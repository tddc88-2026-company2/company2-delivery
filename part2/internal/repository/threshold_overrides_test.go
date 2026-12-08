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

// thresholdRuleDB connects to the test database and adds a camera with one
// zone of two versions. Everything it adds is removed when the test ends.
func thresholdRuleDB(t *testing.T) (context.Context, *PostgresRepository, string, string, [2]string) {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("Skipping live database test: DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("connect and migrate: %v", err)
	}
	t.Cleanup(repo.Close)

	camera := uuid.New().String()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := repo.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO cameras (camera_id, name) VALUES ($1::uuid, 'Threshold rule camera')`, camera)
	exec(`INSERT INTO camera_channels (camera_id, channel_id) VALUES ($1::uuid, '1')`, camera)
	var zone string
	if err := repo.pool.QueryRow(ctx,
		`INSERT INTO zones (camera_id, channel_id, name) VALUES ($1::uuid, '1', 'Parking') RETURNING zone_id::text`,
		camera).Scan(&zone); err != nil {
		t.Fatal(err)
	}
	var versions [2]string
	for i := range versions {
		if err := repo.pool.QueryRow(ctx, `
			INSERT INTO zone_versions (zone_id, version_number, polygon, valid_from, valid_to)
			VALUES ($1::uuid, $2, '[{"x":0,"y":0},{"x":1,"y":0},{"x":1,"y":1}]'::jsonb,
			        now() - make_interval(days => 3 - $2), CASE WHEN $2 = 1 THEN now() - interval '1 day' END)
			RETURNING zone_version_id::text`, zone, i+1).Scan(&versions[i]); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for _, sql := range []string{
			`DELETE FROM threshold_overrides WHERE camera_id = $1::uuid OR zone_id IN (SELECT zone_id FROM zones WHERE camera_id = $1::uuid)`,
			`DELETE FROM baselines WHERE camera_id = $1::uuid`,
			`DELETE FROM zone_versions WHERE zone_id IN (SELECT zone_id FROM zones WHERE camera_id = $1::uuid)`,
			`DELETE FROM zones WHERE camera_id = $1::uuid`,
			`DELETE FROM camera_channels WHERE camera_id = $1::uuid`,
			`DELETE FROM cameras WHERE camera_id = $1::uuid`,
		} {
			if _, err := repo.pool.Exec(ctx, sql, camera); err != nil {
				t.Errorf("clean up: %v", err)
			}
		}
	})
	return ctx, repo, camera, zone, versions
}

// insertRule adds a rule for event type 1 on camera, with the extra columns
// and values given as SQL, and returns its ID.
func insertRule(t *testing.T, ctx context.Context, repo *PostgresRepository, camera, columns, values string, args ...any) string {
	t.Helper()
	var id string
	sql := `INSERT INTO threshold_overrides (event_type_id, camera_id` + columns + `) VALUES (1, $1::uuid` + values + `) RETURNING override_id::text`
	if err := repo.pool.QueryRow(ctx, sql, append([]any{camera}, args...)...).Scan(&id); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return id
}

// Requirement: U3-24-02, U3-24-03
// The most specific rule wins, then the narrowest, then the newest; a rule
// applies only while it is valid and only where it matches.
func TestU3_24_02_ThresholdRuleSelection_Integration(t *testing.T) {
	ctx, repo, camera, zone, versions := thresholdRuleDB(t)
	at := func(weekday, slot int16, zoneVersion *string) (domain.ThresholdOverride, bool) {
		t.Helper()
		o, found, err := repo.ThresholdOverride(ctx, OverrideLookup{
			CameraID: camera, ChannelID: "1", ZoneVersionID: zoneVersion, ObjectType: "human",
			EventTypeID: 1, MetricName: "stationary_duration", Weekday: weekday, TimeSlot: slot, At: time.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return o, found
	}

	if _, found := at(1, 20, nil); found {
		t.Fatal("found a rule before any was added")
	}

	everywhere := insertRule(t, ctx, repo, camera, `, mode`, `, 'p95'`)
	friday := insertRule(t, ctx, repo, camera, `, weekdays, mode`, `, '{5}', 'p99'`)
	fridayAfternoon := insertRule(t, ctx, repo, camera, `, weekdays, slot_from, slot_to, mode, value`, `, '{5}', 30, 33, 'value', 20`)
	parking := insertRule(t, ctx, repo, camera, `, zone_id, mode`, `, $2::uuid, 'ignore'`, zone)

	cases := []struct {
		name    string
		weekday int16
		slot    int16
		zone    *string
		want    string
	}{
		{"Monday morning outside zones", 1, 20, nil, everywhere},
		{"Friday morning", 5, 20, nil, friday},
		{"Friday 16:00", 5, 32, nil, fridayAfternoon},
		{"Friday 17:00, after the range", 5, 34, nil, friday},
		{"in the zone's current version", 1, 20, &versions[1], parking},
		{"in the zone's earlier version", 1, 20, &versions[0], parking},
		// Weekdays and slots name two fields, the zone one.
		{"Friday 16:00 in the zone", 5, 32, &versions[1], fridayAfternoon},
	}
	for _, c := range cases {
		o, found := at(c.weekday, c.slot, c.zone)
		if !found || o.OverrideID != c.want {
			t.Errorf("%s: rule %q (found %v); want %q", c.name, o.OverrideID, found, c.want)
		}
	}
	if o, _ := at(5, 32, nil); o.Mode != domain.OverrideValue || o.Value == nil || *o.Value != 20 {
		t.Errorf("Friday 16:00 rule = %+v; want value 20", o)
	}

	// A newer rule with the same fields replaces the older one.
	newer := insertRule(t, ctx, repo, camera, `, weekdays, mode, created_at`, `, '{5}', 'default', now() + interval '1 second'`)
	if o, _ := at(5, 20, nil); o.OverrideID != newer {
		t.Errorf("Friday morning after a newer rule: %q; want %q", o.OverrideID, newer)
	}

	// A closed rule no longer applies; earlier moments still see it.
	if _, err := repo.pool.Exec(ctx, `UPDATE threshold_overrides SET valid_to = now() WHERE override_id = $1::uuid`, parking); err != nil {
		t.Fatal(err)
	}
	if o, _ := at(1, 20, &versions[1]); o.OverrideID != everywhere {
		t.Errorf("zone after its rule was closed: %q; want the camera-wide rule %q", o.OverrideID, everywhere)
	}

	// Outside zones only matches observations outside every zone.
	outside := insertRule(t, ctx, repo, camera, `, outside_zones, mode`, `, true, 'p99'`)
	if o, _ := at(1, 20, nil); o.OverrideID != outside {
		t.Errorf("outside zones: %q; want %q", o.OverrideID, outside)
	}
	if o, _ := at(1, 20, &versions[1]); o.OverrideID != everywhere {
		t.Errorf("in the zone with an outside-zones rule: %q; want %q", o.OverrideID, everywhere)
	}
}

// Requirement: U3-24-04
// The table refuses rules that cannot be applied.
func TestU3_24_04_InvalidThresholdRulesAreRefused_Integration(t *testing.T) {
	ctx, repo, camera, zone, _ := thresholdRuleDB(t)
	for _, c := range []struct{ columns, values string }{
		{`, mode`, `, 'value'`},
		{`, mode, value`, `, 'p95', 10`},
		{`, mode, value`, `, 'value', -5`},
		{`, mode, value`, `, 'value', 'Infinity'`},
		{`, mode`, `, 'sometimes'`},
		{`, weekdays, mode`, `, '{0}', 'p95'`},
		{`, weekdays, mode`, `, '{}', 'p95'`},
		{`, slot_from, mode`, `, 3, 'p95'`},
		{`, slot_from, slot_to, mode`, `, 10, 9, 'p95'`},
		{`, slot_from, slot_to, mode`, `, 0, 48, 'p95'`},
		{`, zone_id, outside_zones, mode`, `, '` + zone + `', true, 'p95'`},
		{`, source, mode`, `, 'someone', 'p95'`},
	} {
		sql := `INSERT INTO threshold_overrides (event_type_id, camera_id` + c.columns + `) VALUES (1, $1::uuid` + c.values + `)`
		if _, err := repo.pool.Exec(ctx, sql, camera); err == nil {
			t.Errorf("accepted %s", sql)
		}
	}
	// A value of 0 flags every value above 0 (migration 000041).
	if _, err := repo.pool.Exec(ctx, `INSERT INTO threshold_overrides (event_type_id, camera_id, mode, value) VALUES (1, $1::uuid, 'value', 0)`, camera); err != nil {
		t.Errorf("refused a value of 0: %v", err)
	}
}

// Requirement: U3-24-01
// Part 2 stores the rule's own threshold with a baseline, reads it back, and
// can add it to a baseline stored without one.
func TestU3_24_01_DefaultThresholdIsStored_Integration(t *testing.T) {
	ctx, repo, camera, _, _ := thresholdRuleDB(t)
	threshold := 42.5
	rec := domain.BaselineRecord{
		CameraID: camera, ChannelID: "1", ObjectType: "human", EventTypeID: 1,
		MetricName: "stationary_duration", Unit: "seconds", Weekday: 3, TimeSlot: 40,
		TrainingStart: time.Now().Add(-48 * time.Hour), TrainingEnd: time.Now(),
		SampleCount: 5, Statistics: domain.BaselineStatistics{P95: 30, P99: threshold},
		DefaultThreshold: &threshold,
	}
	id, err := repo.WriteBaseline(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	lookup := BaselineLookup{
		CameraID: camera, ChannelID: "1", ObjectType: "human", EventTypeID: 1,
		MetricName: "stationary_duration", Weekday: 3, TimeSlot: 40,
	}
	got, found, err := repo.LatestBaseline(ctx, lookup)
	if err != nil || !found || got.DefaultThreshold == nil || *got.DefaultThreshold != threshold {
		t.Fatalf("read back %v, %v, %v; want default threshold %v", got.DefaultThreshold, found, err, threshold)
	}

	if err := repo.SetDefaultThreshold(ctx, id, 50); err != nil {
		t.Fatal(err)
	}
	got, _, _ = repo.LatestBaseline(ctx, lookup)
	if got.DefaultThreshold == nil || *got.DefaultThreshold != 50 {
		t.Errorf("after SetDefaultThreshold: %v; want 50", got.DefaultThreshold)
	}
}

// Requirement: U3-24-05
// The boolean event types are marked, so the dashboard offers Flag and Don't
// flag for them and not a threshold.
func TestU3_24_05_BooleanEventTypesAreMarked_Integration(t *testing.T) {
	ctx, repo, _, _, _ := thresholdRuleDB(t)
	rows, err := repo.pool.Query(ctx, `SELECT code FROM event_types WHERE is_boolean ORDER BY code`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var codes []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			t.Fatal(err)
		}
		codes = append(codes, code)
	}
	for _, want := range []string{"bag_picked_up", "handover", "left_behind", "entered_zone", "exited_zone", "line_crossed", "unexpected_object_class_in_zone"} {
		found := false
		for _, code := range codes {
			found = found || code == want
		}
		if !found {
			t.Errorf("boolean event types %v; want %s among them", codes, want)
		}
	}
	for _, code := range codes {
		if code == "loitering" || code == "fast_movement" || code == "zone_cross" {
			t.Errorf("%s is marked boolean; it has a threshold", code)
		}
	}
}

// Requirement: U3-24-05
// A Flag rule's severity is read with the rule, and a Flag rule without
// one reads as empty, so the event type's default applies.
func TestFlagRuleSeverityIsRead_Integration(t *testing.T) {
	ctx, repo, camera, _, _ := thresholdRuleDB(t)
	lookup := func(eventType int16) domain.ThresholdOverride {
		t.Helper()
		o, found, err := repo.ThresholdOverride(ctx, OverrideLookup{
			CameraID: camera, ChannelID: "1", ObjectType: "bag", EventTypeID: eventType,
			MetricName: "occurrence_rate", Weekday: 1, TimeSlot: 0, At: time.Now(),
		})
		if err != nil || !found {
			t.Fatalf("event type %d: found = %v, %v; want its rule", eventType, found, err)
		}
		return o
	}
	for _, sql := range []string{
		`INSERT INTO threshold_overrides (event_type_id, camera_id, mode, severity) VALUES (6, $1::uuid, 'flag', 'medium')`,
		`INSERT INTO threshold_overrides (event_type_id, camera_id, mode) VALUES (4, $1::uuid, 'flag')`,
	} {
		if _, err := repo.pool.Exec(ctx, sql, camera); err != nil {
			t.Fatal(err)
		}
	}
	if o := lookup(6); o.Mode != domain.OverrideFlag || o.Severity != "medium" {
		t.Errorf("bag picked up rule = %+v; want flag with severity medium", o)
	}
	if o := lookup(4); o.Mode != domain.OverrideFlag || o.Severity != "" {
		t.Errorf("handover rule = %+v; want flag without a severity", o)
	}
}

// Requirement: U3-24-05
// Migration 000035 gives each boolean event type the default severity the PM
// chose, and no other event type one.
func TestBooleanEventTypesHaveTheirDefaultSeverity_Integration(t *testing.T) {
	ctx, repo, _, _, _ := thresholdRuleDB(t)
	want := map[string]string{
		"possible_fall":                   "high",
		"unexpected_object_class_in_zone": "high",
		"unusual_sound_level":             "medium",
		"tailgating":                      "medium",
		"left_behind":                     "medium",
		"handover":                        "low",
		"bag_picked_up":                   "low",
		"posture_change":                  "low",
		"entered_zone":                    "low",
		"exited_zone":                     "low",
		"line_crossed":                    "low",
	}
	rows, err := repo.pool.Query(ctx, `SELECT code, is_boolean, COALESCE(default_severity, '') FROM event_types`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var code, severity string
		var boolean bool
		if err := rows.Scan(&code, &boolean, &severity); err != nil {
			t.Fatal(err)
		}
		if boolean {
			got[code] = severity
		} else if severity != "" {
			t.Errorf("%s is not boolean but has default severity %q", code, severity)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for code, severity := range want {
		if got[code] != severity {
			t.Errorf("%s default severity = %q; want %q", code, got[code], severity)
		}
	}
	for code := range got {
		if _, ok := want[code]; !ok {
			t.Errorf("boolean event type %s has no agreed default severity", code)
		}
	}
}
