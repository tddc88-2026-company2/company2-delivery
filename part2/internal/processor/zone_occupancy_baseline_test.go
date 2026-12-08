package processor

import (
	"context"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// occupancyRows returns the zone occupancy baseline rows written for one zone version,
// class, weekday and time slot.
func occupancyRows(w *mockWriter, zoneVersion, class string, weekday, slot int16) []domain.BaselineRecord {
	var out []domain.BaselineRecord
	for _, b := range w.baselines {
		if b.EventTypeID == zoneOccupancyEventTypeID && b.MetricName == zoneOccupancyMetricName &&
			b.ZoneVersionID != nil && *b.ZoneVersionID == zoneVersion &&
			b.ObjectType == class && b.Weekday == weekday && b.TimeSlot == slot {
			out = append(out, b)
		}
	}
	return out
}

// Requirement: U2-20-02
// WHEN calculating a zone occupancy baseline, THE system SHALL calculate the 99th percentile
// of the maximum concurrent occupancy per historical 30-minute interval.
// The test proves the maximum of one interval is taken, that a count which does not change
// carries into the next intervals, that an interval nobody was in is 0, and that a count
// from before the first interval still counts.
func TestU2_20_02_IntervalMaximaFollowTheCountStepFunction(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 10, h, m, 0, 0, time.UTC) }
	counts := []repository.ZoneObjectCount{
		{Count: 3, Time: at(11, 0)}, // before the first interval, still in force
		{Count: 2, Time: at(12, 10)},
		{Count: 0, Time: at(12, 20)},
		{Count: 1, Time: at(13, 10)},
	}
	got := intervalMaxima(counts, at(12, 0), at(14, 0))
	want := []int{3, 0, 1, 1} // 12:00 holds 3 until 12:10, then 2, then 0; 12:30 empty; 13:00 reaches 1; 13:30 carries 1
	if len(got) != len(want) {
		t.Fatalf("intervals = %d; want %d", len(got), len(want))
	}
	for i, s := range got {
		if s.Max != want[i] || !s.Start.Equal(at(12, 0).Add(time.Duration(i)*30*time.Minute)) {
			t.Errorf("interval %d = %+v; want start %v max %d", i, s, at(12, 0).Add(time.Duration(i)*30*time.Minute), want[i])
		}
	}
	if empty := intervalMaxima(nil, at(12, 0), at(13, 0)); len(empty) != 2 || empty[0].Max != 0 || empty[1].Max != 0 {
		t.Errorf("no counts = %+v; want two intervals of 0", empty)
	}
}

// Requirement: U2-20-02
// The test proves the baseline rows: the P99 of a class that stays in a zone is its count, a
// class counted only once long ago and a class never counted get a P99 of 0 in the same zone,
// and another zone on the same channel with no counts at all also gets rows of 0.
func TestU2_20_02_WritesZoneBaselineForEveryClassIncludingNeverSeen(t *testing.T) {
	start := zoneNow.AddDate(0, -2, 0)
	s := newZoneScenario(
		zoneCount(start, "Human", 2), // stays for the whole training window
		zoneCount(start, "Car", 1),   // a car passes once, long ago
		zoneCount(start.Add(10*time.Minute), "Car", 0),
	)
	const otherZone = "44444444-4444-4444-4444-444444444444"
	s.writer.zoneVersions[0].ValidFrom = zoneNow.AddDate(0, -4, 0)
	s.writer.zoneVersions = append(s.writer.zoneVersions, domain.ZoneVersion{
		ZoneVersionID: zoneOtherVersion, ZoneID: otherZone, VersionNumber: 1, ValidFrom: zoneNow.AddDate(0, -4, 0),
	})
	if err := s.proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines: %v", err)
	}

	const tuesday, slot = int16(2), int16(24)
	for _, tc := range []struct {
		zoneVersion, class string
		wantP99            float64
	}{
		{zoneTestVersionID, "human", 2},
		{zoneTestVersionID, "car", 0},
		{zoneTestVersionID, "bus", 0}, // never counted, but a default class
		{zoneOtherVersion, "human", 0},
	} {
		rows := occupancyRows(s.writer, tc.zoneVersion, tc.class, tuesday, slot)
		if len(rows) != 1 {
			t.Errorf("%s/%s rows = %d; want 1", tc.zoneVersion, tc.class, len(rows))
			continue
		}
		r := rows[0]
		if r.Statistics.P99 != tc.wantP99 || r.Unit != zoneOccupancyUnit || r.SampleCount == 0 {
			t.Errorf("%s/%s = P99 %v unit %q samples %d; want P99 %v unit %q and samples",
				tc.zoneVersion, tc.class, r.Statistics.P99, r.Unit, r.SampleCount, tc.wantP99, zoneOccupancyUnit)
		}
	}
}

// Requirement: U2-20-02
// The test proves empty intervals count as 0 samples: one busy Tuesday among empty ones gives
// a baseline with minimum 0 and maximum 3, and a P99 between them.
func TestU2_20_02_EmptyIntervalsAreZeroSamples(t *testing.T) {
	start := zoneNow.AddDate(0, -2, 0)
	busy := time.Date(2026, 11, 10, 12, 5, 0, 0, time.UTC) // the Tuesday before zoneNow
	s := newZoneScenario(
		zoneCount(start, "Human", 0),
		zoneCount(busy, "Human", 3),
		zoneCount(busy.Add(15*time.Minute), "Human", 0),
	)
	s.writer.zoneVersions[0].ValidFrom = zoneNow.AddDate(0, -4, 0)
	if err := s.proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines: %v", err)
	}
	rows := occupancyRows(s.writer, zoneTestVersionID, "human", 2, 24)
	if len(rows) != 1 {
		t.Fatalf("rows = %d; want 1", len(rows))
	}
	st := rows[0].Statistics
	if st.Min != 0 || st.Max != 3 || st.P99 <= 0 || st.P99 >= 3 {
		t.Errorf("statistics = %+v; want min 0, max 3 and a P99 between 0 and 3", st)
	}
}

// Requirement: U2-20-06
// WHEN sufficient historical data or a reliable occupancy count is unavailable (for example,
// T1-18 counts are missing for the camera and zone), THE system SHALL not perform a statistical
// anomaly assessment.
// The test proves no baseline rows are written when there are no counts at all, so a rise
// finds no baseline and is not assessed, and that nothing is sampled before the first count.
func TestU2_20_06_NoCountsNoBaseline(t *testing.T) {
	s := newZoneScenario()
	if err := s.proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines: %v", err)
	}
	for _, b := range s.writer.baselines {
		if b.EventTypeID == zoneOccupancyEventTypeID {
			t.Fatalf("baseline %+v written without any T1-18 count", b)
		}
	}

	first := zoneNow.AddDate(0, 0, -3) // counting starts three days ago
	s = newZoneScenario(zoneCount(first, "Human", 1))
	s.writer.zoneVersions[0].ValidFrom = zoneNow.AddDate(0, -4, 0)
	if err := s.proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines: %v", err)
	}
	// Tuesday 10 Nov 12:00 is before the first count: it must not add a 0 sample, so the
	// human baseline for that weekday holds only samples from after the count started.
	for _, b := range s.writer.baselines {
		if b.EventTypeID == zoneOccupancyEventTypeID && b.ObjectType == "human" && b.Weekday == 2 && b.TimeSlot == 24 {
			if b.Statistics.Min != 1 || b.Statistics.P99 != 1 {
				t.Errorf("human Tuesday 12:00 = %+v; want only samples of 1 (nothing before counting began)", b.Statistics)
			}
		}
	}
}

// Requirement: U2-22-01, U2-22-06
// WHEN the count of an object class in a camera zone rises from 0, THE system SHALL
// retrieve the latest matching P99 baseline, and WHEN that baseline is 0, record an
// "unexpected object class in zone" anomaly within one Part 2 processing cycle.
// Test case 01-c of T2-22. The test proves the two stories fit together: one Run builds
// the zone occupancy baseline from the count history and then a car entering a zone that
// has only seen people records an anomaly, while a person already in the zone does not.
func TestU2_22_01_RecalculatedBaselineFeedsTheDetector(t *testing.T) {
	start := zoneNow.AddDate(0, -2, 0)
	rise := zoneNow.Add(-20 * time.Minute)
	s := newZoneScenario(
		zoneCount(start, "Human", 2), // people have always been in the zone
		zoneCount(rise, "Car", 1),    // a car enters now
	)
	s.writer.zoneVersions[0].ValidFrom = zoneNow.AddDate(0, -4, 0)
	s.run(t)

	got := s.unexpected()
	if len(got) != 1 || got[0].ObjectType != "car" || got[0].ObservedValue != 1 || !got[0].DetectedAt.Equal(rise) {
		t.Fatalf("anomalies = %+v; want one for the car at %v", got, rise)
	}
	if got[0].ThresholdValue == nil || *got[0].ThresholdValue != 0 || got[0].BaselineID == "" {
		t.Errorf("anomaly = %+v; want threshold 0 and a baseline reference", got[0])
	}
}

// Requirement: U2-20-02, U2-20-03, U2-20-04
// The test proves that recalculating baselines produces a P99 baseline that the
// unusual zone occupancy detector uses to flag an occupancy spike above P99.
func TestU2_20_02_RecalculatedBaselineFeedsOccupancyDetector(t *testing.T) {
	start := zoneNow.AddDate(0, -2, 0)
	rise := zoneNow.Add(-20 * time.Minute)
	s := newZoneScenario(
		zoneCount(start, "Human", 2),
		zoneCount(rise, "Human", 9),
	)
	s.writer.zoneVersions[0].ValidFrom = zoneNow.AddDate(0, -4, 0)
	s.run(t)

	var occupancyAnomalies []domain.AnomalyRecord
	for _, a := range s.writer.anomalies {
		if a.AnomalyType == zoneOccupancyAnomalyType {
			occupancyAnomalies = append(occupancyAnomalies, a)
		}
	}
	if len(occupancyAnomalies) != 1 || occupancyAnomalies[0].ObjectType != "human" || occupancyAnomalies[0].ObservedValue != 9 {
		t.Fatalf("occupancy anomalies = %+v; want one for human at count 9", occupancyAnomalies)
	}
	if occupancyAnomalies[0].ThresholdValue == nil || *occupancyAnomalies[0].ThresholdValue <= 0 || occupancyAnomalies[0].BaselineID == "" {
		t.Errorf("anomaly = %+v; want positive threshold and baseline reference", occupancyAnomalies[0])
	}
}
