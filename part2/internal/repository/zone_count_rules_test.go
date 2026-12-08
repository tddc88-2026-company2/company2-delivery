package repository

import (
	"context"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// Requirement: U3-31-02
// Migration 000034 adds the zone occupancy and crowd drop metrics a user can
// set a limit for. The test proves that it can be re-run, that its down file
// removes them and can be re-run too, and that both refuse to change anything
// when an event type is not the zone count detector they expect.
func TestU3_31_02_Integration_ZoneCountMetricsMigration(t *testing.T) {
	assertMetricMigration(t, "000034_zone_count_threshold_rules", 13, "max_zone_occupancy", "", "Zone count rules")
	assertMetricMigration(t, "000034_zone_count_threshold_rules", 14, "crowd_disappearance_decrease", "", "Zone count rules")
}

// Requirement: U2-18-05, U3-24-05
// An unexpected class in a zone has no track, so its occurrence rate is per
// the class stored on the event.
func TestU2_18_05_Integration_UnexpectedClassHistoryNamesItsClass(t *testing.T) {
	ctx, repo, camera, zone, versions := thresholdRuleDB(t)
	t.Cleanup(func() {
		if _, err := repo.pool.Exec(ctx, `DELETE FROM events WHERE camera_id = $1::uuid`, camera); err != nil {
			t.Errorf("clean up events: %v", err)
		}
	})
	at := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	if _, err := repo.pool.Exec(ctx, `
		INSERT INTO events (camera_id, channel_id, event_type_id, zone_version_id, start_time, end_time, attributes)
		VALUES ($1::uuid, '1', 12, $2::uuid, $3, $3, '{"object_type": "car"}')`, camera, versions[1], at); err != nil {
		t.Fatal(err)
	}
	history, err := repo.BooleanEventHistory(ctx, camera, at.Add(-time.Hour), at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Events) != 1 || history.Events[0].ObjectType != "car" || history.Events[0].ZoneID != zone {
		t.Errorf("events = %+v; want the car's unexpected class in the zone", history.Events)
	}
}

// Requirement: U3-24-01, U3-24-05
// Migration 000034 gives the active zone occupancy baselines with a P99 above
// 0 and the active crowd baselines their P99 as default threshold, and marks
// the unexpected class boolean; its down file undoes both.
func TestU3_24_01_Integration_ZoneCountDefaultThresholdsMigration(t *testing.T) {
	ctx, repo, camera, _, versions := thresholdRuleDB(t)
	write := func(eventType int16, metric string, slot int16, p99 float64) string {
		t.Helper()
		zv := versions[1]
		id, err := repo.WriteBaseline(ctx, domain.BaselineRecord{
			CameraID: camera, ChannelID: "1", ZoneVersionID: &zv, ObjectType: "human",
			EventTypeID: eventType, MetricName: metric, Unit: "objects", Weekday: 3, TimeSlot: slot,
			TrainingStart: time.Now().Add(-48 * time.Hour), TrainingEnd: time.Now(),
			SampleCount: 5, Statistics: domain.BaselineStatistics{P95: p99, P99: p99},
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	occupancy := write(13, "max_zone_occupancy", 20, 3)
	empty := write(13, "max_zone_occupancy", 21, 0)
	crowd := write(14, "crowd_disappearance_decrease", 20, 2)

	run := func(name string) {
		t.Helper()
		sql, err := migrations.FS.ReadFile("000034_zone_count_threshold_rules." + name + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	check := func(step string, want map[string]*float64, boolean bool) {
		t.Helper()
		for id, threshold := range want {
			var got *float64
			if err := repo.pool.QueryRow(ctx, `SELECT default_threshold FROM baselines WHERE baseline_id = $1::uuid`, id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if (got == nil) != (threshold == nil) || (got != nil && *got != *threshold) {
				t.Errorf("after %s: default threshold of %s = %v; want %v", step, id, got, threshold)
			}
		}
		var isBoolean bool
		if err := repo.pool.QueryRow(ctx, `SELECT is_boolean FROM event_types WHERE event_type_id = 12`).Scan(&isBoolean); err != nil {
			t.Fatal(err)
		}
		if isBoolean != boolean {
			t.Errorf("after %s: unexpected class is_boolean = %v; want %v", step, isBoolean, boolean)
		}
	}
	three, two := 3.0, 2.0
	run("down")
	check("down", map[string]*float64{occupancy: nil, empty: nil, crowd: nil}, false)
	run("up")
	check("up", map[string]*float64{occupancy: &three, empty: nil, crowd: &two}, true)
	run("up")
	check("up again", map[string]*float64{occupancy: &three, empty: nil, crowd: &two}, true)
	run("down")
	check("down after up", map[string]*float64{occupancy: nil, empty: nil, crowd: nil}, false)
	run("up")
	check("up after down", map[string]*float64{occupancy: &three, empty: nil, crowd: &two}, true)
}

// Requirement: U2-18-05, U3-24-05
// Migration 000034 names the class on the unexpected class events stored
// before Part 2 did: an event without object_type gets its anomaly's class,
// while an event that already names its class and an event without an
// anomaly are left as they are.
func TestU2_18_05_Integration_ZoneCountMigrationBackfillsTheClass(t *testing.T) {
	ctx, repo, camera, _, versions := thresholdRuleDB(t)
	t.Cleanup(func() {
		for _, sql := range []string{
			`DELETE FROM anomalies WHERE event_id IN (SELECT event_id FROM events WHERE camera_id = $1::uuid)`,
			`DELETE FROM events WHERE camera_id = $1::uuid`,
		} {
			if _, err := repo.pool.Exec(context.Background(), sql, camera); err != nil {
				t.Errorf("clean up: %v", err)
			}
		}
	})
	at := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	event := func(attributes string, anomalyClass string) string {
		t.Helper()
		var id string
		if err := repo.pool.QueryRow(ctx, `
			INSERT INTO events (camera_id, channel_id, event_type_id, zone_version_id, start_time, end_time, attributes)
			VALUES ($1::uuid, '1', 12, $2::uuid, $3, $3, $4::jsonb) RETURNING event_id::text`,
			camera, versions[1], at, attributes).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if anomalyClass != "" {
			if _, err := repo.pool.Exec(ctx, `
				INSERT INTO anomalies (event_id, anomaly_type, observed_value, score, score_method, rule_version, explanation, object_type)
				VALUES ($1::uuid, 'unexpected_object_class_in_zone', 1, 1, 'rule_trigger', 'test', 'A car entered the zone', $2)`,
				id, anomalyClass); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	missing := event(`{"zone_id": "z"}`, "car")
	named := event(`{"object_type": "truck"}`, "car")
	alone := event(`{}`, "")

	sql, err := migrations.FS.ReadFile("000034_zone_count_threshold_rules.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.pool.Exec(ctx, string(sql)); err != nil {
		t.Fatalf("up: %v", err)
	}

	for id, want := range map[string]string{missing: "car", named: "truck", alone: "(none)"} {
		var got, zone string
		if err := repo.pool.QueryRow(ctx, `
			SELECT COALESCE(attributes ->> 'object_type', '(none)'), COALESCE(attributes ->> 'zone_id', '(none)')
			FROM events WHERE event_id = $1::uuid`, id).Scan(&got, &zone); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("event %s: object_type = %s; want %s", id, got, want)
		}
		if id == missing && zone != "z" {
			t.Errorf("event %s: zone_id = %s; want the other attributes kept", id, zone)
		}
	}
}
