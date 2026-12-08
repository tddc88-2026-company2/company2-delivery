package processor

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// unlearnedWriter is a ruleWriter whose store has no baseline for any
// context, as for a camera or zone the system has not learned yet.
type unlearnedWriter struct {
	*ruleWriter
}

func (unlearnedWriter) LatestBaseline(context.Context, repository.BaselineLookup) (domain.BaselineRecord, bool, error) {
	return domain.BaselineRecord{}, false, nil
}

// newTrackCycle runs one cycle on Tuesday 2026-10-13 03:10 Stockholm time with
// a 100 s human track at 03:00 and no baseline for it.
func newTrackCycle(t *testing.T, rule *domain.ThresholdOverride) *ruleWriter {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	reader := &mockReader{durations: []repository.TrackDuration{
		{ChannelID: "1", ObjectType: "human", TrackID: "new-100", Duration: 100, Time: time.Date(2026, 10, 13, 3, 0, 0, 0, loc)},
	}}
	writer := newRuleWriter(rule)
	proc := New(reader, unlearnedWriter{writer}, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return time.Date(2026, 10, 13, 3, 10, 0, 0, loc) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// Requirement: U3-31-03, U3-31-04
// With no baseline, a track above the user's own limit is a High anomaly that
// names the limit and its unit, linked to no baseline.
func TestU3_31_03_ALimitAppliesWithoutABaseline(t *testing.T) {
	writer := newTrackCycle(t, valueRule(50))

	if len(writer.anomalies) != 1 || len(writer.events) != 1 {
		t.Fatalf("%d anomalies and %d events; want 1 of each", len(writer.anomalies), len(writer.events))
	}
	a, e := writer.anomalies[0], writer.events[0]
	if a.Score != 1 || a.ScoreMethod != userLimitScoreMethod || a.BaselineID != "" ||
		a.ThresholdValue == nil || *a.ThresholdValue != 50 || a.AnomalyType != "significant_dwell_time" || a.ObservedValue != 100 {
		t.Errorf("anomaly = %+v; want a High significant_dwell_time above the user's 50 s, without baseline", a)
	}
	// The limit is the user's value, and there is no learned threshold.
	if a.ThresholdSource != domain.OverrideValue || a.DefaultThreshold != nil {
		t.Errorf("source = %q, default threshold = %v; want value and none", a.ThresholdSource, a.DefaultThreshold)
	}
	want := "Human value 100.00 seconds exceeded the limit 50.00 seconds set by a user; no baseline has been learned for this context yet."
	if a.Explanation != want {
		t.Errorf("explanation = %q; want %q", a.Explanation, want)
	}
	if !e.IsAnomaly || len(e.BaselineIDs) != 0 || e.EventTypeID != dwellEventTypeID {
		t.Errorf("event = %+v; want an anomaly event without baselines", e)
	}
}

// Requirement: U3-31-03
// At or below the limit the track is a normal event; without a value rule, or
// with Don't flag, nothing is flagged as before.
func TestU3_31_03_BelowTheLimitOrWithoutOneNothingIsFlagged(t *testing.T) {
	for name, rule := range map[string]*domain.ThresholdOverride{
		"above the track": valueRule(100),
		"no rule":         nil,
		"percentile":      {OverrideID: "rule", Mode: domain.OverrideP95},
		"don't flag":      {OverrideID: "rule", Mode: domain.OverrideIgnore},
	} {
		writer := newTrackCycle(t, rule)
		if len(writer.anomalies) != 0 || len(writer.events) != 1 || writer.events[0].IsAnomaly {
			t.Errorf("%s: %d anomalies, events %+v; want one normal event", name, len(writer.anomalies), writer.events)
		}
	}
}

// Requirement: U3-31-05
// Once a baseline exists, the user's limit keeps applying, now against it.
func TestU3_31_05_TheLimitStaysWhenABaselineIsLearned(t *testing.T) {
	writer := newRuleWriter(valueRule(50))
	dwellCycle(t, writer)
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.BaselineID == "" || a.ThresholdValue == nil || *a.ThresholdValue != 50 || a.ScoreMethod == userLimitScoreMethod {
		t.Errorf("anomaly = %+v; want the 50 s limit against the learned baseline", a)
	}
}

// Requirement: U3-31-03
// A rule whose measure needs the baseline, such as unusual direction, cannot
// use a limit without one.
func TestU3_31_03_UnusualDirectionNeedsABaselineForItsLimit(t *testing.T) {
	proc := New(&mockReader{}, newRuleWriter(valueRule(30)), "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	k := baselineKey{channel: "1", objectType: "human", eventType: unusualDirectionEventTypeID, metric: "direction_of_travel"}
	if _, _, ok, err := proc.userLimitWithoutBaseline(context.Background(), k, time.Now(), UnusualDirectionRule{}); ok || err != nil {
		t.Errorf("limit without baseline for unusual direction = %v, %v; want none", ok, err)
	}
	k = baselineKey{channel: "1", objectType: "human", eventType: fastMovementEventTypeID, metric: "top_speed"}
	limit, anomalyType, ok, err := proc.userLimitWithoutBaseline(context.Background(), k, time.Now(), FastMovementRule{})
	if !ok || err != nil || limit != 30 || anomalyType != "fast_movement" {
		t.Errorf("fast movement limit = %v %q %v %v; want 30 fast_movement", limit, anomalyType, ok, err)
	}
}

// Requirement: U3-31-02
// event_type_metrics (migration 000024, collision metric replaced in 000031,
// zone counts added in 000034) lists every rule's and zone count detector's
// metric and unit, so the dashboard offers a limit in the
// right unit before a baseline exists, and says which limits need a baseline.
func TestU3_31_02_EventTypeMetricsMatchTheRules(t *testing.T) {
	type metric struct {
		code, name, unit string
		withoutBaseline  bool
	}
	tuples := func(file string) []metric {
		up, err := migrations.FS.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var out []metric
		for _, m := range regexp.MustCompile(`\('(\w+)', '(\w+)', '(\w+)', (true|false)\)`).FindAllStringSubmatch(string(up), -1) {
			out = append(out, metric{m[1], m[2], m[3], m[4] == "true"})
		}
		return out
	}
	// Later migrations delete rows by metric name and may insert new ones.
	later := []string{
		"000031_collision_braking_metric.up.sql", "000032_drop_whole_camera_dwell_metric.up.sql",
		"000034_zone_count_threshold_rules.up.sql",
	}
	deleted := map[string]bool{}
	for _, file := range later {
		up, err := migrations.FS.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`AND metric_name = '(\w+)';`).FindAllStringSubmatch(string(up), -1) {
			deleted[m[1]] = true
		}
	}
	var listed []metric
	for _, m := range tuples("000024_add_zone_line_event_types_and_metrics.up.sql") {
		if !deleted[m.name] {
			listed = append(listed, m)
		}
	}
	for _, file := range later {
		listed = append(listed, tuples(file)...)
	}
	codes := map[int16]string{
		dwellEventTypeID: "loitering", fastMovementEventTypeID: "fast_movement",
		suspectedCollisionEventTypeID: "suspected_collision", suddenMovementEventTypeID: "sudden_movement",
		suddenDirectionChangeEventTypeID: "sudden_direction_change", afterHoursLoiteringEventTypeID: "after_hours_loitering",
		unusualDirectionEventTypeID: "unusual_direction",
	}
	// CollisionBrakingRule only trains, but its metric is the one runCollisions evaluates.
	rules := append(DefaultRules(), AfterHoursLoiteringRule{})
	for _, rule := range rules {
		code := codes[rule.EventTypeID("human")]
		_, needsBaseline := rule.(BaselineModel)
		found := false
		for _, m := range listed {
			if m.code == code && strings.HasPrefix(rule.MetricName(), m.name) && m.unit == rule.Unit() && m.withoutBaseline == !needsBaseline {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: event_type_metrics lacks %s %s in %s (limit without baseline %v)",
				rule.Name(), code, rule.MetricName(), rule.Unit(), !needsBaseline)
		}
	}
	// The zone count detectors are no Rule; they read the user's limit themselves.
	detectors := []metric{
		{"zone_occupancy", zoneOccupancyMetricName, zoneOccupancyUnit, true},
		{"sudden_crowd_disappearance", suddenCrowdMetricName, suddenCrowdUnit, true},
	}
	for _, want := range detectors {
		if !slices.Contains(listed, want) {
			t.Errorf("event_type_metrics lacks %+v", want)
		}
	}
	if len(listed) != len(rules)+len(detectors) {
		t.Errorf("event_type_metrics lists %d metrics; the rules and detectors have %d", len(listed), len(rules)+len(detectors))
	}
}

// Requirement: U2-26-01, U3-24-05
// Zone entries are counted per object class, so a rule made from a person's
// rate row matches a person's entries and not a car's.
func TestU2_26_01_ZoneEntryRatesArePerObjectClass(t *testing.T) {
	entry := func(class string) repository.BooleanEvent {
		return repository.BooleanEvent{ChannelID: "1", EventTypeID: enteredZoneEventTypeID, Code: "entered_zone", ObjectType: class}
	}
	var events []repository.BooleanEvent
	events = append(events, wednesdays(4, 10, 5, entry("Human"))...)
	events = append(events, wednesdays(2, 10, 10, entry("Car"))...)
	proc, _ := rateProcessor(repository.BooleanEventHistory{FirstEvent: longHistory, Events: events}, false)

	recs := rateBaselines(t, proc)

	counts := map[string]int64{}
	for _, rec := range recs {
		if rec.EventTypeID == enteredZoneEventTypeID && rec.Weekday == 3 && rec.TimeSlot == 20 {
			counts[rec.ObjectType] = *rec.Statistics.EventCount
		}
	}
	if len(counts) != 2 || counts["human"] != 4 || counts["car"] != 2 {
		t.Errorf("Wednesday 10:00 entries per class = %v; want human 4 and car 2", counts)
	}
	if got := booleanObjectType(leftBehindEventTypeID, "left_behind", "Human"); got != "bag" {
		t.Errorf("a bag left behind names %q; want bag whatever the track", got)
	}
}
