package repository

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

// Requirement: U2-20-02
// WHEN calculating a zone occupancy baseline, THE system SHALL calculate the 99th percentile of
// the maximum concurrent occupancy per historical 30-minute interval.
// The test proves the event type the baseline rows are stored under is installed by the
// migrations, and that its seed migration is idempotent and never overwrites a conflicting row.
func TestU2_20_02_ZoneOccupancyEventType_Integration(t *testing.T) {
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

	var code, category string
	if err := repo.pool.QueryRow(ctx, "SELECT code, category FROM event_types WHERE event_type_id = 13").Scan(&code, &category); err != nil {
		t.Fatalf("failed to query event_type 13: %v", err)
	}
	if code != "zone_occupancy" || category != "micro_event" {
		t.Fatalf("unexpected event_type 13: code=%s category=%s", code, category)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assertSeedMigrationIdempotentAndSafe(t, ctx, pool, 13, "000017_seed_zone_occupancy_event_type")
}
