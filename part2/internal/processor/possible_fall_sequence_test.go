package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// fallStart is the time of the posture change in the tests below.
var fallStart = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

// runFalls evaluates the given events once, with the window ending at end.
func runFalls(t *testing.T, reader *mockInfluxReaderForPossibleFall, end time.Time) *mockWriterForPossibleFall {
	t.Helper()
	writer := &mockWriterForPossibleFall{}
	if err := newTestProcessorForPossibleFall(reader, writer).runPossibleFalls(context.Background(), end.Add(-queryWindow), end); err != nil {
		t.Fatal(err)
	}
	return writer
}

// possibleFalls returns the possible fall anomalies a full Run wrote.
func possibleFalls(writer *mockWriter) []domain.AnomalyRecord {
	var out []domain.AnomalyRecord
	for _, a := range writer.anomalies {
		if a.AnomalyType == possibleFallAnomalyType {
			out = append(out, a)
		}
	}
	return out
}

// Requirement: U2-07-03
// The motion stop has to follow the posture change. A motion stop half a second before
// the posture change is not associated, so the person lying still for 20 s gives no
// anomaly. This is as implemented: the requirement says "followed by".
func TestU2_07_03_MotionStopBeforePostureChangeIsNotAssociated(t *testing.T) {
	writer := runFalls(t, &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", fallStart)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", fallStart.Add(-500*time.Millisecond))},
	}, fallStart.Add(20*time.Second))

	if len(writer.anomalies) != 0 {
		t.Errorf("anomalies = %+v; want none for a motion stop before the posture change", writer.anomalies)
	}
}

// Requirement: U2-07-04
// The stationary duration runs from the motion stop to the next motion start of the same
// track. A person who stops 1.5 s after the posture change and moves again 14 s later is
// stored with 14 s, from the motion stop to the motion start.
func TestU2_07_04_StationaryDurationRunsFromMotionStopToMotionStart(t *testing.T) {
	stop := fallStart.Add(1500 * time.Millisecond)
	moves := stop.Add(14 * time.Second)
	writer := runFalls(t, &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", fallStart)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", stop)},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", moves)},
	}, moves.Add(time.Minute))

	if len(writer.anomalies) != 1 || len(writer.events) != 1 {
		t.Fatalf("events = %d, anomalies = %d; want 1 and 1", len(writer.events), len(writer.anomalies))
	}
	e, a := writer.events[0], writer.anomalies[0]
	if a.ObservedValue != 14 || e.Attributes[stationaryDurationAtDetection] != 14.0 {
		t.Errorf("stationary duration = %v (%v); want 14 s", a.ObservedValue, e.Attributes[stationaryDurationAtDetection])
	}
	if !e.StartTime.Equal(stop) || e.EndTime == nil || !e.EndTime.Equal(moves) {
		t.Errorf("event %v to %v; want %v to %v", e.StartTime, e.EndTime, stop, moves)
	}
}

// Requirement: U2-07-04
// Only a motion start after the motion stop ends the stationary period. A motion start
// between the posture change and the motion stop does not, so a person still lying 15 s
// after the motion stop is a possible fall.
func TestU2_07_04_MotionStartBeforeTheMotionStopDoesNotEndIt(t *testing.T) {
	stop := fallStart.Add(time.Second)
	writer := runFalls(t, &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", fallStart)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", stop)},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", fallStart.Add(500*time.Millisecond))},
	}, stop.Add(15*time.Second))

	if len(writer.anomalies) != 1 || writer.anomalies[0].ObservedValue != 15 {
		t.Errorf("anomalies = %+v; want one with 15 s stationary", writer.anomalies)
	}
}

// Requirement: U2-07-06
// A person who falls, gets up after 20 s and falls again a minute later gives two
// anomalies with different IDs, one for each fall.
func TestU2_07_06_TwoFallsOnTheSameTrackAreTwoAnomalies(t *testing.T) {
	second := fallStart.Add(time.Minute)
	writer := runFalls(t, &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", fallStart), makePostureChange("track-1", second)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", fallStart.Add(time.Second)), makeMotionStop("track-1", second.Add(time.Second))},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", fallStart.Add(21*time.Second))},
	}, second.Add(20*time.Second))

	if len(writer.anomalies) != 2 {
		t.Fatalf("anomalies = %d; want 2, one per fall", len(writer.anomalies))
	}
	if writer.anomalies[0].AnomalyID == writer.anomalies[1].AnomalyID {
		t.Errorf("both falls have anomaly ID %s; want one each", writer.anomalies[0].AnomalyID)
	}
}

// Requirement: U2-07-06
// Every processing cycle reruns the last hour. A person still lying 30 s after the
// motion stop is recorded with 30 s by the first run; when they get up 40 s after it, the
// next run sees a motion start with a longer duration but adds no second anomaly for the
// same fall and does not change the recorded duration.
func TestU2_07_06_GettingUpLaterAddsNoSecondAnomaly(t *testing.T) {
	stop := fallStart.Add(time.Second)
	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", fallStart)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", stop)},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())

	proc.now = func() time.Time { return stop.Add(30 * time.Second) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if falls := possibleFalls(writer); len(falls) != 1 || falls[0].ObservedValue != 30 {
		t.Fatalf("possible falls after the first run = %+v; want one with 30 s", falls)
	}
	reader.motionStarts = []repository.TrackMotionStart{makeMotionStart("track-1", stop.Add(40*time.Second))}
	proc.now = func() time.Time { return stop.Add(90 * time.Second) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if falls := possibleFalls(writer); len(falls) != 1 || falls[0].ObservedValue != 30 {
		t.Errorf("possible falls = %+v; want still one, with the 30 s recorded first", falls)
	}
}

// Requirement: U2-07-03
// The motion stop has to be on the same camera as the posture change. Each camera's
// events are evaluated on their own, so a motion stop of the same track ID on another
// camera is not associated and gives no anomaly; on the same camera it does.
func TestU2_07_03_MotionStopOnAnotherCameraIsNotAssociated(t *testing.T) {
	for _, tc := range []struct {
		camera string
		want   int
	}{{"cam-1", 1}, {"cam-2", 0}} {
		t.Run("motion stop on "+tc.camera, func(t *testing.T) {
			stop := makeMotionStop("track-1", fallStart.Add(time.Second))
			stop.CameraID = tc.camera
			writer := &mockWriter{}
			proc := New(&mockReader{
				postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", fallStart)},
				motionStops:    []repository.TrackMotionStop{stop},
			}, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
			proc.now = func() time.Time { return fallStart.Add(30 * time.Second) }
			if err := proc.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			if falls := possibleFalls(writer); len(falls) != tc.want {
				t.Errorf("possible falls = %d; want %d", len(falls), tc.want)
			}
		})
	}
}

// Requirement: U2-07-06, U3-24-05
// A Don't flag rule turns possible fall flagging off: the fall is stored as a normal
// possible fall event and no anomaly is written. The rule is looked up for event type 22
// and human.
func TestU2_07_06_DontFlagStoresAPossibleFallAsANormalEvent(t *testing.T) {
	writer := newRuleWriter(&domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore})
	proc := New(&mockReader{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", fallStart)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", fallStart.Add(time.Second))},
	}, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return fallStart.Add(30 * time.Second) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if falls := possibleFalls(writer.mockWriter); len(falls) != 0 {
		t.Errorf("possible falls = %d; want none with a Don't flag rule", len(falls))
	}
	var events []domain.EventRecord
	for _, e := range writer.events {
		if e.EventTypeID == possibleFallEventTypeID {
			events = append(events, e)
		}
	}
	if len(events) != 1 || events[0].IsAnomaly {
		t.Fatalf("possible fall events = %+v; want one normal event", events)
	}
	var lookups []repository.OverrideLookup
	for _, q := range writer.lookups {
		if q.EventTypeID == possibleFallEventTypeID {
			lookups = append(lookups, q)
		}
	}
	if len(lookups) != 1 || lookups[0].ObjectType != "human" {
		t.Errorf("possible fall rule lookups = %+v; want one for human", lookups)
	}
}

// Requirement: U2-07-05
// A person who lies still from the motion stop, with no motion start, is a possible fall
// also when a second tall-to-wide posture change comes while they lie there, 5 s, 11 s,
// 15 s or 20 s after the stop (T2-07, 05-d: the second change used to drop a stop more than
// 2 s old, so the fall was lost). Each case runs the full processor every 10 s for two
// minutes, at each of the 10 offsets, with the posture changes that have happened by each
// run. Every offset records exactly one fall, from the motion stop.
func TestU2_07_05_SecondPostureChangeWhileStillKeepsTheFall(t *testing.T) {
	stop := fallStart.Add(time.Second)
	for _, after := range []time.Duration{5 * time.Second, 11 * time.Second, 15 * time.Second, 20 * time.Second} {
		t.Run(after.String()+" after the motion stop", func(t *testing.T) {
			second := makePostureChange("track-1", stop.Add(after))
			second.EventID = "cccccccc-cccc-cccc-cccc-cccccccccccc"
			changes := []repository.TrackPostureChange{makePostureChange("track-1", fallStart), second}
			for offset := range 10 {
				reader := &mockReader{motionStops: []repository.TrackMotionStop{makeMotionStop("track-1", stop)}}
				writer := &mockWriter{}
				proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
				for now := stop.Add(time.Duration(offset) * time.Second); now.Before(stop.Add(2 * time.Minute)); now = now.Add(10 * time.Second) {
					reader.postureChanges = nil
					for _, pc := range changes {
						if !pc.Time.After(now) {
							reader.postureChanges = append(reader.postureChanges, pc)
						}
					}
					proc.now = func() time.Time { return now }
					if err := proc.Run(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
				if falls := possibleFalls(writer); len(falls) != 1 || !falls[0].DetectedAt.Equal(stop) {
					t.Errorf("offset %d s: possible falls = %+v; want one from the motion stop", offset, falls)
				}
			}
		})
	}
}
