package processor

import (
	"context"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// tailgatingCycle runs one cycle at 12:15 on Friday 2026-11-20, Stockholm
// time, with lines "line-1" (version "lv-1") and "line-2" ("lv-2"), tailgating
// enabled on the lines in enabled, and returns the tailgating events and
// anomalies written.
func tailgatingCycle(t *testing.T, reader *mockReader, enabled ...string) ([]domain.EventRecord, []domain.AnomalyRecord) {
	t.Helper()
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	writer := &lineWriter{ruleWriter: newRuleWriter(nil)}
	for _, line := range []string{"line-1", "line-2"} {
		writer.lines = append(writer.lines, domain.LineVersion{
			LineVersionID: "lv-" + line[len(line)-1:], LineID: line, ValidFrom: from,
			TailgatingEnabled: slices.Contains(enabled, line),
		})
	}
	proc := New(reader, writer, zoneLineTestCamera, "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return fridayAt(t, 12, 15) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	var events []domain.EventRecord
	for _, e := range writer.events {
		if e.EventTypeID == tailgatingEventTypeID {
			events = append(events, e)
		}
	}
	var anomalies []domain.AnomalyRecord
	for _, a := range writer.anomalies {
		if a.AnomalyType == "tailgating" {
			anomalies = append(anomalies, a)
		}
	}
	return events, anomalies
}

func tailgatingCrossing(track, line, direction string, at time.Time) repository.LineCrossing {
	return repository.LineCrossing{
		ChannelID: "1", ObjectType: "Human", TrackID: track, LineID: line, Direction: direction,
		EventID: "lc-" + track, X: 0.5, Y: 0.7, HasPosition: true, Time: at,
	}
}

func nearOther(a, b string, at time.Time) repository.NearOtherTrack {
	distance := 0.05
	return repository.NearOtherTrack{ChannelID: "1", EventID: "near-" + a + "-" + b, ObjectType: "Human", TrackID: a,
		ObjectType2: "Human", TrackID2: b, Distance: &distance, Time: at}
}

// Requirement: U2-09-01, U2-09-02, U2-09-03
// Two tracks that cross an enabled line in the same direction 2 s apart, and
// were reported near each other, give one possible tailgating anomaly with the
// line, direction, times, both tracks, the gap and the source events.
func TestU2_09_01_TwoNearTracksCrossingCloseInTimeArePossibleTailgating(t *testing.T) {
	first := fridayAt(t, 12, 5)
	second := first.Add(2 * time.Second)
	events, anomalies := tailgatingCycle(t, &mockReader{
		lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-1", "a_to_b", second),
		},
		// Part 1 reports the pair with the track ID that sorts first, so
		// the order must not matter.
		nearOthers: []repository.NearOtherTrack{nearOther("b", "a", first.Add(-time.Second))},
	}, "line-1")

	if len(events) != 1 || len(anomalies) != 1 {
		t.Fatalf("%d events and %d anomalies; want 1 of each", len(events), len(anomalies))
	}
	e, a := events[0], anomalies[0]
	if !e.IsAnomaly || e.CameraID != zoneLineTestCamera || e.LineVersionID == nil || *e.LineVersionID != "lv-1" ||
		!e.StartTime.Equal(first) || e.EndTime == nil || !e.EndTime.Equal(second) {
		t.Errorf("event = %+v; want an anomaly on line version lv-1 from %v to %v", e, first, second)
	}
	attrs := e.Attributes
	if attrs["line_id"] != "line-1" || attrs["direction"] != "a_to_b" || attrs["first_track_id"] != "a" ||
		attrs["second_track_id"] != "b" || attrs["gap_seconds"] != 2.0 ||
		attrs["first_crossed_at"] != first.UTC().Format(time.RFC3339Nano) ||
		attrs["second_crossed_at"] != second.UTC().Format(time.RFC3339Nano) {
		t.Errorf("attributes = %v; want line-1, a_to_b, tracks a then b, 2 s apart", attrs)
	}
	if ids, _ := attrs["line_crossed_event_ids"].([]string); len(ids) != 2 || ids[0] != "lc-a" || ids[1] != "lc-b" {
		t.Errorf("line_crossed_event_ids = %v; want [lc-a lc-b]", attrs["line_crossed_event_ids"])
	}
	if attrs["near_other_track_event_id"] != "near-b-a" {
		t.Errorf("near_other_track_event_id = %v; want near-b-a", attrs["near_other_track_event_id"])
	}
	if len(e.AssociatedTracks) != 2 || e.AssociatedTracks[0].SourceTrackID != "a" || e.AssociatedTracks[1].SourceTrackID != "b" {
		t.Errorf("tracks = %+v; want a and b", e.AssociatedTracks)
	}
	if a.EventID != e.EventID || a.BaselineID != "" || a.Score != 1 || !a.DetectedAt.Equal(second) {
		t.Errorf("anomaly = %+v; want a boolean anomaly at the second crossing linked to the event", a)
	}
	if a.ObjectType != "human" || a.Explanation != "Possible tailgating: Human crossed the line 2.0 s after a human, in the same direction." {
		t.Errorf("anomaly = %q, %q; want the follower's class and the gap", a.ObjectType, a.Explanation)
	}
}

// Requirement: U2-09-02
// Tailgating's occurrence-rate baselines name the class of the track that
// followed, as its anomalies do, so a user's Flag or Don't flag made from
// such a baseline applies to them.
func TestU2_09_02_TailgatingBaselinesNameTheFollowersClass(t *testing.T) {
	if got := booleanObjectType(tailgatingEventTypeID, "tailgating", "Human"); got != "human" {
		t.Errorf("booleanObjectType(tailgating, Human) = %q; want human", got)
	}
}

// Requirement: U2-09-02
// When a person follows a car, the event names the person's track as its
// triggering track, so the occurrence-rate history and Part 3 take the
// follower's class from the two subject tracks, as the anomaly does.
func TestU2_09_02_TailgatingNamesTheFollowerAsTriggeringTrack(t *testing.T) {
	first := fridayAt(t, 12, 5)
	car := tailgatingCrossing("a", "line-1", "a_to_b", first)
	car.ObjectType = "Car"
	events, anomalies := tailgatingCycle(t, &mockReader{
		lineCrossings: []repository.LineCrossing{car, tailgatingCrossing("b", "line-1", "a_to_b", first.Add(2*time.Second))},
		nearOthers:    []repository.NearOtherTrack{nearOther("a", "b", first)},
	}, "line-1")

	if len(events) != 1 || len(anomalies) != 1 {
		t.Fatalf("%d events and %d anomalies; want 1 of each", len(events), len(anomalies))
	}
	e := events[0]
	if got := e.Attributes["triggering_track_id"]; got != "b" {
		t.Errorf("triggering_track_id = %v; want the follower b", got)
	}
	if e.ObjectType != "human" || anomalies[0].ObjectType != "human" {
		t.Errorf("event and anomaly classes = %q, %q; want the follower's, human", e.ObjectType, anomalies[0].ObjectType)
	}
	if len(e.AssociatedTracks) != 2 || e.AssociatedTracks[0].ObjectType != "car" || e.AssociatedTracks[1].ObjectType != "human" {
		t.Errorf("tracks = %+v; want the car a and the human b", e.AssociatedTracks)
	}
}

// Requirement: U2-09-01
// Each condition of the rule on its own stops the anomaly.
func TestU2_09_01_NoTailgatingUnlessEveryConditionHolds(t *testing.T) {
	first := fridayAt(t, 12, 5)
	near := []repository.NearOtherTrack{nearOther("a", "b", first)}
	cases := map[string]struct {
		reader  *mockReader
		enabled []string
	}{
		"line not enabled": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-2", "a_to_b", first),
			tailgatingCrossing("b", "line-2", "a_to_b", first.Add(time.Second)),
		}, nearOthers: near}, []string{"line-1"}},
		"no line enabled": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-1", "a_to_b", first.Add(time.Second)),
		}, nearOthers: near}, nil},
		"window is exclusive": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-1", "a_to_b", first.Add(3*time.Second)),
		}, nearOthers: near}, []string{"line-1"}},
		"opposite directions": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-1", "b_to_a", first.Add(time.Second)),
		}, nearOthers: near}, []string{"line-1"}},
		"different lines": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-2", "a_to_b", first.Add(time.Second)),
		}, nearOthers: near}, []string{"line-1", "line-2"}},
		"same track twice": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("a", "line-1", "a_to_b", first.Add(time.Second)),
		}, nearOthers: near}, []string{"line-1"}},
		"never near": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-1", "a_to_b", first.Add(time.Second)),
		}}, []string{"line-1"}},
		"near too early": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-1", "a_to_b", first.Add(time.Second)),
		}, nearOthers: []repository.NearOtherTrack{nearOther("a", "b", first.Add(-6*time.Second))}}, []string{"line-1"}},
		"near another track": {&mockReader{lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-1", "a_to_b", first.Add(time.Second)),
		}, nearOthers: []repository.NearOtherTrack{nearOther("a", "c", first)}}, []string{"line-1"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if events, _ := tailgatingCycle(t, tc.reader, tc.enabled...); len(events) != 0 {
				t.Errorf("%d tailgating events; want none", len(events))
			}
		})
	}
}

// Requirement: U2-09-01
// A near_other_track event can arrive late, so a pair is not decided until
// the proximity window after the second crossing has passed.
func TestU2_09_01_WaitsForTheProximityWindowBeforeDeciding(t *testing.T) {
	second := fridayAt(t, 12, 15).Add(-3 * time.Second)
	events, _ := tailgatingCycle(t, &mockReader{
		lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", second.Add(-time.Second)),
			tailgatingCrossing("b", "line-1", "a_to_b", second),
		},
		nearOthers: []repository.NearOtherTrack{nearOther("a", "b", second)},
	}, "line-1")
	if len(events) != 0 {
		t.Errorf("%d tailgating events; want none until 5 s after the second crossing", len(events))
	}
}

// Requirement: U2-09-02
// Three people in a row give two anomalies, the second and third crossing
// each following the one just before it, and not a third for the first and
// last.
func TestU2_09_02_ThreeInARowGiveTwoAnomalies(t *testing.T) {
	first := fridayAt(t, 12, 5)
	events, _ := tailgatingCycle(t, &mockReader{
		lineCrossings: []repository.LineCrossing{
			tailgatingCrossing("a", "line-1", "a_to_b", first),
			tailgatingCrossing("b", "line-1", "a_to_b", first.Add(time.Second)),
			tailgatingCrossing("c", "line-1", "a_to_b", first.Add(2*time.Second)),
		},
		nearOthers: []repository.NearOtherTrack{
			nearOther("a", "b", first), nearOther("a", "c", first), nearOther("b", "c", first),
		},
	}, "line-1")
	if len(events) != 2 {
		t.Fatalf("%d tailgating events; want 2", len(events))
	}
	for i, want := range [][2]string{{"a", "b"}, {"b", "c"}} {
		if events[i].Attributes["first_track_id"] != want[0] || events[i].Attributes["second_track_id"] != want[1] {
			t.Errorf("event %d tracks = %v then %v; want %s then %s", i,
				events[i].Attributes["first_track_id"], events[i].Attributes["second_track_id"], want[0], want[1])
		}
	}
}
