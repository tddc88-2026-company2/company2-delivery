package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
)

// Requirement: U2-20-03, U2-20-04, U2-20-05
// THE system SHALL retrieve the latest matching P99 baseline from PostgreSQL, and WHEN an
// anomaly is recorded SHALL store the camera ID, zone, object class, timestamp, observed
// occupancy, P99 threshold, and baseline reference.
// The test proves against PostgreSQL that baseline write/lookup works for event type 13,
// that PostgreSQL accepts the event and anomaly with every required value stored,
// and that writing them again is idempotent.
func TestU2_20_04_ZoneOccupancyPersistence_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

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

	camID, channelID, now := uuid.NewString(), "1", time.Now().UTC()
	if err := repo.EnsureCameraChannel(ctx, camID, channelID); err != nil {
		t.Fatal(err)
	}
	zoneID, err := repo.EnsureZone(ctx, camID, channelID, "Concourse")
	if err != nil {
		t.Fatal(err)
	}
	poly := []geometry.Position{{X: 0.1, Y: 0.1}, {X: 0.9, Y: 0.1}, {X: 0.9, Y: 0.9}}
	zvID, err := repo.CreateZoneVersion(ctx, zoneID, 1, poly, now.Add(-time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}

	const p99 = 5.0
	validIntervals := int64(1)
	baselineID, err := repo.WriteBaseline(ctx, domain.BaselineRecord{
		CameraID: camID, ChannelID: channelID, ZoneVersionID: &zvID, ObjectType: "human",
		EventTypeID: 13, MetricName: "max_zone_occupancy", Unit: "objects",
		Weekday: 2, TimeSlot: 24, Timezone: "UTC", BufferMinutes: 60,
		TrainingStart: now.Add(-24 * time.Hour), TrainingEnd: now, SampleCount: 50,
		ValidIntervalCount: &validIntervals,
		Statistics:         domain.BaselineStatistics{Avg: 2.0, P50: 2.0, P95: 4.0, P99: p99, Min: 0.0, Max: 8.0},
		CalculationVersion: "v1", ComputedAt: now, ValidFrom: now,
	})
	if err != nil {
		t.Fatal(err)
	}

	stored, ok, err := repo.LatestBaseline(ctx, BaselineLookup{
		CameraID: camID, ChannelID: channelID, ZoneVersionID: &zvID, ObjectType: "human",
		EventTypeID: 13, MetricName: "max_zone_occupancy", Weekday: 2, TimeSlot: 24,
		Timezone: "UTC", BufferMinutes: 60,
	})
	if err != nil || !ok || stored.BaselineID != baselineID || stored.Statistics.P99 != p99 {
		t.Fatalf("LatestBaseline failed: stored=%+v ok=%v err=%v", stored, ok, err)
	}

	eventID := uuid.NewString()
	p99Copy := p99
	event := domain.EventRecord{
		EventID: eventID, EventTypeID: 13, CameraID: camID, ChannelID: channelID, ZoneVersionID: &zvID,
		ObjectType: "human", StartTime: now, EndTime: &now, CreatedAt: now, IsAnomaly: true,
		BaselineIDs: []string{baselineID},
		Attributes: map[string]any{
			"camera_id": camID, "channel_id": channelID, "zone_id": zoneID, "zone_version_id": zvID,
			"object_type": "human", "occupancy_count": 9, "observed_occupancy": 9, "p99_threshold": p99,
		},
		Metrics: []domain.EventMetric{
			{Name: "occupancy_count", Value: 9.0, Unit: "objects"},
			{Name: "p99_threshold", Value: p99, Unit: "objects"},
		},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: eventID, BaselineID: baselineID, ObjectType: "human",
		AnomalyType: "unusual_zone_occupancy", ObservedValue: 9.0, ThresholdValue: &p99Copy,
		BaselineP95: 4.0, Score: 1.0, ScoreMethod: "percentile", RuleVersion: "v1",
		Explanation: "Human occupancy in zone Concourse reached 9 objects", DetectedAt: now,
	}

	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly initial: %v", err)
	}

	// Perturb observed value on retry to prove ON CONFLICT DO NOTHING preserves original row.
	retryAnomaly := anomaly
	retryAnomaly.ObservedValue = 99.0
	if _, err := repo.WriteAnomaly(ctx, event, retryAnomaly); err != nil {
		t.Fatalf("WriteAnomaly retry: %v", err)
	}

	var typeID int
	var gotZV, gotCam, gotZone, gotOccupancy string
	var isAnomaly bool
	err = pool.QueryRow(ctx, `SELECT event_type_id, zone_version_id::text, camera_id::text, is_anomaly,
		attributes->>'zone_id', attributes->>'occupancy_count' FROM events WHERE event_id = $1::uuid`, eventID).
		Scan(&typeID, &gotZV, &gotCam, &isAnomaly, &gotZone, &gotOccupancy)
	if err != nil {
		t.Fatalf("read event: %v", err)
	}
	if typeID != 13 || gotZV != zvID || gotCam != camID || !isAnomaly || gotZone != zoneID || gotOccupancy != "9" {
		t.Errorf("persisted event mismatch: type=%d zv=%s cam=%s isAnomaly=%v zone=%s count=%s",
			typeID, gotZV, gotCam, isAnomaly, gotZone, gotOccupancy)
	}

	var anomalyCount int
	var gotObserved, gotThreshold float64
	var gotBaselineID string
	if err := pool.QueryRow(ctx, `SELECT count(*), coalesce(max(observed_value), 0), coalesce(max(threshold_value), 0), coalesce(max(baseline_id::text), '') FROM anomalies WHERE event_id = $1::uuid`, eventID).
		Scan(&anomalyCount, &gotObserved, &gotThreshold, &gotBaselineID); err != nil {
		t.Fatalf("query anomalies: %v", err)
	}
	if anomalyCount != 1 || gotObserved != 9.0 || gotThreshold != p99 || gotBaselineID != baselineID {
		t.Errorf("persisted anomaly mismatch: count=%d observed=%v threshold=%v baseline=%s; want 1, 9.0, %v, %s",
			anomalyCount, gotObserved, gotThreshold, gotBaselineID, p99, baselineID)
	}

	var linkedBaseline string
	if err := pool.QueryRow(ctx, `SELECT baseline_id::text FROM event_baselines WHERE event_id = $1::uuid`, eventID).Scan(&linkedBaseline); err != nil {
		t.Fatalf("read event_baselines: %v", err)
	}
	if linkedBaseline != baselineID {
		t.Errorf("linked baseline = %q; want %q", linkedBaseline, baselineID)
	}
}
