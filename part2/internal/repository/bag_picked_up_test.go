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

// Requirement: U2-15-02
// WHEN a "bag picked up" anomaly is recorded, THE system SHALL store
// the picker's track ID (human_track_ID), item pickup location (pickup_position),
// camera ID, and timestamp.
func TestU2_15_02_StoreBagPickedUpAnomalyFields(t *testing.T) {
	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

	pickupTime := time.Date(2026, 11, 5, 10, 30, 0, 0, time.UTC)
	camID := "00000000-0000-0000-0000-0000000000c1"
	channelID := "1"
	humanTrackID := "person_999"

	pickupPos := map[string]any{"x": 0.52, "y": 0.38}
	attributes := map[string]any{
		"pickup_position": pickupPos,
		"position":        pickupPos,
		"human_track_id":  humanTrackID,
	}

	event := domain.EventRecord{
		EventID:     "c5e3d4f6-0000-4000-8000-0000000000e3",
		EventTypeID: 6, // bag_picked_up (seeded in migration 000006)
		CameraID:    camID,
		ChannelID:   channelID,
		ObjectType:  "bag",
		StartTime:   pickupTime,
		EndTime:     &pickupTime,
		Attributes:  attributes,
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: humanTrackID, ObjectType: "human", Role: "subject"},
		},
		CreatedAt: pickupTime,
	}

	anomaly := domain.AnomalyRecord{
		AnomalyID:      "c5e3d4f6-0000-4000-8000-0000000000a3",
		EventID:        event.EventID,
		BaselineID:     "", // Boolean / discrete event without statistical baseline (migration 000005)
		ObjectType:     "bag",
		AnomalyType:    "bag_picked_up",
		ObservedValue:  1.0,
		ThresholdValue: nil,
		BaselineP95:    0.0,
		Score:          1.0,
		ScoreMethod:    "rule_trigger",
		RuleVersion:    "v1",
		Explanation:    "Bag picked up: object retrieved at pickup position (0.52, 0.38) by track person_999",
		DetectedAt:     pickupTime,
	}

	if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed for bag picked up: %v", err)
	}

	// 1. Verify transaction commit
	if !tx.committed {
		t.Error("bag picked up transaction was not committed")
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
	if eventArgs[1] != int16(6) {
		t.Errorf("event_type_id = %v; want 6 (bag_picked_up)", eventArgs[1])
	}
	if eventArgs[2] != camID {
		t.Errorf("camera_id = %v; want %q", eventArgs[2], camID)
	}
	if eventArgs[3] != channelID {
		t.Errorf("channel_id = %v; want %q", eventArgs[3], channelID)
	}
	if eventArgs[4] != pickupTime {
		t.Errorf("start_time = %v; want %v", eventArgs[4], pickupTime)
	}

	// Parse JSON attributes
	var storedAttrs map[string]any
	if err := json.Unmarshal([]byte(eventArgs[6].(string)), &storedAttrs); err != nil {
		t.Fatalf("failed to unmarshal stored event attributes: %v", err)
	}
	if storedAttrs["human_track_id"] != humanTrackID {
		t.Errorf("attributes human_track_id = %v; want %q", storedAttrs["human_track_id"], humanTrackID)
	}
	posMap, ok := storedAttrs["pickup_position"].(map[string]any)
	if !ok || posMap["x"] != 0.52 || posMap["y"] != 0.38 {
		t.Errorf("attributes pickup_position = %v; want (0.52, 0.38)", storedAttrs["pickup_position"])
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
	if anomalyArgs[3] != "bag_picked_up" {
		t.Errorf("anomaly_type = %v; want 'bag_picked_up'", anomalyArgs[3])
	}
}

// Run only against a disposable test database: migrations and fixtures are real.
func TestWriteAnomaly_Integration_BagPickedUp(t *testing.T) {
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
	humanTrackID := "picker_" + uuid.New().String()[:8]

	pickupPos := map[string]any{"x": 0.52, "y": 0.38}
	attributes := map[string]any{
		"pickup_position": pickupPos,
		"position":        pickupPos,
		"human_track_id":  humanTrackID,
	}

	event := domain.EventRecord{
		EventID:     uuid.New().String(),
		EventTypeID: 6, // bag_picked_up (seeded in migration 000006)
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
		AnomalyType:    "bag_picked_up",
		ObservedValue:  1.0,
		ThresholdValue: nil,
		BaselineP95:    0.0,
		Score:          1.0,
		ScoreMethod:    "rule_trigger",
		RuleVersion:    "v1",
		Explanation:    "Bag picked up anomaly detected at pickup position (0.52, 0.38)",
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
	if storedAnomalyType != "bag_picked_up" {
		t.Errorf("expected anomaly_type 'bag_picked_up', got %q", storedAnomalyType)
	}

	// Verify event_tracks has the subject role and is linked to the picker's track
	var role string
	var linkedSourceTrackID string
	err = pool.QueryRow(ctx, `
		SELECT et.role, t.source_track_id 
		FROM event_tracks et
		JOIN tracks t ON et.track_id = t.track_id
		WHERE et.event_id = $1::uuid`,
		event.EventID,
	).Scan(&role, &linkedSourceTrackID)
	if err != nil {
		t.Fatalf("failed to query event_tracks with tracks: %v", err)
	}
	if role != "subject" {
		t.Errorf("event_tracks role = %q; want 'subject'", role)
	}
	if linkedSourceTrackID != humanTrackID {
		t.Errorf("event_tracks linked track = %q; want picker track ID %q", linkedSourceTrackID, humanTrackID)
	}

	// Verify events row has event_type_id = 6 and attributes
	var storedEventTypeID int16
	var rawAttrs []byte
	err = pool.QueryRow(ctx, "SELECT event_type_id, attributes FROM events WHERE event_id = $1::uuid", event.EventID).Scan(&storedEventTypeID, &rawAttrs)
	if err != nil {
		t.Fatalf("failed to query events: %v", err)
	}
	if storedEventTypeID != 6 {
		t.Errorf("events event_type_id = %d; want 6", storedEventTypeID)
	}
	var storedAttrs map[string]any
	if err := json.Unmarshal(rawAttrs, &storedAttrs); err != nil {
		t.Fatalf("failed to unmarshal attributes: %v", err)
	}
	if storedAttrs["human_track_id"] != humanTrackID {
		t.Errorf("unexpected attributes: %v", storedAttrs)
	}

	// Verify retry idempotency: writing again does not error and does not duplicate
	anomalyRetry := anomaly
	anomalyRetry.Explanation = "retry must not replace original"
	if _, err := repo.WriteAnomaly(ctx, event, anomalyRetry); err != nil {
		t.Fatalf("WriteAnomaly retry failed: %v", err)
	}

	var anomalyCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM anomalies WHERE anomaly_id = $1::uuid", anomaly.AnomalyID).Scan(&anomalyCount)
	if err != nil {
		t.Fatalf("failed to query anomaly count after retry: %v", err)
	}
	if anomalyCount != 1 {
		t.Errorf("anomaly count after retry = %d; want 1", anomalyCount)
	}

	var storedExplanation string
	err = pool.QueryRow(ctx, "SELECT explanation FROM anomalies WHERE anomaly_id = $1::uuid", anomaly.AnomalyID).Scan(&storedExplanation)
	if err != nil {
		t.Fatalf("failed to query explanation after retry: %v", err)
	}
	if storedExplanation != anomaly.Explanation {
		t.Errorf("anomaly explanation overwritten on retry: got %q, want original %q", storedExplanation, anomaly.Explanation)
	}
}
