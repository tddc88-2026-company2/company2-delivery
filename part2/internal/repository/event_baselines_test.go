package repository

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// allBoundArguments returns the bound arguments for all executed statements
// containing fragment in order of execution.
func allBoundArguments(tx *mockTx, fragment string) [][]any {
	var matches [][]any
	for i, statement := range tx.executedStatements {
		if strings.Contains(statement, fragment) {
			matches = append(matches, tx.arguments[i])
		}
	}
	return matches
}

// Requirement: U2-19-01
// THE system SHALL store all system events in PostgreSQL with an indication
// of whether they are anomalous.
func TestU2_19_01_StoreAllEventsWithAnomalyStatus(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	camID := "00000000-0000-0000-0000-0000000000c1"
	channelID := "1"

	t.Run("WriteEvent with IsAnomaly=false stores false", func(t *testing.T) {
		tx := &mockTx{}
		repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

		event := domain.EventRecord{
			EventID:     uuid.NewString(),
			EventTypeID: 1,
			CameraID:    camID,
			ChannelID:   channelID,
			ObjectType:  "person",
			StartTime:   now,
			EndTime:     &now,
			CreatedAt:   now,
			IsAnomaly:   false,
		}

		if err := repo.WriteEvent(context.Background(), event); err != nil {
			t.Fatalf("WriteEvent failed: %v", err)
		}
		if !tx.committed {
			t.Error("transaction was not committed")
		}

		eventArgs := boundArguments(t, tx, "INSERT INTO events")
		if len(eventArgs) != 9 {
			t.Fatalf("events INSERT bound %d arguments; want 9", len(eventArgs))
		}
		if eventArgs[8] != false {
			t.Errorf("is_anomaly = %v; want false", eventArgs[8])
		}
	})

	t.Run("WriteEvent with IsAnomaly=true stores true", func(t *testing.T) {
		tx := &mockTx{}
		repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

		event := domain.EventRecord{
			EventID:     uuid.NewString(),
			EventTypeID: 1,
			CameraID:    camID,
			ChannelID:   channelID,
			ObjectType:  "person",
			StartTime:   now,
			EndTime:     &now,
			CreatedAt:   now,
			IsAnomaly:   true,
		}

		if err := repo.WriteEvent(context.Background(), event); err != nil {
			t.Fatalf("WriteEvent failed: %v", err)
		}
		if !tx.committed {
			t.Error("transaction was not committed")
		}

		eventArgs := boundArguments(t, tx, "INSERT INTO events")
		if len(eventArgs) != 9 {
			t.Fatalf("events INSERT bound %d arguments; want 9", len(eventArgs))
		}
		if eventArgs[8] != true {
			t.Errorf("is_anomaly = %v; want true", eventArgs[8])
		}
	})

	t.Run("WriteAnomaly always stores is_anomaly=true on events table", func(t *testing.T) {
		tx := &mockTx{}
		repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

		event := domain.EventRecord{
			EventID:     uuid.NewString(),
			EventTypeID: 1,
			CameraID:    camID,
			ChannelID:   channelID,
			ObjectType:  "person",
			StartTime:   now,
			EndTime:     &now,
			CreatedAt:   now,
			IsAnomaly:   false, // Even if event struct had false, WriteAnomaly enforces true
		}
		anomaly := domain.AnomalyRecord{
			AnomalyID:   uuid.NewString(),
			EventID:     event.EventID,
			BaselineID:  uuid.NewString(),
			AnomalyType: "dwell_time",
			Score:       3.5,
			DetectedAt:  now,
		}

		if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
			t.Fatalf("WriteAnomaly failed: %v", err)
		}
		if !tx.committed {
			t.Error("transaction was not committed")
		}

		eventArgs := boundArguments(t, tx, "INSERT INTO events")
		if len(eventArgs) != 9 {
			t.Fatalf("events INSERT bound %d arguments; want 9", len(eventArgs))
		}
		if eventArgs[8] != true {
			t.Errorf("is_anomaly = %v; want true", eventArgs[8])
		}
	})
}

// Requirement: U2-19-04
// THE system SHALL associate each recorded event with one or more baselines
// in PostgreSQL.
func TestU2_19_04_EventBaselineAssociations(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	camID := "00000000-0000-0000-0000-0000000000c1"
	channelID := "1"

	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

	base1 := uuid.NewString()
	base2 := uuid.NewString()

	event := domain.EventRecord{
		EventID:     uuid.NewString(),
		EventTypeID: 1,
		CameraID:    camID,
		ChannelID:   channelID,
		ObjectType:  "person",
		StartTime:   now,
		EndTime:     &now,
		CreatedAt:   now,
		IsAnomaly:   false,
		BaselineIDs: []string{base1, base2, base1}, // base1 repeated; deduplication should handle it
	}

	if err := repo.WriteEvent(context.Background(), event); err != nil {
		t.Fatalf("WriteEvent failed: %v", err)
	}

	matches := allBoundArguments(tx, "INSERT INTO event_baselines")
	if len(matches) != 2 {
		t.Fatalf("event_baselines INSERT executed %d times; want 2: %v", len(matches), matches)
	}

	// Verify both baseline IDs are bound
	foundBase1, foundBase2 := false, false
	for _, args := range matches {
		if len(args) != 2 {
			t.Fatalf("event_baselines INSERT bound %d args; want 2: %v", len(args), args)
		}
		if args[0] != event.EventID {
			t.Errorf("event_id = %v; want %s", args[0], event.EventID)
		}
		if args[1] == base1 {
			foundBase1 = true
		}
		if args[1] == base2 {
			foundBase2 = true
		}
	}
	if !foundBase1 || !foundBase2 {
		t.Errorf("expected baselines %s and %s in event_baselines inserts, got: %v", base1, base2, matches)
	}
}

// Requirement: U2-19-05
// WHERE an event is produced by a boolean rule rather than a baseline,
// THE system SHALL record no baseline association.
func TestU2_19_05_BooleanEventsHaveNoEventBaselines(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	camID := "00000000-0000-0000-0000-0000000000c1"
	channelID := "1"

	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

	event := domain.EventRecord{
		EventID:     uuid.NewString(),
		EventTypeID: 2, // left_behind boolean rule
		CameraID:    camID,
		ChannelID:   channelID,
		ObjectType:  "bag",
		StartTime:   now,
		EndTime:     &now,
		CreatedAt:   now,
		BaselineIDs: nil, // No baselines
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID:   uuid.NewString(),
		EventID:     event.EventID,
		BaselineID:  "", // Boolean anomaly without statistical baseline
		AnomalyType: "unattended_item",
		Score:       1.0,
		DetectedAt:  now,
	}

	if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed: %v", err)
	}

	matches := allBoundArguments(tx, "INSERT INTO event_baselines")
	if len(matches) != 0 {
		t.Errorf("expected 0 event_baselines inserts for boolean event, got %d: %v", len(matches), matches)
	}
}

// Requirement: U2-19-04, U2-19-06
// WHEN an anomaly is stored with a statistical baseline, THE system SHALL
// associate the event in event_baselines and link the anomaly via baseline_id.
// (Function name kept for test-doc continuity; see TestU2_19_07_WriteAnomalyWithoutBaselineStoresNullAndNoEventBaselines for NULL baseline_id.)
func TestU2_19_07_WriteAnomalyLinksBaselineInEventBaselines(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	camID := "00000000-0000-0000-0000-0000000000c1"
	channelID := "1"
	baseID := uuid.NewString()

	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

	event := domain.EventRecord{
		EventID:     uuid.NewString(),
		EventTypeID: 1,
		CameraID:    camID,
		ChannelID:   channelID,
		ObjectType:  "person",
		StartTime:   now,
		EndTime:     &now,
		CreatedAt:   now,
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID:   uuid.NewString(),
		EventID:     event.EventID,
		BaselineID:  baseID,
		AnomalyType: "fast_movement",
		Score:       4.2,
		DetectedAt:  now,
	}

	if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed: %v", err)
	}

	// 1. Verify event_baselines links baseID
	matches := allBoundArguments(tx, "INSERT INTO event_baselines")
	if len(matches) != 1 {
		t.Fatalf("expected 1 event_baselines insert, got %d", len(matches))
	}
	if matches[0][0] != event.EventID || matches[0][1] != baseID {
		t.Errorf("event_baselines args = %v; want [%s, %s]", matches[0], event.EventID, baseID)
	}

	// 2. Verify anomalies row links eventID and baselineID
	anomalyArgs := boundArguments(t, tx, "INSERT INTO anomalies")
	if anomalyArgs[0] != anomaly.AnomalyID || anomalyArgs[1] != event.EventID || anomalyArgs[2] != baseID {
		t.Errorf("anomalies row links mismatch: anomaly_id=%v event_id=%v baseline_id=%v",
			anomalyArgs[0], anomalyArgs[1], anomalyArgs[2])
	}
}

// Requirement: U2-19-07
// WHEN storing an anomaly without a baseline (such as a boolean rule),
// THE system SHALL leave anomalies.baseline_id NULL and insert no
// event_baselines association rows.
func TestU2_19_07_WriteAnomalyWithoutBaselineStoresNullAndNoEventBaselines(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	camID := "00000000-0000-0000-0000-0000000000c1"
	channelID := "1"

	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())

	event := domain.EventRecord{
		EventID:     uuid.NewString(),
		EventTypeID: 2,
		CameraID:    camID,
		ChannelID:   channelID,
		ObjectType:  "bag",
		StartTime:   now,
		EndTime:     &now,
		CreatedAt:   now,
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID:   uuid.NewString(),
		EventID:     event.EventID,
		BaselineID:  "",
		AnomalyType: "unattended_item",
		Score:       1.0,
		ScoreMethod: "rule_trigger",
		DetectedAt:  now,
	}

	if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed: %v", err)
	}

	if matches := allBoundArguments(tx, "INSERT INTO event_baselines"); len(matches) != 0 {
		t.Fatalf("expected 0 event_baselines inserts for empty BaselineID, got %d: %v", len(matches), matches)
	}

	// Assert the SQL converts empty $3 to NULL via NULLIF($3, '')::uuid.
	anomalyArgs := boundArguments(t, tx, "NULLIF($3, '')::uuid")
	if anomalyArgs[0] != anomaly.AnomalyID || anomalyArgs[1] != event.EventID || anomalyArgs[2] != "" {
		t.Errorf("anomalies args = %v; want anomaly_id=%s, event_id=%s, empty baseline_id ($3 for NULLIF)",
			anomalyArgs[:3], anomaly.AnomalyID, event.EventID)
	}
}

// Migration & Referential Integrity Integration Test (Schema Check; U2-19-08 is covered in baseline_references_test.go).
func TestEventBaselines_Integration_Migration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; PostgreSQL required")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Isolate in temporary schema
	if _, err := tx.Exec(ctx, `
		CREATE TEMP TABLE events (
			event_id UUID PRIMARY KEY,
			created_at TIMESTAMPTZ DEFAULT now()
		);
		CREATE TEMP TABLE baselines (
			baseline_id UUID PRIMARY KEY,
			created_at TIMESTAMPTZ DEFAULT now()
		);
		CREATE TEMP TABLE anomalies (
			anomaly_id UUID PRIMARY KEY,
			event_id UUID,
			baseline_id UUID
		);
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "SET LOCAL search_path TO pg_temp"); err != nil {
		t.Fatal(err)
	}

	up, err := migrations.FS.ReadFile("000012_add_event_baselines_and_is_anomaly.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(up)); err != nil {
		t.Fatalf("up migration failed: %v", err)
	}

	// 1. Verify is_anomaly column exists on events with default FALSE
	var isAnomalyDefault string
	if err := tx.QueryRow(ctx, `
		SELECT column_default
		FROM information_schema.columns
		WHERE table_name = 'events' AND column_name = 'is_anomaly'
	`).Scan(&isAnomalyDefault); err != nil {
		t.Fatalf("failed to query is_anomaly column: %v", err)
	}
	if !strings.Contains(strings.ToLower(isAnomalyDefault), "false") {
		t.Errorf("is_anomaly default = %q; want false", isAnomalyDefault)
	}

	// 2. Test inserting into events, baselines, and event_baselines
	eventID := uuid.New()
	baselineID := uuid.New()
	if _, err := tx.Exec(ctx, "INSERT INTO events (event_id) VALUES ($1)", eventID); err != nil {
		t.Fatalf("insert event failed: %v", err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO baselines (baseline_id) VALUES ($1)", baselineID); err != nil {
		t.Fatalf("insert baseline failed: %v", err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO event_baselines (event_id, baseline_id) VALUES ($1, $2)", eventID, baselineID); err != nil {
		t.Fatalf("insert event_baselines failed: %v", err)
	}

	// 3. Test referential integrity: ON DELETE CASCADE
	if _, err := tx.Exec(ctx, "DELETE FROM events WHERE event_id = $1", eventID); err != nil {
		t.Fatalf("delete event failed: %v", err)
	}
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM event_baselines WHERE event_id = $1", eventID).Scan(&count); err != nil {
		t.Fatalf("query event_baselines count failed: %v", err)
	}
	if count != 0 {
		t.Errorf("expected 0 rows in event_baselines after event deletion; got %d", count)
	}

	// 4. Test down migration executes cleanly
	down, err := migrations.FS.ReadFile("000012_add_event_baselines_and_is_anomaly.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down migration failed: %v", err)
	}

	var tableExists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT FROM information_schema.tables 
			WHERE table_schema = pg_my_temp_schema()::text AND table_name = 'event_baselines'
		)
	`).Scan(&tableExists); err != nil {
		t.Fatal(err)
	}
	if tableExists {
		t.Error("event_baselines table was not dropped by down migration")
	}
}

// Live database integration test: WriteEvent with non-anomalous event
func TestWriteEvent_Integration_NonAnomalousEventAndBaselines(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; PostgreSQL required")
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
	cameraID := uuid.NewString()
	channelID := "1"
	eventID := uuid.NewString()
	baselineID := uuid.NewString()

	if err := repo.EnsureCameraChannel(ctx, cameraID, channelID); err != nil {
		t.Fatalf("ensure camera channel failed: %v", err)
	}

	// Seed a valid baseline row to satisfy foreign key constraint
	_, err = pool.Exec(ctx, `
		INSERT INTO baselines (
			baseline_id, camera_id, channel_id, object_type, event_type_id,
			metric_name, unit, weekday, time_slot, timezone, buffer_minutes,
			training_start, training_end, sample_count, valid_interval_count,
			statistics, calculation_version, computed_at, valid_from
		) VALUES (
			$1::uuid, $2::uuid, $3, 'person', 1,
			'duration', 'seconds', 1, 20, 'Europe/Stockholm', 60,
			$4, $5, 50, 45,
			'{"mean": 10.0, "std_dev": 2.0}'::jsonb, 'v1', now(), $4
		) ON CONFLICT (baseline_id) DO NOTHING`,
		baselineID, cameraID, channelID, now.Add(-24*time.Hour), now,
	)
	if err != nil {
		t.Fatalf("seed baseline failed: %v", err)
	}

	event := domain.EventRecord{
		EventID:     eventID,
		EventTypeID: 1,
		CameraID:    cameraID,
		ChannelID:   channelID,
		ObjectType:  "person",
		StartTime:   now,
		EndTime:     &now,
		CreatedAt:   now,
		IsAnomaly:   false,
		BaselineIDs: []string{baselineID},
	}

	if err := repo.WriteEvent(ctx, event); err != nil {
		t.Fatalf("WriteEvent failed: %v", err)
	}

	// 1. Verify events row has is_anomaly = false
	var isAnomaly bool
	err = pool.QueryRow(ctx, "SELECT is_anomaly FROM events WHERE event_id = $1::uuid", eventID).Scan(&isAnomaly)
	if err != nil {
		t.Fatalf("query events failed: %v", err)
	}
	if isAnomaly {
		t.Errorf("events.is_anomaly = true; want false")
	}

	// 2. Verify event_baselines row exists
	var linkedBaseID string
	err = pool.QueryRow(ctx, "SELECT baseline_id::text FROM event_baselines WHERE event_id = $1::uuid", eventID).Scan(&linkedBaseID)
	if err != nil {
		t.Fatalf("query event_baselines failed: %v", err)
	}
	if linkedBaseID != baselineID {
		t.Errorf("linked baseline_id = %q; want %q", linkedBaseID, baselineID)
	}

	// 3. Verify zero anomalies rows exist
	var anomalyCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM anomalies WHERE event_id = $1::uuid", eventID).Scan(&anomalyCount)
	if err != nil {
		t.Fatalf("query anomalies count failed: %v", err)
	}
	if anomalyCount != 0 {
		t.Errorf("anomalies count = %d; want 0", anomalyCount)
	}
}

// Live database integration test: WriteAnomaly marks is_anomaly=true and links baselines
func TestWriteAnomaly_Integration_SetsIsAnomalyTrueAndLinksBaselines(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; PostgreSQL required")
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
	cameraID := uuid.NewString()
	channelID := "1"
	eventID := uuid.NewString()
	anomalyID := uuid.NewString()
	baselineID := uuid.NewString()

	if err := repo.EnsureCameraChannel(ctx, cameraID, channelID); err != nil {
		t.Fatalf("ensure camera channel failed: %v", err)
	}

	// Seed a valid baseline row
	_, err = pool.Exec(ctx, `
		INSERT INTO baselines (
			baseline_id, camera_id, channel_id, object_type, event_type_id,
			metric_name, unit, weekday, time_slot, timezone, buffer_minutes,
			training_start, training_end, sample_count, valid_interval_count,
			statistics, calculation_version, computed_at, valid_from
		) VALUES (
			$1::uuid, $2::uuid, $3, 'person', 1,
			'duration', 'seconds', 1, 20, 'Europe/Stockholm', 60,
			$4, $5, 50, 45,
			'{"mean": 10.0, "std_dev": 2.0}'::jsonb, 'v1', now(), $4
		) ON CONFLICT (baseline_id) DO NOTHING`,
		baselineID, cameraID, channelID, now.Add(-24*time.Hour), now,
	)
	if err != nil {
		t.Fatalf("seed baseline failed: %v", err)
	}

	event := domain.EventRecord{
		EventID:     eventID,
		EventTypeID: 1,
		CameraID:    cameraID,
		ChannelID:   channelID,
		ObjectType:  "person",
		StartTime:   now,
		EndTime:     &now,
		CreatedAt:   now,
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID:     anomalyID,
		EventID:       eventID,
		BaselineID:    baselineID,
		AnomalyType:   "dwell_time",
		ObservedValue: 45.0,
		Score:         3.8,
		ScoreMethod:   "z_score",
		RuleVersion:   "v1",
		Explanation:   "Person lingered unusually long",
		DetectedAt:    now,
	}

	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed: %v", err)
	}

	// 1. Verify events row has is_anomaly = true
	var isAnomaly bool
	err = pool.QueryRow(ctx, "SELECT is_anomaly FROM events WHERE event_id = $1::uuid", eventID).Scan(&isAnomaly)
	if err != nil {
		t.Fatalf("query events failed: %v", err)
	}
	if !isAnomaly {
		t.Errorf("events.is_anomaly = false; want true")
	}

	// 2. Verify event_baselines row exists
	var linkedBaseID string
	err = pool.QueryRow(ctx, "SELECT baseline_id::text FROM event_baselines WHERE event_id = $1::uuid", eventID).Scan(&linkedBaseID)
	if err != nil {
		t.Fatalf("query event_baselines failed: %v", err)
	}
	if linkedBaseID != baselineID {
		t.Errorf("linked baseline_id = %q; want %q", linkedBaseID, baselineID)
	}

	// 3. Verify anomalies row exists
	var storedAnomalyID string
	err = pool.QueryRow(ctx, "SELECT anomaly_id::text FROM anomalies WHERE anomaly_id = $1::uuid", anomalyID).Scan(&storedAnomalyID)
	if err != nil {
		t.Fatalf("query anomalies failed: %v", err)
	}
	if storedAnomalyID != anomalyID {
		t.Errorf("stored anomaly_id = %q; want %q", storedAnomalyID, anomalyID)
	}
}

// Live database integration test: WriteEvent retry idempotency and multiple baselines
func TestWriteEvent_Integration_MultipleBaselinesAndIdempotency(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; PostgreSQL required")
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
	cameraID := uuid.NewString()
	channelID := "1"
	eventID := uuid.NewString()
	base1 := uuid.NewString()
	base2 := uuid.NewString()

	if err := repo.EnsureCameraChannel(ctx, cameraID, channelID); err != nil {
		t.Fatalf("ensure camera channel failed: %v", err)
	}

	baselinesToSeed := []struct {
		id         string
		metricName string
	}{
		{id: base1, metricName: "duration"},
		{id: base2, metricName: "top_speed"},
	}
	for _, b := range baselinesToSeed {
		_, err = pool.Exec(ctx, `
			INSERT INTO baselines (
				baseline_id, camera_id, channel_id, object_type, event_type_id,
				metric_name, unit, weekday, time_slot, timezone, buffer_minutes,
				training_start, training_end, sample_count, valid_interval_count,
				statistics, calculation_version, computed_at, valid_from
			) VALUES (
				$1::uuid, $2::uuid, $3, 'person', 1,
				$4, 'seconds', 1, 20, 'Europe/Stockholm', 60,
				$5, $6, 50, 45,
				'{"mean": 10.0, "std_dev": 2.0}'::jsonb, 'v1', now(), $5
			) ON CONFLICT (baseline_id) DO NOTHING`,
			b.id, cameraID, channelID, b.metricName, now.Add(-24*time.Hour), now,
		)
		if err != nil {
			t.Fatalf("seed baseline %s failed: %v", b.id, err)
		}
	}

	event := domain.EventRecord{
		EventID:     eventID,
		EventTypeID: 1,
		CameraID:    cameraID,
		ChannelID:   channelID,
		ObjectType:  "person",
		StartTime:   now,
		EndTime:     &now,
		CreatedAt:   now,
		IsAnomaly:   false,
		BaselineIDs: []string{base1, base2},
	}

	// First write
	if err := repo.WriteEvent(ctx, event); err != nil {
		t.Fatalf("first WriteEvent failed: %v", err)
	}

	// Retry write (must be idempotent)
	if err := repo.WriteEvent(ctx, event); err != nil {
		t.Fatalf("retry WriteEvent failed: %v", err)
	}

	// Assert count(*) == 1 on events
	var eventCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM events WHERE event_id = $1::uuid", eventID).Scan(&eventCount)
	if err != nil {
		t.Fatalf("query events count failed: %v", err)
	}
	if eventCount != 1 {
		t.Fatalf("expected exactly 1 row in events on retry; got %d", eventCount)
	}

	// Assert count(*) == 2 on event_baselines
	var baseCount int
	err = pool.QueryRow(ctx, "SELECT count(*) FROM event_baselines WHERE event_id = $1::uuid", eventID).Scan(&baseCount)
	if err != nil {
		t.Fatalf("query event_baselines count failed: %v", err)
	}
	if baseCount != 2 {
		t.Fatalf("expected exactly 2 rows in event_baselines; got %d", baseCount)
	}

	// WriteAnomaly for the same eventID must promote events.is_anomaly from false -> true
	_, err = repo.WriteAnomaly(ctx, event, domain.AnomalyRecord{
		AnomalyID:     uuid.NewString(),
		EventID:       eventID,
		BaselineID:    base1,
		AnomalyType:   "dwell_time",
		ObservedValue: 50.0,
		Score:         0.95,
		ScoreMethod:   "percentile",
		RuleVersion:   "v1",
		Explanation:   "Promoted to anomaly",
		DetectedAt:    now,
	})
	if err != nil {
		t.Fatalf("WriteAnomaly after WriteEvent failed: %v", err)
	}
	var promoted bool
	if err := pool.QueryRow(ctx, "SELECT is_anomaly FROM events WHERE event_id = $1::uuid", eventID).Scan(&promoted); err != nil {
		t.Fatalf("query promoted is_anomaly failed: %v", err)
	}
	if !promoted {
		t.Errorf("events.is_anomaly = false after WriteAnomaly; want true")
	}
}

// Live database integration test: migration 000012 backfills existing anomaly events and event_baselines
func TestMigration000012_BackfillExistingAnomalies_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; PostgreSQL required")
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

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	downSQL, err := migrations.FS.ReadFile("000012_add_event_baselines_and_is_anomaly.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(downSQL)); err != nil {
		t.Fatalf("rollback 000012 inside tx failed: %v", err)
	}

	now := time.Now().UTC()
	camID := uuid.NewString()
	chID := "backfill-ch"
	statEventID := uuid.NewString()
	boolEventID := uuid.NewString()
	baselineID := uuid.NewString()

	if _, err := tx.Exec(ctx, `INSERT INTO cameras (camera_id, name, location, timezone, created_at) VALUES ($1::uuid, 'Cam', 'Lab', 'UTC', $2)`, camID, now); err != nil {
		t.Fatalf("seed camera: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO camera_channels (camera_id, channel_id) VALUES ($1::uuid, $2)`, camID, chID); err != nil {
		t.Fatalf("seed channel: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO baselines (
			baseline_id, camera_id, channel_id, object_type, event_type_id,
			metric_name, unit, weekday, time_slot, timezone, buffer_minutes,
			training_start, training_end, sample_count, statistics,
			calculation_version, computed_at, valid_from
		) VALUES (
			$1::uuid, $2::uuid, $3, 'human', 1,
			'duration', 'seconds', 1, 20, 'UTC', 60,
			$4, $5, 10, '{"avg":5,"p50":5,"p95":10,"p99":15,"min":1,"max":20}'::jsonb,
			'v1', $5, $5
		)`, baselineID, camID, chID, now.Add(-24*time.Hour), now); err != nil {
		t.Fatalf("seed baseline: %v", err)
	}
	for _, eid := range []string{statEventID, boolEventID} {
		if _, err := tx.Exec(ctx, `
			INSERT INTO events (event_id, event_type_id, camera_id, channel_id, start_time, end_time, attributes, created_at)
			VALUES ($1::uuid, 1, $2::uuid, $3, $4, $4, '{}'::jsonb, $4)
		`, eid, camID, chID, now); err != nil {
			t.Fatalf("seed event %s: %v", eid, err)
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO anomalies (anomaly_id, event_id, baseline_id, anomaly_type, observed_value, score, score_method, rule_version, explanation, detected_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'dwell_time', 25, 0.9, 'percentile', 'v1', 'old stat anomaly', $4)
	`, uuid.NewString(), statEventID, baselineID, now); err != nil {
		t.Fatalf("seed stat anomaly: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO anomalies (anomaly_id, event_id, baseline_id, anomaly_type, observed_value, score, score_method, rule_version, explanation, detected_at)
		VALUES ($1::uuid, $2::uuid, NULL, 'unattended_item', 1, 1.0, 'rule_trigger', 'v1', 'old bool anomaly', $3)
	`, uuid.NewString(), boolEventID, now); err != nil {
		t.Fatalf("seed bool anomaly: %v", err)
	}

	upSQL, err := migrations.FS.ReadFile("000012_add_event_baselines_and_is_anomaly.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(upSQL)); err != nil {
		t.Fatalf("re-apply 000012 up failed: %v", err)
	}

	for _, eid := range []string{statEventID, boolEventID} {
		var isAnomaly bool
		if err := tx.QueryRow(ctx, `SELECT is_anomaly FROM events WHERE event_id = $1::uuid`, eid).Scan(&isAnomaly); err != nil {
			t.Fatalf("query event %s: %v", eid, err)
		}
		if !isAnomaly {
			t.Errorf("backfilled event %s has is_anomaly = false; want true", eid)
		}
	}

	var statLinkCount int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM event_baselines WHERE event_id = $1::uuid AND baseline_id = $2::uuid`, statEventID, baselineID).Scan(&statLinkCount); err != nil {
		t.Fatalf("query event_baselines for stat event: %v", err)
	}
	if statLinkCount != 1 {
		t.Errorf("event_baselines count for stat event = %d; want 1", statLinkCount)
	}

	var boolLinkCount int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM event_baselines WHERE event_id = $1::uuid`, boolEventID).Scan(&boolLinkCount); err != nil {
		t.Fatalf("query event_baselines for bool event: %v", err)
	}
	if boolLinkCount != 0 {
		t.Errorf("event_baselines count for bool event = %d; want 0", boolLinkCount)
	}
}
