package processor

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// crowdCount is one T1-18 count for the crowd test zone.
func crowdCount(zoneID, class string, n int, at time.Time) repository.ZoneObjectCount {
	return repository.ZoneObjectCount{
		EventID: "cnt-" + class + "-" + at.Format("150405.000"), ChannelID: "1", ZoneID: zoneID,
		ObjectType: class, Count: n, Time: at,
	}
}

// runCrowd evaluates the counts once and returns the writer.
func runCrowd(t *testing.T, writer repository.PostgresWriter, now time.Time, counts []repository.ZoneObjectCount) {
	t.Helper()
	proc := New(&mockReader{zoneCounts: counts}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	if err := proc.runSuddenCrowdDisappearance(context.Background(), now.Add(-5*time.Minute), now); err != nil {
		t.Fatalf("runSuddenCrowdDisappearance: %v", err)
	}
}

// Requirement: U2-21-01
// Only the part of a decrease that falls inside 20 seconds counts. The count goes
// 10 → 5 → 0 with 25 seconds between the steps, so no 20-second window holds more
// than a decrease of 5, and with P99 = 6 there is no anomaly. The same drop of 10
// within 5 seconds is an anomaly.
func TestU2_21_01_DecreaseSpreadOverMoreThan20sIsNotAdded(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	zoneID, zoneVerID, zones := crowdTestZones(now)

	t.Run("10 to 0 over 25 seconds", func(t *testing.T) {
		writer := &mockWriter{zoneVersions: zones}
		seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 6)
		runCrowd(t, writer, now, []repository.ZoneObjectCount{
			crowdCount(zoneID, "human", 10, now.Add(-90*time.Second)),
			crowdCount(zoneID, "human", 5, now.Add(-65*time.Second)),
			crowdCount(zoneID, "human", 0, now.Add(-40*time.Second)),
		})
		if len(writer.anomalies) != 0 {
			t.Errorf("anomalies = %+v; want none, no 20 s window decreases by more than 5", writer.anomalies)
		}
	})
	t.Run("control: 10 to 0 within 5 seconds", func(t *testing.T) {
		writer := &mockWriter{zoneVersions: zones}
		seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 6)
		runCrowd(t, writer, now, []repository.ZoneObjectCount{
			crowdCount(zoneID, "human", 10, now.Add(-90*time.Second)),
			crowdCount(zoneID, "human", 5, now.Add(-45*time.Second)),
			crowdCount(zoneID, "human", 0, now.Add(-40*time.Second)),
		})
		if len(writer.anomalies) != 1 || writer.anomalies[0].ObservedValue != 10 {
			t.Errorf("anomalies = %+v; want one with decrease 10", writer.anomalies)
		}
	})
}

// Requirement: U2-21-01
// Counts are kept per class. Humans leaving a zone at the same time as cars arrive in
// it is a decrease for humans only; the cars do not hide it, and the humans do not
// make a decrease for cars.
func TestU2_21_01_ClassesAreCountedSeparately(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	writer := &mockWriter{zoneVersions: zones}
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5)
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "car", 5)

	runCrowd(t, writer, now, []repository.ZoneObjectCount{
		crowdCount(zoneID, "Human", 10, now.Add(-90*time.Second)),
		crowdCount(zoneID, "Car", 0, now.Add(-90*time.Second)),
		crowdCount(zoneID, "Car", 10, now.Add(-42*time.Second)),
		crowdCount(zoneID, "Human", 0, now.Add(-40*time.Second)),
	})

	if len(writer.anomalies) != 1 || writer.anomalies[0].ObjectType != "human" {
		t.Errorf("anomalies = %+v; want one for humans only", writer.anomalies)
	}
}

// Requirement: U2-21-02
// The baseline is the P99 of the largest 20-second decrease in each historical 30-minute
// interval. Five weeks at the same weekday and time have largest decreases 2, 2, 2, 2
// and 10, so P99 is 2 + 0.96 × 8 = 9.68 (linear interpolation). The many intervals without
// any decrease are left out, so the sample count is 5.
func TestU2_21_02_P99OfLargestDecreasePerInterval(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	var history []repository.ZoneObjectCount
	for week, decrease := range []int{2, 2, 2, 2, 10} {
		at := now.AddDate(0, 0, -7*(week+1)).Add(5 * time.Minute)
		history = append(history,
			crowdCount(zoneID, "human", 20, at),
			crowdCount(zoneID, "human", 20-decrease, at.Add(5*time.Second)))
	}

	writer := &mockWriter{zoneVersions: zones}
	zones[0].ValidFrom = now.AddDate(0, -3, 0)
	proc := New(&mockReader{zoneCounts: history}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	var recs []domain.BaselineRecord
	if err := proc.appendSuddenCrowdDisappearanceBaselines(context.Background(), now, now.AddDate(0, 0, -42), now, false, &recs); err != nil {
		t.Fatal(err)
	}

	found := findZoneBaseline(t, recs, zoneVerID, "human", now.AddDate(0, 0, -7).Add(5*time.Minute))
	if found.SampleCount != 5 || math.Abs(found.Statistics.P99-9.68) > 1e-9 {
		t.Errorf("baseline = sample count %d, P99 %v; want 5 and 9.68", found.SampleCount, found.Statistics.P99)
	}
}

// findZoneBaseline returns the baseline for the zone version and class at the weekday and
// time slot of at, and fails the test if there is none.
func findZoneBaseline(t *testing.T, recs []domain.BaselineRecord, zoneVerID, objectType string, at time.Time) domain.BaselineRecord {
	t.Helper()
	for _, r := range recs {
		if r.ZoneVersionID != nil && *r.ZoneVersionID == zoneVerID && r.ObjectType == objectType &&
			r.Weekday == ISOWeekday(at) && r.TimeSlot == TimeSlot(at) {
			return r
		}
	}
	t.Fatalf("no baseline for weekday %d slot %d among %d records", ISOWeekday(at), TimeSlot(at), len(recs))
	return domain.BaselineRecord{}
}

// Requirement: U2-21-04
// The processor reruns the last hour every minute. A rerun over the same counts adds
// no new event or anomaly.
func TestU2_21_04_RerunAddsNothing(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	writer := &mockWriter{zoneVersions: zones}
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5)
	counts := []repository.ZoneObjectCount{
		crowdCount(zoneID, "human", 15, now.Add(-90*time.Second)),
		crowdCount(zoneID, "human", 2, now.Add(-40*time.Second)),
	}

	runCrowd(t, writer, now, counts)
	runCrowd(t, writer, now.Add(time.Minute), counts)

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Errorf("after rerun: events = %d, anomalies = %d; want 1 and 1", len(writer.events), len(writer.anomalies))
	}
}

// departure is a crowd of 15 that leaves one person at a time, one every step, down to 2.
func departure(zoneID, class string, step time.Duration, start time.Time) []repository.ZoneObjectCount {
	counts := []repository.ZoneObjectCount{crowdCount(zoneID, class, 15, start.Add(-time.Minute))}
	for i := 1; i <= 13; i++ {
		counts = append(counts, crowdCount(zoneID, class, 15-i, start.Add(time.Duration(i)*step)))
	}
	return counts
}

// Requirement: U2-21-04
// One crowd leaving one person at a time gives one anomaly, not one per person above P99,
// and updates within the active 20-second window to reflect the peak count
// decrease. With P99 = 5: 1 person/s reaches decrease 13, and 1 person/2s
// reaches decrease 11. A rerun over the same counts adds nothing and preserves the peak.
func TestU2_21_04_OneAnomalyPerDepartureAtDifferentSpeeds(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name         string
		step         time.Duration
		want         int
		wantDecrease float64
	}{
		{"one person per second", time.Second, 1, 13},
		{"one person every 2 seconds", 2 * time.Second, 1, 11},
		{"one person every 5 seconds: at most 4 leave within 20 s", 5 * time.Second, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zoneID, zoneVerID, zones := crowdTestZones(now)
			writer := &mockWriter{zoneVersions: zones}
			seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5)
			counts := departure(zoneID, "human", tc.step, now.Add(-3*time.Minute))

			runCrowd(t, writer, now, counts)
			runCrowd(t, writer, now.Add(time.Minute), counts)

			if len(writer.anomalies) != tc.want {
				t.Fatalf("anomalies = %+v; want %d", writer.anomalies, tc.want)
			}
			if tc.want == 1 && writer.anomalies[0].ObservedValue != tc.wantDecrease {
				t.Errorf("decrease = %v; want %v (peak 20-second decrease of departure)", writer.anomalies[0].ObservedValue, tc.wantDecrease)
			}
		})
	}
}

// Requirement: U2-21-04
// Two classes leave the same zone at the same time, one person per second each. Each
// class has its own departure, so each gets one anomaly.
func TestU2_21_04_EachClassHasItsOwnDeparture(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	writer := &mockWriter{zoneVersions: zones}
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5)
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "car", 5)
	start := now.Add(-3 * time.Minute)
	counts := append(departure(zoneID, "Human", time.Second, start), departure(zoneID, "Car", time.Second, start)...)

	runCrowd(t, writer, now, counts)

	classes := map[string]int{}
	for _, a := range writer.anomalies {
		classes[a.ObjectType]++
	}
	if len(writer.anomalies) != 2 || classes["human"] != 1 || classes["car"] != 1 {
		t.Errorf("anomalies = %+v; want one for humans and one for cars", writer.anomalies)
	}
}

func TestU1_21_09_ZoomExcludesPreZoomZoneBaselines(t *testing.T) {
	zoom := time.Date(2026, 11, 18, 10, 29, 55, 0, time.UTC)
	end := time.Date(2026, 11, 18, 11, 0, 0, 0, time.UTC)
	zoneID, _, zones := crowdTestZones(end)
	writer := &mockWriter{zoneVersions: zones}
	reader := &mockReader{
		zoneCounts: []repository.ZoneObjectCount{
			{EventID: "pre", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 5, Time: zoom.Add(-5 * time.Minute)},
			{EventID: "post", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 0, Time: zoom.Add(10 * time.Second)},
		},
	}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())

	buckets := map[baselineKey][]float64{}
	units := map[baselineKey]string{}
	if err := proc.addZoneOccupancySamples(context.Background(), buckets, units, zoom, end, true); err != nil {
		t.Fatalf("addZoneOccupancySamples: %v", err)
	}
	for k, vals := range buckets {
		for _, v := range vals {
			if v != 0 {
				t.Errorf("zone occupancy bucket %+v got sample %v, want 0 (pre-zoom count leaked)", k, v)
			}
		}
	}

	var recs []domain.BaselineRecord
	if err := proc.appendSuddenCrowdDisappearanceBaselines(context.Background(), end, zoom, end, true, &recs); err != nil {
		t.Fatalf("appendSuddenCrowdDisappearanceBaselines: %v", err)
	}
	for _, r := range recs {
		if r.Statistics.P99 != 0 {
			t.Errorf("sudden crowd baseline P99 = %v, want 0 (zoom drop leaked)", r.Statistics.P99)
		}
	}
}

func TestU2_21_05_UpdateAcrossSlotBoundarySyncsThresholdMetadata(t *testing.T) {
	slot1 := time.Date(2026, 11, 18, 11, 59, 55, 0, time.UTC)
	slot2 := time.Date(2026, 11, 18, 12, 0, 5, 0, time.UTC)
	now := slot2.Add(5 * time.Second)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	writer := &mockWriter{zoneVersions: zones}
	seedCrowdBaseline(t, writer, slot1, zoneVerID, "human", 5)
	seedCrowdBaseline(t, writer, slot2, zoneVerID, "human", 8)
	slot2BaselineID := writer.baselines[1].BaselineID

	counts := []repository.ZoneObjectCount{
		{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 20, Time: slot1.Add(-5 * time.Second)},
		{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 11, Time: slot1},
		{EventID: "c3", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 8, Time: slot2},
	}
	runCrowd(t, writer, now, counts)

	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies, want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ThresholdValue == nil {
		t.Errorf("ThresholdValue = nil, want 8")
	} else if *a.ThresholdValue != 8 {
		t.Errorf("ThresholdValue = %v, want 8", *a.ThresholdValue)
	}
	if a.ObservedValue != 12 {
		t.Errorf("ObservedValue = %v, want 12", a.ObservedValue)
	}
	if a.ThresholdSource != "default" {
		t.Errorf("ThresholdSource = %q, want %q", a.ThresholdSource, "default")
	}
	if a.DefaultThreshold == nil {
		t.Errorf("DefaultThreshold = nil, want 8")
	} else if *a.DefaultThreshold != 8 {
		t.Errorf("DefaultThreshold = %v, want 8", *a.DefaultThreshold)
	}
	if a.BaselineID != slot2BaselineID {
		t.Errorf("BaselineID = %q, want %q", a.BaselineID, slot2BaselineID)
	}
	if a.ScoreMethod != "percentile" {
		t.Errorf("ScoreMethod = %q, want %q", a.ScoreMethod, "percentile")
	}
	if !strings.Contains(a.Explanation, "for slot 24") {
		t.Errorf("Explanation = %q, want it to contain %q", a.Explanation, "for slot 24")
	}
}

func TestU2_21_06_UpdateAcrossSlotBoundaryClearsStaleBaselineWhenNewSlotHasNone(t *testing.T) {
	slot1 := time.Date(2026, 11, 18, 11, 59, 55, 0, time.UTC)
	slot2 := time.Date(2026, 11, 18, 12, 0, 5, 0, time.UTC)
	now := slot2.Add(5 * time.Second)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	val := 5.0
	writer := newRuleWriter(&domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideValue, Value: &val})
	writer.zoneVersions = zones
	seedCrowdBaseline(t, writer.mockWriter, slot1, zoneVerID, "human", 4)

	counts := []repository.ZoneObjectCount{
		{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 20, Time: slot1.Add(-5 * time.Second)},
		{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 11, Time: slot1},
		{EventID: "c3", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 8, Time: slot2},
	}
	runCrowd(t, writer, now, counts)

	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies, want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ThresholdSource != "value" {
		t.Errorf("ThresholdSource = %q, want %q", a.ThresholdSource, "value")
	}
	if a.DefaultThreshold != nil {
		t.Errorf("DefaultThreshold = %v, want nil", *a.DefaultThreshold)
	}
	if a.BaselineID != "" {
		t.Errorf("BaselineID = %q, want empty", a.BaselineID)
	}
	if a.ScoreMethod != "user_limit" {
		t.Errorf("ScoreMethod = %q, want %q", a.ScoreMethod, "user_limit")
	}
	if a.BaselineP95 != 0 {
		t.Errorf("BaselineP95 = %v, want 0", a.BaselineP95)
	}
}
