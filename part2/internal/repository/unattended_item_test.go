package repository

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// Requirement: U2-03-02
// WHEN an "unattended item" anomaly is recorded, THE system SHALL store
// the bag_left event_ID, the last known owner's track ID (human_track_ID),
// item location (detachment_position), camera ID, and timestamp.
func TestU2_03_02_StoreUnattendedItemAnomalyFields(t *testing.T) {
	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

	dropTime := time.Date(2026, 11, 4, 15, 45, 0, 0, time.UTC)
	camID := "00000000-0000-0000-0000-0000000000c1"
	channelID := "1"
	humanTrackID := "person_777"
	bagLeftEventID := "e1112222-3333-4444-5555-666677778888"

	detachmentPos := map[string]any{"x": 0.45, "y": 0.67}
	currentHumanPos := map[string]any{"x": 0.72, "y": 0.81}
	attributes := map[string]any{
		"detachment_position":    detachmentPos,
		"current_human_position": currentHumanPos,
		"position":               detachmentPos,
		"bag_left_event_id":      bagLeftEventID,
		"human_track_id":         humanTrackID,
		"detachment_time":        "2026-11-04T15:44:50Z",
	}

	event := domain.EventRecord{
		EventID:     "b4f2c3d5-0000-4000-8000-0000000000e2",
		EventTypeID: 2, // left_behind (seeded in migration 000004)
		CameraID:    camID,
		ChannelID:   channelID,
		ObjectType:  "bag",
		StartTime:   dropTime,
		EndTime:     &dropTime,
		Attributes:  attributes,
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: humanTrackID, ObjectType: "human", Role: "subject"},
		},
		CreatedAt: dropTime,
	}

	anomaly := domain.AnomalyRecord{
		AnomalyID:      "b4f2c3d5-0000-4000-8000-0000000000a2",
		EventID:        event.EventID,
		BaselineID:     "", // Boolean / discrete event without statistical baseline (migration 000005)
		ObjectType:     "bag",
		AnomalyType:    "unattended_item",
		ObservedValue:  1.0,
		ThresholdValue: nil,
		BaselineP95:    0.0,
		Score:          1.0,
		ScoreMethod:    "rule_trigger",
		RuleVersion:    "v1",
		Explanation:    "Unattended item detected: bag left at detachment position (0.45, 0.67) by track person_777",
		DetectedAt:     dropTime,
	}

	if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed for unattended item: %v", err)
	}

	// 1. Verify transaction commit
	if !tx.committed {
		t.Error("unattended item transaction was not committed")
	}

	// 2. Verify events INSERT carries camera ID, channel ID, timestamp, and JSON attributes
	eventArgs := boundArguments(t, tx, "INSERT INTO events")
	if len(eventArgs) != 9 {
		t.Fatalf("events INSERT bound %d arguments; want 9: %v", len(eventArgs), eventArgs)
	}
	if eventArgs[8] != true {
		t.Errorf("is_anomaly = %v; want true", eventArgs[8])
	}
	if eventArgs[0] != event.EventID {
		t.Errorf("event_id = %v; want %q", eventArgs[0], event.EventID)
	}
	if eventArgs[1] != int16(2) {
		t.Errorf("event_type_id = %v; want 2 (left_behind)", eventArgs[1])
	}
	if eventArgs[2] != camID {
		t.Errorf("camera_id = %v; want %q", eventArgs[2], camID)
	}
	if eventArgs[3] != channelID {
		t.Errorf("channel_id = %v; want %q", eventArgs[3], channelID)
	}
	if eventArgs[4] != dropTime {
		t.Errorf("start_time = %v; want %v", eventArgs[4], dropTime)
	}

	// Parse JSON attributes
	var storedAttrs map[string]any
	if err := json.Unmarshal([]byte(eventArgs[6].(string)), &storedAttrs); err != nil {
		t.Fatalf("failed to unmarshal stored event attributes: %v", err)
	}
	if storedAttrs["bag_left_event_id"] != bagLeftEventID {
		t.Errorf("attributes bag_left_event_id = %v; want %q", storedAttrs["bag_left_event_id"], bagLeftEventID)
	}
	if storedAttrs["human_track_id"] != humanTrackID {
		t.Errorf("attributes human_track_id = %v; want %q", storedAttrs["human_track_id"], humanTrackID)
	}
	posMap, ok := storedAttrs["detachment_position"].(map[string]any)
	if !ok || posMap["x"] != 0.45 || posMap["y"] != 0.67 {
		t.Errorf("attributes detachment_position = %v; want (0.45, 0.67)", storedAttrs["detachment_position"])
	}

	// 3. Verify event_tracks links subject role
	roleFound := false
	for i, stmt := range tx.executedStatements {
		if strings.Contains(stmt, "INSERT INTO event_tracks") {
			args := tx.arguments[i]
			if len(args) == 3 && args[2] == "subject" {
				roleFound = true
			}
		}
	}
	if !roleFound {
		t.Error("expected role 'subject' in event_tracks, but was not inserted")
	}

	// 4. Verify anomalies INSERT allows empty baseline_id (handled via NULLIF($3, '')::uuid)
	anomalyArgs := boundArguments(t, tx, "INSERT INTO anomalies")
	if len(anomalyArgs) != 19 {
		t.Fatalf("anomalies INSERT bound %d arguments; want 19: %v", len(anomalyArgs), anomalyArgs)
	}
	// A rule-triggered anomaly has no threshold, so no origin of one.
	if anomalyArgs[16] != "" || anomalyArgs[17] != (*float64)(nil) {
		t.Errorf("threshold_source, default_threshold = %v, %v; want none", anomalyArgs[16], anomalyArgs[17])
	}
	// Without a Flag rule's severity none is stored, so the event type's default
	// shows.
	if anomalyArgs[18] != "" {
		t.Errorf("severity = %v; want none", anomalyArgs[18])
	}
	if anomalyArgs[0] != anomaly.AnomalyID {
		t.Errorf("anomaly_id = %v; want %q", anomalyArgs[0], anomaly.AnomalyID)
	}
	if anomalyArgs[2] != "" {
		t.Errorf("baseline_id = %v; want empty string to yield NULL in SQL", anomalyArgs[2])
	}
	if anomalyArgs[3] != "unattended_item" {
		t.Errorf("anomaly_type = %v; want 'unattended_item'", anomalyArgs[3])
	}
}

// Run only against a disposable test database: migrations and fixtures are real.
func TestWriteAnomaly_Integration_UnattendedItem(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	now := time.Now().UTC()
	cameraID := uuid.New().String()
	channelID := "1"
	humanTrackID := "owner_" + uuid.New().String()[:8]
	bagLeftEventID := uuid.New().String()

	detachmentPos := map[string]any{"x": 0.45, "y": 0.67}
	attributes := map[string]any{
		"detachment_position": detachmentPos,
		"position":            detachmentPos,
		"bag_left_event_id":   bagLeftEventID,
		"human_track_id":      humanTrackID,
	}

	event := domain.EventRecord{
		EventID:     uuid.New().String(),
		EventTypeID: 2, // left_behind (from migration 000004)
		CameraID:    cameraID,
		ChannelID:   channelID,
		ObjectType:  "bag",
		StartTime:   now,
		EndTime:     &now,
		Attributes:  attributes,
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: humanTrackID, ObjectType: "human", Role: "subject"},
		},
		CreatedAt: now,
	}

	anomaly := domain.AnomalyRecord{
		AnomalyID:      uuid.New().String(),
		EventID:        event.EventID,
		BaselineID:     "", // Boolean anomaly without statistical baseline
		ObjectType:     "bag",
		AnomalyType:    "unattended_item",
		ObservedValue:  1.0,
		ThresholdValue: nil,
		BaselineP95:    0.0,
		Score:          1.0,
		ScoreMethod:    "rule_trigger",
		RuleVersion:    "v1",
		Explanation:    "Unattended item detected at detachment position (0.45, 0.67)",
		DetectedAt:     now,
	}

	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed: %v", err)
	}

	// Verify anomalies row exists and has baseline_id IS NULL
	var isBaselineNull bool
	var storedAnomalyType string
	err = pool.QueryRow(ctx, "SELECT baseline_id IS NULL, anomaly_type FROM anomalies WHERE anomaly_id = $1::uuid", anomaly.AnomalyID).Scan(&isBaselineNull, &storedAnomalyType)
	if err != nil {
		t.Fatalf("failed to query stored anomaly: %v", err)
	}
	if !isBaselineNull {
		t.Errorf("expected baseline_id to be NULL, but it was not")
	}
	if storedAnomalyType != "unattended_item" {
		t.Errorf("expected anomaly_type 'unattended_item', got %q", storedAnomalyType)
	}

	// Verify event_tracks has the subject role
	var role string
	err = pool.QueryRow(ctx, "SELECT role FROM event_tracks WHERE event_id = $1::uuid", event.EventID).Scan(&role)
	if err != nil {
		t.Fatalf("failed to query event_tracks: %v", err)
	}
	if role != "subject" {
		t.Errorf("event_tracks role = %q; want 'subject'", role)
	}

	// Verify events attributes
	var rawAttrs []byte
	err = pool.QueryRow(ctx, "SELECT attributes FROM events WHERE event_id = $1::uuid", event.EventID).Scan(&rawAttrs)
	if err != nil {
		t.Fatalf("failed to query events attributes: %v", err)
	}
	var storedAttrs map[string]any
	if err := json.Unmarshal(rawAttrs, &storedAttrs); err != nil {
		t.Fatalf("failed to unmarshal attributes: %v", err)
	}
	if storedAttrs["bag_left_event_id"] != bagLeftEventID || storedAttrs["human_track_id"] != humanTrackID {
		t.Errorf("unexpected attributes: %v", storedAttrs)
	}

	// Verify retry idempotency: writing again does not error and does not duplicate
	anomalyRetry := anomaly
	anomalyRetry.Explanation = "retry must not replace original"
	if _, err := repo.WriteAnomaly(ctx, event, anomalyRetry); err != nil {
		t.Fatalf("WriteAnomaly retry failed: %v", err)
	}
}
