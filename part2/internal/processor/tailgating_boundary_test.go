package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// tailgatingProcessor is a processor with tailgating enabled on line-1, writing to the
// returned writer, so it can be run several times.
func tailgatingProcessor(reader *mockReader) (*Processor, *lineWriter) {
	writer := &lineWriter{ruleWriter: newRuleWriter(nil), lines: []domain.LineVersion{{
		LineVersionID: "lv-1", LineID: "line-1", ValidFrom: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), TailgatingEnabled: true,
	}}}
	return New(reader, writer, zoneLineTestCamera, "Europe/Stockholm", 60, 4, false, zap.NewNop()), writer
}

// tailgatingAnomalies runs proc once at now and returns all tailgating anomalies written so far.
func tailgatingAnomalies(t *testing.T, proc *Processor, writer *lineWriter, now time.Time) []domain.AnomalyRecord {
	t.Helper()
	proc.now = func() time.Time { return now }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var out []domain.AnomalyRecord
	for _, a := range writer.anomalies {
		if a.AnomalyType == "tailgating" {
			out = append(out, a)
		}
	}
	return out
}

// pairOn returns two crossings of line-1 in the same direction, gap apart.
func pairOn(first time.Time, gap time.Duration) []repository.LineCrossing {
	return []repository.LineCrossing{
		tailgatingCrossing("a", "line-1", "a_to_b", first),
		tailgatingCrossing("b", "line-1", "a_to_b", first.Add(gap)),
	}
}

// Requirement: U2-09-01
// The near_other_track event counts from 5 s before the first crossing to 5 s after the
// second, both ends included. Just outside either end it does not count.
func TestU2_09_01_NearEventCountsWithinFiveSecondsOfTheCrossings(t *testing.T) {
	first := fridayAt(t, 12, 5)
	second := first.Add(2 * time.Second)
	for _, tc := range []struct {
		name string
		near time.Time
		want int
	}{
		{"5 s before the first crossing", first.Add(-5 * time.Second), 1},
		{"just over 5 s before the first crossing", first.Add(-5*time.Second - time.Millisecond), 0},
		{"5 s after the second crossing", second.Add(5 * time.Second), 1},
		{"just over 5 s after the second crossing", second.Add(5*time.Second + time.Millisecond), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, writer := tailgatingProcessor(&mockReader{
				lineCrossings: pairOn(first, 2*time.Second),
				nearOthers:    []repository.NearOtherTrack{nearOther("a", "b", tc.near)},
			})
			if got := tailgatingAnomalies(t, proc, writer, fridayAt(t, 12, 15)); len(got) != tc.want {
				t.Errorf("anomalies = %d; want %d", len(got), tc.want)
			}
		})
	}
}

// Requirement: U2-09-01
// The gap has to be shorter than the window: 2.999 s is possible tailgating with the
// default 3 s window (exactly 3 s is not, see TestU2_09_01_NoTailgatingUnlessEveryConditionHolds).
func TestU2_09_01_GapJustUnderTheWindowIsTailgating(t *testing.T) {
	first := fridayAt(t, 12, 5)
	proc, writer := tailgatingProcessor(&mockReader{
		lineCrossings: pairOn(first, 2999*time.Millisecond),
		nearOthers:    []repository.NearOtherTrack{nearOther("a", "b", first)},
	})
	if got := tailgatingAnomalies(t, proc, writer, fridayAt(t, 12, 15)); len(got) != 1 {
		t.Errorf("anomalies = %d; want 1 for a gap of 2.999 s", len(got))
	}
}

// Requirement: U2-09-01
// Both windows are configurable. Two people 4 s apart, reported near each other 8 s before
// the first crossing, are not tailgating with the defaults (3 s and 5 s), but are with a
// tailgating window of 5 s and a proximity window of 10 s.
func TestU2_09_01_ConfiguredWindowsDecide(t *testing.T) {
	first := fridayAt(t, 12, 5)
	for _, tc := range []struct {
		name              string
		window, proximity time.Duration
		want              int
	}{
		{"defaults", 0, 0, 0},
		{"5 s and 10 s", 5 * time.Second, 10 * time.Second, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, writer := tailgatingProcessor(&mockReader{
				lineCrossings: pairOn(first, 4*time.Second),
				nearOthers:    []repository.NearOtherTrack{nearOther("a", "b", first.Add(-8*time.Second))},
			})
			proc.SetTailgating(tc.window, tc.proximity)
			if got := tailgatingAnomalies(t, proc, writer, fridayAt(t, 12, 15)); len(got) != tc.want {
				t.Errorf("anomalies = %d; want %d", len(got), tc.want)
			}
		})
	}
}

// Requirement: U2-09-01
// A near_other_track event can arrive late, so a pair is decided only once the proximity
// window after the second crossing has passed, counted from the second crossing and with
// the configured window: 4.999 s after it nothing yet, exactly 5 s after it one anomaly,
// and with a proximity window of 10 s still nothing 7 s after it.
func TestU2_09_01_DecidesOnceTheProximityWindowAfterTheSecondCrossingHasPassed(t *testing.T) {
	now := fridayAt(t, 12, 15)
	for _, tc := range []struct {
		name        string
		sinceSecond time.Duration
		proximity   time.Duration
		want        int
	}{
		{"4.999 s after the second crossing", 4999 * time.Millisecond, 0, 0},
		{"exactly 5 s after the second crossing", 5 * time.Second, 0, 1},
		{"7 s after the second crossing with a 10 s proximity window", 7 * time.Second, 10 * time.Second, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := now.Add(-tc.sinceSecond - 2*time.Second)
			proc, writer := tailgatingProcessor(&mockReader{
				lineCrossings: pairOn(first, 2*time.Second),
				nearOthers:    []repository.NearOtherTrack{nearOther("a", "b", first)},
			})
			proc.SetTailgating(0, tc.proximity)
			if got := tailgatingAnomalies(t, proc, writer, now); len(got) != tc.want {
				t.Errorf("anomalies = %d; want %d", len(got), tc.want)
			}
		})
	}
}

// Requirement: U2-09-01
// Both crossings and the near_other_track event have to be on the same channel: tracks
// with the same IDs on another channel are other people.
func TestU2_09_01_CrossingsAndNearEventMustBeOnOneChannel(t *testing.T) {
	first := fridayAt(t, 12, 5)
	onChannel2 := func(lc repository.LineCrossing) repository.LineCrossing {
		lc.ChannelID = "2"
		return lc
	}
	nearOnChannel2 := nearOther("a", "b", first)
	nearOnChannel2.ChannelID = "2"
	for _, tc := range []struct {
		name      string
		crossings []repository.LineCrossing
		near      repository.NearOtherTrack
	}{
		{"second crossing on another channel", []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			onChannel2(tailgatingCrossing("b", "line-1", "a_to_b", first.Add(2*time.Second))),
		}, nearOther("a", "b", first)},
		{"near event on another channel", pairOn(first, 2*time.Second), nearOnChannel2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc, writer := tailgatingProcessor(&mockReader{
				lineCrossings: tc.crossings,
				nearOthers:    []repository.NearOtherTrack{tc.near},
			})
			if got := tailgatingAnomalies(t, proc, writer, fridayAt(t, 12, 15)); len(got) != 0 {
				t.Errorf("anomalies = %d; want none", len(got))
			}
		})
	}
}

// Requirement: U2-09-02, U3-24-05
// A Don't flag rule turns tailgating flagging off: the pair is stored as a normal
// tailgating event and no anomaly is written. The rule is looked up for event type 23
// and the class of the track that followed, as its baselines name it.
func TestU2_09_02_DontFlagStoresTailgatingAsANormalEvent(t *testing.T) {
	first := fridayAt(t, 12, 5)
	proc, writer := tailgatingProcessor(&mockReader{
		lineCrossings: pairOn(first, 2*time.Second),
		nearOthers:    []repository.NearOtherTrack{nearOther("a", "b", first)},
	})
	writer.rule = &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore}
	if got := tailgatingAnomalies(t, proc, writer, fridayAt(t, 12, 15)); len(got) != 0 {
		t.Errorf("anomalies = %d; want none with a Don't flag rule", len(got))
	}
	var events []domain.EventRecord
	for _, e := range writer.events {
		if e.EventTypeID == tailgatingEventTypeID {
			events = append(events, e)
		}
	}
	if len(events) != 1 || events[0].IsAnomaly {
		t.Fatalf("tailgating events = %+v; want one normal event", events)
	}
	var lookups []repository.OverrideLookup
	for _, q := range writer.lookups {
		if q.EventTypeID == tailgatingEventTypeID {
			lookups = append(lookups, q)
		}
	}
	if len(lookups) != 1 || lookups[0].ObjectType != "human" || !lookups[0].At.Equal(first) {
		t.Errorf("tailgating rule lookups = %+v; want one for the follower's class, human, at the first crossing", lookups)
	}
}

// Requirement: U2-09-01, U2-09-02
// A pair that is too recent to decide is decided by a later cycle, and the processor's
// reruns over the same crossings add no second anomaly. The second person crosses 3 s
// before 12:15: nothing at 12:15, one anomaly at 12:16 and still one at 12:17.
func TestU2_09_02_LaterCycleDecidesAndRerunsAddNothing(t *testing.T) {
	first := fridayAt(t, 12, 15).Add(-5 * time.Second)
	proc, writer := tailgatingProcessor(&mockReader{
		lineCrossings: pairOn(first, 2*time.Second),
		nearOthers:    []repository.NearOtherTrack{nearOther("a", "b", first)},
	})
	for _, step := range []struct {
		minute, want int
	}{{15, 0}, {16, 1}, {17, 1}} {
		if got := tailgatingAnomalies(t, proc, writer, fridayAt(t, 12, step.minute)); len(got) != step.want {
			t.Errorf("at 12:%d: anomalies = %d; want %d", step.minute, len(got), step.want)
		}
	}
}
