package processor

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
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

// A user's threshold rules apply to the zone count detectors: unusual
// zone occupancy and sudden crowd disappearance compare with the rule's
// threshold instead of their P99, and an unexpected class in a zone is a
// boolean event the rule can stop flagging.

const (
	countRuleZone    = "33333333-3333-3333-3333-3333333333c1"
	countRuleVersion = "44444444-4444-4444-4444-4444444444c2"
)

// countRuleNow is a Thursday; 12:15 UTC is slot 24.
var countRuleNow = time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)

// countRuleWriter is a ruleWriter with the test zone and, when p99 >= 0, a
// baseline of event type eventType for humans in it at countRuleNow with P50
// p99/2, P95 0.9*p99 and that P99. It returns the writer and the baseline ID.
func countRuleWriter(t *testing.T, rule *domain.ThresholdOverride, eventType int16, metric string, p99 float64) (*ruleWriter, string) {
	t.Helper()
	writer := newRuleWriter(rule)
	writer.zoneVersions = []domain.ZoneVersion{{
		ZoneVersionID: countRuleVersion, ZoneID: countRuleZone, VersionNumber: 1,
		ValidFrom: countRuleNow.AddDate(0, -1, 0),
	}}
	if p99 < 0 {
		return writer, ""
	}
	zv := countRuleVersion
	id, err := writer.WriteBaseline(context.Background(), domain.BaselineRecord{
		CameraID: "camera", ChannelID: "1", ZoneVersionID: &zv, ObjectType: "human",
		EventTypeID: eventType, MetricName: metric, Unit: "objects",
		Weekday: ISOWeekday(countRuleNow), TimeSlot: TimeSlot(countRuleNow), Timezone: "UTC", BufferMinutes: 60,
		SampleCount: 30, Statistics: domain.BaselineStatistics{P50: p99 / 2, P95: p99 * 0.9, P99: p99},
		CalculationVersion: "v1", ComputedAt: countRuleNow, ValidFrom: countRuleNow.AddDate(0, -1, 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	return writer, id
}

// humanCount is a T1-18 count of humans in the test zone.
func humanCount(id string, n int, at time.Time) repository.ZoneObjectCount {
	return repository.ZoneObjectCount{EventID: id, ChannelID: "1", ZoneID: countRuleZone, ObjectType: "human", Count: n, Time: at}
}

// occupancyWithRule runs the occupancy detector over a rise from 3 to count
// humans, with an occupancy baseline of P99 p99 (none when p99 < 0) and rule.
func occupancyWithRule(t *testing.T, rule *domain.ThresholdOverride, p99 float64, count int) (*ruleWriter, string) {
	t.Helper()
	writer, baselineID := countRuleWriter(t, rule, zoneOccupancyEventTypeID, zoneOccupancyMetricName, p99)
	start := countRuleNow.Add(-5 * time.Minute)
	reader := &mockReader{zoneCounts: []repository.ZoneObjectCount{
		humanCount("c1", 3, start.Add(-10*time.Second)),
		humanCount("c2", count, countRuleNow.Add(-30*time.Second)),
	}}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return countRuleNow }
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, countRuleNow); err != nil {
		t.Fatal(err)
	}
	return writer, baselineID
}

// Requirement: U3-24-03
// A value rule replaces the P99 of zone occupancy: 4 humans, normal for a P99
// of 5, are an anomaly above the user's 3. The anomaly keeps the learned P99
// beside the user's threshold, and the rule is looked up for the count's own
// context and time.
func TestU3_24_03_AValueRuleReplacesTheOccupancyThreshold(t *testing.T) {
	writer, baselineID := occupancyWithRule(t, valueRule(3), 5, 4)

	if len(writer.anomalies) != 1 || len(writer.events) != 1 {
		t.Fatalf("%d anomalies and %d events; want 1 of each", len(writer.anomalies), len(writer.events))
	}
	a := writer.anomalies[0]
	if *a.ThresholdValue != 3 || a.ThresholdSource != domain.OverrideValue || a.DefaultThreshold == nil ||
		*a.DefaultThreshold != 5 || a.BaselineID != baselineID || a.ScoreMethod != "percentile" {
		t.Errorf("anomaly = %+v; want the user's 3 beside the learned 5 against the baseline", a)
	}
	if !strings.Contains(a.Explanation, "reached 4 objects; threshold was 3.00 set by a user (baseline P99 5.00) for slot 24") {
		t.Errorf("explanation = %q; want the user's threshold beside the P99", a.Explanation)
	}
	if len(writer.lookups) != 1 {
		t.Fatalf("rule lookups = %d; want 1", len(writer.lookups))
	}
	q := writer.lookups[0]
	if q.EventTypeID != zoneOccupancyEventTypeID || q.MetricName != zoneOccupancyMetricName || q.ObjectType != "human" ||
		q.ZoneVersionID == nil || *q.ZoneVersionID != countRuleVersion || q.Weekday != 4 || q.TimeSlot != 24 ||
		!q.At.Equal(countRuleNow.Add(-30*time.Second)) {
		t.Errorf("lookup = %+v; want zone occupancy of humans in the zone on Thursday slot 24 at the count", q)
	}
}

// Requirement: U3-24-02
// A percentile rule uses the baseline's percentile, and a default rule or no
// rule keeps the P99, recorded as the default.
func TestU3_24_02_PercentileAndDefaultRulesForZoneOccupancy(t *testing.T) {
	writer, _ := occupancyWithRule(t, &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideP95}, 5, 5)
	if len(writer.anomalies) != 1 || *writer.anomalies[0].ThresholdValue != 4.5 || writer.anomalies[0].ThresholdSource != domain.OverrideP95 {
		t.Errorf("P95 rule: anomalies = %+v; want one above the P95 4.5", writer.anomalies)
	}
	for _, rule := range []*domain.ThresholdOverride{nil, {OverrideID: "rule", Mode: domain.OverrideDefault}} {
		writer, _ := occupancyWithRule(t, rule, 5, 8)
		if len(writer.anomalies) != 1 {
			t.Fatalf("rule %+v: anomalies = %d; want 1", rule, len(writer.anomalies))
		}
		a := writer.anomalies[0]
		if *a.ThresholdValue != 5 || a.ThresholdSource != domain.OverrideDefault || *a.DefaultThreshold != 5 ||
			!strings.Contains(a.Explanation, "threshold was 5.00 (P99) for slot 24.") {
			t.Errorf("rule %+v: anomaly = %+v; want the P99 5 as the default", rule, a)
		}
	}
}

// Requirement: U3-24-02
// Don't flag turns zone occupancy off for the context: 8 humans above the P99
// of 5 are stored as a normal event.
func TestU3_24_02_DontFlagStopsZoneOccupancyAnomalies(t *testing.T) {
	writer, baselineID := occupancyWithRule(t, &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore}, 5, 8)
	if len(writer.anomalies) != 0 || len(writer.events) != 1 || writer.events[0].IsAnomaly {
		t.Fatalf("%d anomalies, events %+v; want one normal event", len(writer.anomalies), writer.events)
	}
	if ids := writer.events[0].BaselineIDs; len(ids) != 1 || ids[0] != baselineID {
		t.Errorf("baselines = %v; want the event linked to %s", ids, baselineID)
	}
}

// Requirement: U3-31-03, U2-20-06
// Without a baseline a user's own limit flags an occupancy above it, scored by
// its distance to the limit and linked to no baseline; without a limit
// nothing is assessed, as before.
func TestU3_31_03_AnOwnLimitAppliesToZoneOccupancyWithoutABaseline(t *testing.T) {
	writer, _ := occupancyWithRule(t, valueRule(2), -1, 4)
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	// 4 is 2 above the limit 2 on the minimum count scale of 3.
	if severity(a.Score) != "Medium" || a.ScoreMethod != userLimitScoreMethod || a.BaselineID != "" || *a.ThresholdValue != 2 ||
		a.ThresholdSource != domain.OverrideValue || a.DefaultThreshold != nil ||
		!strings.Contains(a.Explanation, "threshold was 2.00 set by a user; no baseline has been learned for slot 24 yet.") {
		t.Errorf("anomaly = %+v; want a Medium anomaly above the user's limit 2 without baseline", a)
	}
	for name, rule := range map[string]*domain.ThresholdOverride{"no rule": nil, "above the count": valueRule(4)} {
		writer, _ := occupancyWithRule(t, rule, -1, 4)
		if len(writer.anomalies) != 0 || len(writer.events) != 1 {
			t.Errorf("%s: %d anomalies and %d events; want one normal event", name, len(writer.anomalies), len(writer.events))
		}
	}
}

// Requirement: U3-24-03
// On a learned P99=0 baseline, a user's value rule flags increases above the
// limit (except the rise from 0, which T2-22 owns), records normal events at or
// below the limit, and leaves p95/p99/ignore rules unevaluated.
func TestU3_24_03_UserValueLimitAppliesToZoneOccupancyWithZeroP99Baseline(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	runSeq := func(rule *domain.ThresholdOverride) *mockWriter {
		writer, proc, _ := occupancyTestScenario(now, 0.0,
			repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 1, Time: now.Add(-120 * time.Second)},
			repository.ZoneObjectCount{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 2, Time: now.Add(-90 * time.Second)},
			repository.ZoneObjectCount{EventID: "c3", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 4, Time: now.Add(-60 * time.Second)},
			repository.ZoneObjectCount{EventID: "c4", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 10, Time: now.Add(-30 * time.Second)},
		)
		rw := newRuleWriter(rule)
		rw.mockWriter = writer
		proc.writer = rw
		if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
			t.Fatalf("runUnusualZoneOccupancy: %v", err)
		}
		return writer
	}

	writer := runSeq(valueRule(3))
	// 0->1 skipped (prev==0); 1->2 normal event; 2->4 and 4->10 anomalies.
	if len(writer.anomalies) != 2 {
		t.Fatalf("anomalies = %d; want 2 (for 4 and 10)", len(writer.anomalies))
	}
	if len(writer.events) != 3 {
		t.Fatalf("events = %d; want 3 (normal for 2, anomalies for 4 and 10)", len(writer.events))
	}
	if writer.events[0].IsAnomaly {
		t.Errorf("first event (count=2 <= limit 3) should be normal, got IsAnomaly=true")
	}
	for i, a := range writer.anomalies {
		if a.DefaultThreshold == nil || *a.DefaultThreshold != 0 || a.ScoreMethod == userLimitScoreMethod || a.ThresholdSource != domain.OverrideValue {
			t.Errorf("anomaly[%d] = %+v; want DefaultThreshold=0, non-user_limit ScoreMethod, OverrideValue", i, a)
		}
	}
	for name, rule := range map[string]*domain.ThresholdOverride{
		"p95":    {Mode: domain.OverrideP95},
		"p99":    {Mode: domain.OverrideP99},
		"ignore": {Mode: domain.OverrideIgnore},
	} {
		w := runSeq(rule)
		if len(w.anomalies) != 0 || len(w.events) != 0 {
			t.Errorf("%s on P99=0: got %d anomalies and %d events; want 0 and 0", name, len(w.anomalies), len(w.events))
		}
	}
}

// Requirement: U3-24-01
// The occupancy detector stores its threshold, the P99, on a baseline that
// lacks it, and new occupancy baselines carry it where the P99 is above 0.
func TestU3_24_01_ZoneOccupancyBaselinesCarryTheirP99(t *testing.T) {
	writer, baselineID := occupancyWithRule(t, nil, 5, 4)
	if got, ok := writer.defaults[baselineID]; !ok || got != 5 {
		t.Errorf("stored default threshold = %v, %v; want 5", got, ok)
	}

	start := zoneNow.AddDate(0, -2, 0)
	s := newZoneScenario(zoneCount(start, "Human", 2)) // humans stay at 2; no car is ever counted
	s.writer.zoneVersions[0].ValidFrom = zoneNow.AddDate(0, -4, 0)
	if err := s.proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatal(err)
	}
	human := occupancyRows(s.writer, zoneTestVersionID, "human", 2, 24)
	car := occupancyRows(s.writer, zoneTestVersionID, "car", 2, 24)
	if len(human) != 1 || human[0].DefaultThreshold == nil || *human[0].DefaultThreshold != 2 {
		t.Errorf("human rows = %+v; want one with the default threshold 2", human)
	}
	if len(car) != 1 || car[0].DefaultThreshold != nil {
		t.Errorf("car rows = %+v; want one without a default threshold, as its P99 is 0", car)
	}
}

// crowdWithRule runs the sudden crowd detector over counts, with a crowd
// baseline of P99 p99 (none when p99 < 0) and rule.
func crowdWithRule(t *testing.T, rule *domain.ThresholdOverride, p99 float64, counts ...repository.ZoneObjectCount) (*ruleWriter, string) {
	t.Helper()
	writer, baselineID := countRuleWriter(t, rule, suddenCrowdEventTypeID, suddenCrowdMetricName, p99)
	start := countRuleNow.Add(-5 * time.Minute)
	proc := New(&mockReader{zoneCounts: counts}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return countRuleNow }
	if err := proc.runSuddenCrowdDisappearance(context.Background(), start, countRuleNow); err != nil {
		t.Fatal(err)
	}
	return writer, baselineID
}

// dropBy returns counts in which 10 humans fall to 10-n within 10 s, at the
// end of the observation window.
func dropBy(n int) []repository.ZoneObjectCount {
	drop := countRuleNow.Add(-30 * time.Second)
	return []repository.ZoneObjectCount{humanCount("d1", 10, drop.Add(-10*time.Second)), humanCount("d2", 10-n, drop)}
}

// Requirement: U3-24-03
// A value rule replaces the P99 of a sudden crowd disappearance: a drop of 4,
// normal for a P99 of 5, is an anomaly above the user's 3, and the anomaly
// keeps the learned P99.
func TestU3_24_03_AValueRuleReplacesTheCrowdDropThreshold(t *testing.T) {
	writer, baselineID := crowdWithRule(t, valueRule(3), 5, dropBy(4)...)
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ObservedValue != 4 || *a.ThresholdValue != 3 || a.ThresholdSource != domain.OverrideValue ||
		*a.DefaultThreshold != 5 || a.BaselineID != baselineID ||
		!strings.Contains(a.Explanation, "dropped by 4 objects within 20s (from 10 to 6); threshold was 3.00 set by a user (baseline P99 5.00) for slot 24.") {
		t.Errorf("anomaly = %+v; want the drop of 4 above the user's 3 beside the learned 5", a)
	}
	q := writer.lookups[0]
	if q.EventTypeID != suddenCrowdEventTypeID || q.MetricName != suddenCrowdMetricName || q.ObjectType != "human" ||
		*q.ZoneVersionID != countRuleVersion || q.Weekday != 4 || q.TimeSlot != 24 || !q.At.Equal(countRuleNow.Add(-30*time.Second)) {
		t.Errorf("lookup = %+v; want sudden crowd disappearance of humans in the zone at the drop", q)
	}

	// Without a rule the same drop stays normal, and a larger one has the P99 as default.
	writer, _ = crowdWithRule(t, nil, 5, dropBy(4)...)
	if len(writer.anomalies) != 0 {
		t.Errorf("no rule, drop of 4: anomalies = %d; want 0", len(writer.anomalies))
	}
	writer, _ = crowdWithRule(t, nil, 5, dropBy(8)...)
	if len(writer.anomalies) != 1 || writer.anomalies[0].ThresholdSource != domain.OverrideDefault ||
		!strings.Contains(writer.anomalies[0].Explanation, "threshold was 5.00 (P99) for slot 24.") {
		t.Errorf("no rule, drop of 8: anomalies = %+v; want one at the default P99", writer.anomalies)
	}
}

// Requirement: U3-24-02
// Don't flag turns sudden crowd disappearance off for the context: a drop of
// 8 above the P99 of 5 is stored as a normal event.
func TestU3_24_02_DontFlagStopsCrowdDisappearanceAnomalies(t *testing.T) {
	writer, _ := crowdWithRule(t, &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore}, 5, dropBy(8)...)
	if len(writer.anomalies) != 0 || len(writer.events) != 1 || writer.events[0].IsAnomaly {
		t.Errorf("%d anomalies, events %+v; want one normal event", len(writer.anomalies), writer.events)
	}
}

// Requirement: U3-31-03, U2-21-06
// Without a baseline a user's own limit flags a drop above it, scored by its
// distance to the limit; without one the drop is a normal event, as
// before.
func TestU3_31_03_AnOwnLimitAppliesToCrowdDropsWithoutABaseline(t *testing.T) {
	writer, _ := crowdWithRule(t, valueRule(3), -1, dropBy(4)...)
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	// A drop of 4 is 1 above the limit 3 on the minimum count scale of 3.
	if severity(a.Score) != "Low" || a.ScoreMethod != userLimitScoreMethod || a.BaselineID != "" || *a.ThresholdValue != 3 ||
		a.ThresholdSource != domain.OverrideValue || a.DefaultThreshold != nil {
		t.Errorf("anomaly = %+v; want a Low anomaly above the user's limit without baseline", a)
	}
	writer, _ = crowdWithRule(t, nil, -1, dropBy(4)...)
	if len(writer.anomalies) != 0 || len(writer.events) != 1 {
		t.Errorf("no rule: %d anomalies and %d events; want one normal event", len(writer.anomalies), len(writer.events))
	}
}

// Requirement: U3-31-03
// Only a value rule is a limit without a baseline. A P95, P99, Default, Flag
// or Don't flag rule that matches a context without a baseline, such as a
// camera-wide rule, sets no limit there, so occupancy and crowd drops stay
// normal events instead of being flagged above 0.
func TestU3_31_03_OnlyAValueRuleIsALimitWithoutABaseline(t *testing.T) {
	for _, mode := range []string{domain.OverrideP95, domain.OverrideP99, domain.OverrideDefault, domain.OverrideFlag, domain.OverrideIgnore} {
		rule := &domain.ThresholdOverride{OverrideID: "rule", Mode: mode}
		writer, _ := occupancyWithRule(t, rule, -1, 4)
		if len(writer.anomalies) != 0 || len(writer.events) != 1 {
			t.Errorf("%s rule, occupancy: %d anomalies and %d events; want one normal event", mode, len(writer.anomalies), len(writer.events))
		}
		writer, _ = crowdWithRule(t, rule, -1, dropBy(4)...)
		if len(writer.anomalies) != 0 || len(writer.events) != 1 {
			t.Errorf("%s rule, crowd drop: %d anomalies and %d events; want one normal event", mode, len(writer.anomalies), len(writer.events))
		}
	}
}

// Requirement: U3-24-03, U2-21-04
// A gradual departure gives one anomaly under a user's threshold too: it is
// created when the drop first passes the user's 10 and updated to the peak.
func TestU3_24_03_AUserThresholdKeepsOneAnomalyPerDeparture(t *testing.T) {
	counts := []repository.ZoneObjectCount{humanCount("g0", 15, countRuleNow.Add(-30*time.Second))}
	for i := 1; i <= 13; i++ {
		counts = append(counts, humanCount(fmt.Sprintf("g%d", i), 15-i, countRuleNow.Add(time.Duration(-30+i)*time.Second)))
	}
	writer, _ := crowdWithRule(t, valueRule(10), 5, counts...)
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ObservedValue != 13 || *a.ThresholdValue != 10 || a.ThresholdSource != domain.OverrideValue {
		t.Errorf("anomaly = %+v; want the peak drop 13 against the user's 10", a)
	}
	if !strings.Contains(a.Explanation, "dropped by 13 objects within 20s (from 15 to 2); threshold was 10.00 set by a user (baseline P99 5.00) for slot 24.") {
		t.Errorf("explanation = %q; want the peak drop against the user's threshold", a.Explanation)
	}
}

// Requirement: U3-24-03, U2-21-04
// A gradual departure gives one anomaly when the user's threshold is below
// the P99 too: with a value rule of 3 and a P99 of 5, 10 humans fall to 6 (a
// drop of 4, created) and then to 5 (a drop of 5, updated, not a second one).
func TestU3_24_03_AUserThresholdBelowTheP99KeepsOneAnomalyPerDeparture(t *testing.T) {
	start := countRuleNow.Add(-30 * time.Second)
	writer, _ := crowdWithRule(t, valueRule(3), 5,
		humanCount("b0", 10, start), humanCount("b1", 6, start.Add(5*time.Second)), humanCount("b2", 5, start.Add(10*time.Second)))
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ObservedValue != 5 || *a.ThresholdValue != 3 || a.ThresholdSource != domain.OverrideValue ||
		!strings.Contains(a.Explanation, "dropped by 5 objects within 20s (from 10 to 5); threshold was 3.00 set by a user (baseline P99 5.00) for slot 24.") {
		t.Errorf("anomaly = %+v; want the peak drop 5 against the user's 3", a)
	}
	// The update scores the peak against the user's 3, not the P99 5.
	if severity(a.Score) != "Medium" {
		t.Errorf("score = %v (%s); want Medium for 2 above the user's 3", a.Score, severity(a.Score))
	}
}

// Requirement: U3-24-03, U3-31-03
// Zone occupancy and crowd drops are scored by their distance above the
// applied threshold, also a user's. With a value rule of 3 and a baseline of
// P50 2.5 and P99 5, the scale is the minimum of 3, so 4, 5 and 6 are Low,
// Medium and High, where the P99 would leave 4 and 5 unflagged. A user's limit
// of 5 without a baseline gives Low, Medium and High for 6, 7 and 8, scored as
// a user's limit.
func TestZoneCountsAreScoredAboveTheAppliedThreshold(t *testing.T) {
	levels := []string{"Low", "Medium", "High"}
	cases := []struct {
		name   string
		limit  float64
		p99    float64
		method string
	}{
		{"value rule with a baseline", 3, 5, "percentile"},
		{"own limit without a baseline", 5, -1, userLimitScoreMethod},
	}
	for _, tc := range cases {
		for i, want := range levels {
			value := int(tc.limit) + 1 + i
			check := func(kind string, writer *ruleWriter) {
				t.Helper()
				if len(writer.anomalies) != 1 {
					t.Fatalf("%s, %s, %d: anomalies = %d; want 1", tc.name, kind, value, len(writer.anomalies))
				}
				a := writer.anomalies[0]
				if severity(a.Score) != want || a.ScoreMethod != tc.method || *a.ThresholdValue != tc.limit {
					t.Errorf("%s, %s, %d: score %v (%s), method %q, threshold %v; want %s, %q and %v",
						tc.name, kind, value, a.Score, severity(a.Score), a.ScoreMethod, *a.ThresholdValue, want, tc.method, tc.limit)
				}
			}
			writer, _ := occupancyWithRule(t, valueRule(tc.limit), tc.p99, value)
			check("occupancy", writer)
			writer, _ = crowdWithRule(t, valueRule(tc.limit), tc.p99, dropBy(value)...)
			check("crowd drop", writer)
		}
	}

	// A drop that grows within one window is updated to the score of its peak
	// against a user's limit without a baseline too: 10 humans fall to 4 (a
	// drop of 6, Low) and then to 2 (a drop of 8, High).
	start := countRuleNow.Add(-30 * time.Second)
	writer, _ := crowdWithRule(t, valueRule(5), -1,
		humanCount("u0", 10, start), humanCount("u1", 4, start.Add(5*time.Second)), humanCount("u2", 2, start.Add(10*time.Second)))
	if len(writer.anomalies) != 1 || writer.anomalies[0].ObservedValue != 8 || severity(writer.anomalies[0].Score) != "High" {
		t.Errorf("anomalies = %+v; want one for the peak drop 8, High", writer.anomalies)
	}
}

// Requirement: U3-24-01
// New crowd baselines carry their P99 as the detector's threshold.
func TestU3_24_01_CrowdBaselinesCarryTheirP99(t *testing.T) {
	proc := New(&mockReader{}, &mockWriter{}, "camera", "UTC", 60, 4, false, zap.NewNop())
	k := baselineKey{channel: "1", zoneVersionID: countRuleVersion, objectType: "human",
		eventType: suddenCrowdEventTypeID, metric: suddenCrowdMetricName, weekday: 4, slot: 24}
	recs := proc.buildSuddenCrowdBaselineRecords(map[baselineKey][]float64{k: {1, 2, 3, 4}}, countRuleNow, countRuleNow, countRuleNow)
	if len(recs) != 1 || recs[0].DefaultThreshold == nil || *recs[0].DefaultThreshold != recs[0].Statistics.P99 {
		t.Errorf("records = %+v; want one with its P99 as the default threshold", recs)
	}
}

// unexpectedWithRule runs one cycle in which a car enters a zone whose car P99
// is 0, with rule, and returns the writer.
func unexpectedWithRule(t *testing.T, rule *domain.ThresholdOverride) *ruleWriter {
	t.Helper()
	rise := zoneNow.Add(-20 * time.Minute)
	writer := newRuleWriter(rule)
	writer.zoneVersions = []domain.ZoneVersion{{
		ZoneVersionID: zoneTestVersionID, ZoneID: zoneTestZoneID, VersionNumber: 1, ValidFrom: zoneNow.AddDate(0, -1, 0),
	}}
	reader := &zoneCountReader{mockReader: &mockReader{}, counts: []repository.ZoneObjectCount{zoneCount(rise, "Car", 1)}}
	proc := New(reader, writer, zoneTestCamera, "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return zoneNow }
	s := &zoneScenario{now: zoneNow, writer: writer.mockWriter, proc: proc}
	s.zeroBaseline("car", rise, 0)
	s.run(t)
	return writer
}

// Requirement: U3-24-05, U2-22-06
// An unexpected class in a zone is flagged without a rule and with Flag, and
// Don't flag for its camera, zone, class, weekday and time stores it as a
// normal event.
func TestU3_24_05_DontFlagAppliesToAnUnexpectedClassInAZone(t *testing.T) {
	for _, rule := range []*domain.ThresholdOverride{nil, {OverrideID: "rule", Mode: domain.OverrideFlag}} {
		writer := unexpectedWithRule(t, rule)
		var flagged int
		for _, a := range writer.anomalies {
			if a.AnomalyType == unexpectedClassAnomalyType {
				flagged++
			}
		}
		if flagged != 1 {
			t.Errorf("rule %+v: unexpected class anomalies = %d; want 1", rule, flagged)
		}
	}

	writer := unexpectedWithRule(t, &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore})
	var normal []domain.EventRecord
	for _, e := range writer.events {
		if e.EventTypeID == unexpectedClassEventTypeID {
			normal = append(normal, e)
		}
	}
	for _, a := range writer.anomalies {
		if a.AnomalyType == unexpectedClassAnomalyType {
			t.Errorf("anomaly %+v; want none with Don't flag", a)
		}
	}
	if len(normal) != 1 || normal[0].IsAnomaly || normal[0].Attributes["object_type"] != "car" {
		t.Fatalf("events = %+v; want one normal unexpected class event naming the car", normal)
	}
	var lookup *repository.OverrideLookup
	for i, q := range writer.lookups {
		if q.EventTypeID == unexpectedClassEventTypeID {
			lookup = &writer.lookups[i]
		}
	}
	if lookup == nil || lookup.ObjectType != "car" || lookup.MetricName != booleanRateMetric ||
		lookup.ZoneVersionID == nil || *lookup.ZoneVersionID != zoneTestVersionID {
		t.Errorf("lookup = %+v; want the unexpected class of cars in the zone", lookup)
	}
}

// Requirement: U3-24-05, U2-18-05
// Migration 000034 marks the unexpected class boolean, so Part 3 offers Flag
// and Don't flag, and its rates and rules are per class.
func TestU3_24_05_UnexpectedClassIsABooleanEventPerClass(t *testing.T) {
	up, err := migrations.FS.ReadFile("000034_zone_count_threshold_rules.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`UPDATE event_types SET is_boolean = true WHERE event_type_id = 12;`).Match(up) {
		t.Error("migration 000034 does not mark event type 12 boolean")
	}
	if got := booleanObjectType(unexpectedClassEventTypeID, unexpectedClassAnomalyType, "Car"); got != "car" {
		t.Errorf("object type = %q; want car", got)
	}
}

// The threshold text of a zone count names where the threshold came from.
func TestZoneCountThresholdText(t *testing.T) {
	for _, tc := range []struct {
		origin thresholdOrigin
		want   string
	}{
		{defaultOrigin(5), "5.00 (P99) for slot 3"},
		{thresholdOrigin{source: domain.OverrideP95, learned: f64Ptr(5)}, "4.00 set by a user (baseline P99 5.00) for slot 3"},
		{userLimitOrigin(), "4.00 set by a user; no baseline has been learned for slot 3 yet"},
	} {
		threshold := 4.0
		if !tc.origin.userRule() {
			threshold = 5
		}
		if got := zoneCountThresholdText(threshold, tc.origin, 3); got != tc.want {
			t.Errorf("text = %q; want %q", got, tc.want)
		}
	}
}

// fullDayReader answers the last() read of the zone count rules with every
// count of its window, which is what the rules once read.
type fullDayReader struct{ *mockReader }

func (r fullDayReader) QueryLatestZoneObjectCounts(ctx context.Context, from, before time.Time) ([]repository.ZoneObjectCount, error) {
	return r.QueryZoneObjectCounts(ctx, from, before)
}

// noSeedReader answers the last() read with nothing, so the rules see only
// the short raw read.
type noSeedReader struct{ *mockReader }

func (noSeedReader) QueryLatestZoneObjectCounts(context.Context, time.Time, time.Time) ([]repository.ZoneObjectCount, error) {
	return nil, nil
}

// equivalenceCounts is a day and more of counts in two zones: dense, medium
// and sparse series, a class written in two spellings, a Head series and a
// car parked since before the lookback.
func equivalenceCounts(now time.Time) []repository.ZoneObjectCount {
	rng := rand.New(rand.NewPCG(672, 1))
	var counts []repository.ZoneObjectCount
	for _, s := range []struct {
		zone, class      string
		minGap, maxGap   time.Duration
		maxStep, maxSize int
	}{
		{"zone-a", "Human", time.Second, 40 * time.Second, 4, 14},
		{"zone-a", "human", 20 * time.Minute, 4 * time.Hour, 3, 6},
		{"zone-a", "Car", 30 * time.Second, 10 * time.Minute, 2, 5},
		{"zone-a", "Head", time.Second, time.Minute, 3, 8},
		{"zone-b", "Human", 10 * time.Minute, 5 * time.Hour, 4, 10},
		{"zone-b", "Bike", 5 * time.Second, 3 * time.Minute, 3, 7},
	} {
		n := 0
		for at := now.Add(-27 * time.Hour); at.Before(now); at = at.Add(s.minGap + time.Duration(rng.Int64N(int64(s.maxGap-s.minGap)))) {
			n += rng.IntN(2*s.maxStep+1) - s.maxStep
			n = slices.Max([]int{0, slices.Min([]int{n, s.maxSize})})
			counts = append(counts, repository.ZoneObjectCount{
				EventID: fmt.Sprintf("%s-%s-%d", s.zone, s.class, at.UnixNano()), ChannelID: "1",
				ZoneID: s.zone, ObjectType: s.class, Count: n, Time: at,
			})
		}
	}
	// A car parked more than a day before the batches, then a second one.
	return append(counts,
		repository.ZoneObjectCount{EventID: "parked", ChannelID: "1", ZoneID: "zone-b", ObjectType: "Car", Count: 1, Time: now.Add(-26*time.Hour - 30*time.Minute)},
		repository.ZoneObjectCount{EventID: "second", ChannelID: "1", ZoneID: "zone-b", ObjectType: "Car", Count: 2, Time: now.Add(-10 * time.Minute)})
}

// equivalenceWriter has both zones and, for every slot of the last three
// hours, the baselines the three zone count rules look up: an occupancy P99
// of 0 for humans and cars (an unexpected class) and of 2 for bikes, and a
// crowd drop P99 of 2 for every class.
func equivalenceWriter(t *testing.T, now time.Time) *mockWriter {
	t.Helper()
	writer := &mockWriter{}
	for i, zone := range []string{"zone-a", "zone-b"} {
		version := fmt.Sprintf("44444444-4444-4444-4444-44444444440%d", i)
		writer.zoneVersions = append(writer.zoneVersions, domain.ZoneVersion{
			ZoneVersionID: version, ZoneID: zone, VersionNumber: 1, ValidFrom: now.AddDate(0, -1, 0),
		})
		for at := now.Add(-3 * time.Hour); !at.After(now); at = at.Add(30 * time.Minute) {
			for _, b := range []struct {
				class, metric, unit string
				eventType           int16
				p99                 float64
			}{
				{"human", zoneOccupancyMetricName, zoneOccupancyUnit, zoneOccupancyEventTypeID, 0},
				{"car", zoneOccupancyMetricName, zoneOccupancyUnit, zoneOccupancyEventTypeID, 0},
				{"bike", zoneOccupancyMetricName, zoneOccupancyUnit, zoneOccupancyEventTypeID, 2},
				{"human", suddenCrowdMetricName, suddenCrowdUnit, suddenCrowdEventTypeID, 2},
				{"car", suddenCrowdMetricName, suddenCrowdUnit, suddenCrowdEventTypeID, 2},
				{"bike", suddenCrowdMetricName, suddenCrowdUnit, suddenCrowdEventTypeID, 2},
			} {
				if _, err := writer.WriteBaseline(context.Background(), domain.BaselineRecord{
					CameraID: "camera", ChannelID: "1", ZoneVersionID: &version, ObjectType: b.class,
					EventTypeID: b.eventType, MetricName: b.metric, Unit: b.unit,
					Weekday: ISOWeekday(at), TimeSlot: TimeSlot(at), Timezone: "UTC", BufferMinutes: 60, SampleCount: 30,
					Statistics:         domain.BaselineStatistics{P50: b.p99 / 2, P95: b.p99 * 0.9, P99: b.p99, Max: b.p99 * 1.5},
					CalculationVersion: "v1", ComputedAt: now.AddDate(0, 0, -1), ValidFrom: now.AddDate(0, -1, 0),
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	return writer
}

// firstDifference returns the index of the first row where got and want
// differ, or of the missing or extra row; differ is false when they are equal.
func firstDifference[T any](got, want []T) (i int, differ bool) {
	shorter := slices.Min([]int{len(got), len(want)})
	for i = range shorter {
		if !reflect.DeepEqual(got[i], want[i]) {
			return i, true
		}
	}
	return shorter, len(got) != len(want)
}

// rowAt returns rows[i], or nil past the end.
func rowAt[T any](rows []T, i int) any {
	if i < len(rows) {
		return rows[i]
	}
	return nil
}

// The zone count rules read every count of the batch and the 40 seconds
// before it, and only the last count of each series from the day before.
// This test proves that they record the same events and anomalies as
// when they read every count of that day, for several batches over a day of
// counts. Without the last counts the results differ, so the test would see
// a lost count.
// Requirement: U2-20-01, U2-21-01, U2-22-01, U2-22-07
func TestZoneCountRulesGiveTheSameResultsAsReadingTheWholeDay(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	counts := equivalenceCounts(now)
	// One writer holds the baselines, so their IDs are the same in every run;
	// each run starts without events and returns its own.
	writer := equivalenceWriter(t, now)
	type results struct {
		events    []domain.EventRecord
		anomalies []domain.AnomalyRecord
	}
	run := func(reader func(*mockReader) repository.InfluxReader, end time.Time) results {
		t.Helper()
		writer.events, writer.anomalies = nil, nil
		source := reader(&mockReader{zoneCounts: counts})
		p := New(source, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
		p.now = func() time.Time { return end }
		cycle := newCycleReader(source, "camera", true)
		if err := p.forCamera("camera", cycle).runZoneObjectRules(context.Background(), end.Add(-queryWindow), end); err != nil {
			t.Fatal(err)
		}
		return results{writer.events, writer.anomalies}
	}
	lastCounts := func(m *mockReader) repository.InfluxReader { return m }
	wholeDay := func(m *mockReader) repository.InfluxReader { return fullDayReader{m} }
	noSeeds := func(m *mockReader) repository.InfluxReader { return noSeedReader{m} }

	byType := map[int16]int{}
	differsWithoutSeeds := false
	for _, end := range []time.Time{now, now.Add(-17 * time.Minute), now.Add(-41 * time.Minute), now.Add(-73*time.Minute - 20*time.Second)} {
		got, want := run(lastCounts, end), run(wholeDay, end)
		if i, differ := firstDifference(got.events, want.events); differ {
			t.Errorf("batch ending %v: event %d of %d = %+v; want %+v of the whole day read", end, i, len(got.events), rowAt(got.events, i), rowAt(want.events, i))
		}
		if i, differ := firstDifference(got.anomalies, want.anomalies); differ {
			t.Errorf("batch ending %v: anomaly %d of %d = %+v; want %+v of the whole day read", end, i, len(got.anomalies), rowAt(got.anomalies, i), rowAt(want.anomalies, i))
		}
		for _, e := range want.events {
			byType[e.EventTypeID]++
		}
		without := run(noSeeds, end)
		differsWithoutSeeds = differsWithoutSeeds || !reflect.DeepEqual(without.events, want.events)
	}
	for _, eventType := range []int16{unexpectedClassEventTypeID, zoneOccupancyEventTypeID, suddenCrowdEventTypeID} {
		if byType[eventType] == 0 {
			t.Errorf("no events of type %d; the counts do not exercise every rule (%v)", eventType, byType)
		}
	}
	if !differsWithoutSeeds {
		t.Error("the results without the last counts before the batch are the same; the counts do not exercise them")
	}
}
