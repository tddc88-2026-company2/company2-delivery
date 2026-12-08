package processor

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

func crowdTestZones(now time.Time) (string, string, []domain.ZoneVersion) {
	const (
		zoneID    = "11111111-1111-1111-1111-1111111111c1"
		zoneVerID = "22222222-2222-2222-2222-2222222222c2"
	)
	zones := []domain.ZoneVersion{
		{
			ZoneVersionID: zoneVerID,
			ZoneID:        zoneID,
			VersionNumber: 1,
			ValidFrom:     now.AddDate(0, -1, 0),
			Polygon:       []geometry.Position{{X: 0, Y: 0}, {X: 0.5, Y: 0}, {X: 0.5, Y: 0.5}, {X: 0, Y: 0.5}},
		},
	}
	return zoneID, zoneVerID, zones
}

func seedCrowdBaseline(t *testing.T, writer *mockWriter, at time.Time, zoneVerID, class string, p99 float64) domain.BaselineRecord {
	t.Helper()
	weekday := ISOWeekday(at.In(time.UTC))
	slot := TimeSlot(at.In(time.UTC))
	zv := zoneVerID
	rec := domain.BaselineRecord{
		CameraID:           "camera",
		ChannelID:          "1",
		ZoneVersionID:      &zv,
		ObjectType:         class,
		EventTypeID:        suddenCrowdEventTypeID,
		MetricName:         suddenCrowdMetricName,
		Unit:               suddenCrowdUnit,
		Weekday:            weekday,
		TimeSlot:           slot,
		Timezone:           "UTC",
		BufferMinutes:      60,
		SampleCount:        15,
		Statistics:         domain.BaselineStatistics{Avg: p99 / 2, P50: p99 / 2, P95: p99 * 0.9, P99: p99, Min: 0, Max: p99 * 1.2},
		CalculationVersion: "v1",
		ComputedAt:         at,
		ValidFrom:          at.AddDate(0, -1, 0),
	}
	id, err := writer.WriteBaseline(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	rec.BaselineID = id
	return rec
}

func assert20sDecrease(t *testing.T, events []repository.ZoneObjectCount, idx int, wantDecrease, wantMax int) {
	t.Helper()
	d, m, _ := calculate20sDecrease(events, idx)
	if d != wantDecrease {
		t.Errorf("idx %d: got decrease=%d; want %d", idx, d, wantDecrease)
	}
	if m != wantMax {
		t.Errorf("idx %d: got max=%d; want %d", idx, m, wantMax)
	}
}

// Requirement: U2-21-01
// WHEN a T1-18 object count is received for a camera, zone, and object class, THE system SHALL
// calculate the decrease in count within a rolling 20-second window, defined as the highest count
// in the window minus the latest count.
func TestU2_21_01_Rolling20sDecreaseCalculation(t *testing.T) {
	base := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	events := []repository.ZoneObjectCount{
		{Time: base.Add(0 * time.Second), Count: 20},
		{Time: base.Add(10 * time.Second), Count: 25},
		{Time: base.Add(15 * time.Second), Count: 10},
		{Time: base.Add(25 * time.Second), Count: 3},
		{Time: base.Add(28 * time.Second), Count: 18},
	}

	testCases := []struct {
		idx          int
		wantDecrease int
		wantMax      int
	}{
		{idx: 0, wantDecrease: 0, wantMax: 20},
		{idx: 1, wantDecrease: 0, wantMax: 25},
		{idx: 2, wantDecrease: 15, wantMax: 25},
		{idx: 3, wantDecrease: 22, wantMax: 25},
		{idx: 4, wantDecrease: 7, wantMax: 25},
	}
	for _, tc := range testCases {
		assert20sDecrease(t, events, tc.idx, tc.wantDecrease, tc.wantMax)
	}
}

// Requirement: U2-21-02
// WHEN calculating a sudden crowd disappearance baseline, THE system SHALL calculate the 99th percentile
// of the maximum count decrease within any 20-second window per historical 30-minute interval, using
// the stored T1-18 counts and the relevant baseline parameters defined in T2-14.
func TestU2_21_02_SuddenCrowdDisappearanceBaselineRecalculation(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	trainingStart := now.AddDate(0, 0, -14)
	trainingEnd := now
	zoneID, _, zones := crowdTestZones(now)

	// Historical intervals with varying 20s decreases
	historicalCounts := []repository.ZoneObjectCount{
		// Day 1, slot 10: drop of 4 objects
		{ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 10, Time: trainingStart.Add(1 * time.Hour)},
		{ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 6, Time: trainingStart.Add(1*time.Hour + 10*time.Second)},
		// Day 2, slot 10: drop of 8 objects
		{ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 12, Time: trainingStart.Add(25 * time.Hour)},
		{ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 4, Time: trainingStart.Add(25*time.Hour + 10*time.Second)},
	}

	reader := &mockReader{zoneCounts: historicalCounts}
	writer := &mockWriter{zoneVersions: zones}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	var recs []domain.BaselineRecord
	err := proc.appendSuddenCrowdDisappearanceBaselines(context.Background(), now, trainingStart, trainingEnd, false, &recs)
	if err != nil {
		t.Fatalf("appendSuddenCrowdDisappearanceBaselines failed: %v", err)
	}

	if len(recs) == 0 {
		t.Fatal("expected baseline records to be generated, got 0")
	}

	for _, rec := range recs {
		if rec.EventTypeID != suddenCrowdEventTypeID {
			t.Errorf("EventTypeID = %d; want %d", rec.EventTypeID, suddenCrowdEventTypeID)
		}
		if rec.MetricName != suddenCrowdMetricName {
			t.Errorf("MetricName = %q; want %q", rec.MetricName, suddenCrowdMetricName)
		}
		if rec.Statistics.P99 <= 0 {
			t.Errorf("P99 = %v; want > 0", rec.Statistics.P99)
		}
	}
}

// Requirements: U2-21-03, U2-21-04, U2-21-05
// When the 20-second count decrease exceeds the historical P99 threshold,
// the system records a new "sudden crowd disappearance" anomaly with all required fields.
func TestU2_21_03_U2_21_04_U2_21_05_RecordsAnomalyWhenDecreaseExceedsP99(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-5 * time.Minute)
	zoneID, zoneVerID, zones := crowdTestZones(now)

	writer := &mockWriter{zoneVersions: zones}
	// Seed P99 threshold = 5.0
	baseline := seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5.0)

	// Count drops from 15 to 2 in 10s (decrease = 13 > 5.0 P99)
	dropTime := now.Add(-30 * time.Second)
	reader := &mockReader{
		zoneCounts: []repository.ZoneObjectCount{
			{EventID: "cnt-1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15, Time: dropTime.Add(-10 * time.Second)},
			{EventID: "cnt-2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 2, Time: dropTime},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now)
	if err != nil {
		t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
	}

	if len(writer.events) != 1 {
		t.Fatalf("got %d events; want 1", len(writer.events))
	}
	assertEventMetadata(t, writer.events[0], zoneVerID, baseline.BaselineID)
	assertEventAttributes(t, writer.events[0], 5.0)

	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies; want 1", len(writer.anomalies))
	}
	assertSuddenCrowdAnomaly(t, writer.anomalies[0], baseline.BaselineID, 5.0)
}

func assertEventMetadata(t *testing.T, event domain.EventRecord, zoneVerID, baselineID string) {
	t.Helper()
	if !event.IsAnomaly {
		t.Errorf("event.IsAnomaly = false; want true")
	}
	if event.EventTypeID != suddenCrowdEventTypeID {
		t.Errorf("EventTypeID = %d; want %d", event.EventTypeID, suddenCrowdEventTypeID)
	}
	if event.CameraID != "camera" || event.ObjectType != "human" {
		t.Errorf("CameraID/ObjectType mismatch: %+v", event)
	}
	if event.ZoneVersionID == nil || *event.ZoneVersionID != zoneVerID {
		t.Errorf("event.ZoneVersionID = %v; want %q", event.ZoneVersionID, zoneVerID)
	}
	if len(event.BaselineIDs) == 0 || event.BaselineIDs[0] != baselineID {
		t.Errorf("event.BaselineIDs = %v; want [%q]", event.BaselineIDs, baselineID)
	}
}

func assertEventAttributes(t *testing.T, event domain.EventRecord, p99 float64) {
	t.Helper()
	if event.Attributes["count_decrease"] != 13 {
		t.Errorf("count_decrease = %v; want 13", event.Attributes["count_decrease"])
	}
	if event.Attributes["highest_count"] != 15 || event.Attributes["latest_count"] != 2 {
		t.Errorf("highest/latest count mismatch: %+v", event.Attributes)
	}
	if event.Attributes["p99_threshold"] != p99 {
		t.Errorf("p99_threshold = %v; want %v", event.Attributes["p99_threshold"], p99)
	}
}

func assertSuddenCrowdAnomaly(t *testing.T, anomaly domain.AnomalyRecord, baselineID string, p99 float64) {
	t.Helper()
	if anomaly.AnomalyType != suddenCrowdAnomalyType {
		t.Errorf("anomaly.AnomalyType = %q; want %q", anomaly.AnomalyType, suddenCrowdAnomalyType)
	}
	if anomaly.ObservedValue != 13.0 {
		t.Errorf("anomaly.ObservedValue = %v; want 13.0", anomaly.ObservedValue)
	}
	if anomaly.ThresholdValue == nil || *anomaly.ThresholdValue != p99 {
		t.Errorf("anomaly.ThresholdValue = %v; want %v", anomaly.ThresholdValue, p99)
	}
	if anomaly.BaselineID != baselineID {
		t.Errorf("anomaly.BaselineID = %q; want %q", anomaly.BaselineID, baselineID)
	}
	if !strings.Contains(anomaly.Explanation, "dropped by 13 objects within 20s") {
		t.Errorf("anomaly.Explanation = %q; want dropped by 13 objects description", anomaly.Explanation)
	}
}

// Requirement: U2-21-04
// When decrease does not exceed P99, normal event is recorded with is_anomaly = false and no anomaly record.
func TestU2_21_04_NormalEventRecordedWhenDecreaseBelowOrEqualP99(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-5 * time.Minute)
	zoneID, zoneVerID, zones := crowdTestZones(now)

	writer := &mockWriter{zoneVersions: zones}
	// Seed P99 threshold = 10.0
	baseline := seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 10.0)

	// Count drops from 10 to 8 in 10s (decrease = 2 <= 10.0 P99)
	dropTime := now.Add(-30 * time.Second)
	reader := &mockReader{
		zoneCounts: []repository.ZoneObjectCount{
			{EventID: "cnt-1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 10, Time: dropTime.Add(-10 * time.Second)},
			{EventID: "cnt-2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 8, Time: dropTime},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now)
	if err != nil {
		t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
	}

	if len(writer.events) != 1 {
		t.Fatalf("got %d events; want 1", len(writer.events))
	}
	event := writer.events[0]
	if event.IsAnomaly {
		t.Errorf("event.IsAnomaly = true; want false for normal event")
	}
	if len(writer.anomalies) != 0 {
		t.Errorf("got %d anomalies; want 0", len(writer.anomalies))
	}
	if len(event.BaselineIDs) == 0 || event.BaselineIDs[0] != baseline.BaselineID {
		t.Errorf("event.BaselineIDs = %v; want [%q]", event.BaselineIDs, baseline.BaselineID)
	}
}

// Requirement: U2-21-06
// WHEN sufficient historical data is unavailable, THE system SHALL not perform a statistical anomaly assessment.
func TestU2_21_06_NoStatisticalAssessmentWhenBaselineMissing(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-5 * time.Minute)
	zoneID, _, zones := crowdTestZones(now)

	// Writer has NO seeded baseline
	writer := &mockWriter{zoneVersions: zones}

	// Count drops by 10
	dropTime := now.Add(-30 * time.Second)
	reader := &mockReader{
		zoneCounts: []repository.ZoneObjectCount{
			{EventID: "cnt-1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15, Time: dropTime.Add(-10 * time.Second)},
			{EventID: "cnt-2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 5, Time: dropTime},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now)
	if err != nil {
		t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
	}

	// Should not flag an anomaly because historical baseline is missing
	if len(writer.anomalies) != 0 {
		t.Errorf("got %d anomalies; want 0 when baseline is missing", len(writer.anomalies))
	}
	if len(writer.events) != 1 {
		t.Fatalf("got %d events; want 1", len(writer.events))
	}
	if writer.events[0].IsAnomaly {
		t.Errorf("event.IsAnomaly = true; want false when baseline is missing")
	}
}

// Regression test for the tester's review, item 1:
// Count increases (e.g. 20 -> 2 -> 3 -> 4) within the rolling 20s window must not re-trigger anomalies.
func TestU2_21_03_CountIncreaseDoesNotTriggerAnomaly(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-5 * time.Minute)
	zoneID, zoneVerID, zones := crowdTestZones(now)

	writer := &mockWriter{zoneVersions: zones}
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5.0)

	dropTime := now.Add(-40 * time.Second)
	reader := &mockReader{
		zoneCounts: []repository.ZoneObjectCount{
			{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 20, Time: dropTime.Add(-5 * time.Second)},
			// Drops 20 -> 2 (decrease = 18 > 5.0 P99) -> anomaly recorded
			{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 2, Time: dropTime},
			// Count increases 2 -> 3 after 5s -> must NOT record disappearance anomaly
			{EventID: "c3", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 3, Time: dropTime.Add(5 * time.Second)},
			// Count increases 3 -> 4 after 10s -> must NOT record disappearance anomaly
			{EventID: "c4", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 4, Time: dropTime.Add(10 * time.Second)},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now); err != nil {
		t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies; want 1 (count increases must not trigger anomalies)", len(writer.anomalies))
	}
	if writer.anomalies[0].ObservedValue != 18.0 {
		t.Errorf("anomaly.ObservedValue = %v; want 18.0", writer.anomalies[0].ObservedValue)
	}
}

// Regression test for the tester's review, item 2:
// InfluxDB 24h lookback captures prior steady count sitting >20s before observationStart.
func TestU2_21_01_LookbackAtBatchBoundaryCapturesPriorCount(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-1 * time.Hour)
	zoneID, zoneVerID, zones := crowdTestZones(now)

	dropTime := observationStart.Add(10 * time.Second)
	writer := &mockWriter{zoneVersions: zones}
	seedCrowdBaseline(t, writer, dropTime, zoneVerID, "human", 5.0)

	reader := &mockReader{
		zoneCounts: []repository.ZoneObjectCount{
			// Prior count of 20 sits 5 minutes before observation window starts
			{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 20, Time: observationStart.Add(-5 * time.Minute)},
			// Drops to 2 ten seconds into the observation window
			{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 2, Time: dropTime},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now); err != nil {
		t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies; want 1 (boundary drop should be detected)", len(writer.anomalies))
	}
	if writer.anomalies[0].ObservedValue != 18.0 {
		t.Errorf("anomaly.ObservedValue = %v; want 18.0", writer.anomalies[0].ObservedValue)
	}
}

// Requirement: U2-21-01, U2-21-04
// A drop just after the batch start is measured over a 20-second window that
// starts before the batch, and compared with the drops inside that window,
// whose own windows reach 20 seconds further back. 12 people stood in
// the zone for hours, 8 were left 28 seconds before the batch, 5 at 12
// seconds before it and 3 at 5 seconds into it. The drop to 5 already counted
// 7 within its window, from the 12, so the drop to 3, 5 within its own
// window, is the same departure and records nothing. Without the 12, the drop
// to 5 counted only 3, and the drop to 3 is an anomaly above the P99 of 4.
func TestU2_21_01_WindowsBeforeTheBatchStartSeeEveryEarlierCount(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-1 * time.Hour)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	count := func(n int, at time.Duration) repository.ZoneObjectCount {
		return repository.ZoneObjectCount{EventID: fmt.Sprintf("c%d", n), ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: n, Time: observationStart.Add(at)}
	}
	departure := []repository.ZoneObjectCount{count(8, -28*time.Second), count(5, -12*time.Second), count(3, 5*time.Second)}
	for _, tc := range []struct {
		name      string
		counts    []repository.ZoneObjectCount
		anomalies int
	}{
		{"12 people for hours before", append([]repository.ZoneObjectCount{count(12, -3*time.Hour)}, departure...), 0},
		{"no one before", departure, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer := &mockWriter{zoneVersions: zones}
			seedCrowdBaseline(t, writer, observationStart, zoneVerID, "human", 4.0)
			proc := New(&mockReader{zoneCounts: tc.counts}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
			proc.now = func() time.Time { return now }

			if err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now); err != nil {
				t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
			}

			if len(writer.anomalies) != tc.anomalies {
				t.Fatalf("got %d anomalies; want %d", len(writer.anomalies), tc.anomalies)
			}
			if tc.anomalies == 1 && writer.anomalies[0].ObservedValue != 5.0 {
				t.Errorf("anomaly.ObservedValue = %v; want 5, the drop from 8 to 3", writer.anomalies[0].ObservedValue)
			}
		})
	}
}

// Requirement: U2-21-04
// One crowd leaving a zone one person at a time (e.g. 15 -> 14 -> ... -> 2)
// records one sudden crowd disappearance anomaly for the departure episode, updated
// to reflect the peak count decrease (13 objects, not just the initial 6 exceeding P99 5.0).
func TestU2_21_04_GradualDepartureYieldsSingleAnomaly(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-5 * time.Minute)
	zoneID, zoneVerID, zones := crowdTestZones(now)

	writer := &mockWriter{zoneVersions: zones}
	// Seed P99 threshold = 5.0
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5.0)

	// 13 people leave one per second (counts 15 -> 2)
	counts := []repository.ZoneObjectCount{
		{EventID: "cnt-0", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15, Time: now.Add(-30 * time.Second)},
	}
	for i := 1; i <= 13; i++ {
		counts = append(counts, repository.ZoneObjectCount{
			EventID:    fmt.Sprintf("cnt-%d", i),
			ChannelID:  "1",
			ZoneID:     zoneID,
			ObjectType: "human",
			Count:      15 - i,
			Time:       now.Add(time.Duration(-30+i) * time.Second),
		})
	}

	reader := &mockReader{zoneCounts: counts}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now)
	if err != nil {
		t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies; want 1 for the departure", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.AnomalyType != suddenCrowdAnomalyType {
		t.Errorf("anomaly type = %q; want %q", a.AnomalyType, suddenCrowdAnomalyType)
	}
	if a.ObservedValue != 13.0 {
		t.Errorf("observed value = %v; want 13.0 (peak count decrease of departure episode)", a.ObservedValue)
	}
	if !strings.Contains(a.Explanation, "dropped by 13 objects within 20s (from 15 to 2)") {
		t.Errorf("anomaly explanation = %q; want peak decrease explanation", a.Explanation)
	}
	var ev *domain.EventRecord
	for i := range writer.events {
		if writer.events[i].EventID == a.EventID {
			ev = &writer.events[i]
			break
		}
	}
	if ev == nil {
		t.Fatalf("anomaly event %q not found among %d written events", a.EventID, len(writer.events))
	}
	if ev.Attributes["count_decrease"] != 13 || ev.Attributes["latest_count"] != 2 {
		t.Errorf("event attributes mismatch: %+v", ev.Attributes)
	}

	// Idempotency: Replaying the exact same counts does not create duplicate anomalies
	// or overwrite the peak decrease with lower values.
	if err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now); err != nil {
		t.Fatalf("replay failed: %v", err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("after replay: got %d anomalies; want 1", len(writer.anomalies))
	}
	if writer.anomalies[0].ObservedValue != 13.0 {
		t.Errorf("after replay: observed value = %v; want 13.0", writer.anomalies[0].ObservedValue)
	}
}

// Requirement: U2-21-04
// A subsequent departure occurring in a new 20-second window correctly triggers a second anomaly.
func TestU2_21_04_SubsequentDepartureInNewWindowTriggersNewAnomaly(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-5 * time.Minute)
	zoneID, zoneVerID, zones := crowdTestZones(now)

	writer := &mockWriter{zoneVersions: zones}
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5.0)

	reader := &mockReader{
		zoneCounts: []repository.ZoneObjectCount{
			// First departure at t=-50s (15 -> 2, decrease 13 > 5.0)
			{EventID: "d1-start", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15, Time: now.Add(-55 * time.Second)},
			{EventID: "d1-end", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 2, Time: now.Add(-50 * time.Second)},
			// Crowd builds back up at t=-25s
			{EventID: "d2-up", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 20, Time: now.Add(-25 * time.Second)},
			// Second departure at t=-5s (20 -> 5, decrease 15 > 5.0)
			{EventID: "d2-end", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 5, Time: now.Add(-5 * time.Second)},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now)
	if err != nil {
		t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
	}

	if len(writer.anomalies) != 2 {
		t.Fatalf("got %d anomalies; want 2 (one per independent departure)", len(writer.anomalies))
	}
}

// A count that Part 1 wrote because the camera's stream stopped is not
// a crowd leaving: no anomaly when the counts are cleared, and none when the
// camera comes back. A real departure after it is still evaluated.
func TestStreamLostDropIsNotASuddenCrowdDisappearance(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-5 * time.Minute)
	zoneID, zoneVerID, zones := crowdTestZones(now)

	writer := &mockWriter{zoneVersions: zones}
	seedCrowdBaseline(t, writer, now.Add(-time.Minute), zoneVerID, "human", 5.0)

	lost := now.Add(-4 * time.Minute)
	back := lost.Add(2 * time.Minute)
	reader := &mockReader{
		zoneCounts: []repository.ZoneObjectCount{
			{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 15, Time: lost.Add(-time.Second)},
			// The stream stops: 15 -> 0, marked
			{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 0, Time: lost,
				Reason: repository.ZoneCountReasonStreamLost},
			// The camera is back with 12 people, who then leave within 10 s
			{EventID: "c3", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 12, Time: back},
			{EventID: "c4", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 0, Time: back.Add(10 * time.Second)},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now); err != nil {
		t.Fatalf("runSuddenCrowdDisappearance failed: %v", err)
	}

	// Only the real departure of 12 is an anomaly
	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies; want 1, for the departure after the outage", len(writer.anomalies))
	}
	if writer.anomalies[0].ObservedValue != 12.0 {
		t.Errorf("anomaly.ObservedValue = %v; want 12.0", writer.anomalies[0].ObservedValue)
	}
	for _, e := range writer.events {
		if e.Attributes["latest_count"] == 0 && e.Attributes["highest_count"] == 15 {
			t.Errorf("event recorded for the stream-lost drop: %+v", e.Attributes)
		}
	}
}

func TestStreamLostDropHasNoDecrease(t *testing.T) {
	base := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	events := []repository.ZoneObjectCount{
		{Count: 15, Time: base},
		{Count: 0, Time: base.Add(time.Second), Reason: repository.ZoneCountReasonStreamLost},
	}
	// No decrease for anomalies or baselines
	assert20sDecrease(t, events, 1, 0, 0)
}
