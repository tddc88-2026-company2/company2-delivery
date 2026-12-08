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
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
)

// Requirement: U2-21-03, U2-21-04, U2-21-05
// THE system SHALL retrieve the latest matching P99 baseline from PostgreSQL, and WHEN an
// anomaly is recorded SHALL store the camera ID, zone, object class, timestamp, observed
// count decrease, highest count, latest count, P99 threshold, and baseline reference.
// The test proves, against a real database, that baseline write/lookup works for event type 14,
// that PostgreSQL accepts the event and anomaly with every required value and constraint satisfied,
// and that writing them again is idempotent.
func TestU2_21_04_SuddenCrowdDisappearancePersistence_Integration(t *testing.T) {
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
	zoneID, zvID := setupTestCameraAndZone(t, repo, camID, channelID, now)

	const p99Threshold = 5.0
	baselineID := seedTestCrowdBaseline(t, repo, camID, channelID, zvID, now, p99Threshold)

	event, anomaly := buildTestCrowdEventAndAnomaly(camID, channelID, zoneID, zvID, baselineID, now, p99Threshold)
	for i := 0; i < 2; i++ {
		if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
			t.Fatalf("WriteAnomaly #%d: %v", i+1, err)
		}
	}

	assertPersistedEventRow(t, pool, event.EventID, zvID, camID, zoneID)
	assertPersistedAnomalyAndBaseline(t, pool, event.EventID, baselineID)
}

func setupTestCameraAndZone(t *testing.T, repo *PostgresRepository, camID, channelID string, now time.Time) (string, string) {
	t.Helper()
	ctx := context.Background()
	if err := repo.EnsureCameraChannel(ctx, camID, channelID); err != nil {
		t.Fatal(err)
	}
	zoneID, err := repo.EnsureZone(ctx, camID, channelID, "Entrance")
	if err != nil {
		t.Fatal(err)
	}
	poly := []geometry.Position{{X: 0.1, Y: 0.1}, {X: 0.9, Y: 0.1}, {X: 0.9, Y: 0.9}}
	zvID, err := repo.CreateZoneVersion(ctx, zoneID, 1, poly, now.Add(-time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	return zoneID, zvID
}

func seedTestCrowdBaseline(t *testing.T, repo *PostgresRepository, camID, channelID, zvID string, now time.Time, p99 float64) string {
	t.Helper()
	ctx := context.Background()
	validIntervals := int64(1)
	baselineID, err := repo.WriteBaseline(ctx, domain.BaselineRecord{
		CameraID:           camID,
		ChannelID:          channelID,
		ZoneVersionID:      &zvID,
		ObjectType:         "human",
		EventTypeID:        14,
		MetricName:         "crowd_disappearance_decrease",
		Unit:               "objects_per_20s_window",
		Weekday:            2,
		TimeSlot:           24,
		Timezone:           "UTC",
		BufferMinutes:      60,
		TrainingStart:      now.Add(-24 * time.Hour),
		TrainingEnd:        now,
		SampleCount:        50,
		ValidIntervalCount: &validIntervals,
		Statistics: domain.BaselineStatistics{
			Avg: 2.0, P50: 2.0, P95: 4.0, P99: p99, Min: 0.0, Max: 8.0,
		},
		CalculationVersion: "v1",
		ComputedAt:         now,
		ValidFrom:          now,
	})
	if err != nil {
		t.Fatal(err)
	}

	stored, ok, err := repo.LatestBaseline(ctx, BaselineLookup{
		CameraID: camID, ChannelID: channelID, ZoneVersionID: &zvID, ObjectType: "human",
		EventTypeID: 14, MetricName: "crowd_disappearance_decrease", Weekday: 2, TimeSlot: 24,
		Timezone: "UTC", BufferMinutes: 60,
	})
	if err != nil || !ok || stored.BaselineID != baselineID || stored.Statistics.P99 != p99 {
		t.Fatalf("LatestBaseline failed: stored=%+v ok=%v err=%v", stored, ok, err)
	}
	return baselineID
}

func buildTestCrowdEventAndAnomaly(
	camID, channelID, zoneID, zvID, baselineID string,
	now time.Time,
	p99 float64,
) (domain.EventRecord, domain.AnomalyRecord) {
	eventID := uuid.NewString()
	windowStart := now.Add(-20 * time.Second)
	p99Copy := p99
	event := domain.EventRecord{
		EventID:       eventID,
		EventTypeID:   14,
		CameraID:      camID,
		ChannelID:     channelID,
		ZoneVersionID: &zvID,
		ObjectType:    "human",
		StartTime:     windowStart,
		EndTime:       &now,
		CreatedAt:     now,
		IsAnomaly:     true,
		BaselineIDs:   []string{baselineID},
		Attributes: map[string]any{
			"camera_id": camID, "channel_id": channelID, "zone_id": zoneID,
			"zone_version_id": zvID, "object_type": "human", "count_decrease": 18,
			"highest_count": 20, "latest_count": 2, "window_seconds": 20, "p99_threshold": p99,
		},
		Metrics: []domain.EventMetric{
			{Name: "count_decrease", Value: 18.0, Unit: "objects"},
			{Name: "highest_count", Value: 20.0, Unit: "objects"},
			{Name: "latest_count", Value: 2.0, Unit: "objects"},
			{Name: "window_seconds", Value: 20.0, Unit: "seconds"},
			{Name: "p99_threshold", Value: p99, Unit: "objects"},
		},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID:      uuid.NewString(),
		EventID:        eventID,
		BaselineID:     baselineID,
		ObjectType:     "human",
		AnomalyType:    "sudden_crowd_disappearance",
		ObservedValue:  18.0,
		ThresholdValue: &p99Copy,
		BaselineP95:    4.0,
		Score:          1.0,
		ScoreMethod:    "percentile",
		RuleVersion:    "v1",
		Explanation:    "Human count in zone Entrance dropped by 18 objects within 20s",
		DetectedAt:     now,
	}
	return event, anomaly
}

func assertPersistedEventRow(t *testing.T, pool *pgxpool.Pool, eventID, zvID, camID, zoneID string) {
	t.Helper()
	ctx := context.Background()
	var typeID int
	var gotZV, gotCam, gotZone, gotDecrease string
	var isAnomaly bool
	err := pool.QueryRow(ctx, `SELECT event_type_id, zone_version_id::text, camera_id::text, is_anomaly,
		attributes->>'zone_id', attributes->>'count_decrease' FROM events WHERE event_id = $1::uuid`, eventID).
		Scan(&typeID, &gotZV, &gotCam, &isAnomaly, &gotZone, &gotDecrease)
	if err != nil {
		t.Fatalf("read event: %v", err)
	}
	if typeID != 14 || gotZV != zvID || gotCam != camID || !isAnomaly || gotZone != zoneID || gotDecrease != "18" {
		t.Errorf("persisted event mismatch: type=%d zv=%s cam=%s isAnomaly=%v zone=%s decrease=%s",
			typeID, gotZV, gotCam, isAnomaly, gotZone, gotDecrease)
	}
}

func assertPersistedAnomalyAndBaseline(t *testing.T, pool *pgxpool.Pool, eventID, baselineID string) {
	t.Helper()
	ctx := context.Background()
	var anomalyCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM anomalies WHERE event_id = $1::uuid`, eventID).Scan(&anomalyCount); err != nil {
		t.Fatalf("count anomalies: %v", err)
	}
	if anomalyCount != 1 {
		t.Errorf("got %d anomalies for event; want 1", anomalyCount)
	}

	var linkedBaseline string
	if err := pool.QueryRow(ctx, `SELECT baseline_id::text FROM event_baselines WHERE event_id = $1::uuid`, eventID).Scan(&linkedBaseline); err != nil {
		t.Fatalf("read event_baselines: %v", err)
	}
	if linkedBaseline != baselineID {
		t.Errorf("linked baseline = %q; want %q", linkedBaseline, baselineID)
	}
}

// Requirement: U2-21-04, U2-21-05
// When a crowd departure continues to grow within the active 20s window, UpdateSuddenCrowdAnomaly
// SHALL update the recorded anomaly's observed_value, score, and explanation to reflect the peak
// decrease, update the associated event attributes and metrics, and maintain idempotency.
func TestU2_21_04_UpdateSuddenCrowdAnomaly_UpdatesToPeakDecreaseAndIsIdempotent(t *testing.T) {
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

	camID, channelID, now := uuid.NewString(), "1", time.Now().UTC().Truncate(time.Second)
	zoneID, zvID := setupTestCameraAndZone(t, repo, camID, channelID, now)

	const p99Threshold = 5.0
	baselineID := seedTestCrowdBaseline(t, repo, camID, channelID, zvID, now, p99Threshold)

	// 1. Initial breach at t0: count drops from 15 to 9 (decrease = 6 > 5.0)
	t0 := now.Add(-10 * time.Second)
	p99Copy := p99Threshold
	initialEvent := domain.EventRecord{
		EventID:       uuid.NewString(),
		EventTypeID:   14,
		CameraID:      camID,
		ChannelID:     channelID,
		ZoneVersionID: &zvID,
		ObjectType:    "human",
		StartTime:     t0.Add(-20 * time.Second),
		EndTime:       &t0,
		CreatedAt:     t0,
		IsAnomaly:     true,
		BaselineIDs:   []string{baselineID},
		Attributes: map[string]any{
			"camera_id": camID, "channel_id": channelID, "zone_id": zoneID,
			"zone_version_id": zvID, "object_type": "human", "count_decrease": 6,
			"highest_count": 15, "latest_count": 9, "window_seconds": 20, "p99_threshold": p99Threshold,
		},
		Metrics: []domain.EventMetric{
			{Name: "count_decrease", Value: 6.0, Unit: "objects"},
			{Name: "highest_count", Value: 15.0, Unit: "objects"},
			{Name: "latest_count", Value: 9.0, Unit: "objects"},
			{Name: "window_seconds", Value: 20.0, Unit: "seconds"},
			{Name: "p99_threshold", Value: p99Threshold, Unit: "objects"},
		},
	}
	initialAnomaly := domain.AnomalyRecord{
		AnomalyID:      uuid.NewString(),
		EventID:        initialEvent.EventID,
		BaselineID:     baselineID,
		ObjectType:     "human",
		AnomalyType:    "sudden_crowd_disappearance",
		ObservedValue:  6.0,
		ThresholdValue: &p99Copy,
		BaselineP95:    4.0,
		Score:          0.6,
		ScoreMethod:    "percentile",
		RuleVersion:    "v1",
		Explanation:    "Human count in zone Entrance dropped by 6 objects within 20s (from 15 to 9)",
		DetectedAt:     t0,
	}

	if _, err := repo.WriteAnomaly(ctx, initialEvent, initialAnomaly); err != nil {
		t.Fatalf("WriteAnomaly initial: %v", err)
	}

	// 2. Departure continues at t1 (3 seconds later): count drops to 2 (decrease = 13)
	t1 := t0.Add(3 * time.Second)
	const newP99Threshold = 8.0
	baselineID2 := seedTestCrowdBaseline(t, repo, camID, channelID, zvID, now.Add(30*time.Minute), newP99Threshold)
	newP99Copy := newP99Threshold
	newSource := "p99"
	newDefault := newP99Threshold
	update := SuddenCrowdUpdate{
		EventTypeID:      14,
		CameraID:         camID,
		ChannelID:        channelID,
		ZoneVersionID:    zvID,
		ObjectType:       "human",
		WindowStart:      t1.Add(-20 * time.Second),
		WindowEnd:        t1,
		PeakDecrease:     13,
		HighestCount:     15,
		LatestCount:      2,
		Score:            0.95,
		Explanation:      "Human count in zone Entrance dropped by 13 objects within 20s (from 15 to 2)",
		ThresholdValue:   &newP99Copy,
		ThresholdSource:  &newSource,
		DefaultThreshold: &newDefault,
		BaselineID:       &baselineID2,
		ScoreMethod:      "percentile",
		BaselineP95:      6.0,
	}

	result, err := repo.UpdateSuddenCrowdAnomaly(ctx, update)
	if err != nil {
		t.Fatalf("UpdateSuddenCrowdAnomaly: %v", err)
	}
	if !result.Found || !result.Updated {
		t.Errorf("expected Found=true, Updated=true; got %+v", result)
	}

	// Verify anomalies table is updated to peak decrease while detected_at stays at t0
	var observedVal, score, threshVal, defaultThresh, baselineP95 float64
	var explanation, threshSource, gotBaselineID, scoreMethod string
	var detectedAt time.Time
	err = pool.QueryRow(ctx, `
		SELECT observed_value, score, explanation, detected_at,
		       threshold_value, threshold_source, default_threshold, baseline_id::text, score_method, baseline_p95
		FROM anomalies WHERE event_id = $1::uuid`, initialEvent.EventID).
		Scan(&observedVal, &score, &explanation, &detectedAt,
			&threshVal, &threshSource, &defaultThresh, &gotBaselineID, &scoreMethod, &baselineP95)
	if err != nil {
		t.Fatalf("read updated anomaly: %v", err)
	}
	if observedVal != 13.0 || score != 0.95 || !strings.Contains(explanation, "dropped by 13 objects") {
		t.Errorf("anomaly row not updated properly: observed_value=%v score=%v explanation=%q", observedVal, score, explanation)
	}
	if !detectedAt.Equal(t0) {
		t.Errorf("detected_at = %v; want %v (must remain at initial detection)", detectedAt, t0)
	}
	if threshVal != newP99Threshold || threshSource != "p99" || defaultThresh != newP99Threshold ||
		gotBaselineID != baselineID2 || scoreMethod != "percentile" || baselineP95 != 6.0 {
		t.Errorf("threshold metadata mismatch: thresh=%v source=%q default=%v baseline=%q method=%q p95=%v",
			threshVal, threshSource, defaultThresh, gotBaselineID, scoreMethod, baselineP95)
	}

	// Verify events table attributes
	var gotDecrease, gotLatest, gotP99 string
	err = pool.QueryRow(ctx, `SELECT attributes->>'count_decrease', attributes->>'latest_count', attributes->>'p99_threshold' FROM events WHERE event_id = $1::uuid`, initialEvent.EventID).
		Scan(&gotDecrease, &gotLatest, &gotP99)
	if err != nil {
		t.Fatalf("read updated event: %v", err)
	}
	if gotDecrease != "13" || gotLatest != "2" || gotP99 != "8" {
		t.Errorf("event attributes mismatch: count_decrease=%s latest_count=%s p99_threshold=%s", gotDecrease, gotLatest, gotP99)
	}

	// Verify event_metrics table
	var metricDecrease, metricLatest, metricP99 float64
	err = pool.QueryRow(ctx, `SELECT value FROM event_metrics WHERE event_id = $1::uuid AND metric_name = 'count_decrease'`, initialEvent.EventID).
		Scan(&metricDecrease)
	if err != nil || metricDecrease != 13.0 {
		t.Errorf("metric count_decrease = %v (err=%v); want 13.0", metricDecrease, err)
	}
	err = pool.QueryRow(ctx, `SELECT value FROM event_metrics WHERE event_id = $1::uuid AND metric_name = 'latest_count'`, initialEvent.EventID).
		Scan(&metricLatest)
	if err != nil || metricLatest != 2.0 {
		t.Errorf("metric latest_count = %v (err=%v); want 2.0", metricLatest, err)
	}
	err = pool.QueryRow(ctx, `SELECT value FROM event_metrics WHERE event_id = $1::uuid AND metric_name = 'p99_threshold'`, initialEvent.EventID).
		Scan(&metricP99)
	if err != nil || metricP99 != newP99Threshold {
		t.Errorf("metric p99_threshold = %v (err=%v); want %v", metricP99, err, newP99Threshold)
	}

	// Verify event_baselines links the new baseline
	var linked int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM event_baselines WHERE event_id = $1::uuid AND baseline_id = $2::uuid`, initialEvent.EventID, baselineID2).
		Scan(&linked)
	if err != nil || linked != 1 {
		t.Errorf("event_baselines count for %s = %d (err=%v); want 1", baselineID2, linked, err)
	}

	// 3. Idempotency test: lower or equal decrease does not update or overwrite peak
	replayLower := update
	replayLower.PeakDecrease = 10
	result, err = repo.UpdateSuddenCrowdAnomaly(ctx, replayLower)
	if err != nil {
		t.Fatalf("UpdateSuddenCrowdAnomaly replay: %v", err)
	}
	if !result.Found || result.Updated {
		t.Errorf("expected Found=true, Updated=false for lower decrease (10 < 13); got %+v", result)
	}

	// Replay same peak
	result, err = repo.UpdateSuddenCrowdAnomaly(ctx, update)
	if err != nil {
		t.Fatalf("UpdateSuddenCrowdAnomaly replay peak: %v", err)
	}
	if !result.Found || result.Updated {
		t.Errorf("expected Found=true, Updated=false for same decrease (13 == 13); got %+v", result)
	}

	// 4. Baseline -> no-baseline transition clears default_threshold, baseline_id, and p99_threshold
	userVal := 5.0
	userSrc := "value"
	noBaselineUpdate := SuddenCrowdUpdate{
		EventTypeID:      14,
		CameraID:         camID,
		ChannelID:        channelID,
		ZoneVersionID:    zvID,
		ObjectType:       "human",
		WindowStart:      t1.Add(-19 * time.Second),
		WindowEnd:        t1.Add(time.Second),
		PeakDecrease:     14,
		HighestCount:     15,
		LatestCount:      1,
		Score:            0.98,
		Explanation:      "Human count in zone Entrance dropped by 14 objects within 20s (from 15 to 1)",
		ThresholdValue:   &userVal,
		ThresholdSource:  &userSrc,
		DefaultThreshold: nil,
		BaselineID:       nil,
		ScoreMethod:      "user_limit",
		BaselineP95:      0,
	}
	result, err = repo.UpdateSuddenCrowdAnomaly(ctx, noBaselineUpdate)
	if err != nil {
		t.Fatalf("UpdateSuddenCrowdAnomaly no-baseline: %v", err)
	}
	if !result.Found || !result.Updated {
		t.Errorf("expected Found=true, Updated=true for no-baseline update; got %+v", result)
	}

	var nullDefault *float64
	var nullBaseline *string
	var gotMethod string
	var gotP95 float64
	err = pool.QueryRow(ctx, `
		SELECT default_threshold, baseline_id::text, score_method, baseline_p95
		FROM anomalies WHERE event_id = $1::uuid`, initialEvent.EventID).
		Scan(&nullDefault, &nullBaseline, &gotMethod, &gotP95)
	if err != nil {
		t.Fatalf("read no-baseline anomaly: %v", err)
	}
	if nullDefault != nil || nullBaseline != nil || gotMethod != "user_limit" || gotP95 != 0 {
		t.Errorf("no-baseline anomaly mismatch: default=%v baseline=%v method=%q p95=%v", nullDefault, nullBaseline, gotMethod, gotP95)
	}

	var hasP99Attr bool
	err = pool.QueryRow(ctx, `SELECT attributes ? 'p99_threshold' FROM events WHERE event_id = $1::uuid`, initialEvent.EventID).
		Scan(&hasP99Attr)
	if err != nil || hasP99Attr {
		t.Errorf("events.attributes ? 'p99_threshold' = %v (err=%v); want false", hasP99Attr, err)
	}

	var p99MetricCount int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM event_metrics WHERE event_id = $1::uuid AND metric_name = 'p99_threshold'`, initialEvent.EventID).
		Scan(&p99MetricCount)
	if err != nil || p99MetricCount != 0 {
		t.Errorf("event_metrics p99_threshold count = %d (err=%v); want 0", p99MetricCount, err)
	}

	// Anomaly observed_value must now be 14.0
	var finalVal float64
	if err := pool.QueryRow(ctx, `SELECT observed_value FROM anomalies WHERE event_id = $1::uuid`, initialEvent.EventID).Scan(&finalVal); err != nil || finalVal != 14.0 {
		t.Errorf("final observed_value = %v; want 14.0", finalVal)
	}
}
