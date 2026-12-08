package processor

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// ruleWriter is a mockWriter that also reads user threshold rules: it answers
// every lookup with rule, when set, and records the lookups and the default
// thresholds stored, and counts the default threshold writes.
type ruleWriter struct {
	*mockWriter
	rule          *domain.ThresholdOverride
	ruleErr       error
	lookups       []repository.OverrideLookup
	defaults      map[string]float64
	defaultWrites int
}

func newRuleWriter(rule *domain.ThresholdOverride) *ruleWriter {
	return &ruleWriter{mockWriter: &mockWriter{}, rule: rule, defaults: map[string]float64{}}
}

func (w *ruleWriter) ThresholdOverride(_ context.Context, q repository.OverrideLookup) (domain.ThresholdOverride, bool, error) {
	w.lookups = append(w.lookups, q)
	if w.ruleErr != nil {
		return domain.ThresholdOverride{}, false, w.ruleErr
	}
	if w.rule == nil {
		return domain.ThresholdOverride{}, false, nil
	}
	return *w.rule, true, nil
}

func (w *ruleWriter) SetDefaultThreshold(_ context.Context, baselineID string, threshold float64) error {
	w.defaults[baselineID] = threshold
	w.defaultWrites++
	return nil
}

func valueRule(v float64) *domain.ThresholdOverride {
	return &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideValue, Value: &v}
}

// dwellCycle runs one cycle on Tuesday 2026-10-13 03:10 Stockholm time with a
// 100 s human track at 03:00 and earlier Tuesdays of 10, 20 and 30 s, so the
// rule's own threshold (P99) is about 30 s and the track is an anomaly
// without a user rule.
func dwellCycle(t *testing.T, writer repository.PostgresWriter) {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	human := func(id string, duration float64, at time.Time) repository.TrackDuration {
		return repository.TrackDuration{ChannelID: "1", ObjectType: "human", TrackID: id, Duration: duration, Time: at}
	}
	reader := &mockReader{
		durations: []repository.TrackDuration{human("now-100", 100, time.Date(2026, 10, 13, 3, 0, 0, 0, loc))},
		history: []repository.TrackDuration{
			human("a", 10, time.Date(2026, 10, 6, 3, 5, 0, 0, loc)),
			human("b", 20, time.Date(2026, 9, 29, 3, 0, 0, 0, loc)),
			human("c", 30, time.Date(2026, 10, 6, 3, 20, 0, 0, loc)),
		},
	}
	proc := New(reader, writer, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return time.Date(2026, 10, 13, 3, 10, 0, 0, loc) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Without a rule, detection is exactly as before: the 100 s track is flagged
// against the rule's own threshold.
func TestU3_24_02_WithoutARuleTheOwnThresholdApplies(t *testing.T) {
	writer := newRuleWriter(nil)
	dwellCycle(t, writer)

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ThresholdValue == nil || *a.ThresholdValue >= 100 {
		t.Errorf("threshold = %v; want the baseline's P99, below 100 s", a.ThresholdValue)
	}
	if strings.Contains(a.Explanation, "set by a user") {
		t.Errorf("explanation %q mentions a user rule without one", a.Explanation)
	}
	// The anomaly says that the threshold is the rule's own.
	if a.ThresholdSource != domain.OverrideDefault || a.DefaultThreshold == nil || *a.DefaultThreshold != *a.ThresholdValue {
		t.Errorf("source = %q, default threshold = %v; want default and the threshold itself", a.ThresholdSource, a.DefaultThreshold)
	}
	if len(writer.lookups) != 1 {
		t.Fatalf("rule lookups = %d; want 1 for the group", len(writer.lookups))
	}
	q := writer.lookups[0]
	if q.EventTypeID != dwellEventTypeID || q.MetricName != "stationary_duration" || q.ObjectType != "human" ||
		q.Weekday != 2 || q.TimeSlot != 6 || q.ChannelID != "1" || q.ZoneVersionID != nil {
		t.Errorf("lookup = %+v; want the track's context: loitering, human, Tuesday slot 6, outside zones", q)
	}
}

// Requirement: U3-24-03
// A value rule above the observation means it is not flagged; a value below it
// flags it against that value.
func TestU3_24_03_AValueRuleReplacesTheThreshold(t *testing.T) {
	high := newRuleWriter(valueRule(200))
	dwellCycle(t, high)
	if len(high.anomalies) != 0 {
		t.Fatalf("anomalies with a 200 s threshold = %d; want 0 for a 100 s track", len(high.anomalies))
	}
	if len(high.events) != 1 || high.events[0].IsAnomaly {
		t.Errorf("events = %+v; want the track stored as one normal event", high.events)
	}

	low := newRuleWriter(valueRule(50))
	dwellCycle(t, low)
	if len(low.anomalies) != 1 {
		t.Fatalf("anomalies with a 50 s threshold = %d; want 1", len(low.anomalies))
	}
	a := low.anomalies[0]
	if a.ThresholdValue == nil || *a.ThresholdValue != 50 {
		t.Errorf("threshold = %v; want 50", a.ThresholdValue)
	}
	// The rule's own text would call 50 s its P99; the explanation must not.
	want := "Human value 100.00 seconds exceeded the threshold 50.00 seconds set by a user (baseline p95="
	if !strings.HasPrefix(a.Explanation, want) || strings.Contains(a.Explanation, "threshold was") {
		t.Errorf("explanation = %q; want it to name the user's threshold", a.Explanation)
	}
	// The anomaly keeps the origin: a user's value, beside the rule's own
	// threshold of about 30 s.
	if a.ThresholdSource != domain.OverrideValue {
		t.Errorf("source = %q; want %q", a.ThresholdSource, domain.OverrideValue)
	}
	if a.DefaultThreshold == nil || *a.DefaultThreshold >= 50 || *a.DefaultThreshold <= 0 {
		t.Errorf("default threshold = %v; want the rule's own P99, below 50 s", a.DefaultThreshold)
	}
}

// Requirement: U3-24-02
func TestU3_24_02_APercentileRuleUsesTheBaselinesPercentile(t *testing.T) {
	writer := newRuleWriter(&domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideP95})
	dwellCycle(t, writer)

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ThresholdValue == nil || *a.ThresholdValue != a.BaselineP95 {
		t.Errorf("threshold = %v; want the baseline's P95 %v", a.ThresholdValue, a.BaselineP95)
	}
	if a.ThresholdSource != domain.OverrideP95 || a.DefaultThreshold == nil || *a.DefaultThreshold == *a.ThresholdValue {
		t.Errorf("source = %q, default threshold = %v; want p95 beside the rule's own P99", a.ThresholdSource, a.DefaultThreshold)
	}
}

// An ignore rule flags nothing, and the observations are still stored as normal
// events linked to their baseline.
func TestU3_24_02_AnIgnoreRuleTurnsFlaggingOff(t *testing.T) {
	writer := newRuleWriter(&domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore})
	dwellCycle(t, writer)

	if len(writer.anomalies) != 0 {
		t.Fatalf("anomalies = %d; want 0", len(writer.anomalies))
	}
	if len(writer.events) != 1 || writer.events[0].IsAnomaly || len(writer.events[0].BaselineIDs) != 1 {
		t.Errorf("events = %+v; want one normal event linked to its baseline", writer.events)
	}
}

func TestU3_24_02_ADefaultRuleKeepsTheOwnThreshold(t *testing.T) {
	without := newRuleWriter(nil)
	dwellCycle(t, without)
	withDefault := newRuleWriter(&domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideDefault})
	dwellCycle(t, withDefault)

	if len(withDefault.anomalies) != 1 || *withDefault.anomalies[0].ThresholdValue != *without.anomalies[0].ThresholdValue {
		t.Errorf("anomalies with a default rule = %+v; want the same threshold as without a rule", withDefault.anomalies)
	}
}

func TestThresholdRuleLookupErrorStopsTheCycle(t *testing.T) {
	writer := newRuleWriter(nil)
	writer.ruleErr = errors.New("connection lost")
	loc, _ := time.LoadLocation("Europe/Stockholm")
	reader := &mockReader{
		durations: []repository.TrackDuration{{ChannelID: "1", ObjectType: "human", TrackID: "t", Duration: 100, Time: time.Date(2026, 10, 13, 3, 0, 0, 0, loc)}},
		history:   []repository.TrackDuration{{ChannelID: "1", ObjectType: "human", TrackID: "h", Duration: 10, Time: time.Date(2026, 10, 6, 3, 0, 0, 0, loc)}},
	}
	proc := New(reader, writer, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return time.Date(2026, 10, 13, 3, 10, 0, 0, loc) }

	if err := proc.Run(context.Background()); err == nil {
		t.Fatal("Run succeeded; want the rule lookup error, so the cycle is retried")
	}
	if len(writer.anomalies) != 0 {
		t.Errorf("anomalies = %d; want none written without knowing the rule", len(writer.anomalies))
	}
}

// Part 2 writes the rule's own threshold on the baselines it calculates, so the
// dashboard can show the threshold that applies.
func TestU3_24_01_BaselinesCarryTheirDefaultThreshold(t *testing.T) {
	writer := newRuleWriter(nil)
	dwellCycle(t, writer)

	if len(writer.baselines) == 0 {
		t.Fatal("no baselines written")
	}
	for _, b := range writer.baselines {
		want, _, _ := DwellRule{}.ThresholdFor(b.ObjectType, b.Statistics)
		if b.DefaultThreshold == nil || *b.DefaultThreshold != want {
			t.Errorf("baseline %d/%d default threshold = %v; want %v", b.Weekday, b.TimeSlot, b.DefaultThreshold, want)
		}
	}
}

// A baseline stored without a default threshold, such as one from before
// migration 000023, gets it when Part 2 next evaluates it.
func TestU3_24_01_AnOlderBaselineGetsItsDefaultThreshold(t *testing.T) {
	writer := newRuleWriter(nil)
	proc := New(&mockReader{}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	stored := domain.BaselineRecord{BaselineID: "older"}

	proc.recordDefaultThreshold(context.Background(), stored, 42)
	if writer.defaults["older"] != 42 {
		t.Errorf("stored default = %v; want 42", writer.defaults["older"])
	}

	same := 42.0
	stored.DefaultThreshold = &same
	writer.defaults = map[string]float64{}
	proc.recordDefaultThreshold(context.Background(), stored, 42)
	if len(writer.defaults) != 0 {
		t.Errorf("wrote %v; want nothing when the baseline already has the threshold", writer.defaults)
	}
}

func TestOverriddenThreshold(t *testing.T) {
	stats := domain.BaselineStatistics{P95: 20, P99: 35}
	v := func(f float64) *float64 { return &f }
	cases := []struct {
		name      string
		rule      domain.ThresholdOverride
		threshold float64
		changed   bool
		flag      bool
	}{
		{"default", domain.ThresholdOverride{Mode: domain.OverrideDefault}, 35, false, true},
		{"flag", domain.ThresholdOverride{Mode: domain.OverrideFlag}, 35, false, true},
		{"p95", domain.ThresholdOverride{Mode: domain.OverrideP95}, 20, true, true},
		{"p99 is already the threshold", domain.ThresholdOverride{Mode: domain.OverrideP99}, 35, false, true},
		{"value", domain.ThresholdOverride{Mode: domain.OverrideValue, Value: v(12.5)}, 12.5, true, true},
		{"value missing", domain.ThresholdOverride{Mode: domain.OverrideValue}, 35, false, true},
		{"ignore", domain.ThresholdOverride{Mode: domain.OverrideIgnore}, 35, false, false},
		{"not a number", domain.ThresholdOverride{Mode: domain.OverrideValue, Value: v(math.NaN())}, 35, false, true},
		{"infinite", domain.ThresholdOverride{Mode: domain.OverrideValue, Value: v(math.Inf(1))}, 35, false, true},
	}
	for _, c := range cases {
		threshold, changed, flag := overriddenThreshold(c.rule, 35, stats)
		if threshold != c.threshold || changed != c.changed || flag != c.flag {
			t.Errorf("%s: got (%v, %v, %v); want (%v, %v, %v)", c.name, threshold, changed, flag, c.threshold, c.changed, c.flag)
		}
	}
	// A baseline without the chosen percentile keeps the rule's own threshold.
	if threshold, _, _ := overriddenThreshold(domain.ThresholdOverride{Mode: domain.OverrideP95}, 35, domain.BaselineStatistics{}); threshold != 35 {
		t.Errorf("p95 of a baseline without one = %v; want 35", threshold)
	}
}

// bagPickupCycle runs one cycle with one bag picked up on Friday 2026-11-20
// 12:10 Stockholm time and returns the writer.
func bagPickupCycle(t *testing.T, rule *domain.ThresholdOverride) *ruleWriter {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	pickup := time.Date(2026, 11, 20, 12, 10, 0, 0, loc)
	reader := &mockReader{pickups: []repository.BagPickup{
		{ChannelID: "1", ObjectType: "Human", TrackID: "p1", X: 0.5, Y: 0.5, Time: pickup},
	}}
	writer := newRuleWriter(rule)
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return pickup.Add(5 * time.Minute) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// Requirement: U3-24-05
// A boolean event is flagged by default, and with a Flag rule.
func TestU3_24_05_BooleanEventsAreFlaggedByDefault(t *testing.T) {
	for _, rule := range []*domain.ThresholdOverride{nil, {OverrideID: "rule", Mode: domain.OverrideFlag}} {
		writer := bagPickupCycle(t, rule)
		if len(writer.anomalies) != 1 || len(writer.events) != 1 {
			t.Errorf("rule %+v: %d anomalies and %d events; want 1 of each", rule, len(writer.anomalies), len(writer.events))
		}
	}
}

// A boolean anomaly gets the severity of the user's Flag rule, and none
// without a rule or when the rule sets none, so the dashboard shows the event
// type's default severity.
func TestBooleanAnomalyGetsTheSeverityOfTheFlagRule(t *testing.T) {
	for _, tc := range []struct {
		name string
		rule *domain.ThresholdOverride
		want string
	}{
		{"no rule", nil, ""},
		{"flag without a severity", &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideFlag}, ""},
		{"flag as medium", &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideFlag, Severity: "medium"}, "medium"},
		{"flag as high", &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideFlag, Severity: "high"}, "high"},
	} {
		writer := bagPickupCycle(t, tc.rule)
		if len(writer.anomalies) != 1 {
			t.Fatalf("%s: %d anomalies; want 1", tc.name, len(writer.anomalies))
		}
		if got := writer.anomalies[0].Severity; got != tc.want {
			t.Errorf("%s: severity = %q; want %q", tc.name, got, tc.want)
		}
	}
}

// Requirement: U3-24-05
// Don't flag stores the bag event as a normal event, without an anomaly, and the
// lookup names the event's context.
func TestU3_24_05_DontFlagStoresABooleanEventAsNormal(t *testing.T) {
	writer := bagPickupCycle(t, &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore})

	if len(writer.anomalies) != 0 {
		t.Fatalf("anomalies = %d; want 0", len(writer.anomalies))
	}
	if len(writer.events) != 1 || writer.events[0].IsAnomaly || writer.events[0].EventTypeID != bagPickedUpEventTypeID {
		t.Errorf("events = %+v; want the pickup as one normal event", writer.events)
	}
	if len(writer.lookups) != 1 {
		t.Fatalf("rule lookups = %d; want 1", len(writer.lookups))
	}
	q := writer.lookups[0]
	// Friday 12:10 Stockholm time is weekday 5, slot 24.
	if q.EventTypeID != bagPickedUpEventTypeID || q.ObjectType != "bag" || q.Weekday != 5 || q.TimeSlot != 24 ||
		q.CameraID != "00000000-0000-0000-0000-0000000000c1" || q.MetricName != booleanRateMetric {
		t.Errorf("lookup = %+v; want bag picked up, bag, Friday slot 24 on the camera", q)
	}
}

// Every boolean anomaly goes through the same check: bag left behind too.
func TestU3_24_05_DontFlagAppliesToBagsLeftBehind(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Stockholm")
	left := time.Date(2026, 11, 20, 12, 10, 0, 0, loc)
	reader := &mockReader{lefts: []repository.BagLeft{
		{ChannelID: "1", ObjectType: "Human", TrackID: "p1", EventID: "e1", X: 0.5, Y: 0.5, Time: left},
	}}
	writer := newRuleWriter(&domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore})
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return left.Add(5 * time.Minute) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.anomalies) != 0 || len(writer.events) != 1 {
		t.Errorf("%d anomalies and %d events; want only the normal event", len(writer.anomalies), len(writer.events))
	}
}

// A writer that cannot read rules, such as an older fake, flags as before.
func TestBooleanEventsWithoutARuleReaderAreFlagged(t *testing.T) {
	proc := New(&mockReader{}, &mockWriter{}, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	flagged, severity, err := proc.booleanEventFlagged(context.Background(), domain.EventRecord{StartTime: time.Now()}, "bag")
	if err != nil || !flagged || severity != "" {
		t.Errorf("flagged, severity = %v, %q, %v; want true and no severity", flagged, severity, err)
	}
}

// Requirement: U3-24-01
// Migration 000023 gives the existing baselines the threshold their rule uses.
// Its list of percentiles must match the rules, or the dashboard would show a
// threshold Part 2 does not use until it corrects it.
func TestU3_24_01_MigrationDefaultThresholdsMatchTheRules(t *testing.T) {
	up, err := migrations.FS.ReadFile("000023_add_threshold_overrides.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	backfilled := map[int16]string{}
	for _, m := range regexp.MustCompile(`\((\d+)::SMALLINT, '(p95|p99)'\)`).FindAllStringSubmatch(string(up), -1) {
		id, _ := strconv.Atoi(m[1])
		backfilled[int16(id)] = m[2]
	}
	stats := domain.BaselineStatistics{P95: 1, P99: 2}
	rules := append(DefaultRules(), AfterHoursLoiteringRule{})
	for _, rule := range rules {
		if _, ok := rule.(BaselineModel); ok {
			continue // unusual direction has its own statement in the migration
		}
		for _, class := range []string{"human", "car", "unknown"} {
			threshold, _, ok := rule.ThresholdFor(class, stats)
			if !ok {
				continue
			}
			want := map[float64]string{1: "p95", 2: "p99"}[threshold]
			if got := backfilled[rule.EventTypeID(class)]; got != want {
				t.Errorf("%s (%s): migration backfills %q; the rule uses %q", rule.Name(), class, got, want)
			}
		}
	}
}

// timedRuleWriter is a ruleWriter whose rule is valid only from `from` until
// `to` (no end when zero), like a rule saved or removed in the Baselines view.
type timedRuleWriter struct {
	*ruleWriter
	from, to time.Time
}

func (w *timedRuleWriter) ThresholdOverride(ctx context.Context, q repository.OverrideLookup) (domain.ThresholdOverride, bool, error) {
	if q.At.Before(w.from) || (!w.to.IsZero() && !q.At.Before(w.to)) {
		w.lookups = append(w.lookups, q)
		return domain.ThresholdOverride{}, false, nil
	}
	return w.ruleWriter.ThresholdOverride(ctx, q)
}

// midSlotRuleCase is a rule saved or removed at 10:20, in the middle of the
// 10:00 slot, the order in which the tracks at 10:05 ("early") and 10:25
// ("late") come from InfluxDB, and the track the rule is valid for.
type midSlotRuleCase struct {
	name           string
	from, to       time.Time
	order          []string
	ruled, unruled string
}

// midSlotRuleCases saves a rule at 10:20, or removes one that was saved the
// day before, with the tracks in both orders.
func midSlotRuleCases(t *testing.T) []midSlotRuleCase {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	at1020 := time.Date(2026, 10, 13, 10, 20, 0, 0, loc)
	dayBefore := at1020.AddDate(0, 0, -1)
	return []midSlotRuleCase{
		{"saved, early first", at1020, time.Time{}, []string{"early", "late"}, "late", "early"},
		{"saved, late first", at1020, time.Time{}, []string{"late", "early"}, "late", "early"},
		{"removed, early first", dayBefore, at1020, []string{"early", "late"}, "early", "late"},
		{"removed, late first", dayBefore, at1020, []string{"late", "early"}, "early", "late"},
	}
}

// midSlotRule evaluates two 100 s human tracks in the 10:00 slot of Tuesday
// 2026-10-13, "early" at 10:05 and "late" at 10:25, in the order of tc, under
// rule valid as tc says. With learned, the context has a baseline whose own
// threshold (P99) is 35 s, so both tracks are anomalies without a rule. It
// returns the threshold each anomaly was compared with by track, and the
// tracks stored as normal events.
func midSlotRule(t *testing.T, tc midSlotRuleCase, rule *domain.ThresholdOverride, learned bool) (map[string]float64, map[string]bool) {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	at := map[string]time.Time{
		"early": time.Date(2026, 10, 13, 10, 5, 0, 0, loc),
		"late":  time.Date(2026, 10, 13, 10, 25, 0, 0, loc),
	}
	var durations []repository.TrackDuration
	for _, id := range tc.order {
		durations = append(durations, repository.TrackDuration{ChannelID: "1", ObjectType: "human", TrackID: id, Duration: 100, Time: at[id]})
	}
	slotStart := time.Date(2026, 10, 13, 10, 0, 0, 0, loc)
	writer := &timedRuleWriter{ruleWriter: newRuleWriter(rule), from: tc.from, to: tc.to}
	if learned {
		if _, err := writer.WriteBaseline(context.Background(), domain.BaselineRecord{
			CameraID: "camera", ChannelID: "1", ObjectType: "human", EventTypeID: dwellEventTypeID,
			MetricName: "stationary_duration", Unit: "seconds", Weekday: 2, TimeSlot: 20,
			Timezone: "Europe/Stockholm", BufferMinutes: 60, SampleCount: 30,
			TrainingStart: slotStart.AddDate(0, -1, 0), TrainingEnd: slotStart, CalculationVersion: "test",
			Statistics: domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 35, Max: 35},
			ComputedAt: slotStart.UTC(), ValidFrom: slotStart.UTC(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	proc := New(&mockReader{durations: durations}, writer, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())

	if err := proc.evaluateRule(context.Background(), DwellRule{}, slotStart, slotStart.Add(30*time.Minute), ""); err != nil {
		t.Fatal(err)
	}

	if len(writer.lookups) != len(tc.order) {
		t.Errorf("rule lookups = %d; want one per observation", len(writer.lookups))
	}
	trackOf := map[string]string{}
	normal := map[string]bool{}
	for _, e := range writer.events {
		trackOf[e.EventID] = e.TrackID
		if !e.IsAnomaly {
			normal[e.TrackID] = true
		}
	}
	thresholds := map[string]float64{}
	for _, a := range writer.anomalies {
		thresholds[trackOf[a.EventID]] = *a.ThresholdValue
	}
	return thresholds, normal
}

// Requirement: U3-24-02, U3-24-03
// A rule saved or removed in the middle of a half-hour slot applies to each
// observation from the moment it was saved until it was removed, whatever the
// order of the observations. The user's 200 s leaves a 100 s track
// normal; without the rule the track is flagged against the baseline's 35 s.
func TestU3_24_02_ARuleSavedOrRemovedMidSlotAppliesAtEachObservationsTime(t *testing.T) {
	for _, tc := range midSlotRuleCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			thresholds, normal := midSlotRule(t, tc, valueRule(200), true)

			if len(normal) != 1 || !normal[tc.ruled] {
				t.Errorf("normal tracks = %v; want only %s, under the user's 200 s", normal, tc.ruled)
			}
			if len(thresholds) != 1 || thresholds[tc.unruled] != 35 {
				t.Errorf("anomaly thresholds by track = %v; want only %s, against the baseline's 35 s", thresholds, tc.unruled)
			}
		})
	}
}

// Requirement: U3-31-03
// Without a baseline, a user's own limit saved or removed in the middle of a
// half-hour slot applies to each observation from the moment it was saved
// until it was removed, whatever the order of the observations. The
// user's 50 s flags a 100 s track; without the limit the track is a normal
// event.
func TestU3_31_03_ALimitSavedOrRemovedMidSlotAppliesAtEachObservationsTime(t *testing.T) {
	for _, tc := range midSlotRuleCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			thresholds, normal := midSlotRule(t, tc, valueRule(50), false)

			if len(thresholds) != 1 || thresholds[tc.ruled] != 50 {
				t.Errorf("anomaly limits by track = %v; want only %s, above the user's 50 s", thresholds, tc.ruled)
			}
			if len(normal) != 1 || !normal[tc.unruled] {
				t.Errorf("normal tracks = %v; want only %s, without a limit at its time", normal, tc.unruled)
			}
		})
	}
}
