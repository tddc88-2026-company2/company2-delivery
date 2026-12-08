package processor

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// trackScenario is a zone scenario with Part 1's zone entries and track ends
// beside the counts.
type trackScenario struct {
	*zoneScenario
	reader *zoneCountReader
}

func newTrackScenario(counts ...repository.ZoneObjectCount) *trackScenario {
	s := newZoneScenario(counts...)
	return &trackScenario{zoneScenario: s, reader: s.proc.reader.(*zoneCountReader)}
}

// entered adds an entered_zone of track id into the test zone at at.
func (s *trackScenario) entered(id string, at time.Time) {
	s.reader.zoneEvents = append(s.reader.zoneEvents, repository.ZoneEvent{
		ChannelID: "1", ObjectType: "Human", TrackID: id, ZoneID: zoneTestZoneID, Entered: true, Time: at,
	})
}

// ended adds the track_features of track id, which Part 1 writes at the
// track's last detection.
func (s *trackScenario) ended(id string, at time.Time) {
	s.reader.durations = append(s.reader.durations, repository.TrackDuration{
		ChannelID: "1", ObjectType: "Human", TrackID: id, Duration: 5, Time: at,
	})
}

// Requirement: U2-22-07
// Dwell-move-back-and-forth: Part 1 loses a person inside the zone, the count
// falls to 0 one second later, and the camera brings the track back with the
// same ID. Back within 10 s of its end it is the same episode; later, a
// different ID, or a track that walked out of the zone first, is a new entry.
func TestU2_22_07_SameTrackBackWithinTenSecondsIsTheSameEpisode(t *testing.T) {
	first := zoneNow.Add(-20 * time.Minute)
	lost := first.Add(5 * time.Second) // the track's last detection
	for _, tc := range []struct {
		name     string
		back     time.Duration // from the track's end to the new entry
		returner string
		walkOut  bool
		want     int
	}{
		{"same ID back after 2.4 s", 2400 * time.Millisecond, "e8451722", false, 1},
		{"same ID back after exactly 10 s", 10 * time.Second, "e8451722", false, 1},
		{"same ID back after 12 s", 12 * time.Second, "e8451722", false, 2},
		{"a different ID within 10 s", 2400 * time.Millisecond, "other", false, 2},
		{"same ID that walked out of the zone first", 2400 * time.Millisecond, "e8451722", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emptied, end := lost.Add(time.Second), lost // Part 1's lost-track timeout
			if tc.walkOut {
				// It left the zone and was lost outside it a little later.
				emptied, end = lost.Add(-time.Second), lost.Add(time.Second)
			}
			back := end.Add(tc.back)
			s := newTrackScenario(zoneCount(first, "Human", 1), zoneCount(emptied, "Human", 0), zoneCount(back, "Human", 1))
			s.entered("e8451722", first)
			s.ended("e8451722", end)
			s.entered(tc.returner, back)
			s.zeroBaseline("human", first, 0)
			s.run(t)
			got := s.unexpected()
			if len(got) != tc.want {
				t.Fatalf("anomalies = %d; want %d", len(got), tc.want)
			}
			if !got[0].DetectedAt.Equal(first) {
				t.Errorf("first anomaly at %v; want the real entry at %v", got[0].DetectedAt, first)
			}
		})
	}
}

// Requirement: U2-22-07
// Two people enter in the same frame (0 to 2) and one of them is a track back
// within 10 s: the other is a new entry, so the rise is an anomaly.
func TestU2_22_07_ANewTrackBesideAReturningOneIsAnEntry(t *testing.T) {
	first := zoneNow.Add(-20 * time.Minute)
	lost := first.Add(5 * time.Second)
	back := lost.Add(3 * time.Second)
	s := newTrackScenario(zoneCount(first, "Human", 1), zoneCount(lost.Add(time.Second), "Human", 0), zoneCount(back, "Human", 2))
	s.entered("a", first)
	s.ended("a", lost)
	s.entered("a", back)
	s.entered("b", back)
	s.zeroBaseline("human", first, 0)
	s.run(t)
	if got := len(s.unexpected()); got != 2 {
		t.Errorf("anomalies = %d; want 2", got)
	}
}

// Requirement: U2-22-07
// The anomaly names the track that entered the zone as its subject, like an
// unattended item names the person who left it.
func TestU2_22_07_AnomalyCarriesTheEnteringTrackAsSubject(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newTrackScenario(zoneCount(rise, "Human", 1))
	s.entered("e8451722", rise)
	s.zeroBaseline("human", rise, 0)
	s.run(t)
	var events []domain.EventRecord
	for _, e := range s.writer.events {
		if e.EventTypeID == unexpectedClassEventTypeID {
			events = append(events, e)
		}
	}
	if len(events) != 1 {
		t.Fatalf("unexpected class events = %d; want 1", len(events))
	}
	want := []domain.TrackAssociation{{SourceTrackID: "e8451722", ObjectType: "human", Role: "subject"}}
	if got := events[0].AssociatedTracks; !slices.Equal(got, want) {
		t.Errorf("tracks = %+v; want %+v", got, want)
	}
}

// Requirement: U2-22-07
// A rise in the first 10 s of the batch is not decided, since the track end
// it is compared with could lie before the batch; an earlier cycle, whose
// batch started before it, decided it.
func TestU2_22_07_ARiseInTheFirstTenSecondsOfTheBatchIsLeftToAnEarlierCycle(t *testing.T) {
	batchStart := zoneNow.Add(-time.Hour)
	for _, tc := range []struct {
		after time.Duration
		want  int
	}{{5 * time.Second, 0}, {10 * time.Second, 1}} {
		t.Run(tc.after.String(), func(t *testing.T) {
			rise := batchStart.Add(tc.after)
			s := newZoneScenario(zoneCount(rise, "Human", 1))
			s.zeroBaseline("human", rise, 0)
			s.run(t)
			if got := len(s.unexpected()); got != tc.want {
				t.Errorf("anomalies = %d; want %d", got, tc.want)
			}
		})
	}
}

// Requirement: U2-22-01
// A rise counts as an entry only when an entering track's median camera class
// score is at least 0.5: the camera's wrong labels (a table called Bike, median
// 0.13 in Posture-change-1) are not entries, real objects (the bike in
// bike-picture, 0.71) are. Missing scores never hide an entry.
func TestU2_22_01_LowClassScoreIsNotAnEntry(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	score := func(id string, median float64) repository.TrackClassScore {
		return repository.TrackClassScore{TrackID: id, ObjectType: "Human", Median: median}
	}
	for _, tc := range []struct {
		name     string
		entering []string
		scores   []repository.TrackClassScore
		want     int
	}{
		{"bogus label, median 0.13", []string{"a"}, []repository.TrackClassScore{score("a", 0.13)}, 0},
		{"real object, median 0.71", []string{"a"}, []repository.TrackClassScore{score("a", 0.71)}, 1},
		{"median exactly 0.5", []string{"a"}, []repository.TrackClassScore{score("a", 0.5)}, 1},
		{"no scores for the track", []string{"a"}, nil, 1},
		{"one bogus and one real track", []string{"a", "b"}, []repository.TrackClassScore{score("a", 0.13), score("b", 0.71)}, 1},
		{"a high score of another class only", []string{"a"},
			[]repository.TrackClassScore{score("a", 0.13), {TrackID: "a", ObjectType: "Bike", Median: 0.9}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTrackScenario(zoneCount(rise, "Human", len(tc.entering)))
			for _, id := range tc.entering {
				s.entered(id, rise)
			}
			s.reader.scores = tc.scores
			s.zeroBaseline("human", rise, 0)
			s.run(t)
			if got := len(s.unexpected()); got != tc.want {
				t.Errorf("anomalies = %d; want %d", got, tc.want)
			}
		})
	}
}

// Requirement: U2-22-01
// A learned P99 below 1 means the class is usually not in the zone, so its
// entry is unexpected; from 1 up it is usual and left to T2-20.
func TestU2_22_01_LearnedBaselineBelowOneIsUnexpected(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	for _, tc := range []struct {
		p99  float64
		want int
	}{{0, 1}, {0.5, 1}, {0.99, 1}, {1, 0}, {2, 0}} {
		t.Run(fmt.Sprint(tc.p99), func(t *testing.T) {
			s := newTrackScenario(zoneCount(rise, "Human", 1))
			s.entered("a", rise)
			s.zeroBaseline("human", rise, tc.p99)
			s.run(t)
			if got := len(s.unexpected()); got != tc.want {
				t.Errorf("P99 %v: %d anomalies; want %d", tc.p99, got, tc.want)
			}
		})
	}
}

// Requirement: U2-22-01
// A failed score query does not hide the entry: the rise is flagged as without
// the check and the run goes on.
func TestU2_22_01_FailedScoreQueryStillFlags(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newTrackScenario(zoneCount(rise, "Human", 1))
	s.entered("a", rise)
	s.reader.scores = []repository.TrackClassScore{{TrackID: "a", ObjectType: "Human", Median: 0.13}}
	s.reader.scoresErr = errors.New("influxdb down")
	s.zeroBaseline("human", rise, 0)
	s.run(t)
	if got := len(s.unexpected()); got != 1 {
		t.Errorf("anomalies = %d; want 1", got)
	}
}

// Requirement: U2-22-01
// A low-score rise with a user's threshold of 0.05 still gets its demo stub, so
// T2-20 ignores it as for any rise: no unexpected class and no unusual zone
// occupancy (Posture-change-1 in the Hub, 5 Dec, gave three of the latter when
// the score was checked before the stub).
func TestU2_22_01_LowClassScoreStillWritesTheStub(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newStubScenario(valueRule(0.05), zoneCount(rise, "Bike", 1))
	reader := s.proc.reader.(*zoneCountReader)
	reader.zoneEvents = []repository.ZoneEvent{{ChannelID: "1", ObjectType: "Bike", TrackID: "a", ZoneID: zoneTestZoneID, Entered: true, Time: rise}}
	reader.scores = []repository.TrackClassScore{{TrackID: "a", ObjectType: "Bike", Median: 0.13}}
	s.run(t)
	if _, ok := s.occupancyStub("bike"); !ok {
		t.Error("no demo stub written for the low-score rise")
	}
	// The test writer answers every rule lookup with the rule, so other rules
	// (zone entry) may flag; only these two are about this rise.
	for _, a := range s.writer.anomalies {
		if a.AnomalyType == unexpectedClassAnomalyType || a.AnomalyType == zoneOccupancyAnomalyType {
			t.Errorf("anomaly %s; want none", a.AnomalyType)
		}
	}
}

// newStubScenario is a zone scenario with DEMO_BASELINE_STUBS on whose writer
// answers every threshold rule lookup with rule, when set.
func newStubScenario(rule *domain.ThresholdOverride, counts ...repository.ZoneObjectCount) *zoneScenario {
	writer := newRuleWriter(rule)
	writer.zoneVersions = []domain.ZoneVersion{{
		ZoneVersionID: zoneTestVersionID, ZoneID: zoneTestZoneID, VersionNumber: 1,
		ValidFrom: zoneNow.AddDate(0, -1, 0),
	}}
	reader := &zoneCountReader{mockReader: &mockReader{}, counts: counts}
	proc := New(reader, writer, zoneTestCamera, "UTC", 60, 4, true, zap.NewNop())
	proc.now = func() time.Time { return zoneNow }
	return &zoneScenario{now: zoneNow, writer: writer.mockWriter, proc: proc}
}

// occupancyStub returns the demo stub occupancy baseline of class, if written.
func (s *zoneScenario) occupancyStub(class string) (domain.BaselineRecord, bool) {
	for _, b := range s.writer.baselines {
		if b.EventTypeID == zoneOccupancyEventTypeID && b.ObjectType == class && b.CalculationVersion == "demo-stub-v1" {
			return b, true
		}
	}
	return domain.BaselineRecord{}, false
}

// Requirement: U2-22-06
// With demo stubs on and nothing learned, every counted class gets a zone
// occupancy baseline of P99 1 with that as its default threshold, so the
// dashboard lets the user change it, and its entry is not flagged.
func TestU2_22_06_DemoStubOfP99OneFlagsNoEntry(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newStubScenario(nil, zoneCount(rise, "Human", 1), zoneCount(rise, "Car", 1), zoneCount(rise, "Bus", 1))
	s.run(t)
	if got := len(s.unexpected()); got != 0 {
		t.Errorf("anomalies = %d; want 0", got)
	}
	for _, class := range []string{"human", "car", "bus"} {
		b, ok := s.occupancyStub(class)
		if !ok {
			t.Fatalf("no demo stub for %s", class)
		}
		if b.Statistics.P99 != 1 || b.DefaultThreshold == nil || *b.DefaultThreshold != 1 ||
			b.ZoneVersionID == nil || *b.ZoneVersionID != zoneTestVersionID ||
			b.Weekday != ISOWeekday(rise) || b.TimeSlot != TimeSlot(rise) {
			t.Errorf("%s stub = %+v; want P99 1, default threshold 1, the zone's version, weekday and slot", class, b)
		}
	}
}

// Requirement: U2-22-06
// A user's threshold of 0.5 on the stub flags every rise from 0, with the
// user's threshold stored; a threshold of 1 flags only 2 or more at once.
func TestU2_22_06_UserThresholdOnTheBaselineFlagsARise(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	for _, tc := range []struct {
		value float64
		count int
		want  int
	}{{0.5, 1, 1}, {1, 1, 0}, {1, 2, 1}} {
		t.Run(fmt.Sprintf("threshold %v, count %d", tc.value, tc.count), func(t *testing.T) {
			s := newStubScenario(valueRule(tc.value), zoneCount(rise, "Human", tc.count))
			s.run(t)
			got := s.unexpected()
			if len(got) != tc.want {
				t.Fatalf("anomalies = %d; want %d", len(got), tc.want)
			}
			if tc.want == 1 && (got[0].ThresholdValue == nil || *got[0].ThresholdValue != tc.value ||
				got[0].ThresholdSource != domain.OverrideValue || got[0].DefaultThreshold == nil || *got[0].DefaultThreshold != 1) {
				t.Errorf("anomaly = %+v; want threshold %v set by a user over P99 1", got[0], tc.value)
			}
		})
	}
}

// Requirement: U2-22-06
// A value rule on the stub that gives no usable threshold (-1 here) does not
// apply: the stub's P99 of 1 stays, so a rise to 2 is not flagged as the user's.
func TestU2_22_06_UnusableRuleOnTheStubKeepsItsDefault(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newStubScenario(valueRule(-1), zoneCount(rise, "Human", 2))
	s.run(t)
	if got := s.unexpected(); len(got) != 0 {
		t.Errorf("anomalies = %+v; want none, the rule gives no threshold", got)
	}
}

// Requirement: U2-22-06, U3-24-03
// A user's value of 0 on the stub flags every entry, like 0.5.
func TestU2_22_06_UserValueOfZeroFlagsEveryEntry(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newStubScenario(valueRule(0), zoneCount(rise, "Human", 1))
	s.run(t)
	if got := s.unexpected(); len(got) != 1 || *got[0].ThresholdValue != 0 || got[0].ThresholdSource != "value" {
		t.Errorf("anomalies = %+v; want one with the user's threshold 0", got)
	}
}

// Requirement: U2-22-06
// A learned P99 of 0 still flags a rise as before, with demo stubs on and off.
func TestU2_22_06_LearnedZeroStillFlags(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	for _, s := range []*zoneScenario{newZoneScenario(zoneCount(rise, "Human", 1)), newStubScenario(nil, zoneCount(rise, "Human", 1))} {
		s.zeroBaseline("human", rise, 0)
		s.run(t)
		if got := s.unexpected(); len(got) != 1 || *got[0].ThresholdValue != 0 {
			t.Errorf("anomalies = %+v; want one, threshold 0", got)
		}
		if _, ok := s.occupancyStub("human"); ok {
			t.Error("a stub was written beside the learned baseline")
		}
	}
}

// Requirement: U2-22-06, U2-20-03
// A user's threshold on a learned baseline with P99 above 0 is T2-20's: with a
// learned P99 of 1 and a value rule of 0.5, a rise from 0 to 1 gives one
// unusual zone occupancy and no unexpected class, so one entry is flagged once.
func TestU2_22_06_UserThresholdOnLearnedBaselineIsNotUnexpectedClass(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newStubScenario(valueRule(0.5), zoneCount(rise, "Human", 1))
	s.zeroBaseline("human", rise, 1)
	s.run(t)
	if got := s.unexpected(); len(got) != 0 {
		t.Errorf("unexpected-class anomalies = %d; want 0", len(got))
	}
	occupancy := 0
	for _, a := range s.writer.anomalies {
		if a.AnomalyType == zoneOccupancyAnomalyType {
			occupancy++
		}
	}
	if occupancy != 1 {
		t.Errorf("unusual zone occupancy anomalies = %d; want 1", occupancy)
	}
}

// Requirement: U2-22-06
// A rule of 1 left from the stub period does not apply once a P99 of 0 is
// learned: a rise from 0 to 1 is flagged against the learned 0.
func TestU2_22_06_RuleLeftFromStubStopsOnLearnedZero(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	s := newStubScenario(valueRule(1), zoneCount(rise, "Human", 1))
	s.zeroBaseline("human", rise, 0)
	s.run(t)
	got := s.unexpected()
	if len(got) != 1 || got[0].ThresholdValue == nil || *got[0].ThresholdValue != 0 {
		t.Errorf("anomalies = %+v; want one, threshold 0", got)
	}
}

// Requirement: U2-22-06, U2-20-03
// T2-20 reads the same baseline rows but ignores the stub of 1, as if it did
// not exist: counts rising 0 -> 1 -> 3 give no unusual zone occupancy, also
// with a user's threshold of 0.5 on the row, and each increase stays a
// normal event. A learned baseline of 1 still flags 3.
func TestU2_22_06_T2_20IgnoresTheDemoStub(t *testing.T) {
	rise := zoneNow.Add(-20 * time.Minute)
	counts := []repository.ZoneObjectCount{zoneCount(rise, "Human", 1), zoneCount(rise.Add(time.Minute), "Human", 3)}
	occupancy := func(s *zoneScenario) (anomalies, events int) {
		for _, a := range s.writer.anomalies {
			if a.AnomalyType == zoneOccupancyAnomalyType {
				anomalies++
			}
		}
		for _, e := range s.writer.events {
			if e.EventTypeID == zoneOccupancyEventTypeID {
				events++
			}
		}
		return anomalies, events
	}
	for _, tc := range []struct {
		name string
		rule *domain.ThresholdOverride
	}{{"no user rule", nil}, {"user threshold 0.5", valueRule(0.5)}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStubScenario(tc.rule, counts...)
			s.run(t)
			if _, ok := s.occupancyStub("human"); !ok {
				t.Fatal("no demo stub written")
			}
			if anomalies, events := occupancy(s); anomalies != 0 || events != 2 {
				t.Errorf("unusual zone occupancy: %d anomalies, %d events; want 0 and 2 normal events", anomalies, events)
			}
		})
	}
	t.Run("a learned baseline of 1 still flags", func(t *testing.T) {
		s := newStubScenario(nil, counts...)
		s.zeroBaseline("human", rise, 1)
		s.run(t)
		if anomalies, _ := occupancy(s); anomalies != 1 {
			t.Errorf("unusual zone occupancy anomalies = %d; want 1, at 3", anomalies)
		}
	})
}
