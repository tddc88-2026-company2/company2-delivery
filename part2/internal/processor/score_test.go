package processor

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// severity is the severity that Part 3 shows for a score (severityLabel).
func severity(score float64) string {
	switch {
	case score >= 1:
		return "High"
	case score >= 0.75:
		return "Medium"
	default:
		return "Low"
	}
}

func percentiles(p50, p95, p99 float64) *domain.BaselineStatistics {
	return &domain.BaselineStatistics{P50: p50, P95: p95, P99: p99}
}

// The score is 0.5 at the threshold, 0.75 half a scale above it and 1
// from one scale above it. The scale is the distance from P50 to the threshold,
// and at least 25 % of the threshold.
func TestContinuousScore(t *testing.T) {
	tests := []struct {
		name             string
		value, threshold float64
		baseline         *domain.BaselineStatistics
		want             float64
	}{
		{"at the threshold", 0.6, 0.6, percentiles(0.3, 0.6, 1), 0.5},
		{"below the threshold", 0.5, 0.6, percentiles(0.3, 0.6, 1), 0.5},
		{"a third of the scale", 0.7, 0.6, percentiles(0.3, 0.6, 1), 0.5 + 0.5/3},
		{"half the scale", 0.75, 0.6, percentiles(0.3, 0.6, 1), 0.75},
		{"one scale", 0.9, 0.6, percentiles(0.3, 0.6, 1), 1},
		{"far above", 9, 0.6, percentiles(0.3, 0.6, 1), 1},
		{"equal percentiles use 25 % of the threshold", 110, 100, percentiles(100, 100, 100), 0.7},
		{"equal percentiles reach Medium", 115, 100, percentiles(100, 100, 100), 0.8},
		{"equal percentiles reach High at 125 %", 125, 100, percentiles(100, 100, 100), 1},
		{"threshold below P50 uses the minimum scale", 55, 50, percentiles(80, 100, 120), 0.5 + 0.5*5/12.5},
		{"the P99 as threshold is not High by itself", 110, 100, percentiles(50, 80, 100), 0.6},
		{"no baseline uses the minimum scale", 0.32, 0.30, nil, 0.5 + 0.5*0.02/0.075},
		{"no baseline reaches High", 0.375, 0.30, nil, 1},
		{"a P50 that is not a number is ignored", 110, 100, percentiles(math.NaN(), 100, 100), 0.7},
		{"an infinite P50 is ignored", 110, 100, percentiles(math.Inf(-1), 100, 100), 0.7},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := continuousScore(tc.value, tc.threshold, tc.baseline); math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("continuousScore(%v, %v) = %v; want %v", tc.value, tc.threshold, got, tc.want)
			}
		})
	}
}

// Whatever the inputs are, the score is a number in 0.5..1.
func TestScoreStaysInRangeForAnyInput(t *testing.T) {
	values := []float64{0, 1e-12, 0.5, 1, 3, 180, 360, -1, math.MaxFloat64, -math.MaxFloat64, math.NaN(), math.Inf(1), math.Inf(-1)}
	for _, value := range values {
		for _, threshold := range values {
			scores := map[string]float64{
				"direction":           directionScore(value, threshold),
				"continuous, no base": continuousScore(value, threshold, nil),
				"count, no base":      countScore(value, threshold, nil),
			}
			for _, p50 := range values {
				stats := percentiles(p50, p50, p50)
				scores[fmt.Sprintf("continuous, P50 %v", p50)] = continuousScore(value, threshold, stats)
				scores[fmt.Sprintf("count, P50 %v", p50)] = countScore(value, threshold, stats)
			}
			for name, got := range scores {
				if !(got >= 0.5 && got <= 1) {
					t.Errorf("%s: score of %v against %v = %v; want 0.5..1", name, value, threshold, got)
				}
			}
		}
	}
}

// A value that is not above its threshold is never scored above 0.5.
func TestScoreIsLowestAtOrBelowTheThreshold(t *testing.T) {
	for _, threshold := range []float64{0, 1, 100, 200, math.NaN(), math.Inf(1)} {
		for _, value := range []float64{0, 1, 100, math.NaN()} {
			if value > threshold {
				continue
			}
			for name, got := range map[string]float64{
				"continuous": continuousScore(value, threshold, percentiles(1, 2, 3)),
				"count":      countScore(value, threshold, percentiles(1, 2, 3)),
				"direction":  directionScore(value, threshold),
			} {
				if got != 0.5 {
					t.Errorf("%s: score of %v against %v = %v; want 0.5", name, value, threshold, got)
				}
			}
		}
	}
}

// A threshold of 0 has no scale, so anything above it is as far above normal as
// can be said.
func TestScoreAboveAThresholdWithoutScaleIsHigh(t *testing.T) {
	if got := continuousScore(1, 0, percentiles(0, 0, 0)); got != 1 {
		t.Errorf("score = %v; want 1", got)
	}
}

// The minimum scale of a count is 3, so with the threshold 1 the counts
// 2, 3 and 4 are Low, Medium and High, also without history.
func TestCountScore(t *testing.T) {
	for value, want := range map[float64]string{2: "Low", 3: "Medium", 4: "High", 5: "High"} {
		for name, stats := range map[string]*domain.BaselineStatistics{
			"seeded":      percentiles(1, 1, 1),
			"no baseline": nil,
		} {
			if got := severity(countScore(value, 1, stats)); got != want {
				t.Errorf("%s: count %v above 1 is %s; want %s", name, value, got, want)
			}
		}
	}
	// A wide history widens the scale: 20 is 15 above P50.
	if got := countScore(27, 20, percentiles(5, 15, 20)); math.Abs(got-(0.5+0.5*7.0/15)) > 1e-9 {
		t.Errorf("score = %v; want a scale of 15", got)
	}
}

// A deviation is at most 180 degrees, so the scale is 80 % of what is
// left above the threshold and High can be reached below 180.
func TestDirectionScore(t *testing.T) {
	tests := []struct {
		name                 string
		deviation, threshold float64
		want                 string
	}{
		{"just above", 61, 60, "Low"},
		{"under half", 100, 60, "Low"},
		{"over half", 120, 60, "Medium"},
		{"High below 180", 156, 60, "High"},
		{"a wide usual spread reaches High", 180, 170, "High"},
		{"a threshold near 180 still reaches High at 180", 180, 178.9, "High"},
		{"at 179.5 the smallest scale makes 180 Medium", 180, 179.5, "Medium"},
		{"at 180 nothing is above", 180, 180, "Low"},
		{"a user's limit above 180 is never above", 180, 200, "Low"},
		{"a user's limit that is not a number", 180, math.NaN(), "Low"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := severity(directionScore(tc.deviation, tc.threshold)); got != tc.want {
				t.Errorf("deviation %v above %v is %s; want %s", tc.deviation, tc.threshold, got, tc.want)
			}
		})
	}
	// A larger deviation never scores lower.
	last := 0.0
	for d := 60.0; d <= 180; d++ {
		got := directionScore(d, 60)
		if got < last {
			t.Fatalf("score falls at %v: %v after %v", d, got, last)
		}
		last = got
	}
}

// For every rule that compares a value with a baseline, Low, Medium and
// High are reachable at the rule's own threshold, also when P99 is the
// threshold (then the score used to be 1 for every anomaly).
func TestEveryBaselineRuleReachesAllSeverities(t *testing.T) {
	stats := domain.BaselineStatistics{P50: 10, P95: 20, P99: 40}
	mean, length := 0.0, 0.9
	direction := domain.BaselineStatistics{P50: 10, P95: 20, P99: 40, MeanDirection: &mean, ResultantLength: &length}
	rules := []struct {
		rule  Rule
		class string
		stats domain.BaselineStatistics
	}{
		{ZoneDwellRule{}, "human", stats},
		{DwellRule{}, "human", stats},
		{AfterHoursLoiteringRule{}, "human", stats},
		{FastMovementRule{}, "human", stats},
		{SuddenMovementRule{}, "human", stats},
		{DirectionChangeRule{}, "human", stats},
		{CollisionBrakingRule{}, "human", stats},
		{UnusualDirectionRule{}, "human", direction},
	}
	for _, r := range rules {
		threshold, _, ok := r.rule.ThresholdFor(r.class, r.stats)
		if !ok {
			t.Fatalf("%s: no threshold", r.rule.Name())
		}
		seen := map[string]bool{}
		for v := threshold + 0.01; v <= 180; v += 0.5 {
			seen[severity(r.rule.Score(v, threshold, &r.stats))] = true
		}
		for _, level := range []string{"Low", "Medium", "High"} {
			if !seen[level] {
				t.Errorf("%s: no value gives %s at threshold %v", r.rule.Name(), level, threshold)
			}
		}
	}
	// The count rules do not implement Rule: occupancy and crowd decrease use
	// the P99, and group movement the P90, with the same function.
	seen := map[string]bool{}
	for count := 11.0; count <= 30; count++ {
		seen[severity(countScore(count, 10, percentiles(4, 8, 10)))] = true
	}
	if len(seen) != 3 {
		t.Errorf("counts reach %v; want all three severities", seen)
	}
}

// The score is measured from the threshold that was applied, so the same
// value scores higher under a user's lower threshold and lower under a higher
// one. In dwellCycle the stored baseline has P50 20 and P99 about 29.8.
func TestScoreUsesTheThresholdOfAUsersRule(t *testing.T) {
	scoreWith := func(rule *domain.ThresholdOverride) domain.AnomalyRecord {
		writer := newRuleWriter(rule)
		dwellCycle(t, writer)
		if len(writer.anomalies) != 1 {
			t.Fatalf("%d anomalies; want 1", len(writer.anomalies))
		}
		return writer.anomalies[0]
	}
	stored := newRuleWriter(nil)
	dwellCycle(t, stored)
	stats := stored.baselines[0].Statistics

	def := scoreWith(nil)
	// value 100 is far above the learned threshold of about 30.
	if severity(def.Score) != "High" {
		t.Errorf("default threshold: score %v; want High", def.Score)
	}
	same := scoreWith(valueRule(*def.ThresholdValue))
	if same.Score != def.Score || same.ThresholdSource != domain.OverrideDefault {
		t.Errorf("a rule at the default threshold: score %v, source %q; want %v and default", same.Score, same.ThresholdSource, def.Score)
	}
	above := scoreWith(valueRule(95))
	want := continuousScore(100, 95, &stats)
	if above.Score != want || severity(above.Score) != "Low" {
		t.Errorf("a rule above the default threshold: score %v; want %v (Low)", above.Score, want)
	}
	if above.ScoreMethod != "percentile" {
		t.Errorf("score method = %q; want percentile", above.ScoreMethod)
	}
	below := scoreWith(valueRule(10))
	if severity(below.Score) != "High" || *below.ThresholdValue != 10 {
		t.Errorf("a rule below the default threshold: score %v at %v; want High at 10", below.Score, *below.ThresholdValue)
	}
}

// Without a baseline the score is the distance to the user's own limit,
// so a track just above it is Low and one well above it High.
func TestScoreOfAUsersLimitWithoutABaseline(t *testing.T) {
	for limit, want := range map[float64]string{95: "Low", 85: "Medium", 50: "High"} {
		writer := newTrackCycle(t, valueRule(limit)) // the track is 100 s
		if len(writer.anomalies) != 1 {
			t.Fatalf("%d anomalies with limit %v; want 1", len(writer.anomalies), limit)
		}
		a := writer.anomalies[0]
		if severity(a.Score) != want || a.ScoreMethod != userLimitScoreMethod || a.BaselineID != "" {
			t.Errorf("limit %v: score %v (%s), method %q; want %s and user_limit without a baseline",
				limit, a.Score, severity(a.Score), a.ScoreMethod, want)
		}
	}
}

// A fast occupancy rise is scored by its distance to the P99.
func TestZoneOccupancySeverity(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	for count, want := range map[int]string{6: "Low", 7: "Medium", 8: "High"} {
		const zoneID = "33333333-3333-3333-3333-3333333333c1"
		counts := []repository.ZoneObjectCount{
			{ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 3, Time: now.Add(-10 * time.Minute)},
			{ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: count, Time: now.Add(-time.Minute)},
		}
		// P99 5 and P50 2.5: the scale is the minimum of 3.
		writer, proc, _ := occupancyTestScenario(now, 5, counts...)
		if err := proc.runUnusualZoneOccupancy(context.Background(), now.Add(-5*time.Minute), now); err != nil {
			t.Fatal(err)
		}
		if len(writer.anomalies) != 1 || severity(writer.anomalies[0].Score) != want {
			t.Errorf("count %d: anomalies = %+v; want one %s", count, writer.anomalies, want)
		}
	}
}

// Group movement with the seeded P90 = 1 (no groups in history) gives
// Low for 2 tracks, Medium for 3 and High for 4.
func TestSuddenGroupMovementSeverityWithTheSeededP90(t *testing.T) {
	for tracks, want := range map[int]string{2: "Low", 3: "Medium", 4: "High"} {
		anomaly := groupAnomaly(t, tracks, nil)
		if severity(anomaly.Score) != want || anomaly.ScoreMethod != "percentile" {
			t.Errorf("%d tracks: score %v (%s), method %q; want %s and percentile", tracks, anomaly.Score, severity(anomaly.Score), anomaly.ScoreMethod, want)
		}
	}
}

// A user's limit on the group size without a baseline is scored by the
// distance to it, not by a fixed 1.0.
func TestSuddenGroupMovementSeverityWithAUsersLimitOnly(t *testing.T) {
	for tracks, want := range map[int]string{3: "Low", 4: "Medium", 5: "High"} {
		anomaly := groupAnomaly(t, tracks, valueRule(2))
		if severity(anomaly.Score) != want || anomaly.ScoreMethod != userLimitScoreMethod || anomaly.BaselineID != "" {
			t.Errorf("%d tracks: score %v (%s), method %q; want %s and user_limit", tracks, anomaly.Score, severity(anomaly.Score), anomaly.ScoreMethod, want)
		}
	}
}

// groupAnomaly writes the anomaly of a burst of tracks with the seeded group
// baseline (P50 = P90 = P99 = 1), or with a user's limit and no baseline.
func groupAnomaly(t *testing.T, tracks int, limit *domain.ThresholdOverride) domain.AnomalyRecord {
	t.Helper()
	_, zoneVerID, _, _, zones := groupTestZones()
	writer := newRuleWriter(limit)
	writer.zoneVersions = zones
	proc := New(&mockReader{}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	ids := make([]string, tracks)
	for i := range ids {
		ids[i] = fmt.Sprintf("t%d", i)
	}
	burst := suddenGroupWindowMatch{start: collisionTime, end: collisionTime, count: tracks, tracks: ids, accelThreshold: 2}
	gk := suddenGroupKey{channel: "1", zoneVersionID: zoneVerID, objectType: "human"}
	if limit == nil {
		seedGroupBaselines(t, writer.mockWriter, zoneVerID, "human", 2, 1, 1)
	}
	if err := proc.persistSuddenGroupBurst(context.Background(), gk, burst, collisionTime, collisionNow, map[suddenBaselineCacheKey]cachedSuddenBaseline{}); err != nil {
		t.Fatal(err)
	}
	_, anomalies := groupEventsAndAnomalies(writer.mockWriter)
	if len(anomalies) != 1 {
		t.Fatalf("%d tracks: %d anomalies; want 1", tracks, len(anomalies))
	}
	return anomalies[0]
}

// scaledCarHistory is brakingHistory for a Car times 10: P50 55 and P99 99.1.
func scaledCarHistory() []repository.TrackAcceleration {
	history := brakingHistory("Car")
	for i := range history {
		history[i].Acceleration *= 10
	}
	return history
}

// collisionScores runs a meeting of a Car and a Human braking at carValue and
// humanValue, and returns the anomaly and its event. The Human's baseline has
// P50 5.5 and P99 9.91.
func collisionScores(t *testing.T, carHistory []repository.TrackAcceleration, carValue, humanValue float64) (domain.AnomalyRecord, domain.EventRecord) {
	t.Helper()
	writer := runCollisionCycle(t, &mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -carValue, 0), braking("Human", "h1", -humanValue, -time.Second)},
		accelHistory:  append(brakingHistory("Human"), carHistory...),
	})
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one", writer.anomalies)
	}
	return writer.anomalies[0], collisionEvents(writer)[0]
}

// When both sides exceed their threshold, the higher score fills the
// collision: the side furthest above its own normal. The Car's history is 91 to
// 100, P50 95.5 and P99 99.91, so its scale is the minimum of 24.98. At 115 it
// is 0.60 scales above, and the Human's 11.8 is 0.43 scales above, although the
// Human's braking is further above its threshold by ratio (1.19 against 1.15).
func TestCollisionIsFilledByTheHigherScore(t *testing.T) {
	carHistory := brakingHistory("Car")
	for i := range carHistory {
		carHistory[i].Acceleration -= 90
	}
	anomaly, event := collisionScores(t, carHistory, 115, 11.8)
	if anomaly.ObjectType != "car" || event.TrackID != "c1" || severity(anomaly.Score) != "Medium" {
		t.Errorf("filled from %s %s with score %v; want the car with Medium", anomaly.ObjectType, event.TrackID, anomaly.Score)
	}
	// 101 is 0.04 scales above, so the Human's 11.8 fills it.
	anomaly, event = collisionScores(t, carHistory, 101, 11.8)
	if anomaly.ObjectType != "human" || event.TrackID != "h1" || severity(anomaly.Score) != "Low" {
		t.Errorf("filled from %s %s with score %v; want the human with Low", anomaly.ObjectType, event.TrackID, anomaly.Score)
	}
}

// The score is capped at 1, so two sides beyond their scale tie, and the
// one further above its own threshold by ratio fills the collision.
func TestCollisionTieAtTheCapGoesToTheLargerRatio(t *testing.T) {
	anomaly, _ := collisionScores(t, scaledCarHistory(), 300, 20) // 3.03 and 2.02 times the threshold
	if anomaly.Score != 1 || anomaly.ObjectType != "car" {
		t.Errorf("anomaly = %+v; want the car, at score 1", anomaly)
	}
	anomaly, _ = collisionScores(t, scaledCarHistory(), 200, 30) // 2.02 and 3.03 times
	if anomaly.Score != 1 || anomaly.ObjectType != "human" {
		t.Errorf("anomaly = %+v; want the human, at score 1", anomaly)
	}
}

// A side that does not exceed never fills an anomaly, however the scores
// compare, and the explanation still names the side that did.
func TestCollisionIsFilledByTheSideThatExceeds(t *testing.T) {
	anomaly, event := collisionScores(t, scaledCarHistory(), 90, 10) // the car is below its P99 of 99.1
	if anomaly.ObjectType != "human" || event.TrackID != "h1" || !strings.Contains(anomaly.Explanation, "h1") {
		t.Errorf("anomaly = %+v; want it filled from the human", anomaly)
	}
}

// A collision flagged by a user's limit without a baseline is scored by
// the distance to the limit: 12 is 0.8 of the minimum scale (2.5) above 10.
func TestCollisionScoreOfAUsersLimitWithoutABaseline(t *testing.T) {
	writer := newRuleWriter(valueRule(10))
	proc := New(&mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -12, 0)},
	}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.anomalies) != 1 || math.Abs(writer.anomalies[0].Score-0.9) > 1e-9 {
		t.Errorf("anomalies = %+v; want one with score 0.9 (Medium)", writer.anomalies)
	}
}

// A side flagged by a user's limit only fills the
// collision when it is further above its normal than a side with a baseline.
// The user's limit of 10 applies to both. The Car has no baseline, so its 13 is
// 1.2 minimum scales (2.5) above the limit: High. The Human's baseline has P50
// 5.5, so its 10.2 is 0.04 scales (4.5) above: Low. The Human still fills the
// collision when the Car is the one nearer its limit.
func TestCollisionAUserLimitSideCanOutscoreABaselineSide(t *testing.T) {
	run := func(carValue float64) (domain.AnomalyRecord, domain.EventRecord) {
		t.Helper()
		writer := newRuleWriter(valueRule(10))
		proc := New(&mockReader{
			nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
			accelerations: []repository.TrackAcceleration{braking("Car", "c1", -carValue, 0), braking("Human", "h1", -10.2, -time.Second)},
			accelHistory:  brakingHistory("Human"),
		}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
		proc.now = func() time.Time { return collisionNow }
		proc.rules = []Rule{CollisionBrakingRule{}}
		if err := proc.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(writer.anomalies) != 1 {
			t.Fatalf("anomalies = %+v; want one", writer.anomalies)
		}
		return writer.anomalies[0], collisionEvents(writer.mockWriter)[0]
	}
	anomaly, event := run(13)
	if anomaly.ObjectType != "car" || event.TrackID != "c1" || anomaly.ScoreMethod != userLimitScoreMethod || severity(anomaly.Score) != "High" {
		t.Errorf("filled from %s %s (%s) with score %v; want the car's user_limit High", anomaly.ObjectType, event.TrackID, anomaly.ScoreMethod, anomaly.Score)
	}
	if len(event.BaselineIDs) != 1 {
		t.Errorf("event baselines = %v; want the Human's", event.BaselineIDs)
	}
	anomaly, event = run(10.05) // 0.02 scales above
	if anomaly.ObjectType != "human" || event.TrackID != "h1" || anomaly.BaselineID == "" || severity(anomaly.Score) != "Low" {
		t.Errorf("filled from %s %s with score %v; want the human's baseline Low", anomaly.ObjectType, event.TrackID, anomaly.Score)
	}
}

// Crowd disappearance is scored by its distance to the P99, also when a
// later, larger decrease updates the anomaly.
func TestSuddenCrowdDisappearanceSeverity(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	// P99 5 and P50 2.5: the scale is the minimum of 3.
	for decrease, want := range map[int]string{6: "Low", 7: "Medium", 8: "High"} {
		writer := &mockWriter{zoneVersions: zones}
		seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5)
		proc := New(&mockReader{zoneCounts: []repository.ZoneObjectCount{
			{EventID: "a", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15, Time: now.Add(-40 * time.Second)},
			{EventID: "b", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15 - decrease, Time: now.Add(-30 * time.Second)},
		}}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
		proc.now = func() time.Time { return now }
		if err := proc.runSuddenCrowdDisappearance(context.Background(), now.Add(-5*time.Minute), now); err != nil {
			t.Fatal(err)
		}
		if len(writer.anomalies) != 1 || severity(writer.anomalies[0].Score) != want {
			t.Errorf("decrease %d: anomalies = %+v; want one %s", decrease, writer.anomalies, want)
		}
	}
	// Dropping 6 and then 7 or 8 within the window updates the one anomaly
	// from Low to Medium or High.
	for decrease, want := range map[int]string{7: "Medium", 8: "High"} {
		writer := &mockWriter{zoneVersions: zones}
		seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5)
		proc := New(&mockReader{zoneCounts: []repository.ZoneObjectCount{
			{EventID: "a", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15, Time: now.Add(-40 * time.Second)},
			{EventID: "b", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 9, Time: now.Add(-35 * time.Second)},
			{EventID: "c", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15 - decrease, Time: now.Add(-30 * time.Second)},
		}}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
		proc.now = func() time.Time { return now }
		if err := proc.runSuddenCrowdDisappearance(context.Background(), now.Add(-5*time.Minute), now); err != nil {
			t.Fatal(err)
		}
		if len(writer.anomalies) != 1 || writer.anomalies[0].ObservedValue != float64(decrease) ||
			severity(writer.anomalies[0].Score) != want {
			t.Errorf("6 then %d: anomalies = %+v; want one with decrease %d, %s", decrease, writer.anomalies, decrease, want)
		}
	}
}
