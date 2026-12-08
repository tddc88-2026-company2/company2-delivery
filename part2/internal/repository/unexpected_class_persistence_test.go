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

// Requirement: U2-22-01, U2-22-03, U2-22-07
// THE system SHALL retrieve the latest matching P99 baseline from PostgreSQL, and WHEN an
// anomaly is recorded SHALL store the camera ID, zone, object class, timestamp, observed
// count, P99 threshold, and baseline reference.
// The test proves, against a real database, that the zone baseline lookup the detector
// makes finds a P99 of 0, that PostgreSQL accepts the event and anomaly the detector
// builds with every required value stored, and that writing them again adds nothing.
func TestU2_22_03_UnexpectedClassAnomalyStored_Integration(t *testing.T) {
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
	zoneID, err := repo.EnsureZone(ctx, camID, channelID, "Entrance")
	if err != nil {
		t.Fatal(err)
	}
	zvID, err := repo.CreateZoneVersion(ctx, zoneID, 1, []geometry.Position{{X: 0.1, Y: 0.1}, {X: 0.9, Y: 0.1}, {X: 0.9, Y: 0.9}}, now.Add(-time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}

	baselineID, err := repo.WriteBaseline(ctx, domain.BaselineRecord{
		CameraID: camID, ChannelID: channelID, ZoneVersionID: &zvID, ObjectType: "human", EventTypeID: 13,
		MetricName: "max_zone_occupancy", Unit: "objects", Weekday: 2, TimeSlot: 24, Timezone: "UTC", BufferMinutes: 60,
		TrainingStart: now.Add(-24 * time.Hour), TrainingEnd: now, SampleCount: 100,
		Statistics: domain.BaselineStatistics{}, CalculationVersion: "v1", ComputedAt: now, ValidFrom: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	stored, ok, err := repo.LatestBaseline(ctx, BaselineLookup{
		CameraID: camID, ChannelID: channelID, ZoneVersionID: &zvID, ObjectType: "human", EventTypeID: 13,
		MetricName: "max_zone_occupancy", Weekday: 2, TimeSlot: 24, Timezone: "UTC", BufferMinutes: 60,
	})
	if err != nil || !ok || stored.BaselineID != baselineID || stored.Statistics.P99 != 0 {
		t.Fatalf("LatestBaseline = %+v ok=%v err=%v; want baseline %s with P99 0", stored, ok, err, baselineID)
	}

	eventID, threshold := uuid.NewString(), 0.0
	event := domain.EventRecord{
		EventID: eventID, EventTypeID: 12, CameraID: camID, ChannelID: channelID, ZoneVersionID: &zvID,
		ObjectType: "human", StartTime: now, EndTime: &now, CreatedAt: now, IsAnomaly: true, BaselineIDs: []string{baselineID},
		Attributes: map[string]any{"zone_id": zoneID, "zone_version_id": zvID, "object_count": 1},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: eventID, BaselineID: baselineID, ObjectType: "human",
		AnomalyType: "unexpected_object_class_in_zone", ObservedValue: 1, ThresholdValue: &threshold,
		Score: 1, ScoreMethod: "rule_trigger", RuleVersion: "v1", Explanation: "test", DetectedAt: now,
	}
	for i := 0; i < 2; i++ {
		if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
			t.Fatalf("WriteAnomaly #%d: %v", i+1, err)
		}
	}

	var typeID int
	var gotZV, gotCam, gotZone, gotCount string
	var isAnomaly bool
	if err := pool.QueryRow(ctx, `SELECT event_type_id, zone_version_id::text, camera_id::text, is_anomaly,
		attributes->>'zone_id', attributes->>'object_count' FROM events WHERE event_id = $1::uuid`, eventID).
		Scan(&typeID, &gotZV, &gotCam, &isAnomaly, &gotZone, &gotCount); err != nil {
		t.Fatalf("read event: %v", err)
	}
	if typeID != 12 || gotZV != zvID || gotCam != camID || !isAnomaly || gotZone != zoneID || gotCount != "1" {
		t.Errorf("event = type %d zone version %s camera %s anomaly %v zone %s count %s; want 12, %s, %s, true, %s, 1",
			typeID, gotZV, gotCam, isAnomaly, gotZone, gotCount, zvID, camID, zoneID)
	}
	var rows int
	var anomalyType, objectType, gotBaseline string
	var observed, gotThreshold float64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM anomalies WHERE event_id = $1::uuid`, eventID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("anomaly rows = %d err=%v; want 1 after writing twice", rows, err)
	}
	if err := pool.QueryRow(ctx, `SELECT anomaly_type, object_type, observed_value, threshold_value, baseline_id::text
		FROM anomalies WHERE event_id = $1::uuid`, eventID).Scan(&anomalyType, &objectType, &observed, &gotThreshold, &gotBaseline); err != nil {
		t.Fatalf("read anomaly: %v", err)
	}
	if anomalyType != "unexpected_object_class_in_zone" || objectType != "human" || observed != 1 || gotThreshold != 0 || gotBaseline != baselineID {
		t.Errorf("anomaly = %s %s observed %v threshold %v baseline %s; want unexpected_object_class_in_zone human 1 0 %s",
			anomalyType, objectType, observed, gotThreshold, gotBaseline, baselineID)
	}
	var links int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM event_baselines WHERE event_id = $1::uuid AND baseline_id = $2::uuid`, eventID, baselineID).Scan(&links); err != nil || links != 1 {
		t.Errorf("event_baselines links = %d err=%v; want 1", links, err)
	}
}
