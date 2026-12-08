package repository

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// fixedNow is the injected clock for all skip-write tests; no wall clock is read.
var fixedNow = time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)

func baselineFixture(validFrom time.Time) domain.BaselineRecord {
	return domain.BaselineRecord{
		BaselineID:         uuid.New().String(),
		CameraID:           "00000000-0000-0000-0000-0000000000c1",
		ChannelID:          "1",
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "stationary_duration",
		Unit:               "seconds",
		Weekday:            2,
		TimeSlot:           20,
		Timezone:           "Europe/Stockholm",
		BufferMinutes:      60,
		TrainingStart:      validFrom.AddDate(0, -4, 0),
		TrainingEnd:        validFrom.Add(-time.Hour),
		ComputedAt:         validFrom,
		ValidFrom:          validFrom,
		SampleCount:        10,
		Statistics:         domain.BaselineStatistics{Avg: 10.5, P50: 9, P95: 20, P99: 25.25, Min: 5, Max: 30},
		CalculationVersion: "v1",
	}
}

func openFixture(rec domain.BaselineRecord) *OpenBaseline {
	return &OpenBaseline{
		BaselineID:         uuid.New().String(),
		Statistics:         rec.Statistics,
		SampleCount:        rec.SampleCount,
		TrainingStart:      rec.TrainingStart,
		TrainingEnd:        rec.TrainingEnd,
		ValidFrom:          rec.ValidFrom,
		CalculationVersion: rec.CalculationVersion,
		Unit:               rec.Unit,
		Timezone:           rec.Timezone,
		BufferMinutes:      rec.BufferMinutes,
	}
}

func TestBaselineUnchanged(t *testing.T) {
	base := baselineFixture(fixedNow)
	open := *openFixture(base)
	later := baselineFixture(fixedNow.Add(time.Minute))

	for _, tc := range []struct {
		name string
		rec  func(domain.BaselineRecord) domain.BaselineRecord
		want bool
	}{
		{"identical later run", func(r domain.BaselineRecord) domain.BaselineRecord { return r }, true},
		{"float formatting noise within tolerance", func(r domain.BaselineRecord) domain.BaselineRecord {
			r.Statistics.Avg = 10.5 + 1e-12
			r.Statistics.P99 = 25.25 - 1e-12
			return r
		}, true},
		{"sliding training window alone", func(r domain.BaselineRecord) domain.BaselineRecord {
			r.TrainingStart = r.TrainingStart.Add(time.Minute)
			r.TrainingEnd = r.TrainingEnd.Add(time.Minute)
			return r
		}, true},
		{"p95 changed", func(r domain.BaselineRecord) domain.BaselineRecord { r.Statistics.P95 = 21; return r }, false},
		{"min changed", func(r domain.BaselineRecord) domain.BaselineRecord { r.Statistics.Min = 4; return r }, false},
		{"sample count changed", func(r domain.BaselineRecord) domain.BaselineRecord { r.SampleCount = 11; return r }, false},
		{"calculation version changed", func(r domain.BaselineRecord) domain.BaselineRecord {
			r.CalculationVersion = "demo-stub-v1"
			return r
		}, false},
		{"timezone changed", func(r domain.BaselineRecord) domain.BaselineRecord { r.Timezone = "UTC"; return r }, false},
		{"buffer minutes changed", func(r domain.BaselineRecord) domain.BaselineRecord { r.BufferMinutes = 30; return r }, false},
		{"unit changed", func(r domain.BaselineRecord) domain.BaselineRecord { r.Unit = "milliseconds"; return r }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.rec(later)

			got := BaselineUnchanged(open, rec, DefaultBaselineMaxAge)

			if got != tc.want {
				t.Fatalf("BaselineUnchanged = %v; want %v", got, tc.want)
			}
		})
	}
}

// Requirement: U2-14-02
// The baseline is updated at least once every other week even when nothing changed.
func TestU2_14_02_BaselineRefreshedAtLeastBiweekly(t *testing.T) {
	open := *openFixture(baselineFixture(fixedNow))

	for _, tc := range []struct {
		name string
		age  time.Duration
		want bool
	}{
		{"one minute old", time.Minute, true},
		{"just under fourteen days", 14*24*time.Hour - time.Second, true},
		{"exactly fourteen days", 14 * 24 * time.Hour, false},
		{"fifteen days", 15 * 24 * time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := baselineFixture(fixedNow.Add(tc.age))

			got := BaselineUnchanged(open, rec, DefaultBaselineMaxAge)

			if got != tc.want {
				t.Fatalf("BaselineUnchanged after %v = %v; want %v", tc.age, got, tc.want)
			}
		})
	}
	t.Run("max age above fourteen days is capped", func(t *testing.T) {
		rec := baselineFixture(fixedNow.Add(14 * 24 * time.Hour))

		if BaselineUnchanged(open, rec, 28*24*time.Hour) {
			t.Fatal("a 28-day max age kept a fourteen-day-old row open")
		}
	})
}

func TestWriteBaseline_UnchangedOpenRow_SkipsWriteAndReturnsOpenID(t *testing.T) {
	first := baselineFixture(fixedNow)
	pool := &mockPool{tx: &mockTx{}, openBaseline: openFixture(first)}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())
	second := baselineFixture(fixedNow.Add(time.Minute))

	id, err := repo.WriteBaseline(context.Background(), second)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != pool.openBaseline.BaselineID {
		t.Errorf("returned ID %q; want open row ID %q so anomalies keep linking", id, pool.openBaseline.BaselineID)
	}
	if pool.beginCalls != 0 || len(pool.tx.executedStatements) != 0 {
		t.Errorf("expected no transaction for an unchanged baseline; begin=%d statements=%v", pool.beginCalls, pool.tx.executedStatements)
	}
	if len(pool.queries) != 1 || !strings.Contains(pool.queries[0], "FROM baselines") {
		t.Errorf("expected one open-row read, got %v", pool.queries)
	}
}

func TestWriteBaseline_ChangedStatistics_ClosesAndInserts(t *testing.T) {
	first := baselineFixture(fixedNow)
	pool := &mockPool{tx: &mockTx{}, openBaseline: openFixture(first)}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())
	second := baselineFixture(fixedNow.Add(time.Minute))
	second.Statistics.P95 = 22

	id, err := repo.WriteBaseline(context.Background(), second)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != second.BaselineID {
		t.Errorf("returned ID %q; want new ID %q", id, second.BaselineID)
	}
	assertClosedAndInserted(t, pool.tx)
}

func TestWriteBaseline_StubRows_WrittenOnceWhileUnchanged(t *testing.T) {
	stub := baselineFixture(fixedNow)
	stub.SampleCount = 0
	stub.CalculationVersion = "demo-stub-v1"
	stub.Statistics = domain.BaselineStatistics{Avg: 7.5, P50: 7.5 * 0.7, P95: 20, P99: 35, Min: 1, Max: 35 * 1.2}
	pool := &mockPool{tx: &mockTx{}, openBaseline: openFixture(stub)}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())
	nextMinute := stub
	nextMinute.BaselineID = uuid.New().String()
	nextMinute.ValidFrom = fixedNow.Add(time.Minute)
	nextMinute.TrainingStart = nextMinute.ValidFrom.Add(-time.Hour)
	nextMinute.TrainingEnd = nextMinute.ValidFrom

	id, err := repo.WriteBaseline(context.Background(), nextMinute)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != pool.openBaseline.BaselineID || pool.beginCalls != 0 {
		t.Errorf("stub rewritten: id=%q begin=%d", id, pool.beginCalls)
	}
}

func TestWriteBaseline_ChangedTimezone_ClosesAndInserts(t *testing.T) {
	first := baselineFixture(fixedNow)
	pool := &mockPool{tx: &mockTx{}, openBaseline: openFixture(first)}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())
	second := baselineFixture(fixedNow.Add(time.Minute))
	second.Timezone = "UTC"

	id, err := repo.WriteBaseline(context.Background(), second)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != second.BaselineID {
		t.Errorf("returned ID %q; want new ID %q", id, second.BaselineID)
	}
	assertClosedAndInserted(t, pool.tx)
}

func TestWriteBaseline_NoOpenRow_Inserts(t *testing.T) {
	pool := &mockPool{tx: &mockTx{}}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())
	rec := baselineFixture(fixedNow)

	id, err := repo.WriteBaseline(context.Background(), rec)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != rec.BaselineID {
		t.Errorf("returned ID %q; want %q", id, rec.BaselineID)
	}
	assertClosedAndInserted(t, pool.tx)
}

func TestWriteBaseline_OpenRowReadFailure_ReturnsError(t *testing.T) {
	pool := &mockPool{tx: &mockTx{}, queryErr: errors.New("connection reset")}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	_, err := repo.WriteBaseline(context.Background(), baselineFixture(fixedNow))

	if err == nil || !strings.Contains(err.Error(), "read open baseline") {
		t.Fatalf("expected open-row read error, got %v", err)
	}
	if pool.beginCalls != 0 {
		t.Errorf("expected no transaction after a failed read; begin=%d", pool.beginCalls)
	}
}

func assertClosedAndInserted(t *testing.T, tx *mockTx) {
	t.Helper()
	if !tx.committed {
		t.Errorf("expected transaction to be committed")
	}
	hasUpdate, hasInsert := false, false
	for _, stmt := range tx.executedStatements {
		if strings.Contains(stmt, "UPDATE baselines") {
			hasUpdate = true
		}
		if strings.Contains(stmt, "INSERT INTO baselines") {
			hasInsert = true
		}
	}
	if !hasUpdate || !hasInsert {
		t.Errorf("expected close and insert in one transaction; got update=%v insert=%v", hasUpdate, hasInsert)
	}
}

// Integration test executed when DATABASE_URL points at a disposable database.
func TestWriteBaseline_Integration_UnchangedBaselineSkipsWrite(t *testing.T) {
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
	start := time.Now().UTC().Add(-time.Hour)
	first := baselineFixture(start)
	first.CameraID = uuid.New().String()
	first.Statistics = domain.BaselineStatistics{Avg: 10.123456789, P50: 9.1, P95: 20.000000001, P99: 25.25, Min: 0.1, Max: 30}
	firstID, err := repo.WriteBaseline(ctx, first)
	if err != nil {
		t.Fatal(err)
	}

	unchanged := first
	unchanged.BaselineID = uuid.New().String()
	unchanged.ValidFrom = start.Add(time.Minute)
	unchanged.ComputedAt = unchanged.ValidFrom
	unchanged.TrainingEnd = first.TrainingEnd.Add(time.Minute)
	secondID, err := repo.WriteBaseline(ctx, unchanged)
	if err != nil {
		t.Fatal(err)
	}

	if secondID != firstID {
		t.Fatalf("unchanged baseline got a new row: first=%s second=%s", firstID, secondID)
	}
	countSQL := "SELECT count(*), count(*) FILTER (WHERE valid_to IS NULL) FROM baselines WHERE camera_id=$1::uuid"
	var rows, open int
	if err := repo.pool.QueryRow(ctx, countSQL, first.CameraID).Scan(&rows, &open); err != nil || rows != 1 || open != 1 {
		t.Fatalf("rows=%d open=%d err=%v; want one open row", rows, open, err)
	}

	changed := unchanged
	changed.BaselineID = uuid.New().String()
	changed.ValidFrom = start.Add(2 * time.Minute)
	changed.ComputedAt = changed.ValidFrom
	changed.SampleCount = 11
	changed.Statistics.P95 = 21
	thirdID, err := repo.WriteBaseline(ctx, changed)
	if err != nil {
		t.Fatal(err)
	}

	if thirdID != changed.BaselineID {
		t.Fatalf("changed baseline not inserted: got %s", thirdID)
	}
	if err := repo.pool.QueryRow(ctx, countSQL, first.CameraID).Scan(&rows, &open); err != nil || rows != 2 || open != 1 {
		t.Fatalf("rows=%d open=%d err=%v; want two rows with one open", rows, open, err)
	}
	var openID string
	if err := repo.pool.QueryRow(ctx, "SELECT baseline_id::text FROM baselines WHERE camera_id=$1::uuid AND valid_to IS NULL", first.CameraID).Scan(&openID); err != nil || openID != thirdID {
		t.Fatalf("open row=%s err=%v; want %s", openID, err, thirdID)
	}

	current := changed
	for i, change := range []func(*domain.BaselineRecord){
		func(r *domain.BaselineRecord) { r.Timezone = "UTC" },
		func(r *domain.BaselineRecord) { r.BufferMinutes = 30 },
		func(r *domain.BaselineRecord) { r.Unit = "milliseconds" },
	} {
		next := current
		change(&next)
		next.BaselineID = uuid.New().String()
		next.ValidFrom = start.Add(time.Duration(3+i) * time.Minute)
		next.ComputedAt = next.ValidFrom
		gotID, err := repo.WriteBaseline(ctx, next)
		if err != nil {
			t.Fatal(err)
		}
		if gotID != next.BaselineID {
			t.Fatalf("interpretation change %d reused row %s", i, gotID)
		}
		var closedTo *time.Time
		if err := repo.pool.QueryRow(ctx, "SELECT valid_to FROM baselines WHERE baseline_id=$1::uuid", current.BaselineID).Scan(&closedTo); err != nil || closedTo == nil {
			t.Fatalf("previous row %s not closed: valid_to=%v err=%v", current.BaselineID, closedTo, err)
		}
		current = next
	}
	if err := repo.pool.QueryRow(ctx, countSQL, first.CameraID).Scan(&rows, &open); err != nil || rows != 5 || open != 1 {
		t.Fatalf("rows=%d open=%d err=%v; want five rows with one open", rows, open, err)
	}
	var storedTimezone string
	var storedBuffer int16
	var storedUnit string
	if err := repo.pool.QueryRow(ctx, "SELECT timezone, buffer_minutes, unit FROM baselines WHERE baseline_id=$1::uuid", current.BaselineID).Scan(&storedTimezone, &storedBuffer, &storedUnit); err != nil {
		t.Fatal(err)
	}
	if storedTimezone != "UTC" || storedBuffer != 30 || storedUnit != "milliseconds" {
		t.Fatalf("open row stores %s/%d/%s; want the changed interpretation", storedTimezone, storedBuffer, storedUnit)
	}
}
