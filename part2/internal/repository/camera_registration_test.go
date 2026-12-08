package repository

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// A camera Part 2 registers itself gets no location and Part 2's TIMEZONE,
// not the placeholder location "Staging" and a fixed timezone.
func TestEnsureCameraChannel_NewCameraHasNoLocationAndConfiguredTimezone(t *testing.T) {
	tests := []struct {
		name     string
		timezone string // "" leaves the default
		want     string
	}{
		{name: "configured timezone", timezone: "Europe/London", want: "Europe/London"},
		{name: "default timezone", timezone: "", want: DefaultCameraTimezone},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pool := &mockPool{}
			repo := NewPostgresRepositoryWithPool(pool, zap.NewNop())
			if tc.timezone != "" {
				repo.SetCameraTimezone(tc.timezone)
			}
			cameraID := uuid.New().String()

			if err := repo.EnsureCameraChannel(context.Background(), cameraID, "1"); err != nil {
				t.Fatal(err)
			}

			insert := pool.executedStatements[0]
			if !strings.Contains(insert, "INSERT INTO cameras") {
				t.Fatalf("first statement = %q; want the cameras insert", insert)
			}
			if strings.Contains(insert, "Staging") || strings.Contains(insert, "Europe/Stockholm") {
				t.Errorf("cameras insert has a fixed location or timezone: %s", insert)
			}
			if !strings.Contains(insert, "VALUES ($1::uuid, 'Camera ' || $1, NULL, $2, now())") {
				t.Errorf("cameras insert = %s; want NULL location and timezone $2", insert)
			}
			args := pool.arguments[0]
			if len(args) != 2 || args[0] != cameraID || args[1] != tc.want {
				t.Errorf("cameras insert arguments = %v; want [%s %s]", args, cameraID, tc.want)
			}
		})
	}
}

func TestSetCameraTimezone_BlankRestoresDefault(t *testing.T) {
	repo := NewPostgresRepositoryWithPool(&mockPool{}, zap.NewNop())
	repo.SetCameraTimezone("Europe/London")

	repo.SetCameraTimezone("  ")

	if repo.cameraTimezone != DefaultCameraTimezone {
		t.Errorf("cameraTimezone = %q; want %q", repo.cameraTimezone, DefaultCameraTimezone)
	}
}

// Against PostgreSQL, the row Part 2 inserts for a new camera has no location
// and the configured timezone. Runs when DATABASE_URL is set (CI test:go:part2).
func TestEnsureCameraChannel_Integration_NoLocationConfiguredTimezone(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping postgres integration test: DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository failed: %v", err)
	}
	defer repo.Close()
	repo.SetCameraTimezone("Europe/London")
	cameraID := uuid.New().String()
	t.Cleanup(func() {
		_, _ = repo.pool.Exec(context.Background(), `DELETE FROM camera_channels WHERE camera_id = $1::uuid`, cameraID)
		_, _ = repo.pool.Exec(context.Background(), `DELETE FROM cameras WHERE camera_id = $1::uuid`, cameraID)
	})

	if err := repo.EnsureCameraChannel(ctx, cameraID, "1"); err != nil {
		t.Fatalf("EnsureCameraChannel failed: %v", err)
	}

	var name, timezone string
	var location *string
	if err := repo.pool.QueryRow(ctx,
		`SELECT name, location, timezone FROM cameras WHERE camera_id = $1::uuid`, cameraID,
	).Scan(&name, &location, &timezone); err != nil {
		t.Fatalf("read camera: %v", err)
	}
	if location != nil {
		t.Errorf("location = %q; want NULL", *location)
	}
	if timezone != "Europe/London" {
		t.Errorf("timezone = %q; want Europe/London", timezone)
	}
	if name != "Camera "+cameraID {
		t.Errorf("name = %q; want the placeholder %q", name, "Camera "+cameraID)
	}
}

// Migration 000039 clears the placeholder location "Staging" only on cameras
// Part 2 registered itself (placeholder name), and its down migration restores it.
// Runs in a transaction that is rolled back, when DATABASE_URL is set.
func TestMigration000039_ClearsOnlyAutoRegisteredStagingLocation(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("skipping postgres integration test: DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository failed: %v", err)
	}
	defer repo.Close()
	tx, err := repo.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	type camera struct {
		name, location string // "" location is NULL
		afterUp        string
		afterDown      string
	}
	cameras := map[string]*camera{}
	add := func(label string, c camera, placeholderName bool) {
		t.Helper()
		id := uuid.New().String()
		if placeholderName {
			c.name = "Camera " + id
		}
		var location any
		if c.location != "" {
			location = c.location
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO cameras (camera_id, name, location) VALUES ($1::uuid, $2, $3)`,
			id, c.name, location,
		); err != nil {
			t.Fatalf("seed %s: %v", label, err)
		}
		cameras[id] = &c
	}
	add("auto-registered", camera{location: "Staging", afterUp: "", afterDown: "Staging"}, true)
	add("named, at Staging", camera{name: "Loading dock", location: "Staging", afterUp: "Staging", afterDown: "Staging"}, false)
	add("placeholder name, own location", camera{location: "Dock 2", afterUp: "Dock 2", afterDown: "Dock 2"}, true)
	add("named, no location", camera{name: "Entrance", afterUp: "", afterDown: ""}, false)

	check := func(step string, want func(*camera) string) {
		t.Helper()
		for id, c := range cameras {
			var location *string
			if err := tx.QueryRow(ctx, `SELECT location FROM cameras WHERE camera_id = $1::uuid`, id).Scan(&location); err != nil {
				t.Fatalf("%s: read %s: %v", step, id, err)
			}
			got := ""
			if location != nil {
				got = *location
			}
			if got != want(c) {
				t.Errorf("%s: camera %q (stored location %q): location = %q; want %q",
					step, c.name, c.location, got, want(c))
			}
		}
	}
	run := func(file string) {
		t.Helper()
		sql, err := migrations.FS.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}

	run("000039_auto_registered_camera_location.up.sql")
	check("up", func(c *camera) string { return c.afterUp })
	run("000039_auto_registered_camera_location.down.sql")
	check("down", func(c *camera) string { return c.afterDown })
}
