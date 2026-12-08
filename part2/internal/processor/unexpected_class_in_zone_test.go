package processor

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	zoneTestCamera    = "00000000-0000-0000-0000-0000000000c1"
	zoneTestZoneID    = "11111111-1111-1111-1111-111111111111"
	zoneTestVersionID = "22222222-2222-2222-2222-222222222222"
	zoneOtherVersion  = "33333333-3333-3333-3333-333333333333"
)

// zoneCountReader adds the T1-18 zone_object_count reader to the shared mockReader.
type zoneCountReader struct {
	*mockReader
	counts []repository.ZoneObjectCount
	// scores are the median class scores QueryTrackClassScores serves.
	scores []repository.TrackClassScore
	// scoresErr, when set, is the error QueryTrackClassScores returns.
	scoresErr error
}

func (r *zoneCountReader) QueryTrackClassScores(_ context.Context, _, _ time.Time, trackIDs []string) ([]repository.TrackClassScore, error) {
	if r.scoresErr != nil {
		return nil, r.scoresErr
	}
	var out []repository.TrackClassScore
	for _, s := range r.scores {
		if slices.Contains(trackIDs, s.TrackID) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (r *zoneCountReader) QueryZoneObjectCounts(_ context.Context, start, stop time.Time) ([]repository.ZoneObjectCount, error) {
	var out []repository.ZoneObjectCount
	for _, c := range r.counts {
		if !c.Time.Before(start) && c.Time.Before(stop) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (r *zoneCountReader) QueryLatestZoneObjectCounts(_ context.Context, from, before time.Time) ([]repository.ZoneObjectCount, error) {
	return latestZoneCounts(r.counts, from, before), nil
}

// zoneScenario is one processor over a fake count stream, with one zone version.
type zoneScenario struct {
	now    time.Time
	reader *zoneCountReader
	writer *mockWriter
	proc   *Processor
}

// zoneNow is a Tuesday, so the baseline context is weekday 2.
var zoneNow = time.Date(2026, 11, 17, 12, 30, 0, 0, time.UTC)

func newZoneScenario(counts ...repository.ZoneObjectCount) *zoneScenario {
	writer := &mockWriter{zoneVersions: []domain.ZoneVersion{{
		ZoneVersionID: zoneTestVersionID, ZoneID: zoneTestZoneID, VersionNumber: 1,
		ValidFrom: zoneNow.AddDate(0, -1, 0),
	}}}
	reader := &zoneCountReader{mockReader: &mockReader{}, counts: counts}
	proc := New(reader, writer, zoneTestCamera, "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return zoneNow }
	return &zoneScenario{now: zoneNow, reader: reader, writer: writer, proc: proc}
}

// zoneCount is one T1-18 event: the new count of a class in the test zone.
func zoneCount(at time.Time, class string, n int) repository.ZoneObjectCount {
	return repository.ZoneObjectCount{
		EventID: "zc-" + class + "-" + at.Format("150405"), ChannelID: "1", ZoneID: zoneTestZoneID,
		ObjectType: class, Count: n, Time: at,
	}
}

// baseline stores one occupancy baseline row. zoneVersion "" is a camera-wide row.
func (s *zoneScenario) baseline(zoneVersion, class string, weekday, slot int16, p99 float64) string {
	var zv *string
	if zoneVersion != "" {
		zv = &zoneVersion
	}
	computed := s.now.AddDate(0, 0, -1) // inside the 14-day schedule: no recalculation runs
	id, err := s.writer.WriteBaseline(context.Background(), domain.BaselineRecord{
		CameraID: zoneTestCamera, ChannelID: "1", ZoneVersionID: zv, ObjectType: class,
		EventTypeID: zoneOccupancyEventTypeID, MetricName: zoneOccupancyMetricName, Unit: "objects",
		Weekday: weekday, TimeSlot: slot, Timezone: "UTC", BufferMinutes: 60, SampleCount: 100,
		Statistics: domain.BaselineStatistics{P99: p99}, CalculationVersion: "v1",
		ComputedAt: computed, ValidFrom: computed,
	})
	if err != nil {
		panic(err)
	}
	return id
}

// zeroBaseline stores the matching row for a rise at `at`.
func (s *zoneScenario) zeroBaseline(class string, at time.Time, p99 float64) string {
	return s.baseline(zoneTestVersionID, class, ISOWeekday(at), TimeSlot(at), p99)
}

func (s *zoneScenario) run(t *testing.T) {
	t.Helper()
	if err := s.proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func (s *zoneScenario) unexpected() []domain.AnomalyRecord {
	var out []domain.AnomalyRecord
	for _, a := range s.writer.anomalies {
		if a.AnomalyType == unexpectedClassAnomalyType {
			out = append(out, a)
		}
	}
	return out
}

// Requirement: U2-22-01
// WHEN the T1-18 count of an object class in a camera zone rises from 0 to at least 1,
// THE system SHALL retrieve the latest matching P99 baseline for the camera, zone,
// object class, interval, and day of week from PostgreSQL.
// The test proves the lookup uses exactly that context: rows for the next interval,
// another weekday, another class, another zone and the whole camera never decide the outcome.
func TestU2_22_01_UsesBaselineOfMatchingContext(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	for _, tc := range []struct {
		name          string
		matching      float64
		others        float64
		wantAnomalies int
	}{
		{"matching baseline is 0 and every other row is above 0", 0, 5, 1},
		{"matching baseline is above 0 and every other row is 0", 3, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newZoneScenario(zoneCount(rise, "Human", 1))
			wd, slot := ISOWeekday(rise), TimeSlot(rise)
			s.baseline(zoneTestVersionID, "human", wd, slot, tc.matching)
			s.baseline(zoneTestVersionID, "human", wd, slot+1, tc.others)
			s.baseline(zoneTestVersionID, "human", wd%7+1, slot, tc.others)
			s.baseline(zoneTestVersionID, "car", wd, slot, tc.others)
			s.baseline(zoneOtherVersion, "human", wd, slot, tc.others)
			s.baseline("", "human", wd, slot, tc.others)
			s.run(t)
			if got := len(s.unexpected()); got != tc.wantAnomalies {
				t.Errorf("anomalies = %d; want %d", got, tc.wantAnomalies)
			}
		})
	}
}

// Requirement: U2-22-06
// WHEN the matching P99 baseline is 0, THE system SHALL record an "unexpected object
// class in zone" anomaly within one Part 2 processing cycle.
// Test cases 06-a to 06-d of T2-22. The test proves one processing cycle (one Run)
// records one anomaly for a rise from 0 against a zero baseline, while a positive
// baseline (T2-20's case) and a count of 0 record none.
func TestU2_22_06_RecordsAnomalyWhenBaselineIsZero(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	for _, tc := range []struct {
		name      string
		counts    []repository.ZoneObjectCount
		p99       float64
		wantCount int
		wantValue float64
	}{
		{"one object enters", []repository.ZoneObjectCount{zoneCount(rise, "Human", 1)}, 0, 1, 1},
		{"two objects enter in the same frame", []repository.ZoneObjectCount{zoneCount(rise, "Human", 2)}, 0, 1, 2},
		{"baseline above 0 belongs to T2-20", []repository.ZoneObjectCount{zoneCount(rise, "Human", 1)}, 1, 0, 0},
		{"a count of 0 is not a rise", []repository.ZoneObjectCount{zoneCount(rise, "Human", 0)}, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newZoneScenario(tc.counts...)
			s.zeroBaseline("human", rise, tc.p99)
			s.run(t)
			got := s.unexpected()
			if len(got) != tc.wantCount {
				t.Fatalf("anomalies = %d; want %d", len(got), tc.wantCount)
			}
			if tc.wantCount == 1 && got[0].ObservedValue != tc.wantValue {
				t.Errorf("observed = %v; want %v", got[0].ObservedValue, tc.wantValue)
			}
		})
	}
}

// Requirement: U2-22-06
// WHEN the matching P99 baseline is 0, THE system SHALL record an "unexpected object
// class in zone" anomaly within one Part 2 processing cycle.
// Test case 06-e of T2-22. Part 2 calls Run once per PROCESSING_INTERVAL (1 second by
// default), and each Run reads the batch [now-EVENT_LOOKBACK, now). The test runs
// cycles 1 second apart and proves the anomaly is recorded by the first cycle that can
// read the rise from InfluxDB, carries the time of the rise, and is not repeated by
// later cycles. A rise at a cycle's own time is outside that batch, so the next cycle
// records it. A rise that reaches InfluxDB after the cycle covering its time has run
// is recorded by the next cycle.
func TestU2_22_06_RecordedWithinOneProcessingCycle(t *testing.T) {
	const interval = time.Second // PROCESSING_INTERVAL default
	first := zoneNow.Add(-10 * time.Minute)
	for _, tc := range []struct {
		name       string
		rise       time.Time
		readableAt int // first cycle in which the count is in InfluxDB
		wantCycle  int // cycle that records the anomaly
	}{
		{"a rise just before a cycle is recorded by that cycle", first.Add(-time.Millisecond), 0, 0},
		{"a rise half a cycle earlier is recorded by that cycle", first.Add(-interval / 2), 0, 0},
		{"a rise at the cycle's own time is recorded by the next cycle", first, 0, 1},
		{"a rise that reaches InfluxDB after its cycle is recorded by the next cycle", first.Add(-interval / 2), 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newZoneScenario()
			s.zeroBaseline("human", tc.rise, 0)

			for cycle := 0; cycle < 4; cycle++ {
				if cycle == tc.readableAt {
					s.reader.counts = append(s.reader.counts, zoneCount(tc.rise, "Human", 1))
				}
				now := first.Add(time.Duration(cycle) * interval)
				s.proc.now = func() time.Time { return now }
				s.run(t)

				want := 0
				if cycle >= tc.wantCycle {
					want = 1
				}
				got := s.unexpected()
				if len(got) != want {
					t.Fatalf("after cycle %d at %v: anomalies = %d; want %d", cycle, now, len(got), want)
				}
				if want == 1 && !got[0].DetectedAt.Equal(tc.rise) {
					t.Errorf("after cycle %d: detected at %v; want the rise at %v", cycle, got[0].DetectedAt, tc.rise)
				}
			}
		})
	}
}

// Requirement: U2-22-03
// WHEN an anomaly is recorded, THE system SHALL store the camera ID, zone, object class,
// timestamp, observed count, P99 threshold, and baseline reference.
// The test proves each of the seven values lands on the stored event or anomaly.
func TestU2_22_03_StoresRequiredFields(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newZoneScenario(zoneCount(rise, "Human", 1))
	baselineID := s.zeroBaseline("human", rise, 0)
	s.run(t)

	if len(s.writer.anomalies) != 1 || len(s.writer.events) != 1 {
		t.Fatalf("got %d anomalies and %d events; want 1 of each", len(s.writer.anomalies), len(s.writer.events))
	}
	a, e := s.writer.anomalies[0], s.writer.events[0]
	if a.AnomalyType != unexpectedClassAnomalyType || a.ObjectType != "human" || a.ObservedValue != 1 ||
		a.ThresholdValue == nil || *a.ThresholdValue != 0 || a.BaselineID != baselineID ||
		!a.DetectedAt.Equal(rise) || a.EventID != e.EventID {
		t.Errorf("anomaly = %+v; want type %s, class human, observed 1, threshold 0, baseline %s, detected %v",
			a, unexpectedClassAnomalyType, baselineID, rise)
	}
	if e.CameraID != zoneTestCamera || e.ChannelID != "1" || e.ObjectType != "human" ||
		e.EventTypeID != unexpectedClassEventTypeID || !e.IsAnomaly || !e.StartTime.Equal(rise) {
		t.Errorf("event = %+v; want camera %s, channel 1, class human, type %d, anomaly, start %v",
			e, zoneTestCamera, unexpectedClassEventTypeID, rise)
	}
	if e.ZoneVersionID == nil || *e.ZoneVersionID != zoneTestVersionID || e.Attributes["zone_id"] != zoneTestZoneID ||
		e.Attributes["object_count"] != 1 {
		t.Errorf("zone/count = %v %v %v; want version %s, zone_id %s, object_count 1",
			e.ZoneVersionID, e.Attributes["zone_id"], e.Attributes["object_count"], zoneTestVersionID, zoneTestZoneID)
	}
	if len(e.BaselineIDs) != 1 || e.BaselineIDs[0] != baselineID {
		t.Errorf("event baselines = %v; want [%s]", e.BaselineIDs, baselineID)
	}
}

// Requirement: U2-22-07
// WHEN an anomaly has been recorded for the same camera, zone, and object class within the
// previous 24 hours and the count has not returned to 0, THE system SHALL NOT record another
// anomaly.
// Formerly named TestU2_22_04_OneAnomalyPerEpisode. The test proves a further rise (1 to 2) is silent, a new rise after a return to 0 is
// recorded, a count already above 0 before the window does not look like a rise, classes
// are independent, and a rerun over the same window adds nothing.
func TestU2_22_07_OneAnomalyPerEpisode(t *testing.T) {
	at := func(minutesBeforeNow int) time.Time {
		return zoneNow.Add(-time.Duration(minutesBeforeNow) * time.Minute)
	}

	t.Run("a further rise and a fall to 1 stay silent, a new rise after 0 is recorded", func(t *testing.T) {
		s := newZoneScenario(
			zoneCount(at(50), "Human", 1), zoneCount(at(40), "Human", 2),
			zoneCount(at(30), "Human", 0), zoneCount(at(20), "Human", 1))
		s.zeroBaseline("human", at(50), 0) // 11:40 is slot 23
		s.zeroBaseline("human", at(20), 0) // 12:10 is slot 24
		s.zeroBaseline("human", at(40), 0)
		s.run(t)
		got := s.unexpected()
		if len(got) != 2 || !got[0].DetectedAt.Equal(at(50)) || !got[1].DetectedAt.Equal(at(20)) {
			t.Errorf("anomalies = %+v; want two, detected at %v and %v", got, at(50), at(20))
		}
	})
	t.Run("a count already above 0 before the window is not a rise", func(t *testing.T) {
		s := newZoneScenario(zoneCount(zoneNow.Add(-3*time.Hour), "Human", 1), zoneCount(at(20), "Human", 2))
		s.zeroBaseline("human", at(20), 0)
		s.run(t)
		if got := len(s.unexpected()); got != 0 {
			t.Errorf("anomalies = %d; want 0", got)
		}
	})
	t.Run("classes in the same zone are independent", func(t *testing.T) {
		s := newZoneScenario(zoneCount(at(25), "Human", 1), zoneCount(at(20), "Car", 1))
		s.zeroBaseline("human", at(25), 0)
		s.zeroBaseline("car", at(20), 0)
		s.run(t)
		if got := len(s.unexpected()); got != 2 {
			t.Errorf("anomalies = %d; want 2", got)
		}
	})
	t.Run("a rerun over the same window records nothing new", func(t *testing.T) {
		s := newZoneScenario(zoneCount(at(20), "Human", 1))
		s.zeroBaseline("human", at(20), 0)
		s.run(t)
		s.run(t)
		if got := len(s.unexpected()); got != 1 {
			t.Errorf("anomalies = %d; want 1", got)
		}
	})
}

// Requirement: U2-22-07
// Test case 07-e of T2-22: a car parks in the zone and stays, then a second
// car enters (1 → 2). The last count before the batch is read however old it
// is, so 1 → 2 is not a rise from 0 and gives no anomaly. Earlier
// versions did not read a count more than 24 hours before the batch, and 1 → 2
// gave one anomaly.
func TestU2_22_07_ACountOfAnyAgeIsThePreviousCount(t *testing.T) {
	second := zoneNow.Add(-20 * time.Minute)
	for _, tc := range []struct {
		parked time.Duration
		want   int
	}{{3 * time.Hour, 0}, {23 * time.Hour, 0}, {25 * time.Hour, 0}, {25*time.Hour + 20*time.Second, 0}, {26 * time.Hour, 0}, {48 * time.Hour, 0}, {30 * 24 * time.Hour, 0}} {
		t.Run(fmt.Sprintf("first car %v before", tc.parked), func(t *testing.T) {
			s := newZoneScenario(zoneCount(zoneNow.Add(-tc.parked), "Car", 1), zoneCount(second, "Car", 2))
			s.zeroBaseline("car", second, 0)
			s.run(t)
			if got := len(s.unexpected()); got != tc.want {
				t.Errorf("anomalies = %d; want %d", got, tc.want)
			}
		})
	}
}

// Requirement: U2-22-07
// Test case 07-e of T2-22 over successive processing cycles. A cycle evaluates
// the rises of its last EVENT_LOOKBACK (1 hour by default), and every cycle that
// evaluates the rise (1 → 2) sees the count of 1 before it, however long it has
// held. So the rise is never recorded, nor the next one (2 → 3). In earlier
// versions a cycle saw an earlier count only if it was at most 24 hours before its
// window, and a count unchanged for longer gave one anomaly about 25 hours after
// it last changed.
func TestU2_22_07_ARiseAfterAHeldCountIsNeverRecorded(t *testing.T) {
	rise := zoneNow.Add(-2 * time.Hour) // the second car enters, 1 → 2
	var cycles []time.Duration          // after the rise: every minute while it is in the window, and one after
	for d := time.Second; d < queryWindow; d += time.Minute {
		cycles = append(cycles, d)
	}
	cycles = append(cycles, queryWindow, queryWindow+time.Second)
	parked := func(before time.Duration) []repository.ZoneObjectCount {
		return []repository.ZoneObjectCount{zoneCount(rise.Add(-before), "Car", 1)}
	}

	for _, tc := range []struct {
		name    string
		history []repository.ZoneObjectCount // the counts before the rise
		// recordedAfter is the time after the rise of the cycle that records
		// it; 0 means that no cycle does.
		recordedAfter time.Duration
	}{
		{"unchanged for 23 hours", parked(23 * time.Hour), 0},
		{"unchanged for exactly 24 hours", parked(24 * time.Hour), 0},
		{"unchanged for 24.5 hours", parked(24*time.Hour + 30*time.Minute), 0},
		{"unchanged for 25.5 hours", parked(25*time.Hour + 30*time.Minute), 0},
		{"unchanged for 48 hours", parked(48 * time.Hour), 0},
		{"unchanged for 30 days", parked(30 * 24 * time.Hour), 0},
		{"parked 30 hours, but the count last changed 9 hours before", append(parked(30*time.Hour),
			zoneCount(rise.Add(-10*time.Hour), "Car", 2), zoneCount(rise.Add(-9*time.Hour), "Car", 1)), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			counts := slices.Concat(tc.history, []repository.ZoneObjectCount{zoneCount(rise, "Car", 2), zoneCount(rise.Add(10*time.Minute), "Car", 3)})
			s := newZoneScenario(counts...)
			s.zeroBaseline("car", rise, 0)
			var now time.Time
			s.proc.now = func() time.Time { return now }

			// Act
			var recordedAfter time.Duration
			for _, d := range cycles {
				now = rise.Add(d)
				s.run(t)
				if recordedAfter == 0 && len(s.unexpected()) > 0 {
					recordedAfter = d
				}
			}

			// Assert
			got := s.unexpected()
			if recordedAfter != tc.recordedAfter {
				t.Errorf("recorded by the cycle %v after the rise; want %v (0 = never)", recordedAfter, tc.recordedAfter)
			}
			if tc.recordedAfter == 0 {
				if len(got) != 0 {
					t.Errorf("anomalies = %+v; want none", got)
				}
				return
			}
			if len(got) != 1 || !got[0].DetectedAt.Equal(rise) || got[0].ObservedValue != 2 {
				t.Errorf("anomalies = %+v; want one, detected at %v with count 2", got, rise)
			}
		})
	}
}

// Requirement: U2-22-05
// WHEN no matching baseline exists, THE system SHALL not perform an assessment.
// The test proves a rise with no baseline row, and a rise in a zone that has no active
// version, record no anomaly.
func TestU2_22_05_NoBaselineNoAssessment(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)

	t.Run("no baseline row", func(t *testing.T) {
		s := newZoneScenario(zoneCount(rise, "Human", 1))
		s.run(t)
		if got := len(s.writer.anomalies); got != 0 {
			t.Errorf("anomalies = %d; want 0", got)
		}
	})
	t.Run("unknown zone", func(t *testing.T) {
		c := zoneCount(rise, "Human", 1)
		c.ZoneID = "99999999-9999-9999-9999-999999999999"
		s := newZoneScenario(c)
		s.zeroBaseline("human", rise, 0)
		s.run(t)
		if got := len(s.writer.anomalies); got != 0 {
			t.Errorf("anomalies = %d; want 0", got)
		}
	})
}

// Requirement: U2-22-01
// WHEN the T1-18 count of an object class in a camera zone rises from 0 to at least 1,
// THE system SHALL retrieve the latest matching P99 baseline ... from PostgreSQL.
// The test proves "latest": when a context has an older and a newer baseline version,
// only the newer one decides.
func TestU2_22_01_UsesLatestBaselineVersion(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	for _, tc := range []struct {
		name          string
		older, newer  float64
		wantAnomalies int
	}{
		{"a newer positive baseline replaces an older zero", 0, 4, 0},
		{"a newer zero baseline replaces an older positive", 4, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newZoneScenario(zoneCount(rise, "Human", 1))
			s.zeroBaseline("human", rise, tc.older)
			s.zeroBaseline("human", rise, tc.newer)
			s.run(t)
			if got := len(s.unexpected()); got != tc.wantAnomalies {
				t.Errorf("anomalies = %d; want %d", got, tc.wantAnomalies)
			}
		})
	}
}

// Requirement: U2-22-07
// WHEN an anomaly has been recorded for the same camera, zone, and object class within the
// previous 24 hours and the count has not returned to 0, THE system SHALL NOT record another
// anomaly.
// Formerly named TestU2_22_04_ZonesAreIndependent. The test proves an anomaly in one zone does not hide the same class entering another zone.
func TestU2_22_07_ZonesAreIndependent(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	const otherZone = "44444444-4444-4444-4444-444444444444"
	inOther := zoneCount(rise.Add(time.Minute), "Human", 1)
	inOther.ZoneID = otherZone
	s := newZoneScenario(zoneCount(rise, "Human", 1), inOther)
	s.writer.zoneVersions = append(s.writer.zoneVersions, domain.ZoneVersion{
		ZoneVersionID: zoneOtherVersion, ZoneID: otherZone, VersionNumber: 1, ValidFrom: zoneNow.AddDate(0, -1, 0),
	})
	s.zeroBaseline("human", rise, 0)
	s.baseline(zoneOtherVersion, "human", ISOWeekday(rise), TimeSlot(rise), 0)
	s.run(t)
	got := s.unexpected()
	if len(got) != 2 {
		t.Fatalf("anomalies = %d; want 2, one per zone", len(got))
	}
	if got[0].EventID == got[1].EventID {
		t.Errorf("both anomalies share event %s; want one event per zone", got[0].EventID)
	}
}

// Requirement: U2-29-01
// A Head and a Human enter a zone where neither is usual. Only the Human is
// an unexpected class: the Head is ignored, also with a Head baseline stored
// before T2-29.
func TestU2_29_01_HeadEnteringAZoneIsNotAnUnexpectedClass(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newZoneScenario(zoneCount(rise, "Head", 1), zoneCount(rise, "Human", 1))
	s.zeroBaseline("head", rise, 0)
	s.zeroBaseline("human", rise, 0)

	s.run(t)

	got := s.unexpected()
	if len(got) != 1 || got[0].ObjectType != "human" {
		t.Fatalf("anomalies = %+v; want one, for the Human", got)
	}
}

// Requirement: U2-22-01
// Within one run the zone versions of a channel are read once, and the baseline of each
// context (zone version, class and slot) once, however many rises use them. Each rise
// still gets the baseline of its own zone, class and slot.
func TestU2_22_01_ZoneVersionsAndBaselinesAreReadOncePerRun(t *testing.T) {
	const otherZoneID = "11111111-1111-1111-1111-1111111111b2"
	at := func(hour, minute int) time.Time { return time.Date(2026, 11, 17, hour, minute, 0, 0, time.UTC) }
	otherZone := func(when time.Time, class string, n int) repository.ZoneObjectCount {
		c := zoneCount(when, class, n)
		c.EventID, c.ZoneID = "zc-other-"+class+"-"+when.Format("150405"), otherZoneID
		return c
	}
	s := newZoneScenario(
		zoneCount(at(11, 52), "car", 1),    // rise, slot 23: P99 0
		zoneCount(at(11, 55), "car", 0),    // back to 0
		zoneCount(at(11, 58), "car", 1),    // rise, slot 23: P99 0
		zoneCount(at(12, 1), "car", 0),     // back to 0
		zoneCount(at(12, 5), "car", 2),     // rise, slot 24: P99 3, T2-20's case
		zoneCount(at(12, 6), "bicycle", 1), // rise, slot 24: P99 0
		otherZone(at(12, 7), "bicycle", 1), // rise, other zone, slot 24: P99 0
	)
	s.writer.zoneVersions = append(s.writer.zoneVersions, domain.ZoneVersion{
		ZoneVersionID: zoneOtherVersion, ZoneID: otherZoneID, VersionNumber: 1, ValidFrom: zoneNow.AddDate(0, -1, 0),
	})
	carSlot23 := s.baseline(zoneTestVersionID, "car", ISOWeekday(zoneNow), 23, 0)
	s.baseline(zoneTestVersionID, "car", ISOWeekday(zoneNow), 24, 3)
	bicycle := s.baseline(zoneTestVersionID, "bicycle", ISOWeekday(zoneNow), 24, 0)
	otherBicycle := s.baseline(zoneOtherVersion, "bicycle", ISOWeekday(zoneNow), 24, 0)

	if err := s.proc.runUnexpectedClassesInZone(context.Background(), at(11, 50), zoneNow); err != nil {
		t.Fatalf("runUnexpectedClassesInZone: %v", err)
	}

	if s.writer.zoneQueryCount != 1 {
		t.Errorf("ZoneVersionsInWindow calls = %d; want 1 for channel 1 across 5 rises", s.writer.zoneQueryCount)
	}
	if s.writer.latestBaselineCount != 4 {
		t.Errorf("LatestBaseline calls = %d; want 4, one per context across 5 rises", s.writer.latestBaselineCount)
	}
	type found struct {
		baselineID, zoneID string
		at                 time.Time
	}
	var got []found
	for _, a := range s.unexpected() {
		for _, e := range s.writer.events {
			if e.EventID == a.EventID {
				got = append(got, found{a.BaselineID, fmt.Sprint(e.Attributes["zone_id"]), a.DetectedAt})
			}
		}
	}
	want := []found{
		{carSlot23, zoneTestZoneID, at(11, 52)},
		{carSlot23, zoneTestZoneID, at(11, 58)},
		{bicycle, zoneTestZoneID, at(12, 6)},
		{otherBicycle, otherZoneID, at(12, 7)},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("anomalies = %v; want %v", got, want)
	}
}

// Requirement: U2-20-03, U2-22-01
// With DEMO_BASELINE_STUBS on, the zone occupancy demo stubs belong to the
// unexpected-class detector: it flags the car rise against the car stub with P99 0,
// and the occupancy detector ignores both stubs (isUnexpectedClassStub). The two
// detectors keep separate baseline caches, so one does not reuse the other's read.
func TestU2_20_03_U2_22_01_DemoStubBaselinesApplyToUnexpectedClassOnly(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newZoneScenario(
		zoneCount(rise, "human", 5),
		zoneCount(rise, "car", 1),
	)
	s.proc.demoStubs = true
	stub := func(class string, p99 float64) string {
		zv := zoneTestVersionID
		computed := s.now.AddDate(0, 0, -1)
		id, err := s.writer.WriteBaseline(context.Background(), domain.BaselineRecord{
			CameraID: zoneTestCamera, ChannelID: "1", ZoneVersionID: &zv, ObjectType: class,
			EventTypeID: zoneOccupancyEventTypeID, MetricName: zoneOccupancyMetricName, Unit: "objects",
			Weekday: ISOWeekday(rise), TimeSlot: TimeSlot(rise), Timezone: "UTC", BufferMinutes: 60,
			Statistics: domain.BaselineStatistics{P99: p99}, CalculationVersion: "demo-stub-v1",
			ComputedAt: computed, ValidFrom: computed,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	stub("human", 2)
	carStub := stub("car", 0)

	start := zoneNow.Add(-time.Hour)
	if err := s.proc.runUnusualZoneOccupancy(context.Background(), start, zoneNow); err != nil {
		t.Fatalf("runUnusualZoneOccupancy: %v", err)
	}
	if err := s.proc.runUnexpectedClassesInZone(context.Background(), start, zoneNow); err != nil {
		t.Fatalf("runUnexpectedClassesInZone: %v", err)
	}

	if len(s.writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies; want 1, the car entry against the car stub", len(s.writer.anomalies))
	}
	if a := s.writer.anomalies[0]; a.AnomalyType == zoneOccupancyAnomalyType || a.BaselineID != carStub {
		t.Errorf("anomaly = %s on baseline %s; want the unexpected class on the car stub %s", a.AnomalyType, a.BaselineID, carStub)
	}
	if got := s.unexpected(); len(got) != 1 {
		t.Errorf("unexpected-class anomalies = %d; want 1, the car", len(got))
	}
}
