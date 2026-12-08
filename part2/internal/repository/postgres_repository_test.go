package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// mockTx implements DBTx for testing transaction lifecycle.
type mockTx struct {
	executedStatements []string
	arguments          [][]any // arguments[i] were bound to executedStatements[i]
	insertErr          error
	failOnInsertCall   int
	insertCalls        int
	updateErr          error
	committed          bool
	rolledBack         bool
	failStatement      string
	trackErr           error
	commitErr          error
	anomalyConflict    bool // the anomaly INSERT hits ON CONFLICT DO NOTHING: 0 rows
}

func (m *mockTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.executedStatements = append(m.executedStatements, sql)
	m.arguments = append(m.arguments, args)
	if m.failStatement != "" && strings.Contains(sql, m.failStatement) {
		return pgconn.CommandTag{}, errors.New("simulated write failure")
	}
	if strings.Contains(sql, "UPDATE baselines") && m.updateErr != nil {
		return pgconn.CommandTag{}, m.updateErr
	}
	if m.anomalyConflict && strings.Contains(sql, "INSERT INTO anomalies") {
		return pgconn.NewCommandTag("INSERT 0 0"), nil
	}
	if strings.Contains(sql, "INSERT INTO baselines") {
		m.insertCalls++
		if m.insertErr != nil && (m.failOnInsertCall <= 0 || m.insertCalls == m.failOnInsertCall) {
			return pgconn.CommandTag{}, m.insertErr
		}
	}
	return pgconn.NewCommandTag("OK 1"), nil
}

func (m *mockTx) Commit(_ context.Context) error {
	if m.commitErr != nil {
		return m.commitErr
	}
	m.committed = true
	return nil
}

type mockTrackRow struct{ err error }

func (r mockTrackRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*string) = "00000000-0000-0000-0000-000000000001"
	return nil
}

func (m *mockTx) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	return mockTrackRow{err: m.trackErr}
}

func (m *mockTx) Rollback(_ context.Context) error {
	m.rolledBack = true
	return nil
}

// mockBaselineRow scans the fake open baseline row, or reports no row / a read failure.
type mockBaselineRow struct {
	open *OpenBaseline
	err  error
}

func (r mockBaselineRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if r.open == nil {
		return pgx.ErrNoRows
	}
	statsJSON, err := json.Marshal(r.open.Statistics)
	if err != nil {
		return err
	}
	*dest[0].(*string) = r.open.BaselineID
	*dest[1].(*string) = string(statsJSON)
	*dest[2].(*int64) = r.open.SampleCount
	*dest[3].(*time.Time) = r.open.TrainingStart
	*dest[4].(*time.Time) = r.open.TrainingEnd
	*dest[5].(*time.Time) = r.open.ValidFrom
	*dest[6].(*string) = r.open.CalculationVersion
	*dest[7].(*string) = r.open.Unit
	*dest[8].(*string) = r.open.Timezone
	*dest[9].(*int16) = r.open.BufferMinutes
	if len(dest) > 10 {
		*dest[10].(**string) = r.open.ZoneVersionID
	}
	return nil
}

// mockPool implements DBPool for unit testing.
type mockPool struct {
	tx                 *mockTx
	beginErr           error
	beginCalls         int
	executedStatements []string
	arguments          [][]any // arguments[i] were bound to executedStatements[i]
	queries            []string
	openBaseline       *OpenBaseline
	queryErr           error
	customRow          pgx.Row
	pingErr            error
}

func (m *mockPool) Begin(_ context.Context) (DBTx, error) {
	m.beginCalls++
	if m.beginErr != nil {
		return nil, m.beginErr
	}
	return m.tx, nil
}

func (m *mockPool) Exec(_ context.Context, statement string, args ...any) (pgconn.CommandTag, error) {
	m.executedStatements = append(m.executedStatements, statement)
	m.arguments = append(m.arguments, args)
	return pgconn.NewCommandTag("OK 1"), nil
}

func (m *mockPool) QueryRow(_ context.Context, statement string, _ ...any) pgx.Row {
	m.queries = append(m.queries, statement)
	if m.customRow != nil {
		return m.customRow
	}
	return mockBaselineRow{open: m.openBaseline, err: m.queryErr}
}

func (m *mockPool) Query(_ context.Context, statement string, _ ...any) (pgx.Rows, error) {
	m.queries = append(m.queries, statement)
	return nil, m.queryErr
}

func (m *mockPool) Ping(_ context.Context) error { return m.pingErr }

func (m *mockPool) Close() {}

func TestPing_ReturnsThePoolsError(t *testing.T) {
	pool := &mockPool{}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())
	if err := repo.Ping(context.Background()); err != nil {
		t.Fatalf("Ping = %v; want nil", err)
	}
	pool.pingErr = errors.New("connection refused")
	if err := repo.Ping(context.Background()); !errors.Is(err, pool.pingErr) {
		t.Fatalf("Ping = %v; want the pool's error", err)
	}
}

func TestEnsureCameraChannel_DoesNotSeedDictionary(t *testing.T) {
	pool := &mockPool{}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())
	if err := repo.EnsureCameraChannel(context.Background(), uuid.New().String(), "entrance"); err != nil {
		t.Fatal(err)
	}
	if len(pool.executedStatements) != 2 {
		t.Fatalf("unexpected registry writes: %v", pool.executedStatements)
	}
	for _, statement := range pool.executedStatements {
		if strings.Contains(statement, "event_types") {
			t.Fatal("static dictionary reseeded at runtime")
		}
	}
}

// Requirement Review Comment 5:
// Close previous validity interval and insert replacement atomically in one transaction with error handling.
// Add a failure test proving a rejected replacement leaves the previous baseline active.
func TestWriteBaseline_AtomicRollbackOnInsertFailure(t *testing.T) {
	tx := &mockTx{
		insertErr: errors.New("simulated foreign key violation on camera_id"),
	}
	pool := &mockPool{tx: tx}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	rec := domain.BaselineRecord{
		BaselineID:         uuid.New().String(),
		CameraID:           uuid.New().String(),
		ChannelID:          "1",
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "duration_seconds",
		Unit:               "seconds",
		Weekday:            2,
		TimeSlot:           20,
		Timezone:           "Europe/Stockholm",
		BufferMinutes:      60,
		TrainingStart:      time.Now().Add(-24 * time.Hour),
		TrainingEnd:        time.Now(),
		ValidFrom:          time.Now(),
		SampleCount:        10,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
		CalculationVersion: "v1",
	}

	_, err := repo.WriteBaseline(context.Background(), rec)
	if err == nil {
		t.Fatalf("expected error from WriteBaseline when INSERT fails, got nil")
	}

	// Verify that UPDATE was executed, but transaction was rolled back and NOT committed.
	// This proves that closing the previous baseline interval was discarded on failure,
	// leaving the previous baseline active.
	if !tx.rolledBack {
		t.Errorf("expected transaction to be rolled back on INSERT error")
	}
	if tx.committed {
		t.Errorf("expected transaction NOT to be committed on INSERT error")
	}

	hasUpdate := false
	hasInsert := false
	for _, stmt := range tx.executedStatements {
		if strings.Contains(stmt, "UPDATE baselines") {
			hasUpdate = true
		}
		if strings.Contains(stmt, "INSERT INTO baselines") {
			hasInsert = true
		}
	}
	if !hasUpdate || !hasInsert {
		t.Errorf("expected both UPDATE and INSERT to be executed within tx; got update=%v, insert=%v", hasUpdate, hasInsert)
	}
}

func TestWriteBaseline_AtomicSuccessCommit(t *testing.T) {
	tx := &mockTx{}
	pool := &mockPool{tx: tx}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	rec := domain.BaselineRecord{
		BaselineID:         uuid.New().String(),
		CameraID:           uuid.New().String(),
		ChannelID:          "1",
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "duration_seconds",
		Unit:               "seconds",
		Weekday:            2,
		TimeSlot:           20,
		Timezone:           "Europe/Stockholm",
		BufferMinutes:      60,
		TrainingStart:      time.Now().Add(-24 * time.Hour),
		TrainingEnd:        time.Now(),
		ValidFrom:          time.Now(),
		SampleCount:        10,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
		CalculationVersion: "v1",
	}

	id, err := repo.WriteBaseline(context.Background(), rec)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != rec.BaselineID {
		t.Errorf("expected returned ID %q, got %q", rec.BaselineID, id)
	}
	if !tx.committed {
		t.Errorf("expected transaction to be committed on success")
	}
}

// Integration test executed when DATABASE_URL is set (e.g. CI integration:flow)
func TestWriteBaseline_Integration_AtomicRollback(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping postgres integration test: DATABASE_URL not set")
	}

	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository failed: %v", err)
	}
	defer repo.Close()

	cameraID := uuid.New().String()
	if err := repo.EnsureCameraChannel(ctx, cameraID, "1"); err != nil {
		t.Fatalf("EnsureCameraChannel failed: %v", err)
	}

	now := time.Now().UTC()
	rec1 := domain.BaselineRecord{
		BaselineID:         uuid.New().String(),
		CameraID:           cameraID,
		ChannelID:          "1",
		ObjectType:         "integration_test_human",
		EventTypeID:        1,
		MetricName:         "duration_seconds",
		Unit:               "seconds",
		Weekday:            1,
		TimeSlot:           10,
		Timezone:           "Europe/Stockholm",
		BufferMinutes:      60,
		TrainingStart:      now.Add(-2 * time.Hour),
		TrainingEnd:        now.Add(-time.Hour),
		ValidFrom:          now.Add(-time.Hour),
		SampleCount:        10,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
		CalculationVersion: "v1",
	}

	// 1. Write initial baseline
	id1, err := repo.WriteBaseline(ctx, rec1)
	if err != nil {
		t.Fatalf("write initial baseline failed: %v", err)
	}

	// 2. Attempt replacement with invalid training interval (violates CHECK training_end >= training_start).
	// Changed statistics make this a real replacement rather than an unchanged (skipped) baseline.
	rec2Invalid := rec1
	rec2Invalid.BaselineID = uuid.New().String()
	rec2Invalid.ValidFrom = now
	rec2Invalid.Statistics.P95 = 21
	rec2Invalid.TrainingStart = now
	rec2Invalid.TrainingEnd = now.Add(-10 * time.Minute) // VIOLATES CHECK

	_, err = repo.WriteBaseline(ctx, rec2Invalid)
	if err == nil {
		t.Fatalf("expected WriteBaseline to fail with CHECK violation, but got success")
	}

	// 3. Verify original baseline rec1 is STILL active (valid_to is NULL)
	var validTo *time.Time
	err = repo.pool.QueryRow(ctx, "SELECT valid_to FROM baselines WHERE baseline_id = $1::uuid", id1).Scan(&validTo)
	if err != nil {
		t.Fatalf("query initial baseline failed: %v", err)
	}
	if validTo != nil {
		t.Errorf("initial baseline was closed prematurely! valid_to = %v; expected NULL (still active)", validTo)
	}
}

func TestEnsureCameraChannel_Caching(t *testing.T) {
	pool := &mockPool{tx: &mockTx{}}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	// First call populates cache
	if err := repo.EnsureCameraChannel(context.Background(), "cam-1", "ch-1"); err != nil {
		t.Fatalf("unexpected error on first call: %v", err)
	}
	if len(pool.executedStatements) != 2 {
		t.Fatalf("expected 2 statements on first call, got %d", len(pool.executedStatements))
	}

	// Subsequent calls for the same camera and channel hit cache
	if err := repo.EnsureCameraChannel(context.Background(), "cam-1", "ch-1"); err != nil {
		t.Fatalf("unexpected error on cached hit: %v", err)
	}
	if len(pool.executedStatements) != 2 {
		t.Fatalf("expected no additional statements on cached hit, got %d", len(pool.executedStatements))
	}
}

// Requirement: U2-14-17
func TestU2_14_17_WriteRecalculatedBaselines_AtomicRollbackOnInsertFailure(t *testing.T) {
	tx := &mockTx{
		insertErr:        errors.New("simulated insert failure on 2nd baseline"),
		failOnInsertCall: 2,
	}
	pool := &mockPool{tx: tx}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	recalcNow := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	recs := []domain.BaselineRecord{
		{
			CameraID:           "00000000-0000-0000-0000-0000000000c1",
			ChannelID:          "1",
			ObjectType:         "human",
			EventTypeID:        1,
			MetricName:         "stationary_duration",
			Unit:               "seconds",
			Weekday:            3,
			TimeSlot:           24,
			Timezone:           "Europe/Stockholm",
			BufferMinutes:      60,
			TrainingStart:      recalcNow.AddDate(0, -1, 0),
			TrainingEnd:        recalcNow.Add(-time.Hour),
			SampleCount:        10,
			Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
			CalculationVersion: "v1",
		},
		{
			CameraID:           "00000000-0000-0000-0000-0000000000c1",
			ChannelID:          "1",
			ObjectType:         "vehicle",
			EventTypeID:        7,
			MetricName:         "top_speed",
			Unit:               "m/s",
			Weekday:            3,
			TimeSlot:           24,
			Timezone:           "Europe/Stockholm",
			BufferMinutes:      60,
			TrainingStart:      recalcNow.AddDate(0, -1, 0),
			TrainingEnd:        recalcNow.Add(-time.Hour),
			SampleCount:        8,
			Statistics:         domain.BaselineStatistics{Avg: 3, P50: 3, P95: 8, P99: 12, Min: 1, Max: 15},
			CalculationVersion: "v1",
		},
	}

	err := repo.WriteRecalculatedBaselines(context.Background(), "00000000-0000-0000-0000-0000000000c1", recalcNow, recs)
	if err == nil {
		t.Fatalf("expected error from WriteRecalculatedBaselines when 2nd INSERT fails, got nil")
	}
	if tx.committed {
		t.Errorf("transaction MUST NOT commit when a batch insert fails")
	}
	if !tx.rolledBack {
		t.Errorf("transaction MUST roll back when a batch insert fails")
	}
}

// Requirement: U2-14-17
func TestU2_14_17_WriteRecalculatedBaselines_EmptyRecsClosesOnlyNonStubRows(t *testing.T) {
	tx := &mockTx{}
	pool := &mockPool{tx: tx}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	recalcNow := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	if err := repo.WriteRecalculatedBaselines(context.Background(), "00000000-0000-0000-0000-0000000000c1", recalcNow, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !tx.committed {
		t.Fatalf("expected transaction to commit")
	}
	if len(tx.executedStatements) != 1 {
		t.Fatalf("expected 1 UPDATE statement when recs is empty, got %d", len(tx.executedStatements))
	}
	if !strings.Contains(tx.executedStatements[0], "calculation_version <> 'demo-stub-v1'") {
		t.Errorf("expected empty-recs UPDATE to preserve demo-stub-v1 rows, got SQL: %s", tx.executedStatements[0])
	}
}

// Requirement: U2-14-17
func TestU2_14_17_WriteRecalculatedBaselines_EnforcesCameraIDAndRecalcNow(t *testing.T) {
	tx := &mockTx{}
	pool := &mockPool{tx: tx}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	targetCam := "00000000-0000-0000-0000-0000000000c1"
	staleTime := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	recalcNow := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)

	rec := domain.BaselineRecord{
		CameraID:           "00000000-0000-0000-0000-000000000099", // mismatched camera ID
		ChannelID:          "1",
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "stationary_duration",
		Unit:               "seconds",
		Weekday:            3,
		TimeSlot:           24,
		Timezone:           "Europe/Stockholm",
		BufferMinutes:      60,
		TrainingStart:      recalcNow.AddDate(0, -1, 0),
		TrainingEnd:        recalcNow.Add(-time.Hour),
		ValidFrom:          staleTime, // stale copied timestamp (< recalcNow)
		ComputedAt:         staleTime,
		SampleCount:        10,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
		CalculationVersion: "v1",
	}

	if err := repo.WriteRecalculatedBaselines(context.Background(), targetCam, recalcNow, []domain.BaselineRecord{rec}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tx.arguments) != 2 {
		t.Fatalf("expected 2 tx Exec calls (UPDATE + INSERT), got %d", len(tx.arguments))
	}
	insertArgs := tx.arguments[1]
	if gotCam, _ := insertArgs[1].(string); gotCam != targetCam {
		t.Errorf("INSERT camera_id = %q, want %q", gotCam, targetCam)
	}
	if gotComputed, _ := insertArgs[17].(time.Time); !gotComputed.Equal(recalcNow) {
		t.Errorf("INSERT computed_at = %v, want %v", gotComputed, recalcNow)
	}
	if gotValidFrom, _ := insertArgs[18].(time.Time); !gotValidFrom.Equal(recalcNow) {
		t.Errorf("INSERT valid_from = %v, want %v", gotValidFrom, recalcNow)
	}
}

// Requirement: U2-14-17
func TestU2_14_17_CloseBaselineBeforeValidFrom_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping postgres integration test: DATABASE_URL not set")
	}

	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository failed: %v", err)
	}
	defer repo.Close()

	later := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	earlier := later.Add(-time.Minute)

	makeRec := func(cam string, vf time.Time, p95 float64) domain.BaselineRecord {
		return domain.BaselineRecord{
			BaselineID:         uuid.New().String(),
			CameraID:           cam,
			ChannelID:          "1",
			ObjectType:         "human",
			EventTypeID:        2,
			MetricName:         "zone_dwell_duration",
			Weekday:            4,
			TimeSlot:           24,
			Statistics:         domain.BaselineStatistics{P95: p95, P99: p95 + 1},
			SampleCount:        10,
			TrainingStart:      vf.Add(-24 * time.Hour),
			TrainingEnd:        vf,
			ValidFrom:          vf,
			CalculationVersion: "test-v1",
			Unit:               "s",
			Timezone:           "UTC",
			BufferMinutes:      60,
		}
	}

	// 1. WriteBaseline at T, then with different stats at T - 1 min.
	cam1 := uuid.New().String()
	if _, err := repo.WriteBaseline(ctx, makeRec(cam1, later, 10)); err != nil {
		t.Fatalf("WriteBaseline(later): %v", err)
	}
	rec1b := makeRec(cam1, earlier, 20)
	id1b, err := repo.WriteBaseline(ctx, rec1b)
	if err != nil {
		t.Fatalf("WriteBaseline(earlier): %v", err)
	}
	var openCount int
	var openID string
	if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*), COALESCE(MAX(baseline_id::text), '') FROM baselines WHERE camera_id = $1::uuid AND valid_to IS NULL`, cam1).Scan(&openCount, &openID); err != nil {
		t.Fatalf("query open baselines cam1: %v", err)
	}
	if openCount != 1 || openID != id1b {
		t.Errorf("cam1 open = (%d, %s), want (1, %s)", openCount, openID, id1b)
	}

	// 2. WriteRecalculatedBaselines at T - 1 min after a baseline at T.
	cam2 := uuid.New().String()
	if _, err := repo.WriteBaseline(ctx, makeRec(cam2, later, 10)); err != nil {
		t.Fatalf("WriteBaseline cam2: %v", err)
	}
	rec2b := makeRec(cam2, earlier, 30)
	if err := repo.WriteRecalculatedBaselines(ctx, cam2, earlier, []domain.BaselineRecord{rec2b}); err != nil {
		t.Fatalf("WriteRecalculatedBaselines(earlier): %v", err)
	}
	if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*), COALESCE(MAX(baseline_id::text), '') FROM baselines WHERE camera_id = $1::uuid AND valid_to IS NULL`, cam2).Scan(&openCount, &openID); err != nil {
		t.Fatalf("query open baselines cam2: %v", err)
	}
	if openCount != 1 || openID != rec2b.BaselineID {
		t.Errorf("cam2 open = (%d, %s), want (1, %s)", openCount, openID, rec2b.BaselineID)
	}

	// 3. CloseBaselines at T - 1 min after an open row from T.
	cam3 := uuid.New().String()
	if _, err := repo.WriteBaseline(ctx, makeRec(cam3, later, 10)); err != nil {
		t.Fatalf("WriteBaseline cam3: %v", err)
	}
	if err := repo.CloseBaselines(ctx, cam3, earlier); err != nil {
		t.Fatalf("CloseBaselines(earlier): %v", err)
	}
	if err := repo.pool.QueryRow(ctx, `SELECT COUNT(*) FROM baselines WHERE camera_id = $1::uuid AND valid_to IS NULL`, cam3).Scan(&openCount); err != nil {
		t.Fatalf("query open baselines cam3: %v", err)
	}
	if openCount != 0 {
		t.Errorf("cam3 open = %d, want 0", openCount)
	}
}

// Requirement: U2-14-17
func TestU2_14_17_WriteRecalculatedBaselines_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping postgres integration test: DATABASE_URL not set")
	}

	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository failed: %v", err)
	}
	defer repo.Close()

	cameraID := uuid.New().String()
	t0 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(14 * 24 * time.Hour)
	t2 := t1.Add(14 * 24 * time.Hour)

	recA := domain.BaselineRecord{
		BaselineID:         uuid.New().String(),
		CameraID:           cameraID,
		ChannelID:          "1",
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "stationary_duration",
		Unit:               "seconds",
		Weekday:            3,
		TimeSlot:           24,
		Timezone:           "Europe/Stockholm",
		BufferMinutes:      60,
		TrainingStart:      t0.AddDate(0, -1, 0),
		TrainingEnd:        t0.Add(-time.Hour),
		ValidFrom:          t0,
		ComputedAt:         t0,
		SampleCount:        10,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
		CalculationVersion: "v1",
	}
	recB := recA
	recB.BaselineID = uuid.New().String()
	recB.TimeSlot = 25

	stubC := recA
	stubC.BaselineID = uuid.New().String()
	stubC.TimeSlot = 26
	stubC.CalculationVersion = "demo-stub-v1"

	if err := repo.WriteRecalculatedBaselines(ctx, cameraID, t0, []domain.BaselineRecord{recA, recB}); err != nil {
		t.Fatalf("initial WriteRecalculatedBaselines failed: %v", err)
	}
	if _, err := repo.WriteBaseline(ctx, stubC); err != nil {
		t.Fatalf("WriteBaseline stubC failed: %v", err)
	}

	// Write an anomaly referencing recA.BaselineID to verify historical links survive recalculation.
	ev := domain.EventRecord{
		EventID:     uuid.New().String(),
		CameraID:    cameraID,
		ChannelID:   "1",
		EventTypeID: 1,
		ObjectType:  "human",
		TrackID:     "trk-u2-14-17",
		StartTime:   t0.Add(5 * time.Minute),
		CreatedAt:   t0.Add(5 * time.Minute),
	}
	threshold := 20.0
	anom := domain.AnomalyRecord{
		AnomalyID:      uuid.New().String(),
		EventID:        ev.EventID,
		BaselineID:     recA.BaselineID,
		ObjectType:     "human",
		AnomalyType:    "significant_dwell_time",
		ObservedValue:  30,
		ThresholdValue: &threshold,
		BaselineP95:    20,
		Score:          1.5,
		ScoreMethod:    "ratio_to_p95",
		RuleVersion:    "v1",
		Explanation:    "dwell above threshold",
		DetectedAt:     t0.Add(5 * time.Minute),
	}
	if _, err := repo.WriteAnomaly(ctx, ev, anom); err != nil {
		t.Fatalf("WriteAnomaly failed: %v", err)
	}

	// At t1, slot 24 has updated statistics, slot 25 has 0 samples (omitted), and slot 26 gets a real v1 baseline replacing stubC.
	recAUpdated := recA
	recAUpdated.BaselineID = uuid.New().String()
	recAUpdated.TrainingStart = t1.AddDate(0, -1, 0)
	recAUpdated.TrainingEnd = t1.Add(-time.Hour)
	recAUpdated.Statistics = domain.BaselineStatistics{Avg: 12, P50: 12, P95: 24, P99: 30, Min: 6, Max: 35}

	recCReal := recAUpdated
	recCReal.BaselineID = uuid.New().String()
	recCReal.TimeSlot = 26

	if err := repo.WriteRecalculatedBaselines(ctx, cameraID, t1, []domain.BaselineRecord{recAUpdated, recCReal}); err != nil {
		t.Fatalf("t1 WriteRecalculatedBaselines failed: %v", err)
	}

	// Verify old rows were not overwritten and were closed at t1.
	var oldValidTo *time.Time
	var oldComputedAt time.Time
	var oldStatsJSON string
	if err := repo.pool.QueryRow(ctx,
		`SELECT valid_to, computed_at, statistics::text FROM baselines WHERE baseline_id = $1::uuid`,
		recA.BaselineID,
	).Scan(&oldValidTo, &oldComputedAt, &oldStatsJSON); err != nil {
		t.Fatalf("query recA failed: %v", err)
	}
	if oldValidTo == nil || !oldValidTo.Equal(t1) {
		t.Errorf("recA valid_to = %v, want %v", oldValidTo, t1)
	}
	if !oldComputedAt.Equal(t0) {
		t.Errorf("recA computed_at = %v, want %v", oldComputedAt, t0)
	}
	var oldStats domain.BaselineStatistics
	if err := json.Unmarshal([]byte(oldStatsJSON), &oldStats); err != nil {
		t.Fatalf("unmarshal recA stats: %v", err)
	}
	if oldStats.P95 != 20 {
		t.Errorf("recA P95 overwritten: got %v, want 20", oldStats.P95)
	}

	// Verify 0-sample slot 25 has 0 open rows.
	var openSlot25 int
	if err := repo.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM baselines WHERE camera_id = $1::uuid AND time_slot = 25 AND valid_to IS NULL`,
		cameraID,
	).Scan(&openSlot25); err != nil {
		t.Fatalf("count open slot 25: %v", err)
	}
	if openSlot25 != 0 {
		t.Errorf("open rows for 0-sample slot 25 = %d, want 0", openSlot25)
	}

	// Verify anomaly still points to recA.BaselineID.
	var linkedBaselineID string
	if err := repo.pool.QueryRow(ctx,
		`SELECT baseline_id::text FROM anomalies WHERE anomaly_id = $1::uuid`,
		anom.AnomalyID,
	).Scan(&linkedBaselineID); err != nil {
		t.Fatalf("query anomaly baseline_id: %v", err)
	}
	if linkedBaselineID != recA.BaselineID {
		t.Errorf("anomaly baseline_id = %s, want %s", linkedBaselineID, recA.BaselineID)
	}

	// Insert a stub on slot 27 and call WriteRecalculatedBaselines with empty recs at t2.
	stubD := stubC
	stubD.BaselineID = uuid.New().String()
	stubD.TimeSlot = 27
	stubD.ValidFrom = t1
	stubD.ComputedAt = t1
	if _, err := repo.WriteBaseline(ctx, stubD); err != nil {
		t.Fatalf("WriteBaseline stubD failed: %v", err)
	}
	if err := repo.WriteRecalculatedBaselines(ctx, cameraID, t2, nil); err != nil {
		t.Fatalf("t2 empty WriteRecalculatedBaselines failed: %v", err)
	}

	var openLearned, openStubs int
	if err := repo.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM baselines WHERE camera_id = $1::uuid AND calculation_version <> 'demo-stub-v1' AND valid_to IS NULL`,
		cameraID,
	).Scan(&openLearned); err != nil {
		t.Fatalf("count open learned rows: %v", err)
	}
	if openLearned != 0 {
		t.Errorf("open learned rows after 0-sample recalc = %d, want 0", openLearned)
	}
	if err := repo.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM baselines WHERE camera_id = $1::uuid AND calculation_version = 'demo-stub-v1' AND valid_to IS NULL`,
		cameraID,
	).Scan(&openStubs); err != nil {
		t.Fatalf("count open stub rows: %v", err)
	}
	if openStubs != 1 {
		t.Errorf("open stub rows after 0-sample recalc = %d, want 1", openStubs)
	}
}

type mockLatestBaselineRow struct {
	rec *domain.BaselineRecord
	err error
}

func (r mockLatestBaselineRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if r.rec == nil {
		return pgx.ErrNoRows
	}
	statsJSON, err := json.Marshal(r.rec.Statistics)
	if err != nil {
		return err
	}
	*dest[0].(*string) = r.rec.BaselineID
	*dest[1].(*string) = r.rec.CameraID
	*dest[2].(*string) = r.rec.ChannelID
	*dest[3].(*string) = r.rec.ObjectType
	*dest[4].(*int16) = r.rec.EventTypeID
	*dest[5].(*string) = r.rec.MetricName
	*dest[6].(*string) = r.rec.Unit
	*dest[7].(*int16) = r.rec.Weekday
	*dest[8].(*int16) = r.rec.TimeSlot
	*dest[9].(*string) = r.rec.Timezone
	*dest[10].(*int16) = r.rec.BufferMinutes
	*dest[11].(*time.Time) = r.rec.TrainingStart
	*dest[12].(*time.Time) = r.rec.TrainingEnd
	*dest[13].(*int64) = r.rec.SampleCount
	*dest[14].(**int64) = r.rec.ValidIntervalCount
	*dest[15].(*string) = string(statsJSON)
	*dest[16].(*string) = r.rec.CalculationVersion
	*dest[17].(*time.Time) = r.rec.ComputedAt
	*dest[18].(*time.Time) = r.rec.ValidFrom
	*dest[19].(**time.Time) = r.rec.ValidTo
	if len(dest) > 20 {
		*dest[20].(**string) = r.rec.ZoneVersionID
	}
	return nil
}

type mockNullTimeRow struct {
	nt  sql.NullTime
	err error
}

func (r mockNullTimeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*sql.NullTime) = r.nt
	return nil
}

// Requirement: U2-14-18
func TestU2_14_18_LatestBaseline_Unit(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	expected := domain.BaselineRecord{
		BaselineID:         "00000000-0000-0000-0000-0000000000b1",
		CameraID:           "00000000-0000-0000-0000-0000000000c1",
		ChannelID:          "ch-1",
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "stationary_duration",
		Unit:               "seconds",
		Weekday:            3,
		TimeSlot:           24,
		Timezone:           "Europe/Stockholm",
		BufferMinutes:      60,
		TrainingStart:      now.AddDate(0, -1, 0),
		TrainingEnd:        now.Add(-time.Hour),
		SampleCount:        15,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 25, P99: 30, Min: 2, Max: 35},
		CalculationVersion: "v1",
		ComputedAt:         now,
		ValidFrom:          now,
	}

	pool := &mockPool{customRow: mockLatestBaselineRow{rec: &expected}}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	lookup := BaselineLookup{
		CameraID:      expected.CameraID,
		ChannelID:     expected.ChannelID,
		ObjectType:    expected.ObjectType,
		EventTypeID:   expected.EventTypeID,
		MetricName:    expected.MetricName,
		Weekday:       expected.Weekday,
		TimeSlot:      expected.TimeSlot,
		Timezone:      expected.Timezone,
		BufferMinutes: expected.BufferMinutes,
		IncludeStubs:  false,
	}

	got, found, err := repo.LatestBaseline(context.Background(), lookup)
	if err != nil || !found {
		t.Fatalf("LatestBaseline = (%+v, %v, %v), want found=true, err=nil", got, found, err)
	}
	if got.BaselineID != expected.BaselineID || got.Statistics != expected.Statistics {
		t.Errorf("got = %+v, want %+v", got, expected)
	}

	// ErrNoRows -> found=false, err=nil (including when ZoneVersionID is set: no fallback to camera baseline)
	pool.customRow = mockLatestBaselineRow{rec: nil}
	_, found, err = repo.LatestBaseline(context.Background(), lookup)
	if err != nil || found {
		t.Errorf("LatestBaseline on ErrNoRows = (found=%v, err=%v), want (false, nil)", found, err)
	}
	zvID := "00000000-0000-0000-0000-0000000000a2"
	lookup.ZoneVersionID = &zvID
	beforeQueries := len(pool.queries)
	_, found, err = repo.LatestBaseline(context.Background(), lookup)
	if err != nil || found {
		t.Errorf("LatestBaseline(zone) on ErrNoRows = (found=%v, err=%v), want (false, nil)", found, err)
	}
	if len(pool.queries)-beforeQueries != 1 {
		t.Errorf("LatestBaseline(zone) executed %d queries on ErrNoRows, want 1 (no fallback query)", len(pool.queries)-beforeQueries)
	}
}

// Requirement: U2-14-20
func TestU2_14_20_LastBaselineRecalculation_Unit(t *testing.T) {
	pool := &mockPool{customRow: mockNullTimeRow{nt: sql.NullTime{Valid: false}}}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	ts, ok, err := repo.LastBaselineRecalculation(context.Background(), "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60)
	if err != nil || ok || !ts.IsZero() {
		t.Fatalf("LastBaselineRecalculation on NULL = (%v, %v, %v), want (zero, false, nil)", ts, ok, err)
	}

	wantTime := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	pool.customRow = mockNullTimeRow{nt: sql.NullTime{Time: wantTime, Valid: true}}
	ts, ok, err = repo.LastBaselineRecalculation(context.Background(), "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60)
	if err != nil || !ok || !ts.Equal(wantTime) {
		t.Fatalf("LastBaselineRecalculation = (%v, %v, %v), want (%v, true, nil)", ts, ok, err, wantTime)
	}
}

// Requirement: U2-14-20
func TestU2_14_20_LastBaselineRecalculation_ReturnsDatabaseError(t *testing.T) {
	sentinel := errors.New("connection reset")
	pool := &mockPool{customRow: mockNullTimeRow{err: sentinel}}
	repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())

	ts, ok, err := repo.LastBaselineRecalculation(context.Background(), "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60)
	if !errors.Is(err, sentinel) || ok || !ts.IsZero() {
		t.Fatalf("LastBaselineRecalculation on error = (%v, %v, %v), want (zero, false, %v)", ts, ok, err, sentinel)
	}
}

// Requirement: U2-14-18
func TestU2_14_18_LatestBaseline_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping postgres integration test: DATABASE_URL not set")
	}

	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository failed: %v", err)
	}
	defer repo.Close()

	cameraID := uuid.New().String()
	t0 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(14 * 24 * time.Hour)

	rec0 := domain.BaselineRecord{
		BaselineID:         uuid.New().String(),
		CameraID:           cameraID,
		ChannelID:          "1",
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "stationary_duration",
		Unit:               "seconds",
		Weekday:            3,
		TimeSlot:           24,
		Timezone:           "UTC",
		BufferMinutes:      60,
		TrainingStart:      t0.AddDate(0, -1, 0),
		TrainingEnd:        t0.Add(-time.Hour),
		ValidFrom:          t0,
		ComputedAt:         t0,
		SampleCount:        10,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
		CalculationVersion: "v1",
	}
	recClosed := rec0
	recClosed.BaselineID = uuid.New().String()
	recClosed.TimeSlot = 25

	if err := repo.WriteRecalculatedBaselines(ctx, cameraID, t0, []domain.BaselineRecord{rec0, recClosed}); err != nil {
		t.Fatalf("t0 WriteRecalculatedBaselines failed: %v", err)
	}

	rec1 := rec0
	rec1.BaselineID = uuid.New().String()
	rec1.Statistics = domain.BaselineStatistics{Avg: 15, P50: 15, P95: 30, P99: 40, Min: 5, Max: 50}
	if err := repo.WriteRecalculatedBaselines(ctx, cameraID, t1, []domain.BaselineRecord{rec1}); err != nil {
		t.Fatalf("t1 WriteRecalculatedBaselines failed: %v", err)
	}

	stub := rec1
	stub.BaselineID = uuid.New().String()
	stub.TimeSlot = 26
	stub.ValidFrom = t1
	stub.ComputedAt = t1
	stub.CalculationVersion = "demo-stub-v1"
	if _, err := repo.WriteBaseline(ctx, stub); err != nil {
		t.Fatalf("WriteBaseline stub failed: %v", err)
	}

	q := BaselineLookup{
		CameraID:      cameraID,
		ChannelID:     "1",
		ObjectType:    "human",
		EventTypeID:   1,
		MetricName:    "stationary_duration",
		Weekday:       3,
		TimeSlot:      24,
		Timezone:      "UTC",
		BufferMinutes: 60,
		IncludeStubs:  false,
	}
	got, found, err := repo.LatestBaseline(ctx, q)
	if err != nil || !found {
		t.Fatalf("LatestBaseline slot 24 = (%+v, %v, %v), want found=true", got, found, err)
	}
	if got.BaselineID != rec1.BaselineID || got.Statistics.P95 != 30 {
		t.Errorf("LatestBaseline returned %s (P95=%v), want %s (P95=30)", got.BaselineID, got.Statistics.P95, rec1.BaselineID)
	}

	// Mismatched timezone or buffer_minutes returns found=false.
	qWrongTZ := q
	qWrongTZ.Timezone = "Europe/Stockholm"
	if _, found, err := repo.LatestBaseline(ctx, qWrongTZ); err != nil || found {
		t.Errorf("LatestBaseline with mismatched timezone = (found=%v, err=%v), want (false, nil)", found, err)
	}
	qWrongBuf := q
	qWrongBuf.BufferMinutes = 30
	if _, found, err := repo.LatestBaseline(ctx, qWrongBuf); err != nil || found {
		t.Errorf("LatestBaseline with mismatched buffer_minutes = (found=%v, err=%v), want (false, nil)", found, err)
	}

	// Closed 0-sample context (slot 25) returns found=false.
	qClosed := q
	qClosed.TimeSlot = 25
	if _, found, err := repo.LatestBaseline(ctx, qClosed); err != nil || found {
		t.Errorf("LatestBaseline on closed 0-sample slot 25 = (found=%v, err=%v), want (false, nil)", found, err)
	}

	// Stub slot 26 returns found=false when IncludeStubs=false, and found=true when IncludeStubs=true.
	qStub := q
	qStub.TimeSlot = 26
	if _, found, err := repo.LatestBaseline(ctx, qStub); err != nil || found {
		t.Errorf("LatestBaseline on stub slot with IncludeStubs=false = (found=%v, err=%v), want (false, nil)", found, err)
	}
	qStub.IncludeStubs = true
	if gotStub, found, err := repo.LatestBaseline(ctx, qStub); err != nil || !found || gotStub.BaselineID != stub.BaselineID {
		t.Errorf("LatestBaseline on stub slot with IncludeStubs=true = (%+v, %v, %v), want %s", gotStub, found, err, stub.BaselineID)
	}
}

// Requirement: U2-14-20 (Review Focus #5: reverting config back to prior closed setting triggers recalculation)
func TestU2_14_20_LastBaselineRecalculation_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping postgres integration test: DATABASE_URL not set")
	}

	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository failed: %v", err)
	}
	defer repo.Close()

	cameraID := uuid.New().String()
	t0 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Hour)

	// 1. Empty camera -> found=false.
	if _, ok, err := repo.LastBaselineRecalculation(ctx, cameraID, "UTC", 60); err != nil || ok {
		t.Fatalf("empty camera LastBaselineRecalculation = (ok=%v, err=%v), want (false, nil)", ok, err)
	}

	// 2. Only demo-stub-v1 present -> found=false.
	stub := domain.BaselineRecord{
		BaselineID:         uuid.New().String(),
		CameraID:           cameraID,
		ChannelID:          "1",
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "stationary_duration",
		Unit:               "seconds",
		Weekday:            3,
		TimeSlot:           24,
		Timezone:           "UTC",
		BufferMinutes:      60,
		TrainingStart:      t0.AddDate(0, -1, 0),
		TrainingEnd:        t0.Add(-time.Hour),
		ValidFrom:          t0,
		ComputedAt:         t0,
		SampleCount:        0,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
		CalculationVersion: "demo-stub-v1",
	}
	if _, err := repo.WriteBaseline(ctx, stub); err != nil {
		t.Fatalf("WriteBaseline stub failed: %v", err)
	}
	if _, ok, err := repo.LastBaselineRecalculation(ctx, cameraID, "UTC", 60); err != nil || ok {
		t.Fatalf("stub-only LastBaselineRecalculation = (ok=%v, err=%v), want (false, nil)", ok, err)
	}

	// 3. Learned baseline under (UTC, 60) at t0 -> returns (t0, true, nil) for (UTC, 60) and false for (Europe/Stockholm, 60).
	recUTC := stub
	recUTC.BaselineID = uuid.New().String()
	recUTC.CalculationVersion = "v1"
	recUTC.SampleCount = 10
	if err := repo.WriteRecalculatedBaselines(ctx, cameraID, t0, []domain.BaselineRecord{recUTC}); err != nil {
		t.Fatalf("t0 WriteRecalculatedBaselines failed: %v", err)
	}
	gotAt, ok, err := repo.LastBaselineRecalculation(ctx, cameraID, "UTC", 60)
	if err != nil || !ok || !gotAt.Equal(t0) {
		t.Fatalf("LastBaselineRecalculation(UTC, 60) = (%v, %v, %v), want (%v, true, nil)", gotAt, ok, err, t0)
	}
	if _, ok, err := repo.LastBaselineRecalculation(ctx, cameraID, "Europe/Stockholm", 60); err != nil || ok {
		t.Fatalf("LastBaselineRecalculation(Europe/Stockholm, 60) = (ok=%v, err=%v), want (false, nil)", ok, err)
	}

	// 4. Recalculate under (Europe/Stockholm, 60) at t1, closing the t0 UTC row.
	// Reverting back to (UTC, 60) must return found=false because no UTC row has valid_to IS NULL.
	recSthlm := recUTC
	recSthlm.BaselineID = uuid.New().String()
	recSthlm.Timezone = "Europe/Stockholm"
	if err := repo.WriteRecalculatedBaselines(ctx, cameraID, t1, []domain.BaselineRecord{recSthlm}); err != nil {
		t.Fatalf("t1 WriteRecalculatedBaselines failed: %v", err)
	}
	if _, ok, err := repo.LastBaselineRecalculation(ctx, cameraID, "UTC", 60); err != nil || ok {
		t.Errorf("after config change to Europe/Stockholm, reverted (UTC, 60) returned ok=%v err=%v, want (false, nil)", ok, err)
	}
}
