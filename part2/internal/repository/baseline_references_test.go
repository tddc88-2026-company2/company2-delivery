package repository

import (
	"context"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// referenceFixture is a migrated database with one camera, one baseline context and
// one anomalous and one normal event, both evaluated against the first baseline.
type referenceFixture struct {
	ctx            context.Context
	pool           *pgxpool.Pool
	repo           *PostgresRepository
	cameraID       string
	baseline       domain.BaselineRecord
	firstID        string
	anomalyEvent   domain.EventRecord
	anomaly        domain.AnomalyRecord
	normalEvent    domain.EventRecord
	evaluationTime time.Time
}

func newReferenceFixture(t *testing.T) *referenceFixture {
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
	t.Cleanup(repo.Close)
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	f := &referenceFixture{ctx: ctx, pool: pool, repo: repo, cameraID: uuid.NewString()}
	f.evaluationTime = time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	if err := repo.EnsureCameraChannel(ctx, f.cameraID, "1"); err != nil {
		t.Fatal(err)
	}

	f.baseline = domain.BaselineRecord{
		CameraID: f.cameraID, ChannelID: "1", ObjectType: "human", EventTypeID: 1,
		MetricName: "stationary_duration", Unit: "seconds", Weekday: 1, TimeSlot: 20,
		Timezone: "UTC", BufferMinutes: 60, SampleCount: 30,
		TrainingStart: f.evaluationTime.AddDate(0, -1, 0), TrainingEnd: f.evaluationTime.Add(-time.Hour),
		Statistics: domain.BaselineStatistics{Avg: 20, P50: 20, P95: 30, P99: 35, Min: 5, Max: 40},
		ComputedAt: f.evaluationTime.Add(-time.Hour), ValidFrom: f.evaluationTime.Add(-time.Hour),
	}
	f.firstID, err = repo.WriteBaseline(ctx, f.baseline)
	if err != nil {
		t.Fatalf("write first baseline: %v", err)
	}

	end := f.evaluationTime
	f.anomalyEvent = domain.EventRecord{
		EventID: uuid.NewString(), EventTypeID: 1, CameraID: f.cameraID, ChannelID: "1",
		ObjectType: "human", StartTime: f.evaluationTime.Add(-time.Minute), EndTime: &end,
		CreatedAt: f.evaluationTime, BaselineIDs: []string{f.firstID},
	}
	threshold := 35.0
	f.anomaly = domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: f.anomalyEvent.EventID, BaselineID: f.firstID,
		ObjectType: "human", AnomalyType: "significant_dwell_time", ObservedValue: 60,
		ThresholdValue: &threshold, Score: 1, ScoreMethod: "percentile", RuleVersion: "v1",
		DetectedAt: f.evaluationTime,
	}
	if _, err := repo.WriteAnomaly(ctx, f.anomalyEvent, f.anomaly); err != nil {
		t.Fatalf("write anomaly: %v", err)
	}

	f.normalEvent = domain.EventRecord{
		EventID: uuid.NewString(), EventTypeID: 1, CameraID: f.cameraID, ChannelID: "1",
		ObjectType: "human", StartTime: f.evaluationTime.Add(-time.Minute), EndTime: &end,
		CreatedAt: f.evaluationTime, BaselineIDs: []string{f.firstID},
	}
	if err := repo.WriteEvent(ctx, f.normalEvent); err != nil {
		t.Fatalf("write normal event: %v", err)
	}
	return f
}

// linkedBaselines returns the sorted baseline IDs in event_baselines for an event.
func (f *referenceFixture) linkedBaselines(t *testing.T, eventID string) []string {
	t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT baseline_id::text FROM event_baselines WHERE event_id = $1::uuid`, eventID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// anomalyRows returns the baseline IDs of every anomaly row for an event, "" for NULL.
func (f *referenceFixture) anomalyRows(t *testing.T, eventID string) []string {
	t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT COALESCE(baseline_id::text, '') FROM anomalies WHERE event_id = $1::uuid`, eventID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func (f *referenceFixture) isAnomaly(t *testing.T, eventID string) bool {
	t.Helper()
	var v bool
	if err := f.pool.QueryRow(f.ctx, `SELECT is_anomaly FROM events WHERE event_id = $1::uuid`, eventID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// openBaselineID returns the open baseline of the fixture's context.
func (f *referenceFixture) openBaselineID(t *testing.T) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(f.ctx, `
		SELECT baseline_id::text FROM baselines
		WHERE camera_id = $1::uuid AND metric_name = 'stationary_duration' AND valid_to IS NULL`,
		f.cameraID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// assertOriginalReferences checks that both events and the anomaly still point at
// the first baseline only, and that the first baseline row still exists.
func (f *referenceFixture) assertOriginalReferences(t *testing.T) {
	t.Helper()
	var exists, closed bool
	if err := f.pool.QueryRow(f.ctx, `
		SELECT true, valid_to IS NOT NULL FROM baselines WHERE baseline_id = $1::uuid`,
		f.firstID).Scan(&exists, &closed); err != nil {
		t.Fatalf("first baseline row is gone: %v", err)
	}
	if !closed {
		t.Errorf("first baseline is still open; want it closed by the new version")
	}
	for name, eventID := range map[string]string{"anomalous": f.anomalyEvent.EventID, "normal": f.normalEvent.EventID} {
		if got := f.linkedBaselines(t, eventID); len(got) != 1 || got[0] != f.firstID {
			t.Errorf("%s event baselines = %v; want only the first baseline %s", name, got, f.firstID)
		}
	}
	if got := f.anomalyRows(t, f.anomalyEvent.EventID); len(got) != 1 || got[0] != f.firstID {
		t.Errorf("anomaly baseline_id = %v; want the first baseline %s", got, f.firstID)
	}
	if !f.isAnomaly(t, f.anomalyEvent.EventID) || f.isAnomaly(t, f.normalEvent.EventID) {
		t.Errorf("is_anomaly changed by a new baseline version")
	}
}

// Requirement: U2-19-02
// An event first stored as normal and later identified as an anomaly, for example by
// another rule or a later run, gets is_anomaly TRUE and an anomaly row. The event row
// is not duplicated.
func TestU2_19_02_Integration_NormalEventLaterIdentifiedAsAnomaly(t *testing.T) {
	f := newReferenceFixture(t)
	if f.isAnomaly(t, f.normalEvent.EventID) {
		t.Fatalf("normal event stored with is_anomaly TRUE")
	}

	later := domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: f.normalEvent.EventID, BaselineID: f.firstID,
		ObjectType: "human", AnomalyType: "significant_dwell_time", ObservedValue: 40,
		Score: 1, RuleVersion: "v1", DetectedAt: f.evaluationTime,
	}
	if _, err := f.repo.WriteAnomaly(f.ctx, f.normalEvent, later); err != nil {
		t.Fatalf("write anomaly for the stored event: %v", err)
	}

	if !f.isAnomaly(t, f.normalEvent.EventID) {
		t.Errorf("is_anomaly = FALSE; want TRUE after the anomaly is recorded")
	}
	if got := f.anomalyRows(t, f.normalEvent.EventID); len(got) != 1 || got[0] != f.firstID {
		t.Errorf("anomalies = %v; want one linked to %s", got, f.firstID)
	}
	var rows int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM events WHERE event_id = $1::uuid`, f.normalEvent.EventID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("events rows = %d; want 1", rows)
	}
}

// Requirement: U2-19-05, U2-19-07
// A boolean event, here an unattended item, is stored with its anomaly but without any
// event_baselines row, and the anomaly's baseline_id is NULL.
func TestU2_19_05_Integration_EventWithoutBaselineHasNoLinks(t *testing.T) {
	f := newReferenceFixture(t)

	end := f.evaluationTime
	event := domain.EventRecord{
		EventID: uuid.NewString(), EventTypeID: 2, CameraID: f.cameraID, ChannelID: "1",
		ObjectType: "bag", StartTime: f.evaluationTime, EndTime: &end, CreatedAt: f.evaluationTime,
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: event.EventID, ObjectType: "bag",
		AnomalyType: "unattended_item", ObservedValue: 1, Score: 1, ScoreMethod: "rule_trigger",
		RuleVersion: "v1", DetectedAt: f.evaluationTime,
	}
	if _, err := f.repo.WriteAnomaly(f.ctx, event, anomaly); err != nil {
		t.Fatalf("write unattended item: %v", err)
	}

	if got := f.linkedBaselines(t, event.EventID); len(got) != 0 {
		t.Errorf("event_baselines = %v; want none", got)
	}
	if got := f.anomalyRows(t, event.EventID); len(got) != 1 || got[0] != "" {
		t.Errorf("anomaly baseline_id = %v; want one anomaly with NULL", got)
	}
	if !f.isAnomaly(t, event.EventID) {
		t.Errorf("is_anomaly = FALSE; want TRUE")
	}
}

// Requirement: U2-19-08
// A scheduled recalculation stores a new version of the baseline. The events and the
// anomaly keep pointing at the version that was used when they were evaluated.
func TestU2_19_08_Integration_RecalculationKeepsOriginalReferences(t *testing.T) {
	f := newReferenceFixture(t)

	next := f.baseline
	next.BaselineID = ""
	next.Statistics = domain.BaselineStatistics{Avg: 40, P50: 40, P95: 70, P99: 80, Min: 10, Max: 90}
	if err := f.repo.WriteRecalculatedBaselines(f.ctx, f.cameraID, f.evaluationTime.Add(time.Hour), []domain.BaselineRecord{next}); err != nil {
		t.Fatalf("recalculate: %v", err)
	}
	if open := f.openBaselineID(t); open == f.firstID {
		t.Fatalf("open baseline is still the first one; want a new version")
	}

	f.assertOriginalReferences(t)
}

// Requirement: U2-19-08
// A single-context update through WriteBaseline, the other way a new version is
// stored, also leaves the existing references untouched.
func TestU2_19_08_Integration_WriteBaselineKeepsOriginalReferences(t *testing.T) {
	f := newReferenceFixture(t)

	next := f.baseline
	next.BaselineID = ""
	next.Statistics = domain.BaselineStatistics{Avg: 40, P50: 40, P95: 70, P99: 80, Min: 10, Max: 90}
	next.ComputedAt = f.evaluationTime.Add(time.Hour)
	next.ValidFrom = f.evaluationTime.Add(time.Hour)
	newID, err := f.repo.WriteBaseline(f.ctx, next)
	if err != nil {
		t.Fatalf("write new baseline version: %v", err)
	}
	if newID == f.firstID {
		t.Fatalf("WriteBaseline returned the first baseline; want a new version")
	}

	f.assertOriginalReferences(t)
}
