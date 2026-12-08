package repository

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// Requirement: U2-12-01
// The after-hours loitering events need their own event type. This test proves the
// migration keeps the house style: a transaction, a RAISE EXCEPTION guard instead of
// overwriting a conflicting ID or code, and a down file that deletes nothing.
func TestU2_12_01_AfterHoursEventTypeMigrationFiles(t *testing.T) {
	up, err := migrations.FS.ReadFile("000019_seed_after_hours_loitering_event_type.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BEGIN;", "RAISE EXCEPTION", "(15, 'after_hours_loitering'", "COMMIT;"} {
		if !strings.Contains(string(up), want) {
			t.Errorf("up migration missing %q", want)
		}
	}
	down, err := migrations.FS.ReadFile("000019_seed_after_hours_loitering_event_type.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if upper := strings.ToUpper(string(down)); strings.Contains(upper, "DELETE FROM") || strings.Contains(upper, "DROP ") {
		t.Error("down migration deletes data; historical events may reference the event type")
	}
}

// Requirement: U2-12-01
// This test proves against PostgreSQL that the migrations install event type 15
// after_hours_loitering as a micro event.
func TestU2_12_01_AfterHoursEventType_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("Skipping live database test: DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("connect and migrate: %v", err)
	}
	defer repo.Close()
	var code, category string
	if err := repo.pool.QueryRow(ctx, `SELECT code, category FROM event_types WHERE event_type_id = 15`).Scan(&code, &category); err != nil {
		t.Fatal(err)
	}
	if code != "after_hours_loitering" || category != "micro_event" {
		t.Fatalf("event type 15 = %s/%s; want after_hours_loitering/micro_event", code, category)
	}
}
