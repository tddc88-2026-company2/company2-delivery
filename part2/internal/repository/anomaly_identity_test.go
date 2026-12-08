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

// Run only against a disposable test database: migrations and fixtures are real.
func TestWriteAnomaly_Integration_BaselineIndependentIdentity(t *testing.T) {
	for _, channel := range []string{"entrance", "gate-1", "01", "1"} {
		t.Run(channel, func(t *testing.T) { testWriteAnomalyIdentity(t, channel) })
	}
}

func testWriteAnomalyIdentity(t *testing.T, channel string) {
	t.Helper()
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
	now := time.Now().UTC()
	cameraID := uuid.New().String()
	baseline := domain.BaselineRecord{
		CameraID: cameraID, ChannelID: channel, ObjectType: "human", EventTypeID: 1,
		MetricName: "stationary_duration", Unit: "seconds", Weekday: 2, TimeSlot: 20,
		Timezone: "Europe/Stockholm", BufferMinutes: 60,
		TrainingStart: now.AddDate(0, -4, 0), TrainingEnd: now.Add(-time.Hour),
		SampleCount: 10, CalculationVersion: "v1", ValidFrom: now.Add(-time.Minute),
		Statistics: domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
	}
	firstBaseline, err := repo.WriteBaseline(ctx, baseline)
	if err != nil {
		t.Fatal(err)
	}
	event := domain.EventRecord{EventID: uuid.New().String(), EventTypeID: 1, CameraID: cameraID, ChannelID: channel, ObjectType: "human", TrackID: "identity-test", StartTime: now.Add(-time.Minute), EndTime: &now}
	threshold := 25.0
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.New().String(), EventID: event.EventID, BaselineID: firstBaseline,
		ObjectType: "human", AnomalyType: "significant_dwell_time", ObservedValue: 60,
		ThresholdValue: &threshold, BaselineP95: 20, Score: 1, ScoreMethod: "percentile",
		RuleVersion: "v1", Explanation: "original evidence", DetectedAt: now,
	}
	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatal(err)
	}
	// A rebuilt baseline with changed statistics gets its own row; an unchanged one would keep the first ID.
	baseline.BaselineID = uuid.New().String()
	baseline.ValidFrom = now
	baseline.Statistics.P95 = 21
	secondBaseline, err := repo.WriteBaseline(ctx, baseline)
	if err != nil {
		t.Fatal(err)
	}
	if secondBaseline == firstBaseline {
		t.Fatal("changed baseline did not get a new row")
	}
	// A fresh ID deliberately exercises SQL uniqueness, not only the primary key.
	anomaly.AnomalyID = uuid.New().String()
	anomaly.BaselineID = secondBaseline
	anomaly.Score = 0.6
	anomaly.Explanation = "retry must not replace evidence"
	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := repo.pool.QueryRow(ctx, "SELECT count(*) FROM anomalies WHERE event_id=$1::uuid", event.EventID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	var storedBaseline, explanation string
	var score float64
	if err := repo.pool.QueryRow(ctx, "SELECT baseline_id::text, score, explanation FROM anomalies WHERE event_id=$1::uuid", event.EventID).Scan(&storedBaseline, &score, &explanation); err != nil {
		t.Fatal(err)
	}
	if storedBaseline != firstBaseline || score != 1 || explanation != "original evidence" {
		t.Fatalf("original evidence changed: baseline=%s score=%v explanation=%s", storedBaseline, score, explanation)
	}
	var eventChannel, baselineChannel, trackChannel, anomalyChannel string
	if err := repo.pool.QueryRow(ctx, `SELECT e.channel_id,b.channel_id,t.channel_id,a.channel_id
		FROM anomalies a JOIN events e USING(event_id)
		JOIN baselines b USING(baseline_id) JOIN event_tracks et USING(event_id)
		JOIN tracks t ON t.track_id=et.track_id WHERE a.event_id=$1::uuid`, event.EventID).Scan(&eventChannel, &baselineChannel, &trackChannel, &anomalyChannel); err != nil {
		t.Fatal(err)
	}
	if eventChannel != channel || baselineChannel != channel || trackChannel != channel || anomalyChannel != channel {
		t.Fatalf("channel identity changed: event=%q baseline=%q track=%q anomaly=%q", eventChannel, baselineChannel, trackChannel, anomalyChannel)
	}
	// Separate categories and rule versions still produce separate assessments.
	anomaly.AnomalyID = uuid.New().String()
	anomaly.AnomalyType = "other_category"
	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatal(err)
	}
	anomaly.AnomalyID = uuid.New().String()
	anomaly.AnomalyType = "significant_dwell_time"
	anomaly.RuleVersion = "v2"
	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatal(err)
	}
	if err := repo.pool.QueryRow(ctx, "SELECT count(*) FROM anomalies WHERE event_id=$1::uuid", event.EventID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("distinct category/rule count=%d err=%v", count, err)
	}
	// A late FK failure must leave no new event, track, link or anomaly.
	badEvent := event
	badEvent.EventID = uuid.New().String()
	badEvent.TrackID = "rollback-track"
	badAnomaly := anomaly
	badAnomaly.AnomalyID = uuid.New().String()
	badAnomaly.BaselineID = uuid.New().String() // nonexistent FK
	badAnomaly.RuleVersion = "rollback-test"    // not an existing duplicate tuple
	if _, err := repo.WriteAnomaly(ctx, badEvent, badAnomaly); err == nil {
		t.Fatal("missing baseline FK accepted")
	}
	if err := repo.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM events WHERE event_id=$1::uuid) +
		(SELECT count(*) FROM tracks WHERE camera_id=$2::uuid AND source_track_id=$3) +
		(SELECT count(*) FROM event_tracks WHERE event_id=$1::uuid) +
		(SELECT count(*) FROM anomalies WHERE event_id=$1::uuid)`, badEvent.EventID, cameraID, badEvent.TrackID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial detection survived rollback: count=%d err=%v", count, err)
	}
	// Updates to an existing track must also roll back, without losing old alarms.
	badEvent = event
	badEvent.EventID = uuid.New().String() // a reused event ID no longer touches its tracks
	later := now.Add(10 * time.Minute)
	badEvent.EndTime = &later
	if _, err := repo.WriteAnomaly(ctx, badEvent, badAnomaly); err == nil {
		t.Fatal("missing baseline FK accepted on retry")
	}
	var endTime time.Time
	if err := repo.pool.QueryRow(ctx, "SELECT end_time FROM tracks WHERE camera_id=$1::uuid AND source_track_id=$2", cameraID, event.TrackID).Scan(&endTime); err != nil || endTime.UnixMicro() != now.UnixMicro() {
		t.Fatalf("track update survived rollback: end=%v err=%v", endTime, err)
	}

	// Simulate a legacy database with duplicate assessments in a rolled-back
	// transaction. The upgrade must reject it without silently deleting evidence.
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
	if _, err := tx.Exec(ctx, "ALTER TABLE anomalies DROP CONSTRAINT anomalies_event_type_rule_key"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO anomalies
		(anomaly_id,event_id,baseline_id,anomaly_type,observed_value,score,score_method,rule_version,explanation)
		VALUES ($1::uuid,$2::uuid,$3::uuid,'significant_dwell_time',60,1,'percentile','v1','legacy assessment')`, uuid.New().String(), event.EventID, secondBaseline); err != nil {
		t.Fatal(err)
	}
	script, err := migrations.FS.ReadFile("000003_operational_anomaly_identity.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	// Omit transaction wrappers: this test already owns the rollback boundary.
	guard := strings.TrimSuffix(strings.Replace(string(script), "BEGIN;\n", "", 1), "COMMIT;\n")
	if _, err := tx.Exec(ctx, guard); err == nil || !strings.Contains(err.Error(), "duplicate event/category/rule") {
		t.Fatalf("expected explicit duplicate migration rejection, got %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.pool.QueryRow(ctx, "SELECT count(*) FROM anomalies WHERE event_id=$1::uuid", event.EventID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("failed migration changed existing evidence: count=%d err=%v", count, err)
	}
}
