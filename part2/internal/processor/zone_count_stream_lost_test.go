package processor

import (
	"context"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// streamLostCount is the count Part 1 writes when the camera channel stopped
// sending and its tracks were ended.
func streamLostCount(at time.Time, class string) repository.ZoneObjectCount {
	c := zoneCount(at, class, 0)
	c.Reason = repository.ZoneCountReasonStreamLost
	return c
}

// crowdBaseline stores the crowd disappearance baseline of the test zone for
// the context of at.
func (s *zoneScenario) crowdBaseline(t *testing.T, at time.Time, p99 float64) {
	t.Helper()
	zv := zoneTestVersionID
	computed := s.now.AddDate(0, 0, -1)
	if _, err := s.writer.WriteBaseline(context.Background(), domain.BaselineRecord{
		CameraID: zoneTestCamera, ChannelID: "1", ZoneVersionID: &zv, ObjectType: "human",
		EventTypeID: suddenCrowdEventTypeID, MetricName: suddenCrowdMetricName, Unit: suddenCrowdUnit,
		Weekday: ISOWeekday(at), TimeSlot: TimeSlot(at), Timezone: "UTC", BufferMinutes: 60, SampleCount: 100,
		Statistics: domain.BaselineStatistics{P99: p99}, CalculationVersion: "v1",
		ComputedAt: computed, ValidFrom: computed.AddDate(0, -1, 0),
	}); err != nil {
		t.Fatal(err)
	}
}

func minutesBefore(n int) time.Time { return zoneNow.Add(-time.Duration(n) * time.Minute) }

// An object that stays in the zone through a camera outage is not a new
// unexpected class when the camera comes back: the count after the outage is
// compared with the one before it, not with the marked 0.
func TestU2_22_07_AnObjectThatStaysThroughAStreamOutageIsNotANewEpisode(t *testing.T) {
	t.Run("outage inside the window", func(t *testing.T) {
		s := newZoneScenario(
			zoneCount(minutesBefore(50), "Human", 1),
			streamLostCount(minutesBefore(40), "Human"),
			zoneCount(minutesBefore(30), "Human", 1))
		s.zeroBaseline("human", minutesBefore(50), 0)
		s.zeroBaseline("human", minutesBefore(30), 0)
		s.run(t)
		if got := s.unexpected(); len(got) != 1 || !got[0].DetectedAt.Equal(minutesBefore(50)) {
			t.Errorf("anomalies = %+v; want one, at the first rise %v", got, minutesBefore(50))
		}
	})
	t.Run("outage before the window, read as the seed", func(t *testing.T) {
		s := newZoneScenario(
			zoneCount(zoneNow.Add(-3*time.Hour), "Human", 1),
			streamLostCount(zoneNow.Add(-2*time.Hour), "Human"),
			zoneCount(minutesBefore(20), "Human", 1))
		s.zeroBaseline("human", minutesBefore(20), 0)
		s.run(t)
		if got := len(s.unexpected()); got != 0 {
			t.Errorf("anomalies = %d; want 0: the seed is the count before the outage", got)
		}
	})
	t.Run("outage more than 24 hours before the window", func(t *testing.T) {
		s := newZoneScenario(
			zoneCount(zoneNow.Add(-40*time.Hour), "Human", 1),
			streamLostCount(zoneNow.Add(-30*time.Hour), "Human"),
			zoneCount(minutesBefore(20), "Human", 1))
		s.zeroBaseline("human", minutesBefore(20), 0)
		s.run(t)
		if got := len(s.unexpected()); got != 0 {
			t.Errorf("anomalies = %d; want 0: the seed is the count before the outage, however old", got)
		}
	})
}

// A group that stays in the zone through a camera outage is not a new rise in
// occupancy when the camera comes back.
// From the Process Manager's review: Part 1 writes an unmarked 0 in the first frame
// after an outage that shows the zone empty, so a different object that
// enters later is a new entry, also when the outage is read as the seed.
func TestU2_22_07_AnEntryAfterAnEmptyReturnIsANewEpisode(t *testing.T) {
	t.Run("outage inside the window", func(t *testing.T) {
		s := newZoneScenario(
			zoneCount(minutesBefore(50), "Human", 1),
			streamLostCount(minutesBefore(40), "Human"),
			zoneCount(minutesBefore(35), "Human", 0),
			zoneCount(minutesBefore(30), "Human", 1))
		s.zeroBaseline("human", minutesBefore(50), 0)
		s.zeroBaseline("human", minutesBefore(30), 0)
		s.run(t)
		if got := s.unexpected(); len(got) != 2 {
			t.Errorf("anomalies = %+v; want two, the entry before the outage and the one after it", got)
		}
	})
	t.Run("outage and empty return before the window, read as the seed", func(t *testing.T) {
		s := newZoneScenario(
			zoneCount(zoneNow.Add(-3*time.Hour), "Human", 1),
			streamLostCount(zoneNow.Add(-2*time.Hour), "Human"),
			zoneCount(zoneNow.Add(-90*time.Minute), "Human", 0),
			zoneCount(minutesBefore(20), "Human", 1))
		s.zeroBaseline("human", minutesBefore(20), 0)
		s.run(t)
		if got := s.unexpected(); len(got) != 1 || !got[0].DetectedAt.Equal(minutesBefore(20)) {
			t.Errorf("anomalies = %+v; want one, at the entry %v", got, minutesBefore(20))
		}
	})
}

func TestU2_20_04_AGroupThatStaysThroughAStreamOutageIsNotANewRise(t *testing.T) {
	s := newZoneScenario(
		zoneCount(minutesBefore(50), "Human", 5),
		streamLostCount(minutesBefore(40), "Human"),
		zoneCount(minutesBefore(30), "Human", 5))
	s.zeroBaseline("human", minutesBefore(50), 2)
	s.zeroBaseline("human", minutesBefore(30), 2)
	s.run(t)
	if _, got := s.occupancy(); len(got) != 1 || !got[0].DetectedAt.Equal(minutesBefore(50)) {
		t.Errorf("anomalies = %+v; want one, at the first rise %v", got, minutesBefore(50))
	}
}

// From the Product Manager's review: the crowd rule must see the marked 0 also when it is
// only in the seed range, before the raw read, or it reads the counts before
// and after the outage as a drop.
func TestStreamLostDropBeforeTheRawReadIsNotASuddenCrowdDisappearance(t *testing.T) {
	for _, tc := range []struct {
		name   string
		counts []repository.ZoneObjectCount
	}{
		{"fewer objects after the outage", []repository.ZoneObjectCount{
			zoneCount(zoneNow.Add(-3*time.Hour), "Human", 5),
			streamLostCount(zoneNow.Add(-2*time.Hour), "Human"),
			zoneCount(minutesBefore(20), "Human", 2)}},
		{"empty reconnect, then a person enters", []repository.ZoneObjectCount{
			zoneCount(zoneNow.Add(-3*time.Hour), "Human", 5),
			streamLostCount(zoneNow.Add(-2*time.Hour), "Human"),
			zoneCount(minutesBefore(20), "Human", 1)}},
		{"empty return confirmed by Part 1, outage in the seed", []repository.ZoneObjectCount{
			zoneCount(zoneNow.Add(-3*time.Hour), "Human", 5),
			streamLostCount(zoneNow.Add(-2*time.Hour), "Human"),
			zoneCount(minutesBefore(20), "Human", 0)}},
		{"empty return confirmed by Part 1, all in the raw read", []repository.ZoneObjectCount{
			zoneCount(minutesBefore(50), "Human", 5),
			streamLostCount(minutesBefore(40), "Human"),
			zoneCount(minutesBefore(30), "Human", 0)}},
		{"seven-minute outage seen in a later cycle", []repository.ZoneObjectCount{
			zoneCount(minutesBefore(63), "Human", 5),
			streamLostCount(minutesBefore(62), "Human"),
			zoneCount(minutesBefore(55), "Human", 2)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newZoneScenario(tc.counts...)
			last := tc.counts[len(tc.counts)-1]
			s.crowdBaseline(t, last.Time, 1)
			if err := s.proc.runSuddenCrowdDisappearance(context.Background(), zoneNow.Add(-time.Hour), zoneNow); err != nil {
				t.Fatal(err)
			}
			for _, a := range s.writer.anomalies {
				if a.AnomalyType == suddenCrowdAnomalyType {
					t.Errorf("sudden crowd disappearance recorded across an outage: %+v", a)
				}
			}
		})
	}
	t.Run("control: a real drop in the same place is recorded", func(t *testing.T) {
		s := newZoneScenario(zoneCount(minutesBefore(21), "Human", 5), zoneCount(minutesBefore(20), "Human", 2))
		s.crowdBaseline(t, minutesBefore(20), 1)
		if err := s.proc.runSuddenCrowdDisappearance(context.Background(), zoneNow.Add(-time.Hour), zoneNow); err != nil {
			t.Fatal(err)
		}
		if len(s.writer.anomalies) != 1 {
			t.Errorf("anomalies = %d; want 1", len(s.writer.anomalies))
		}
	})
}
