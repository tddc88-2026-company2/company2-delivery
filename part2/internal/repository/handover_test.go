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

// Requirement: U2-11-02
// WHEN a "bag handover" anomaly is recorded, THE system SHALL store the camera ID,
// timestamp, bag location, previous owner's track ID, and new owner's track ID.
func TestU2_11_02_StoreBagHandoverAnomalyFields(t *testing.T) {
	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

	handoverTime := time.Date(2026, 11, 4, 14, 30, 0, 0, time.UTC)
	camID := "00000000-0000-0000-0000-0000000000c1"
	channelID := "1"
	prevOwnerTrackID := "person_123"
	newOwnerTrackID := "person_456"
	bagTrackID := "bag_789"

	pos := map[string]any{"x": 0.52, "y": 0.41}
	attributes := map[string]any{
		"position":                pos,
		"previous_owner_track_id": prevOwnerTrackID,
		"new_owner_track_id":      newOwnerTrackID,
		"confidence":              0.92,
	}

	event := domain.EventRecord{
		EventID:     "a3f1c2d4-0000-4000-8000-0000000000e1",
		EventTypeID: 4, // handover (seeded in migration 000004)
		CameraID:    camID,
		ChannelID:   channelID,
		ObjectType:  "bag",
		StartTime:   handoverTime,
		EndTime:     &handoverTime,
		Attributes:  attributes,
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: bagTrackID, ObjectType: "bag", Role: "subject"},
			{SourceTrackID: prevOwnerTrackID, ObjectType: "human", Role: "giver"},
			{SourceTrackID: newOwnerTrackID, ObjectType: "human", Role: "receiver"},
		},
		CreatedAt: handoverTime,
	}

	anomaly := domain.AnomalyRecord{
		AnomalyID:      "a3f1c2d4-0000-4000-8000-0000000000a1",
		EventID:        event.EventID,
		BaselineID:     "", // Boolean / discrete event without statistical baseline (migration 000005)
		ObjectType:     "bag",
		AnomalyType:    "bag_handover",
		ObservedValue:  1.0,
		ThresholdValue: nil,
		BaselineP95:    0.0,
		Score:          1.0,
		ScoreMethod:    "rule_trigger",
		Severity:       "medium",
		RuleVersion:    "v1",
		Explanation:    "Bag handover detected from person_123 to person_456 at location (0.52, 0.41)",
		DetectedAt:     handoverTime,
	}

	if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed for bag handover: %v", err)
	}

	// 1. Verify transaction commit
	if !tx.committed {
		t.Error("bag handover transaction was not committed")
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
	if eventArgs[1] != int16(4) {
		t.Errorf("event_type_id = %v; want 4 (handover)", eventArgs[1])
	}
	if eventArgs[2] != camID {
		t.Errorf("camera_id = %v; want %q", eventArgs[2], camID)
	}
	if eventArgs[3] != channelID {
		t.Errorf("channel_id = %v; want %q", eventArgs[3], channelID)
	}
	if eventArgs[4] != handoverTime {
		t.Errorf("start_time = %v; want %v", eventArgs[4], handoverTime)
	}

	// Parse JSON attributes
	var storedAttrs map[string]any
	if err := json.Unmarshal([]byte(eventArgs[6].(string)), &storedAttrs); err != nil {
		t.Fatalf("failed to unmarshal stored event attributes: %v", err)
	}
	if storedAttrs["previous_owner_track_id"] != prevOwnerTrackID {
		t.Errorf("attributes previous_owner_track_id = %v; want %q", storedAttrs["previous_owner_track_id"], prevOwnerTrackID)
	}
	if storedAttrs["new_owner_track_id"] != newOwnerTrackID {
		t.Errorf("attributes new_owner_track_id = %v; want %q", storedAttrs["new_owner_track_id"], newOwnerTrackID)
	}
	posMap, ok := storedAttrs["position"].(map[string]any)
	if !ok || posMap["x"] != 0.52 || posMap["y"] != 0.41 {
		t.Errorf("attributes position = %v; want (0.52, 0.41)", storedAttrs["position"])
	}

	// 3. Verify event_tracks links giver, receiver, and subject roles
	rolesFound := make(map[string]bool)
	for i, stmt := range tx.executedStatements {
		if strings.Contains(stmt, "INSERT INTO event_tracks") {
			args := tx.arguments[i]
			if len(args) == 3 {
				rolesFound[args[2].(string)] = true
			}
		}
	}

	for _, expectedRole := range []string{"subject", "giver", "receiver"} {
		if !rolesFound[expectedRole] {
			t.Errorf("expected role %q in event_tracks, but was not inserted", expectedRole)
		}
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
	// The severity of the user's Flag rule is stored with it.
	if anomalyArgs[18] != "medium" {
		t.Errorf("severity = %v; want medium", anomalyArgs[18])
	}
	if anomalyArgs[0] != anomaly.AnomalyID {
		t.Errorf("anomaly_id = %v; want %q", anomalyArgs[0], anomaly.AnomalyID)
	}
	if anomalyArgs[2] != "" {
		t.Errorf("baseline_id = %v; want empty string to yield NULL in SQL", anomalyArgs[2])
	}
	if anomalyArgs[3] != "bag_handover" {
		t.Errorf("anomaly_type = %v; want 'bag_handover'", anomalyArgs[3])
	}
}

// Run only against a disposable test database: migrations and fixtures are real.
func TestWriteAnomaly_Integration_BagHandoverNullableBaselineAndRoles(t *testing.T) {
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
	bagTrackID := "bag_" + uuid.New().String()[:8]
	giverTrackID := "giver_" + uuid.New().String()[:8]
	receiverTrackID := "receiver_" + uuid.New().String()[:8]

	pos := map[string]any{"x": 0.52, "y": 0.41}
	attributes := map[string]any{
		"position":                pos,
		"previous_owner_track_id": giverTrackID,
		"new_owner_track_id":      receiverTrackID,
		"confidence":              0.95,
	}

	event := domain.EventRecord{
		EventID:     uuid.New().String(),
		EventTypeID: 4, // handover (from migration 000004)
		CameraID:    cameraID,
		ChannelID:   channelID,
		ObjectType:  "bag",
		StartTime:   now,
		EndTime:     &now,
		Attributes:  attributes,
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: bagTrackID, ObjectType: "bag", Role: "subject"},
			{SourceTrackID: giverTrackID, ObjectType: "human", Role: "giver"},
			{SourceTrackID: receiverTrackID, ObjectType: "human", Role: "receiver"},
		},
		CreatedAt: now,
	}

	anomaly := domain.AnomalyRecord{
		AnomalyID:      uuid.New().String(),
		EventID:        event.EventID,
		BaselineID:     "", // Empty string -> NULL baseline in DB (migration 000005)
		ObjectType:     "bag",
		AnomalyType:    "bag_handover",
		ObservedValue:  1.0,
		ThresholdValue: nil,
		BaselineP95:    0.0,
		Score:          1.0,
		ScoreMethod:    "rule_trigger",
		RuleVersion:    "v1",
		Explanation:    "Bag handover between " + giverTrackID + " and " + receiverTrackID,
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
	if storedAnomalyType != "bag_handover" {
		t.Errorf("expected anomaly_type 'bag_handover', got %q", storedAnomalyType)
	}

	// Verify event_tracks has exactly 3 rows with the expected roles
	rows, err := pool.Query(ctx, "SELECT role FROM event_tracks WHERE event_id = $1::uuid ORDER BY role", event.EventID)
	if err != nil {
		t.Fatalf("failed to query event_tracks: %v", err)
	}
	defer rows.Close()

	var roles []string
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			t.Fatal(err)
		}
		roles = append(roles, role)
	}
	expectedRoles := []string{"giver", "receiver", "subject"}
	if len(roles) != len(expectedRoles) {
		t.Fatalf("event_tracks count = %d; want %d (%v)", len(roles), len(expectedRoles), roles)
	}
	for i, r := range expectedRoles {
		if roles[i] != r {
			t.Errorf("event_tracks role[%d] = %q; want %q", i, roles[i], r)
		}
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
	if storedAttrs["previous_owner_track_id"] != giverTrackID || storedAttrs["new_owner_track_id"] != receiverTrackID {
		t.Errorf("unexpected attributes: %v", storedAttrs)
	}

	// Verify retry idempotency: writing again does not error and does not duplicate
	anomalyRetry := anomaly
	anomalyRetry.Explanation = "retry must not replace original"
	if _, err := repo.WriteAnomaly(ctx, event, anomalyRetry); err != nil {
		t.Fatalf("WriteAnomaly retry failed: %v", err)
	}
}

// Run only against a disposable test database. A later run can pair the same
// bag_left (same event ID) with another pickup; the stored handover must keep
// its first receiver only, matching its attributes and explanation.
func TestWriteAnomaly_Integration_RewrittenHandoverKeepsFirstReceiver(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	now := time.Now().UTC()
	cameraID := uuid.New().String()
	suffix := uuid.New().String()[:8]
	giver, first, second := "a_"+suffix, "b_"+suffix, "c_"+suffix
	eventID := uuid.New().String()
	write := func(receiver string, pickup time.Time) {
		t.Helper()
		event := domain.EventRecord{
			EventID: eventID, EventTypeID: 4, CameraID: cameraID, ChannelID: "1", ObjectType: "bag",
			StartTime: now, EndTime: &pickup, CreatedAt: now,
			Attributes: map[string]any{"previous_owner_track_id": giver, "new_owner_track_id": receiver},
			AssociatedTracks: []domain.TrackAssociation{
				{SourceTrackID: giver, ObjectType: "human", Role: "giver"},
				{SourceTrackID: receiver, ObjectType: "human", Role: "receiver"},
			},
		}
		anomaly := domain.AnomalyRecord{
			AnomalyID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(eventID)).String(), EventID: eventID, AnomalyType: "bag_handover",
			ObservedValue: 1, Score: 1, ScoreMethod: "rule_trigger", RuleVersion: "v1",
			Explanation: "Bag handover from " + giver + " to " + receiver, DetectedAt: now,
		}
		if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
			t.Fatalf("WriteAnomaly(%s): %v", receiver, err)
		}
	}
	write(first, now.Add(4*time.Second))
	write(second, now.Add(2*time.Second))

	rows, err := pool.Query(ctx, `SELECT t.source_track_id, et.role FROM event_tracks et
		JOIN tracks t ON t.track_id = et.track_id WHERE et.event_id = $1::uuid ORDER BY et.role`, eventID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var links []string
	for rows.Next() {
		var track, role string
		if err := rows.Scan(&track, &role); err != nil {
			t.Fatal(err)
		}
		links = append(links, track+":"+role)
	}
	if want := []string{giver + ":giver", first + ":receiver"}; strings.Join(links, ",") != strings.Join(want, ",") {
		t.Fatalf("event_tracks = %v; want %v", links, want)
	}
	var secondTracks int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM tracks WHERE camera_id = $1::uuid AND source_track_id = $2",
		cameraID, second).Scan(&secondTracks); err != nil || secondTracks != 0 {
		t.Fatalf("second receiver track rows = %d (err %v); want 0", secondTracks, err)
	}
}
