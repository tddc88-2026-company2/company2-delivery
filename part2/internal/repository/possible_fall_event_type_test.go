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

// Requirement: U2-07-06
// The possible_fall events need their own event type. This test proves the
// migration keeps the house style: a transaction, a RAISE EXCEPTION guard instead of
// overwriting a conflicting ID or code, and a down file that deletes nothing.
func TestU2_07_06_PossibleFallEventTypeMigrationFiles(t *testing.T) {
	up, err := migrations.FS.ReadFile("000028_seed_possible_fall_event_type.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BEGIN;", "RAISE EXCEPTION", "(22, 'possible_fall'", "COMMIT;"} {
		if !strings.Contains(string(up), want) {
			t.Errorf("up migration missing %q", want)
		}
	}
	// Verify is_boolean=true is set and category=composite_event in the INSERT
	if !strings.Contains(string(up), "'composite_event', true)") {
		t.Error("up migration missing 'composite_event', true) in INSERT")
	}
	down, err := migrations.FS.ReadFile("000028_seed_possible_fall_event_type.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if upper := strings.ToUpper(string(down)); strings.Contains(upper, "DELETE FROM") || strings.Contains(upper, "DROP ") {
		t.Error("down migration deletes data; historical events may reference the event type")
	}
}

// Requirement: U2-07-06
// This test proves against PostgreSQL that the migrations install event type 22
// possible_fall as a composite event with is_boolean=true.
func TestU2_07_06_PossibleFallEventType_Integration(t *testing.T) {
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
	var isBoolean bool
	if err := repo.pool.QueryRow(ctx, `SELECT code, category, is_boolean FROM event_types WHERE event_type_id = 22`).Scan(&code, &category, &isBoolean); err != nil {
		t.Fatal(err)
	}
	if code != "possible_fall" || category != "composite_event" || !isBoolean {
		t.Fatalf("event type 22 = %s/%s/is_boolean=%v; want possible_fall/composite_event/true", code, category, isBoolean)
	}
}
