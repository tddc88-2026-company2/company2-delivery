package repository

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

// Requirement: U2-22-03
// WHEN an anomaly is recorded, THE system SHALL store the camera ID, zone, object class,
// timestamp, observed count, P99 threshold, and baseline reference.
// The test proves the event type the anomaly's event is stored under is installed by the
// migrations, and that its seed migration is idempotent and never overwrites a conflicting row.
func TestU2_22_03_UnexpectedClassEventType_Integration(t *testing.T) {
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
	if err := repo.pool.QueryRow(ctx, "SELECT code, category FROM event_types WHERE event_type_id = 12").Scan(&code, &category); err != nil {
		t.Fatalf("failed to query event_type 12: %v", err)
	}
	if code != "unexpected_object_class_in_zone" || category != "micro_event" {
		t.Fatalf("unexpected event_type 12: code=%s category=%s", code, category)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assertSeedMigrationIdempotentAndSafe(t, ctx, pool, 12, "000016_seed_unexpected_class_in_zone_event_type")
}
