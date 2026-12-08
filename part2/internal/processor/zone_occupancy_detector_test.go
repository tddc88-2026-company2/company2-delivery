package processor

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

func occupancyTestScenario(now time.Time, p99 float64, counts ...repository.ZoneObjectCount) (*mockWriter, *Processor, string) {
	const (
		zoneID    = "33333333-3333-3333-3333-3333333333c1"
		zoneVerID = "44444444-4444-4444-4444-4444444444c2"
	)
	zones := []domain.ZoneVersion{
		{
			ZoneVersionID: zoneVerID,
			ZoneID:        zoneID,
			VersionNumber: 1,
			ValidFrom:     now.AddDate(0, -1, 0),
			Polygon:       []geometry.Position{{X: 0, Y: 0}, {X: 0.8, Y: 0}, {X: 0.8, Y: 0.8}, {X: 0, Y: 0.8}},
		},
	}
	writer := &mockWriter{zoneVersions: zones}
	var baselineID string
	if p99 >= 0 {
		weekday := ISOWeekday(now.In(time.UTC))
		slot := TimeSlot(now.In(time.UTC))
		zv := zoneVerID
		validIntervals := int64(1)
		id, err := writer.WriteBaseline(context.Background(), domain.BaselineRecord{
			CameraID:           "camera",
			ChannelID:          "1",
			ZoneVersionID:      &zv,
			ObjectType:         "human",
			EventTypeID:        zoneOccupancyEventTypeID,
			MetricName:         zoneOccupancyMetricName,
			Unit:               zoneOccupancyUnit,
			Weekday:            weekday,
			TimeSlot:           slot,
			Timezone:           "UTC",
			BufferMinutes:      60,
			SampleCount:        30,
			ValidIntervalCount: &validIntervals,
			Statistics: domain.BaselineStatistics{
				Avg: p99 / 2, P50: p99 / 2, P95: p99 * 0.9, P99: p99, Min: 0, Max: p99 * 1.5,
			},
			CalculationVersion: "v1",
			ComputedAt:         now,
			ValidFrom:          now.AddDate(0, -1, 0),
		})
		if err != nil {
			panic(err)
		}
		baselineID = id
	}
	reader := &mockReader{zoneCounts: counts}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	return writer, proc, baselineID
}

// Requirement: U2-20-01, U2-20-03, U2-20-04, U2-20-05
// When zone occupancy increases above the historical P99 threshold (> 0),
// an unusual zone occupancy anomaly is recorded with all required attributes and metrics.
func TestU2_20_03_U2_20_04_U2_20_05_RecordsAnomalyWhenOccupancyExceedsP99(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const (
		zoneID    = "33333333-3333-3333-3333-3333333333c1"
		zoneVerID = "44444444-4444-4444-4444-4444444444c2"
	)
	writer, proc, seededBaselineID := occupancyTestScenario(now, 5.0,
		// Prior count 3 sits before the observation window to establish state (slot 24)
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 3, Time: start.Add(-10 * time.Second)},
		// Increases 3 -> 8 (> P99 5.0) in window (slot 24)
		repository.ZoneObjectCount{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 8, Time: now.Add(-30 * time.Second)},
	)
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("got %d events and %d anomalies; want 1 of each", len(writer.events), len(writer.anomalies))
	}
	e, a := writer.events[0], writer.anomalies[0]
	if !e.IsAnomaly || e.EventTypeID != zoneOccupancyEventTypeID || *e.ZoneVersionID != zoneVerID || e.Attributes["occupancy_count"] != 8 {
		t.Errorf("event = %+v; want anomaly event of type %d for count 8", e, zoneOccupancyEventTypeID)
	}
	if a.BaselineID != seededBaselineID || len(e.BaselineIDs) != 1 || e.BaselineIDs[0] != seededBaselineID {
		t.Errorf("baseline reference mismatch: a.BaselineID=%q e.BaselineIDs=%v want %q", a.BaselineID, e.BaselineIDs, seededBaselineID)
	}
	if a.AnomalyType != zoneOccupancyAnomalyType || a.ObservedValue != 8.0 || *a.ThresholdValue != 5.0 || !strings.Contains(a.Explanation, "reached 8 objects") {
		t.Errorf("anomaly = %+v; want type %s, observed 8, threshold 5.0", a, zoneOccupancyAnomalyType)
	}
}

// Requirement: U2-20-04
// When occupancy decreases (e.g. 10 -> 8 -> 6), no anomaly is triggered,
// even if values remain above the historical P99 threshold.
func TestU2_20_04_DecreasingCountDoesNotTriggerAnomaly(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	writer, proc, _ := occupancyTestScenario(now, 5.0,
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 10, Time: now.Add(-40 * time.Second)},
		repository.ZoneObjectCount{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 8, Time: now.Add(-30 * time.Second)},
		repository.ZoneObjectCount{EventID: "c3", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 6, Time: now.Add(-20 * time.Second)},
	)
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if len(writer.anomalies) != 1 || writer.anomalies[0].ObservedValue != 10.0 {
		t.Fatalf("got %d anomalies; want 1 for the initial count of 10", len(writer.anomalies))
	}
}

// Requirement: U2-20-04
// When count increases but remains <= P99, normal event is recorded with is_anomaly = false.
// When count exceeds P99 (e.g. 11 > 10.0), an anomaly is triggered.
func TestU2_20_04_NormalEventWhenCountBelowOrEqualP99(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	writer, proc, _ := occupancyTestScenario(now, 10.0,
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 4, Time: now.Add(-40 * time.Second)},
		repository.ZoneObjectCount{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 10, Time: now.Add(-30 * time.Second)},
		repository.ZoneObjectCount{EventID: "c3", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 11, Time: now.Add(-20 * time.Second)},
	)
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if len(writer.events) != 3 {
		t.Fatalf("got %d events; want 3", len(writer.events))
	}
	if writer.events[0].IsAnomaly || writer.events[1].IsAnomaly || !writer.events[2].IsAnomaly {
		t.Errorf("unexpected event anomaly flags: [0]=%v [1]=%v [2]=%v; want false, false, true",
			writer.events[0].IsAnomaly, writer.events[1].IsAnomaly, writer.events[2].IsAnomaly)
	}
	if len(writer.anomalies) != 1 || writer.anomalies[0].ObservedValue != 11.0 {
		t.Errorf("got %d anomalies; want 1 with observed 11.0", len(writer.anomalies))
	}
}

// Requirement: U2-20-04
// When P99 threshold is 0, unusual zone occupancy detector ignores it
// (cases where P99 == 0 are handled by unexpected_object_class_in_zone under T2-22).
func TestU2_20_04_ZeroBaselineIgnored(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	writer, proc, _ := occupancyTestScenario(now, 0.0,
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 2, Time: now.Add(-30 * time.Second)},
	)
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if len(writer.anomalies) != 0 || len(writer.events) != 0 {
		t.Errorf("got %d anomalies and %d events; want 0 (P99==0 handled by T2-22)", len(writer.anomalies), len(writer.events))
	}
}

// A P99 below 1 means the class is usually not in the zone: its entry is
// T2-22's, and T2-20 judges only a P99 of 1 or more.
func TestU2_20_04_BaselineBelowOneIsLeftToUnexpectedClass(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	for _, tc := range []struct {
		p99  float64
		want int
	}{{0.5, 0}, {0.99, 0}, {1, 1}} {
		t.Run(fmt.Sprint(tc.p99), func(t *testing.T) {
			writer, proc, _ := occupancyTestScenario(now, tc.p99,
				repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 2, Time: now.Add(-30 * time.Second)},
			)
			if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
				t.Fatalf("runUnusualZoneOccupancy: %v", err)
			}
			if len(writer.anomalies) != tc.want {
				t.Errorf("P99 %v: %d anomalies; want %d", tc.p99, len(writer.anomalies), tc.want)
			}
		})
	}
}

func TestU2_20_04_ZeroBaselineWithUserValueRule(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	writer, proc, _ := occupancyTestScenario(now, 0.0,
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 4, Time: now.Add(-60 * time.Second)},
		repository.ZoneObjectCount{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 10, Time: now.Add(-30 * time.Second)},
	)
	rw := newRuleWriter(valueRule(3))
	rw.mockWriter = writer
	proc.writer = rw
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies, want 1 (rise from 0 skipped for T2-22, 4->10 flagged)", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ObservedValue != 10 || a.ThresholdSource != "value" || a.ThresholdValue == nil || *a.ThresholdValue != 3.0 ||
		a.DefaultThreshold == nil || *a.DefaultThreshold != 0.0 || a.ScoreMethod == userLimitScoreMethod || a.BaselineID == "" {
		t.Errorf("got observed=%v threshold_source=%q threshold_value=%v default_threshold=%v score_method=%q baseline_id=%q; want 10, value, 3, 0, non-user_limit, non-empty",
			a.ObservedValue, a.ThresholdSource, a.ThresholdValue, a.DefaultThreshold, a.ScoreMethod, a.BaselineID)
	}
}

// Requirement: U2-20-06
// When sufficient historical data or baseline is missing,
// the system shall not perform statistical anomaly assessment and record a normal event.
func TestU2_20_06_NoStatisticalAssessmentWhenBaselineMissing(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	// p99 = -1 seeds no baseline
	writer, proc, _ := occupancyTestScenario(now, -1.0,
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15, Time: now.Add(-30 * time.Second)},
	)
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if len(writer.anomalies) != 0 || len(writer.events) != 1 || writer.events[0].IsAnomaly {
		t.Errorf("got %d anomalies and %d events (isAnomaly=%v); want 0 anomalies and 1 normal event",
			len(writer.anomalies), len(writer.events), len(writer.events) > 0 && writer.events[0].IsAnomaly)
	}
}

// Regression test for batch boundary lookback:
// Prior count of 8 sitting 10 minutes before observationStart must be remembered,
// so that a drop to 6 at window start does not appear as an increase from 0.
func TestU2_20_01_LookbackAtBatchBoundaryCapturesPriorCount(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-1 * time.Hour)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	writer, proc, _ := occupancyTestScenario(now, 5.0,
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 8, Time: start.Add(-10 * time.Minute)},
		repository.ZoneObjectCount{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 6, Time: start.Add(5 * time.Minute)},
	)
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if len(writer.anomalies) != 0 {
		t.Errorf("got %d anomalies; want 0 (drop from 8 to 6 across boundary)", len(writer.anomalies))
	}
}

// Requirement: U2-20-01
// An increase is compared with the count before it, also when that count is
// hours older than the batch and only the last count before the batch is
// read for it. A count of 8 three hours, 25 hours or 30 days before
// the batch makes 6 in the batch a decrease, not an increase from 0 above the
// P99 of 5: the last count is read however old it is.
func TestU2_20_01_CountHoursBeforeTheBatchIsThePreviousCount(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-1 * time.Hour)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	for _, tc := range []struct {
		before    time.Duration
		anomalies int
	}{{3 * time.Hour, 0}, {24 * time.Hour, 0}, {25 * time.Hour, 0}, {30 * 24 * time.Hour, 0}} {
		t.Run(fmt.Sprintf("8 at %v before the batch", tc.before), func(t *testing.T) {
			writer, proc, _ := occupancyTestScenario(now, 5.0,
				repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 8, Time: start.Add(-tc.before)},
				repository.ZoneObjectCount{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 6, Time: start.Add(55 * time.Minute)},
			)
			if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
				t.Fatalf("runUnusualZoneOccupancy: %v", err)
			}
			if len(writer.events) != tc.anomalies || len(writer.anomalies) != tc.anomalies {
				t.Errorf("got %d events and %d anomalies; want %d of each", len(writer.events), len(writer.anomalies), tc.anomalies)
			}
		})
	}
}

// Requirement: U2-20-03
// ZoneVersionsInWindow is queried once per channel across multiple occupancy increases
// within the same batch tick and cached in memory.
func TestU2_20_03_ZoneVersionsInWindowIsCachedAcrossChannelEvents(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const (
		zoneID1 = "33333333-3333-3333-3333-3333333333c1"
		zoneID2 = "33333333-3333-3333-3333-3333333333c2"
	)
	writer, proc, _ := occupancyTestScenario(now, 5.0,
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID1, ObjectType: "human", Count: 6, Time: now.Add(-40 * time.Second)},
		repository.ZoneObjectCount{EventID: "c2", ChannelID: "1", ZoneID: zoneID1, ObjectType: "human", Count: 8, Time: now.Add(-30 * time.Second)},
		repository.ZoneObjectCount{EventID: "c3", ChannelID: "1", ZoneID: zoneID2, ObjectType: "human", Count: 7, Time: now.Add(-20 * time.Second)},
	)
	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if writer.zoneQueryCount != 1 {
		t.Errorf("zoneQueryCount = %d; want 1 cached query for channel 1 across 3 increases", writer.zoneQueryCount)
	}
}

// Requirement: U2-20-03, U2-20-06, U3-24-01
// Within one run the occupancy baseline of each context (zone version, class and slot) is
// read once, and its default threshold is stored once, however many increases use it.
// Each increase still gets the baseline of its own zone, class and slot: the cache never
// lets one context answer for another, nor a missing baseline for a stored one.
func TestU2_20_03_BaselineIsReadOncePerContextAndRun(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC) // Thursday
	start := now.Add(-25 * time.Minute)                    // 11:50: slots 23 and 24
	const (
		zoneA, versionA = "33333333-3333-3333-3333-3333333333a1", "44444444-4444-4444-4444-4444444444a1"
		zoneB, versionB = "33333333-3333-3333-3333-3333333333b1", "44444444-4444-4444-4444-4444444444b1"
	)
	writer := newRuleWriter(nil)
	for _, zv := range []struct{ zone, version string }{{zoneA, versionA}, {zoneB, versionB}} {
		writer.zoneVersions = append(writer.zoneVersions, domain.ZoneVersion{
			ZoneVersionID: zv.version, ZoneID: zv.zone, VersionNumber: 1, ValidFrom: now.AddDate(0, -1, 0),
		})
	}
	baseline := func(version, class string, slot int16, p99 float64) string {
		zv := version
		id, err := writer.WriteBaseline(context.Background(), domain.BaselineRecord{
			CameraID: "camera", ChannelID: "1", ZoneVersionID: &zv, ObjectType: class,
			EventTypeID: zoneOccupancyEventTypeID, MetricName: zoneOccupancyMetricName, Unit: zoneOccupancyUnit,
			Weekday: ISOWeekday(now), TimeSlot: slot, Timezone: "UTC", BufferMinutes: 60, SampleCount: 30,
			Statistics:         domain.BaselineStatistics{P95: p99, P99: p99},
			CalculationVersion: "v1", ComputedAt: now, ValidFrom: now.AddDate(0, -1, 0),
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	humanA23 := baseline(versionA, "human", 23, 10)
	humanA24 := baseline(versionA, "human", 24, 5)
	carA24 := baseline(versionA, "car", 24, 20)
	humanB24 := baseline(versionB, "human", 24, 7)
	// Zone B has no car baseline: only a user's limit could flag those increases (U2-20-06).

	count := func(id, zone, class string, n int, at time.Time) repository.ZoneObjectCount {
		return repository.ZoneObjectCount{EventID: id, ChannelID: "1", ZoneID: zone, ObjectType: class, Count: n, Time: at}
	}
	at := func(hour, minute int) time.Time { return time.Date(2026, 11, 19, hour, minute, 0, 0, time.UTC) }
	reader := &mockReader{zoneCounts: []repository.ZoneObjectCount{
		count("a-human-1", zoneA, "human", 6, at(11, 52)),
		count("a-human-2", zoneA, "human", 8, at(11, 55)),
		count("a-human-3", zoneA, "human", 9, at(12, 2)),
		count("a-human-4", zoneA, "human", 11, at(12, 5)),
		count("a-car-1", zoneA, "car", 15, at(12, 6)),
		count("b-human-1", zoneB, "human", 8, at(12, 7)),
		count("a-car-2", zoneA, "car", 21, at(12, 8)),
		count("b-car-1", zoneB, "car", 3, at(12, 9)),
		count("b-car-2", zoneB, "car", 4, at(12, 10)),
	}}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}

	if writer.latestBaselineCount != 5 {
		t.Errorf("LatestBaseline calls = %d; want 5, one per context across 9 increases", writer.latestBaselineCount)
	}
	if writer.defaultWrites != 4 {
		t.Errorf("SetDefaultThreshold calls = %d; want 4, one per stored baseline", writer.defaultWrites)
	}
	wantDefaults := map[string]float64{humanA23: 10, humanA24: 5, carA24: 20, humanB24: 7}
	for id, p99 := range wantDefaults {
		if got, ok := writer.defaults[id]; !ok || got != p99 {
			t.Errorf("default threshold of %s = %v (stored %v); want %v", id, got, ok, p99)
		}
	}

	want := map[string]struct {
		baselineID string
		anomaly    bool
	}{
		"a-human-1": {humanA23, false}, // 6 <= 10
		"a-human-2": {humanA23, false}, // 8 <= 10
		"a-human-3": {humanA24, true},  // 9 > 5
		"a-human-4": {humanA24, true},  // 11 > 5
		"a-car-1":   {carA24, false},   // 15 <= 20
		"b-human-1": {humanB24, true},  // 8 > 7
		"a-car-2":   {carA24, true},    // 21 > 20
		"b-car-1":   {"", false},       // no baseline
		"b-car-2":   {"", false},       // no baseline
	}
	if len(writer.events) != len(want) {
		t.Fatalf("got %d events; want %d", len(writer.events), len(want))
	}
	anomalies := 0
	for _, e := range writer.events {
		source, _ := e.Attributes["source_event_id"].(string)
		w, ok := want[source]
		if !ok {
			t.Errorf("unexpected event for count %q", source)
			continue
		}
		var gotBaseline string
		if len(e.BaselineIDs) == 1 {
			gotBaseline = e.BaselineIDs[0]
		}
		if gotBaseline != w.baselineID || e.IsAnomaly != w.anomaly {
			t.Errorf("count %s: baseline %q, anomaly %v; want baseline %q, anomaly %v", source, gotBaseline, e.IsAnomaly, w.baselineID, w.anomaly)
		}
		if w.anomaly {
			anomalies++
		}
	}
	if len(writer.anomalies) != anomalies {
		t.Errorf("got %d anomalies; want %d", len(writer.anomalies), anomalies)
	}
}

// An anomaly that stays in the event lookback is evaluated again in every cycle,
// but "detected and written" is logged once, when the row is inserted.
func TestUnusualZoneOccupancyLogsDetectionOnce(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 15, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	const zoneID = "33333333-3333-3333-3333-3333333333c1"
	writer, proc, _ := occupancyTestScenario(now, 5.0,
		repository.ZoneObjectCount{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 10, Time: now.Add(-30 * time.Second)},
	)
	core, logs := observer.New(zap.InfoLevel)
	proc.logger = zap.New(core)

	for cycle := 0; cycle < 2; cycle++ {
		if err := proc.runUnusualZoneOccupancy(context.Background(), start, now); err != nil {
			t.Fatalf("cycle %d: runUnusualZoneOccupancy: %v", cycle, err)
		}
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies, want 1", len(writer.anomalies))
	}
	if got := logs.FilterMessageSnippet("detected and written").Len(); got != 1 {
		t.Errorf("logged %d \"detected and written\" entries over two cycles, want 1", got)
	}
}
