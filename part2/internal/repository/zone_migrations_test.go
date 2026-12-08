package repository

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// Requirement: U2-14-09
// Verify that migration files 000013 exist in embedded filesystem and define required tables.
func TestU2_14_09_ZoneMigrationFilesExist(t *testing.T) {
	up, err := migrations.FS.ReadFile("000013_add_zones_and_zone_versions.up.sql")
	if err != nil {
		t.Fatalf("failed to read 000013 up migration: %v", err)
	}
	upContent := string(up)
	for _, expected := range []string{
		"CREATE TABLE IF NOT EXISTS zones",
		"CREATE TABLE IF NOT EXISTS zone_versions",
		"CREATE TABLE IF NOT EXISTS lines",
		"CREATE TABLE IF NOT EXISTS line_versions",
		"ALTER TABLE baselines ADD COLUMN IF NOT EXISTS zone_version_id",
		"ALTER TABLE events ADD COLUMN IF NOT EXISTS zone_version_id",
		"ALTER TABLE events ADD COLUMN IF NOT EXISTS line_version_id",
		"baselines_context_excl",
	} {
		if !strings.Contains(upContent, expected) {
			t.Errorf("up migration missing %q", expected)
		}
	}

	down, err := migrations.FS.ReadFile("000013_add_zones_and_zone_versions.down.sql")
	if err != nil {
		t.Fatalf("failed to read 000013 down migration: %v", err)
	}
	downContent := string(down)
	for _, expected := range []string{
		"DELETE FROM baselines WHERE zone_version_id IS NOT NULL",
		"DROP TABLE IF EXISTS line_versions",
		"DROP TABLE IF EXISTS lines",
		"DROP TABLE IF EXISTS zone_versions",
		"DROP TABLE IF EXISTS zones",
		"DROP COLUMN IF EXISTS line_version_id",
		"DROP COLUMN IF EXISTS zone_version_id",
	} {
		if !strings.Contains(downContent, expected) {
			t.Errorf("down migration missing %q", expected)
		}
	}
}

// Requirement: U2-14-09
// Tests 000013 up and down execution against live PostgreSQL in CI.
func TestU2_14_09_ZoneMigrations_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("Skipping live database test: DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to database: %v", err)
	}
	defer pool.Close()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	up, err := migrations.FS.ReadFile("000013_add_zones_and_zone_versions.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(up)); err != nil {
		t.Fatalf("up migration failed: %v", err)
	}

	// Verify tables exist
	for _, table := range []string{"zones", "zone_versions", "lines", "line_versions"} {
		var exists bool
		err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT FROM information_schema.tables
				WHERE table_schema = 'public' AND table_name = $1
			)
		`, table).Scan(&exists)
		if err != nil || !exists {
			t.Errorf("table %s was not created by migration: %v", table, err)
		}
	}

	// Populate both a whole-camera baseline and a zone-specific baseline with overlapping
	// validity intervals in the same context to verify rollback restores the whole-camera
	// exclusion constraint without failing.
	camID := uuid.New().String()
	channelID := "rollback-zone-ch"
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := tx.Exec(ctx, `
		INSERT INTO cameras (camera_id, name, location, timezone, created_at)
		VALUES ($1::uuid, 'Rollback Cam', 'Lab', 'Europe/Stockholm', $2)
	`, camID, now); err != nil {
		t.Fatalf("seed camera: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO camera_channels (camera_id, channel_id)
		VALUES ($1::uuid, $2)
	`, camID, channelID); err != nil {
		t.Fatalf("seed camera_channel: %v", err)
	}
	var zoneID, zvID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO zones (camera_id, channel_id, name)
		VALUES ($1::uuid, $2, 'Rollback Zone')
		RETURNING zone_id::text
	`, camID, channelID).Scan(&zoneID); err != nil {
		t.Fatalf("seed zone: %v", err)
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO zone_versions (zone_id, version_number, polygon, valid_from)
		VALUES ($1::uuid, 1, '[{"x":0.1,"y":0.1},{"x":0.5,"y":0.1},{"x":0.5,"y":0.5}]'::jsonb, $2)
		RETURNING zone_version_id::text
	`, zoneID, now.Add(-time.Hour)).Scan(&zvID); err != nil {
		t.Fatalf("seed zone_version: %v", err)
	}

	cameraBaselineID := uuid.New().String()
	zoneBaselineID := uuid.New().String()
	baselineInsert := `
		INSERT INTO baselines (
			baseline_id, camera_id, channel_id, zone_version_id, object_type,
			event_type_id, metric_name, unit, weekday, time_slot, timezone,
			buffer_minutes, training_start, training_end, sample_count,
			statistics, calculation_version, computed_at, valid_from, valid_to
		) VALUES (
			$1::uuid, $2::uuid, $3, $4::uuid, 'car',
			1, 'duration', 'seconds', 1, 20, 'Europe/Stockholm',
			60, $5, $6, 10,
			'{"avg":10,"p50":10,"p95":20,"p99":25,"min":1,"max":30}'::jsonb, 'v1', $6, $6, NULL
		)`
	if _, err := tx.Exec(ctx, baselineInsert, cameraBaselineID, camID, channelID, nil, now.Add(-24*time.Hour), now); err != nil {
		t.Fatalf("seed whole-camera baseline: %v", err)
	}
	if _, err := tx.Exec(ctx, baselineInsert, zoneBaselineID, camID, channelID, zvID, now.Add(-24*time.Hour), now); err != nil {
		t.Fatalf("seed overlapping zone baseline: %v", err)
	}

	// Test down migration rollback. Migrations roll back newest first, so the
	// threshold rules that refer to zones (000023) go before the zones do.
	laterDown, err := migrations.FS.ReadFile("000023_add_threshold_overrides.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(laterDown)); err != nil {
		t.Fatalf("roll back threshold rules: %v", err)
	}
	down, err := migrations.FS.ReadFile("000013_add_zones_and_zone_versions.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down migration failed with populated overlapping baselines: %v", err)
	}

	// Whole-camera baseline must remain intact after rollback
	var remaining int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM baselines WHERE camera_id = $1::uuid`, camID).Scan(&remaining); err != nil {
		t.Fatalf("count remaining baselines: %v", err)
	}
	if remaining != 1 {
		t.Errorf("remaining baselines after rollback = %d, want 1 (whole-camera baseline)", remaining)
	}

	// Verify tables dropped
	for _, table := range []string{"zones", "zone_versions", "lines", "line_versions"} {
		var exists bool
		err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT FROM information_schema.tables
				WHERE table_schema = 'public' AND table_name = $1
			)
		`, table).Scan(&exists)
		if err != nil || exists {
			t.Errorf("table %s was not dropped by down migration: %v", table, err)
		}
	}
}

// Requirement: U2-14-09
// Tests live PostgreSQL persistence for zones, zone_versions, zone baselines, and events.
func TestU2_14_09_ZoneBaselinesPersistence_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("Skipping live database test: DATABASE_URL not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("NewPostgresRepository: %v", err)
	}
	defer repo.Close()

	camID := uuid.New().String()
	channelID := "gate-zone-test"
	now := time.Now().UTC()

	// 1. Ensure Camera and Channel
	if err := repo.EnsureCameraChannel(ctx, camID, channelID); err != nil {
		t.Fatalf("EnsureCameraChannel: %v", err)
	}

	// 2. Create Zone
	zoneID, err := repo.EnsureZone(ctx, camID, channelID, "Secure Vault Zone")
	if err != nil {
		t.Fatalf("EnsureZone: %v", err)
	}
	if zoneID == "" {
		t.Fatal("expected non-empty zoneID")
	}

	// 3. Create Zone Version with Polygon
	poly := []geometry.Position{
		{X: 0.1, Y: 0.1},
		{X: 0.9, Y: 0.1},
		{X: 0.9, Y: 0.9},
		{X: 0.1, Y: 0.9},
	}
	zvID, err := repo.CreateZoneVersion(ctx, zoneID, 1, poly, now.Add(-time.Hour), nil)
	if err != nil {
		t.Fatalf("CreateZoneVersion: %v", err)
	}

	// 4. Query Active Zone Versions
	active, err := repo.ActiveZoneVersions(ctx, camID, channelID, now)
	if err != nil {
		t.Fatalf("ActiveZoneVersions: %v", err)
	}
	if len(active) == 0 {
		t.Fatalf("expected at least 1 active zone version, got 0")
	}
	found := false
	for _, a := range active {
		if a.ZoneVersionID == zvID {
			found = true
			if len(a.Polygon) != 4 || a.Polygon[0].X != 0.1 {
				t.Errorf("unexpected polygon parsed: %+v", a.Polygon)
			}
		}
	}
	if !found {
		t.Errorf("created zone version %s not found in active zone versions", zvID)
	}

	// 5. Write Baseline with ZoneVersionID
	baseID, err := repo.WriteBaseline(ctx, domain.BaselineRecord{
		CameraID:           camID,
		ChannelID:          channelID,
		ZoneVersionID:      &zvID,
		ObjectType:         "human",
		EventTypeID:        1,
		MetricName:         "duration",
		Unit:               "seconds",
		Weekday:            1,
		TimeSlot:           20,
		Timezone:           "Europe/Stockholm",
		BufferMinutes:      60,
		TrainingStart:      now.Add(-24 * time.Hour),
		TrainingEnd:        now,
		SampleCount:        50,
		Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 1, Max: 30},
		CalculationVersion: "v1",
		ComputedAt:         now,
		ValidFrom:          now,
	})
	if err != nil {
		t.Fatalf("WriteBaseline with zone: %v", err)
	}
	if baseID == "" {
		t.Fatal("expected non-empty baseline ID")
	}

	// 6. Fetch LatestBaseline with ZoneVersionID
	latest, ok, err := repo.LatestBaseline(ctx, BaselineLookup{
		CameraID:      camID,
		ChannelID:     channelID,
		ZoneVersionID: &zvID,
		ObjectType:    "human",
		EventTypeID:   1,
		MetricName:    "duration",
		Weekday:       1,
		TimeSlot:      20,
		Timezone:      "Europe/Stockholm",
		BufferMinutes: 60,
	})
	if err != nil || !ok {
		t.Fatalf("LatestBaseline(zone): ok=%v, err=%v", ok, err)
	}
	if latest.ZoneVersionID == nil || *latest.ZoneVersionID != zvID {
		t.Errorf("LatestBaseline zone_version_id = %v; want %q", latest.ZoneVersionID, zvID)
	}
}

// Repository persistence and ZoneVersionsInWindow check against PostgreSQL for
// collision (type 8), sudden direction change (type 11), and bag events
// (types 2, 4, 6) using hand-built EventRecords with and without ZoneVersionID.
// Processor zone resolution for U2-25-01..05 is tested in internal/processor.
func TestZonePersistence_Integration_RemainingEventTypes(t *testing.T) {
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

	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	camID := uuid.NewString()
	channelID := "1"
	if err := repo.EnsureCameraChannel(ctx, camID, channelID); err != nil {
		t.Fatal(err)
	}

	var zoneID, zvID string
	if err := repo.pool.QueryRow(ctx,
		`INSERT INTO zones (camera_id, channel_id, name) VALUES ($1::uuid, $2, 'Loading Bay') RETURNING zone_id::text`,
		camID, channelID,
	).Scan(&zoneID); err != nil {
		t.Fatal(err)
	}
	polyJSON, _ := json.Marshal([]geometry.Position{{X: 0, Y: 0}, {X: 0.5, Y: 0}, {X: 0.5, Y: 0.5}, {X: 0, Y: 0.5}})
	if err := repo.pool.QueryRow(ctx,
		`INSERT INTO zone_versions (zone_id, version_number, polygon, origin, valid_from)
		 VALUES ($1::uuid, 1, $2::jsonb, 'manual', $3) RETURNING zone_version_id::text`,
		zoneID, string(polyJSON), now.Add(-time.Hour),
	).Scan(&zvID); err != nil {
		t.Fatal(err)
	}

	// Verify ZoneVersionsInWindow picks up the window-overlapping zone version.
	versions, err := repo.ZoneVersionsInWindow(ctx, camID, channelID, now.Add(-10*time.Minute), now)
	if err != nil || len(versions) != 1 || versions[0].ZoneVersionID != zvID {
		t.Fatalf("ZoneVersionsInWindow = %+v, err=%v; want [%s]", versions, err, zvID)
	}

	cases := []struct {
		name      string
		eventType int16
		anomType  string
		withZone  bool
	}{
		{"collision_in_zone", 8, "suspected_collision", true},
		{"direction_in_zone", 11, "sudden_direction_change", true},
		{"bag_left_in_zone", 2, "unattended_item", true},
		{"bag_picked_up_in_zone", 6, "bag_picked_up", true},
		{"bag_handover_in_zone", 4, "bag_handover", true},
		{"collision_outside_zone", 8, "suspected_collision", false},
	}

	for i, tc := range cases {
		at := now.Add(time.Duration(i) * time.Second)
		eventID := uuid.NewString()
		attrs := map[string]any{"position": map[string]any{"x": 0.25, "y": 0.25}}
		var evZvID *string
		if tc.withZone {
			evZvID = &zvID
			attrs["zone_id"] = zoneID
			attrs["zone_version_id"] = zvID
		}
		ev := domain.EventRecord{
			EventID: eventID, EventTypeID: tc.eventType, CameraID: camID, ChannelID: channelID,
			ZoneVersionID: evZvID, ObjectType: "car", TrackID: "trk-" + tc.name,
			StartTime: at, EndTime: &at, Attributes: attrs, CreatedAt: at, IsAnomaly: true,
		}
		anom := domain.AnomalyRecord{
			AnomalyID: uuid.NewString(), EventID: eventID, ObjectType: "car",
			AnomalyType: tc.anomType, ObservedValue: 1.0, Score: 1.0, ScoreMethod: "rule_trigger",
			RuleVersion: "v1", Explanation: tc.name, DetectedAt: at,
		}
		// Write twice to assert idempotency and unchanged row fields.
		for range 2 {
			if _, err := repo.WriteAnomaly(ctx, ev, anom); err != nil {
				t.Fatalf("%s WriteAnomaly: %v", tc.name, err)
			}
		}

		var count int
		var storedZv *string
		var rawAttrs []byte
		if err := repo.pool.QueryRow(ctx,
			`SELECT (SELECT count(*) FROM events WHERE event_id = $1::uuid), zone_version_id::text, attributes
			 FROM events WHERE event_id = $1::uuid`, eventID,
		).Scan(&count, &storedZv, &rawAttrs); err != nil {
			t.Fatalf("%s query: %v", tc.name, err)
		}
		if count != 1 {
			t.Errorf("%s event count = %d; want 1", tc.name, count)
		}
		if tc.withZone && (storedZv == nil || *storedZv != zvID) {
			t.Errorf("%s stored zone_version_id = %v; want %s", tc.name, storedZv, zvID)
		}
		if !tc.withZone && storedZv != nil {
			t.Errorf("%s stored zone_version_id = %v; want nil", tc.name, storedZv)
		}
		var gotAttrs map[string]any
		if err := json.Unmarshal(rawAttrs, &gotAttrs); err != nil {
			t.Fatal(err)
		}
		if tc.withZone && (gotAttrs["zone_id"] != zoneID || gotAttrs["zone_version_id"] != zvID) {
			t.Errorf("%s stored attrs = %v; want zone_id=%s zone_version_id=%s", tc.name, gotAttrs, zoneID, zvID)
		}
		if !tc.withZone && gotAttrs["zone_id"] != nil {
			t.Errorf("%s stored attrs unexpectedly contain zone_id: %v", tc.name, gotAttrs)
		}
	}
}
