package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// Requirement: U1-21-09
func TestU1_21_09_ViewChangeAndClosingBaselines_Integration(t *testing.T) {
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

	// Arrange: a camera with a learned baseline and no zoom change yet
	cameraID := uuid.New().String()
	t0 := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	if _, err := repo.WriteBaseline(ctx, domain.BaselineRecord{
		BaselineID: uuid.New().String(), CameraID: cameraID, ChannelID: "1", ObjectType: "human",
		EventTypeID: 1, MetricName: "stationary_duration", Unit: "seconds", Weekday: 1, TimeSlot: 24,
		Timezone: "UTC", BufferMinutes: 60, TrainingStart: t0.AddDate(0, 0, -14), TrainingEnd: t0.Add(-time.Hour),
		ValidFrom: t0, ComputedAt: t0, SampleCount: 3,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
		CalculationVersion: "v1",
	}); err != nil {
		t.Fatalf("WriteBaseline: %v", err)
	}
	if _, ok, err := repo.LatestViewChange(ctx, cameraID); err != nil || ok {
		t.Fatalf("LatestViewChange before any zoom = (ok=%v, err=%v), want (false, nil)", ok, err)
	}

	// Act: Part 3 records two zoom changes; Part 2 closes the baselines
	zoomed := t0.Add(time.Hour)
	for _, at := range []time.Time{t0.Add(30 * time.Minute), zoomed} {
		if _, err := repo.pool.Exec(ctx,
			`INSERT INTO camera_view_changes (camera_id, changed_at, magnification_before, magnification)
			 VALUES ($1::uuid, $2, 1.0, 1.5)`, cameraID, at); err != nil {
			t.Fatalf("insert camera_view_changes (migration 000030 applied?): %v", err)
		}
	}
	latest, ok, err := repo.LatestViewChange(ctx, cameraID)
	if err != nil || !ok || !latest.Equal(zoomed) {
		t.Fatalf("LatestViewChange = (%v, %v, %v), want (%v, true, nil)", latest, ok, err, zoomed)
	}
	if err := repo.CloseBaselines(ctx, cameraID, zoomed.Add(time.Minute)); err != nil {
		t.Fatalf("CloseBaselines: %v", err)
	}

	// Assert: nothing open is left, and the closed row is kept as history
	if _, ok, err := repo.LastBaselineRecalculation(ctx, cameraID, "UTC", 60); err != nil || ok {
		t.Errorf("open baselines after closing = (ok=%v, err=%v), want (false, nil)", ok, err)
	}
	var rows int
	if err := repo.pool.QueryRow(ctx, `SELECT count(*) FROM baselines WHERE camera_id = $1::uuid`, cameraID).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("baseline rows = %d (%v), want the closed one kept", rows, err)
	}
}
