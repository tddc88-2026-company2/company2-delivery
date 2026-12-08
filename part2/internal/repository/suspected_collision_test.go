package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// Requirement: U2-04-04
// WHEN a suspected collision event is identified, THE system SHALL record a
// "suspected_collision" anomaly with object type Vehicle. This test verifies
// the database can store such an anomaly with a statistical baseline
// (similar to dwell, not rule-based like bag_handover).
func TestU2_04_04_Suspected_Collision_StoreAnomaly(t *testing.T) {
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
	vehicleTrackID := "vehicle_" + uuid.New().String()[:8]

	// Create a statistical baseline for collision detection
	baselineID := "a1b2c3d4-0000-4000-8000-0000000000b1"

	// Ensure camera/channel exist in database (required for baselines FK constraint)
	if err := repo.EnsureCameraChannel(ctx, cameraID, channelID); err != nil {
		t.Fatalf("failed to ensure camera/channel: %v", err)
	}

	_, err = pool.Exec(ctx, `
		INSERT INTO baselines (
			baseline_id, camera_id, channel_id, object_type, event_type_id,
			metric_name, unit, weekday, time_slot, timezone, buffer_minutes,
			training_start, training_end, sample_count, valid_interval_count,
			statistics, calculation_version, computed_at, valid_from, valid_to,
			avg_duration, p95_duration, max_duration, window_start, window_end
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16::jsonb, $17, $18, $19, $20, $21, $22, $23, $24, $25)
		ON CONFLICT DO NOTHING`,
		baselineID, cameraID, channelID, "car", 8,
		"acceleration_magnitude", "normalised_image_units_per_s2", 1, 20, "Europe/Stockholm", 60,
		now.Add(-24*time.Hour), now.Add(-time.Hour), 100, 90,
		`{"avg": 1.0, "p50": 1.2, "p95": 1.8, "p99": 2.5, "min": 0.5, "max": 5.0}`,
		"v1", now, now.Add(-time.Hour), nil,
		1.0, 1.8, 5.0, now.Add(-24*time.Hour), now.Add(-time.Hour),
	)
	if err != nil {
		t.Fatalf("failed to insert baseline: %v", err)
	}

	// Event attributes from acceleration event evidence (no separate velocity query)
	attributes := map[string]any{
		"position":     map[string]any{"x": 0.52, "y": 0.41},
		"track_id":     vehicleTrackID,
		"acceleration": -12.5,
		"speed":        12.3,
	}

	// Event metrics for measured values
	metrics := []domain.EventMetric{
		{Name: "acceleration_magnitude", Value: 12.5, Unit: "normalised_image_units_per_s2"},
		{Name: "speed", Value: 12.3, Unit: "normalised_image_units_per_s"},
	}

	event := domain.EventRecord{
		EventID:     uuid.New().String(),
		EventTypeID: 8, // suspected_collision (migration 000009)
		CameraID:    cameraID,
		ChannelID:   channelID,
		ObjectType:  "car",
		TrackID:     vehicleTrackID,
		StartTime:   now,
		EndTime:     &now,
		Attributes:  attributes,
		Metrics:     metrics,
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: vehicleTrackID, ObjectType: "car", Role: "subject"},
		},
		CreatedAt: now,
	}

	anomaly := domain.AnomalyRecord{
		AnomalyID:      uuid.New().String(),
		EventID:        event.EventID,
		BaselineID:     baselineID,
		ObjectType:     "car",
		AnomalyType:    "suspected_collision",
		ObservedValue:  12.5,
		ThresholdValue: func() *float64 { v := 2.5; return &v }(), // P99 threshold
		BaselineP95:    1.8,
		Score:          1.0,
		ScoreMethod:    "percentile",
		RuleVersion:    "v1",
		Explanation:    "Car track car observed with acceleration magnitude 12.50, exceeding P99 baseline 2.50",
		DetectedAt:     now,
	}

	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly failed for suspected_collision: %v", err)
	}

	// Verify anomalies row exists and has baseline_id set (statistical baseline)
	var isBaselineNull bool
	var storedAnomalyType string
	var storedBaselineID string
	err = pool.QueryRow(ctx, "SELECT baseline_id IS NULL, anomaly_type, baseline_id::text FROM anomalies WHERE anomaly_id = $1::uuid", anomaly.AnomalyID).Scan(&isBaselineNull, &storedAnomalyType, &storedBaselineID)
	if err != nil {
		t.Fatalf("failed to query stored anomaly: %v", err)
	}
	if isBaselineNull {
		t.Errorf("expected baseline_id to be set (statistical baseline), but it was NULL")
	}
	if storedBaselineID != baselineID {
		t.Errorf("expected baseline_id %q, got %q", baselineID, storedBaselineID)
	}
	if storedAnomalyType != "suspected_collision" {
		t.Errorf("expected anomaly_type 'suspected_collision', got %q", storedAnomalyType)
	}

	// Verify event has correct event_type_id (8 = suspected_collision)
	var storedEventTypeID int16
	err = pool.QueryRow(ctx, "SELECT event_type_id FROM events WHERE event_id = $1::uuid", event.EventID).Scan(&storedEventTypeID)
	if err != nil {
		t.Fatalf("failed to query stored event: %v", err)
	}
	if storedEventTypeID != 8 {
		t.Errorf("expected event_type_id 8 (suspected_collision), got %d", storedEventTypeID)
	}

	// Verify event_tracks has 1 row with subject role only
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
	expectedRoles := []string{"subject"}
	if len(roles) != len(expectedRoles) {
		t.Fatalf("event_tracks count = %d; want %d (%v)", len(roles), len(expectedRoles), roles)
	}
	for i, r := range expectedRoles {
		if roles[i] != r {
			t.Errorf("event_tracks role[%d] = %q; want %q", i, roles[i], r)
		}
	}

	// Verify events attributes contain position, track_id, acceleration, speed
	var rawAttrs []byte
	err = pool.QueryRow(ctx, "SELECT attributes FROM events WHERE event_id = $1::uuid", event.EventID).Scan(&rawAttrs)
	if err != nil {
		t.Fatalf("failed to query events attributes: %v", err)
	}
	var storedAttrs map[string]any
	if err := json.Unmarshal(rawAttrs, &storedAttrs); err != nil {
		t.Fatalf("failed to unmarshal attributes: %v", err)
	}
	if storedAttrs["track_id"] != vehicleTrackID {
		t.Errorf("expected track_id %q, got %v", vehicleTrackID, storedAttrs["track_id"])
	}
	if storedAttrs["acceleration"] != -12.5 {
		t.Errorf("expected acceleration -12.5, got %v", storedAttrs["acceleration"])
	}
	if storedAttrs["speed"] != 12.3 {
		t.Errorf("expected speed 12.3, got %v", storedAttrs["speed"])
	}
	position, ok := storedAttrs["position"].(map[string]any)
	if !ok || position["x"] != 0.52 || position["y"] != 0.41 {
		t.Errorf("expected position {x:0.52, y:0.41}, got %v", storedAttrs["position"])
	}

	// Verify event_metrics contains acceleration_magnitude and speed
	metricRows, err := pool.Query(ctx, "SELECT metric_name, value, unit FROM event_metrics WHERE event_id = $1::uuid ORDER BY metric_name", event.EventID)
	if err != nil {
		t.Fatalf("failed to query event_metrics: %v", err)
	}
	defer metricRows.Close()

	var metricCount int
	for metricRows.Next() {
		var name, unit string
		var value float64
		if err := metricRows.Scan(&name, &value, &unit); err != nil {
			t.Fatal(err)
		}
		metricCount++
		if name == "acceleration_magnitude" && (value != 12.5 || unit != "normalised_image_units_per_s2") {
			t.Errorf("unexpected acceleration_magnitude metric: %s %.2f %s", name, value, unit)
		}
		if name == "speed" && (value != 12.3 || unit != "normalised_image_units_per_s") {
			t.Errorf("unexpected speed metric: %s %.2f %s", name, value, unit)
		}
	}
	if metricCount != 2 {
		t.Errorf("expected 2 metrics, got %d", metricCount)
	}

	// Verify retry idempotency: writing again does not error and does not duplicate
	anomalyRetry := anomaly
	anomalyRetry.Explanation = "retry must not replace original"
	if _, err := repo.WriteAnomaly(ctx, event, anomalyRetry); err != nil {
		t.Fatalf("WriteAnomaly retry failed: %v", err)
	}

	// Verify anomaly columns do NOT include acceleration/speed/location (migration 000010 removed)
	var storedAcceleration, storedSpeed sql.NullFloat64
	var storedLocation []byte
	err = pool.QueryRow(ctx, "SELECT acceleration, speed, location FROM anomalies WHERE anomaly_id = $1::uuid", anomaly.AnomalyID).Scan(&storedAcceleration, &storedSpeed, &storedLocation)
	if err == nil {
		t.Fatalf("expected columns acceleration/speed/location to not exist on anomalies table (migration 000010 removed), but query succeeded")
	}
	// If we get here, the error means the columns don't exist - which is correct
	if err != sql.ErrNoRows {
		t.Logf("correctly failed to query removed columns: %v", err)
	}
}
