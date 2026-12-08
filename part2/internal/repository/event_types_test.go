package repository

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

func TestEventTypes_Integration_Migration(t *testing.T) {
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
	for i, want := range []string{"loitering", "left_behind", "attribute_change", "handover", "zone_cross", "bag_picked_up", "fast_movement", "suspected_collision", "sudden_movement", "sudden_group_movement", "sudden_direction_change", "unexpected_object_class_in_zone", "zone_occupancy", "sudden_crowd_disappearance", "after_hours_loitering", "unusual_direction"} {
		var code string
		if err := repo.pool.QueryRow(ctx, "SELECT code FROM event_types WHERE event_type_id=$1", i+1).Scan(&code); err != nil || code != want {
			t.Fatalf("dictionary not installed at migration: id=%d code=%s err=%v", i+1, code, err)
		}
	}
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	script, err := migrations.FS.ReadFile("000004_seed_event_types.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.TrimSuffix(strings.Replace(string(script), "BEGIN;\n", "", 1), "COMMIT;\n")
	for _, conflict := range []bool{false, true} {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, "UPDATE event_types SET display_name='custom label' WHERE event_type_id=1"); err != nil {
				t.Fatal(err)
			}
			if conflict {
				if _, err := tx.Exec(ctx, "UPDATE event_types SET code='conflicting-code' WHERE event_type_id=1"); err != nil {
					t.Fatal(err)
				}
			}
			_, err := tx.Exec(ctx, up)
			if conflict {
				if err == nil || !strings.Contains(err.Error(), "ID/code mapping conflicts") {
					t.Fatalf("conflicting mapping not rejected: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var label string
			if err := tx.QueryRow(ctx, "SELECT display_name FROM event_types WHERE event_type_id=1").Scan(&label); err != nil || label != "custom label" {
				t.Fatalf("existing dictionary row overwritten: label=%s err=%v", label, err)
			}
			code := uuid.NewString()
			var generatedID int
			if err := tx.QueryRow(ctx, "INSERT INTO event_types(code,display_name,description,category) VALUES($1,'test','test','micro_event') RETURNING event_type_id", code).Scan(&generatedID); err != nil || generatedID <= 5 {
				t.Fatalf("seed collided with generated ID: id=%d err=%v", generatedID, err)
			}
			down, err := migrations.FS.ReadFile("000004_seed_event_types.down.sql")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, string(down)); err != nil {
				t.Fatal(err)
			}
			var count int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM event_types WHERE event_type_id BETWEEN 1 AND 5").Scan(&count); err != nil || count != 5 {
				t.Fatalf("rollback deleted dictionary: count=%d err=%v", count, err)
			}
		}()
	}
}

func TestEventTypes_Integration_BagPickedUp_Migration(t *testing.T) {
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

	var code, category, displayName string
	err = repo.pool.QueryRow(ctx, "SELECT code, category, display_name FROM event_types WHERE event_type_id = 6").Scan(&code, &category, &displayName)
	if err != nil {
		t.Fatalf("failed to query event_type 6: %v", err)
	}
	if code != "bag_picked_up" || category != "micro_event" || displayName != "Bag picked up" {
		t.Fatalf("unexpected event_type 6 data: code=%s category=%s displayName=%s", code, category, displayName)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// Verify idempotency of 000006_add_bag_picked_up_event_type.up.sql
	upScript, err := migrations.FS.ReadFile("000006_add_bag_picked_up_event_type.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.TrimSuffix(strings.Replace(string(upScript), "BEGIN;\n", "", 1), "COMMIT;\n")

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, up); err != nil {
		t.Fatalf("re-running migration 000006 up failed: %v", err)
	}

	// Verify down migration executes cleanly in transaction (no-op SELECT 1)
	downScript, err := migrations.FS.ReadFile("000006_add_bag_picked_up_event_type.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(downScript)); err != nil {
		t.Fatalf("running migration 000006 down failed: %v", err)
	}

	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM event_types WHERE event_type_id = 6 AND code = 'bag_picked_up'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("down migration must preserve dictionary row: count=%d err=%v", count, err)
	}
}

func TestEventTypes_Integration_FastMovement_Migration(t *testing.T) {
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

	var code, category, displayName string
	if err := repo.pool.QueryRow(ctx, "SELECT code, category, display_name FROM event_types WHERE event_type_id = 7").Scan(&code, &category, &displayName); err != nil {
		t.Fatalf("failed to query event_type 7: %v", err)
	}
	if code != "fast_movement" || category != "micro_event" || displayName != "Fast movement" {
		t.Fatalf("unexpected event_type 7: code=%s category=%s displayName=%s", code, category, displayName)
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assertSeedMigrationIdempotentAndSafe(t, ctx, pool, 7, "000008_seed_fast_movement_event_type")
}

func assertSeedMigrationIdempotentAndSafe(t *testing.T, ctx context.Context, pool *pgxpool.Pool, wantID int, prefix string) {
	t.Helper()
	upScript, err := migrations.FS.ReadFile(prefix + ".up.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.TrimSuffix(strings.Replace(string(upScript), "BEGIN;\n", "", 1), "COMMIT;\n")
	downScript, err := migrations.FS.ReadFile(prefix + ".down.sql")
	if err != nil {
		t.Fatal(err)
	}

	// Conflict case must fail rather than overwrite dictionary row.
	conflictTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() { _ = conflictTx.Rollback(ctx) }()
		if _, err := conflictTx.Exec(ctx, "UPDATE event_types SET code='conflicting-code' WHERE event_type_id=$1", wantID); err != nil {
			t.Fatal(err)
		}
		if _, err := conflictTx.Exec(ctx, up); err == nil || !strings.Contains(err.Error(), "ID/code mapping conflicts") {
			t.Fatalf("conflicting mapping not rejected: %v", err)
		}
	}()

	// Clean rerun + down check must preserve row and advance identity sequence.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, up); err != nil {
		t.Fatalf("re-running %s.up.sql failed: %v", prefix, err)
	}
	var generatedID int
	if err := tx.QueryRow(ctx, "INSERT INTO event_types(code,display_name,description,category) VALUES($1,'test','test','micro_event') RETURNING event_type_id", uuid.NewString()).Scan(&generatedID); err != nil || generatedID <= wantID {
		t.Fatalf("seed collided with generated ID: id=%d err=%v", generatedID, err)
	}
	if _, err := tx.Exec(ctx, string(downScript)); err != nil {
		t.Fatalf("running %s.down.sql failed: %v", prefix, err)
	}
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM event_types WHERE event_type_id = $1", wantID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("down migration removed dictionary row: count=%d err=%v", count, err)
	}
}

// Requirement: U2-13-02
// Migration 000009 installs the suspected_collision event type as ID 8 (checked with the whole
// dictionary in TestEventTypes_Integration_Migration), can be re-run and rejects a
// conflicting existing row.
func TestU2_13_02_Integration_SuspectedCollisionEventTypeMigration(t *testing.T) {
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

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assertSeedMigrationIdempotentAndSafe(t, ctx, pool, 8, "000009_seed_suspected_collision_event_type")
}

// Requirement: U2-16-03
// Migration 000011 installs the sudden_movement event type as ID 9 (checked with the whole
// dictionary in TestEventTypes_Integration_Migration), can be re-run and rejects a
// conflicting existing row.
func TestU2_16_03_Integration_SuddenMovementEventTypeMigration(t *testing.T) {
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

	script, err := migrations.FS.ReadFile("000011_seed_sudden_movement_event_type.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.TrimSuffix(strings.Replace(string(script), "BEGIN;\n", "", 1), "COMMIT;\n")

	tx, err := repo.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, up); err != nil {
		t.Fatalf("re-running migration 000011 up failed: %v", err)
	}
	if _, err := tx.Exec(ctx, "UPDATE event_types SET code = 'conflicting-code' WHERE event_type_id = 9"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, up); err == nil || !strings.Contains(err.Error(), "ID/code mapping conflicts") {
		t.Fatalf("conflicting mapping not rejected: %v", err)
	}
}

// Requirement: U2-08-04
// Migration 000014 installs the sudden_group_movement event type as ID 10
// (checked with the whole dictionary in TestEventTypes_Integration_Migration),
// can be re-run safely, and rejects a conflicting existing row.
func TestU2_08_04_Integration_SuddenGroupMovementEventTypeMigration(t *testing.T) {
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

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assertSeedMigrationIdempotentAndSafe(t, ctx, pool, 10, "000014_seed_sudden_group_movement_event_type")
}

// Requirement: U2-17-04
// Migration 000015 installs the sudden_direction_change event type as ID 11
// (checked with the whole dictionary in TestEventTypes_Integration_Migration),
// can be re-run safely, and rejects a conflicting existing row.
func TestU2_17_04_Integration_SuddenDirectionChangeEventTypeMigration(t *testing.T) {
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

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assertSeedMigrationIdempotentAndSafe(t, ctx, pool, 11, "000015_seed_sudden_direction_change_event_type")

	var displayName string
	if err := pool.QueryRow(ctx, "SELECT display_name FROM event_types WHERE event_type_id = 11").Scan(&displayName); err != nil {
		t.Fatalf("read event_type 11 display_name: %v", err)
	}
	if displayName != "Sharp turn" {
		t.Fatalf("event_type 11 display_name = %q; want %q", displayName, "Sharp turn")
	}
}

// Requirement: U2-21-04, U2-21-05
// Migration 000018 installs the sudden_crowd_disappearance event type as ID 14
// (checked with the whole dictionary in TestEventTypes_Integration_Migration),
// can be re-run safely, and rejects a conflicting existing row.
func TestU2_21_04_Integration_SuddenCrowdDisappearanceEventTypeMigration(t *testing.T) {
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

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assertSeedMigrationIdempotentAndSafe(t, ctx, pool, 14, "000018_seed_sudden_crowd_disappearance_event_type")
}

// Requirement: U2-10-06
// Migration 000022 installs the unusual_direction event type as ID 16 (checked with the whole
// dictionary in TestEventTypes_Integration_Migration), can be re-run safely, and rejects a
// conflicting existing row.
func TestU2_10_06_Integration_UnusualDirectionEventTypeMigration(t *testing.T) {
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

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	assertSeedMigrationIdempotentAndSafe(t, ctx, pool, 16, "000022_seed_unusual_direction_event_type")
}

// Requirement: U2-04-06, U3-31-02
// Migration 000031 makes braking_magnitude the collision metric a user can set a
// limit for. The test proves that it can be re-run, that its down file restores
// acceleration_magnitude and can be re-run too, and that both refuse to change
// anything when event type 8 is not suspected_collision.
func TestU2_04_06_Integration_CollisionBrakingMetricMigration(t *testing.T) {
	assertMetricMigration(t, "000031_collision_braking_metric", 8, "braking_magnitude", "acceleration_magnitude", "Collision metric")
}

// Requirement: U2-05-07, U3-31-02
// Migration 000032 removes stationary_duration, the whole-camera dwell metric, from
// the metrics a user can set a limit for; zone_dwell_duration stays. The test proves
// the same re-run, restore and wrong-event-type guarantees as for 000031.
func TestU2_05_07_Integration_DropWholeCameraDwellMetricMigration(t *testing.T) {
	assertMetricMigration(t, "000032_drop_whole_camera_dwell_metric", 1, "zone_dwell_duration", "stationary_duration,zone_dwell_duration", "Dwell metric")
}

// assertMetricMigration runs a migration that changes one event type's rows in
// event_type_metrics: up and down can each be re-run and leave upWant or downWant
// (the type's metric names, sorted and comma-separated), and both stop with
// "<errPrefix> migration/rollback blocked" when the event type's code is wrong.
func assertMetricMigration(t *testing.T, file string, eventType int16, upWant, downWant, errPrefix string) {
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

	script := func(name string) string {
		b, err := migrations.FS.ReadFile(file + "." + name + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSuffix(strings.Replace(string(b), "BEGIN;\n", "", 1), "COMMIT;\n")
	}
	up, down := script("up"), script("down")
	metrics := func(q interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	}) string {
		var names string
		if err := q.QueryRow(ctx, "SELECT coalesce(string_agg(metric_name, ',' ORDER BY metric_name), '') FROM event_type_metrics WHERE event_type_id = $1", eventType).Scan(&names); err != nil {
			t.Fatal(err)
		}
		return names
	}

	tx, err := repo.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, step := range []struct{ name, sql, want string }{
		{"up again", up, upWant},
		{"down", down, downWant},
		{"down again", down, downWant},
		{"up after down", up, upWant},
	} {
		if _, err := tx.Exec(ctx, step.sql); err != nil {
			t.Fatalf("%s failed: %v", step.name, err)
		}
		if got := metrics(tx); got != step.want {
			t.Fatalf("after %s: metrics of event type %d = %q; want %q", step.name, eventType, got, step.want)
		}
	}
	// tx holds the event type's row lock until it ends; the checks below update that row.
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct{ name, sql, wantErr string }{
		{"up", up, errPrefix + " migration blocked"},
		{"down", down, errPrefix + " rollback blocked"},
	} {
		func() {
			conflict, err := repo.pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conflict.Rollback(ctx) }()
			// A lock held elsewhere fails the test quickly instead of hanging it.
			if _, err := conflict.Exec(ctx, "SET LOCAL lock_timeout = '5s'"); err != nil {
				t.Fatal(err)
			}
			if _, err := conflict.Exec(ctx, "UPDATE event_types SET code = 'conflicting-code' WHERE event_type_id = $1", eventType); err != nil {
				t.Fatal(err)
			}
			before := metrics(conflict)
			if _, err := conflict.Exec(ctx, "SAVEPOINT s"); err != nil {
				t.Fatal(err)
			}
			if _, err := conflict.Exec(ctx, step.sql); err == nil || !strings.Contains(err.Error(), step.wantErr) {
				t.Fatalf("%s on a wrong event type %d: err = %v; want %q", step.name, eventType, err, step.wantErr)
			}
			if _, err := conflict.Exec(ctx, "ROLLBACK TO SAVEPOINT s"); err != nil {
				t.Fatal(err)
			}
			if got := metrics(conflict); got != before {
				t.Fatalf("%s on a wrong event type %d changed metrics to %q; want %q", step.name, eventType, got, before)
			}
		}()
	}
}
