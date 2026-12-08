package processor

import (
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// occupancy returns the unusual zone occupancy events and anomalies a scenario wrote.
func (s *zoneScenario) occupancy() ([]domain.EventRecord, []domain.AnomalyRecord) {
	var events []domain.EventRecord
	for _, e := range s.writer.events {
		if e.EventTypeID == zoneOccupancyEventTypeID {
			events = append(events, e)
		}
	}
	var anomalies []domain.AnomalyRecord
	for _, a := range s.writer.anomalies {
		if a.AnomalyType == zoneOccupancyAnomalyType {
			anomalies = append(anomalies, a)
		}
	}
	return events, anomalies
}

// Requirement: U2-20-03
// When a context has an older and a newer baseline version, only the newer one decides.
// A rise to 5 people is an anomaly against a newer P99 of 2, and a normal event against a
// newer P99 of 10, whatever the older version said.
func TestU2_20_03_UsesLatestBaselineVersion(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	for _, tc := range []struct {
		name         string
		older, newer float64
		wantAnomaly  bool
	}{
		{"a newer lower baseline replaces an older higher", 10, 2, true},
		{"a newer higher baseline replaces an older lower", 2, 10, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newZoneScenario(zoneCount(rise, "Human", 5))
			s.zeroBaseline("human", rise, tc.older)
			newer := s.zeroBaseline("human", rise, tc.newer)
			s.run(t)

			events, anomalies := s.occupancy()
			if len(events) != 1 || len(anomalies) == 1 != tc.wantAnomaly {
				t.Fatalf("events = %d, anomalies = %+v; want one event, anomaly %v", len(events), anomalies, tc.wantAnomaly)
			}
			if len(events[0].BaselineIDs) != 1 || events[0].BaselineIDs[0] != newer {
				t.Errorf("baselines = %v; want only the newer %s", events[0].BaselineIDs, newer)
			}
		})
	}
}

// Requirement: U2-20-03, U2-20-06
// Only the baseline of the same zone, class, weekday and time slot matches. With low P99
// rows only for the next slot, another weekday, cars and the whole camera, a rise to 5
// people in the zone has no matching baseline and is stored without an assessment.
func TestU2_20_03_OnlyTheMatchingContextIsUsed(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newZoneScenario(zoneCount(rise, "Human", 5))
	weekday, slot := ISOWeekday(rise), TimeSlot(rise)
	s.baseline(zoneTestVersionID, "human", weekday, slot+1, 1)
	s.baseline(zoneTestVersionID, "human", weekday%7+1, slot, 1)
	s.baseline(zoneTestVersionID, "car", weekday, slot, 1)
	s.baseline("", "human", weekday, slot, 1)
	s.run(t)

	events, anomalies := s.occupancy()
	if len(anomalies) != 0 || len(events) != 1 {
		t.Fatalf("events = %d, anomalies = %+v; want one event and no anomaly", len(events), anomalies)
	}
	if e := events[0]; e.IsAnomaly || len(e.BaselineIDs) != 0 || e.Attributes["p99_threshold"] != nil {
		t.Errorf("event = %+v; want a normal event with no baseline or threshold", e)
	}
}

// Requirement: U2-20-04
// Every increase above P99 is a new anomaly, also when the count was already above it.
// With P99 3 the count goes 4, 6, 5, 7 and 7 again: the increases to 4, 6 and 7 are
// anomalies, the drop to 5 and the unchanged 7 are not.
func TestU2_20_04_EachIncreaseAboveP99IsANewAnomaly(t *testing.T) {
	first := zoneNow.Add(-25 * time.Minute)
	var counts []repository.ZoneObjectCount
	for i, n := range []int{4, 6, 5, 7, 7} {
		counts = append(counts, zoneCount(first.Add(time.Duration(i)*time.Minute), "Human", n))
	}
	s := newZoneScenario(counts...)
	s.zeroBaseline("human", first, 3)
	s.run(t)

	_, anomalies := s.occupancy()
	var observed []float64
	for _, a := range anomalies {
		observed = append(observed, a.ObservedValue)
	}
	if len(observed) != 3 || observed[0] != 4 || observed[1] != 6 || observed[2] != 7 {
		t.Errorf("anomalies observed %v; want 4, 6 and 7", observed)
	}
}

// Requirement: U2-20-04
// The processor reruns the last hour every minute. A rerun over the same count adds no
// new event or anomaly.
func TestU2_20_04_RerunAddsNothing(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newZoneScenario(zoneCount(rise, "Human", 5))
	s.zeroBaseline("human", rise, 2)
	s.run(t)
	s.proc.now = func() time.Time { return zoneNow.Add(time.Minute) }
	s.run(t)

	events, anomalies := s.occupancy()
	if len(events) != 1 || len(anomalies) != 1 {
		t.Errorf("after rerun: events = %d, anomalies = %d; want 1 and 1", len(events), len(anomalies))
	}
}

// Requirement: U2-20-05
// The anomaly stores the camera ID, zone, object class, timestamp, observed occupancy,
// P99 threshold and baseline reference, and links the T1-18 event.
func TestU2_20_05_StoresTheAnomalyFields(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	count := zoneCount(rise, "Human", 5)
	s := newZoneScenario(count)
	baselineID := s.zeroBaseline("human", rise, 2)
	s.run(t)

	events, anomalies := s.occupancy()
	if len(events) != 1 || len(anomalies) != 1 {
		t.Fatalf("events = %d, anomalies = %d; want 1 and 1", len(events), len(anomalies))
	}
	e, a := events[0], anomalies[0]
	if e.CameraID != zoneTestCamera || !e.StartTime.Equal(rise) || !a.DetectedAt.Equal(rise) {
		t.Errorf("camera %q, start %v, detected %v; want %q and %v", e.CameraID, e.StartTime, a.DetectedAt, zoneTestCamera, rise)
	}
	if e.ZoneVersionID == nil || *e.ZoneVersionID != zoneTestVersionID || e.Attributes["zone_id"] != zoneTestZoneID {
		t.Errorf("zone version %v, zone %v; want %s and %s", e.ZoneVersionID, e.Attributes["zone_id"], zoneTestVersionID, zoneTestZoneID)
	}
	if e.ObjectType != "human" || a.ObjectType != "human" {
		t.Errorf("class: event %q, anomaly %q; want human", e.ObjectType, a.ObjectType)
	}
	if a.ObservedValue != 5 || e.Attributes["observed_occupancy"] != 5 || a.ThresholdValue == nil || *a.ThresholdValue != 2 || e.Attributes["p99_threshold"] != 2.0 {
		t.Errorf("observed %v (%v), threshold %v (%v); want 5 and 2", a.ObservedValue, e.Attributes["observed_occupancy"], a.ThresholdValue, e.Attributes["p99_threshold"])
	}
	if a.BaselineID != baselineID || len(e.BaselineIDs) != 1 || e.BaselineIDs[0] != baselineID {
		t.Errorf("baseline: anomaly %q, event %v; want %s", a.BaselineID, e.BaselineIDs, baselineID)
	}
	if e.Attributes["source_event_id"] != count.EventID {
		t.Errorf("source event = %v; want %s", e.Attributes["source_event_id"], count.EventID)
	}
}

// Requirement: U2-20-02
// A count that arrives exactly at the start of an interval belongs to that interval, not
// to the one before. With 1 person from 12:00, 5 at exactly 12:30 and 0 at 12:45, the
// interval maxima are 1 and 5.
func TestU2_20_02_CountAtTheIntervalBoundaryBelongsToTheNextInterval(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 10, h, m, 0, 0, time.UTC) }
	got := intervalMaxima([]repository.ZoneObjectCount{
		{Count: 1, Time: at(12, 0)},
		{Count: 5, Time: at(12, 30)},
		{Count: 0, Time: at(12, 45)},
	}, at(12, 0), at(13, 0))
	if len(got) != 2 || got[0].Max != 1 || got[1].Max != 5 {
		t.Errorf("maxima = %+v; want 1 for 12:00 and 5 for 12:30", got)
	}
}

// Requirement: U2-20-06
// A count without a zone, or for a zone the camera does not have, is not a reliable
// occupancy count: nothing is stored or assessed, even with a low P99 for the context.
func TestU2_20_06_CountWithoutAKnownZoneIsNotAssessed(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	noZone := zoneCount(rise, "Human", 5)
	noZone.ZoneID = ""
	unknownZone := zoneCount(rise.Add(time.Minute), "Human", 5)
	unknownZone.ZoneID = "55555555-5555-5555-5555-555555555555"
	s := newZoneScenario(noZone, unknownZone)
	s.zeroBaseline("human", rise, 1)
	s.run(t)

	if events, anomalies := s.occupancy(); len(events) != 0 || len(anomalies) != 0 {
		t.Errorf("events = %+v, anomalies = %+v; want none", events, anomalies)
	}
}
