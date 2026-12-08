package processor

import (
	"context"
	"math"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// collisionNow is a fixed clock: a Tuesday in the 10:30 slot.
var collisionNow = time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)

// collisionTime is the observation time (one minute before collisionNow).
var collisionTime = collisionNow.Add(-time.Minute)

// collisionHistory returns ten samples 1..10 for the class, one per week at the
// same weekday and time as collisionNow. Their P99 is 9.91.
func collisionHistory(class string) []repository.TrackAcceleration {
	var out []repository.TrackAcceleration
	for i := 1; i <= 10; i++ {
		out = append(out, repository.TrackAcceleration{
			ChannelID: "1", ObjectType: class, TrackID: "h", Acceleration: float64(i),
			Time: collisionNow.AddDate(0, 0, -7*i),
		})
	}
	return out
}

// acceleration returns one observation one minute before collisionNow.
func acceleration(class, trackID string, value float64) repository.TrackAcceleration {
	return repository.TrackAcceleration{
		ChannelID: "1", ObjectType: class, TrackID: trackID, Acceleration: value,
		Time: collisionTime,
	}
}

// braking returns trackID's acceleration value offset from collisionTime.
func braking(class, trackID string, value float64, offset time.Duration) repository.TrackAcceleration {
	a := acceleration(class, trackID, value)
	a.Time = collisionTime.Add(offset)
	return a
}

// meeting returns a near_other_track between two tracks at collisionTime.
func meeting(class, trackID, class2, trackID2 string) repository.NearOtherTrack {
	distance := 0.04
	return repository.NearOtherTrack{
		ChannelID: "1", EventID: "near-1",
		ObjectType: class, TrackID: trackID, ObjectType2: class2, TrackID2: trackID2,
		Position: &repository.Position{X: 0.40, Y: 0.50}, Position2: &repository.Position{X: 0.43, Y: 0.52},
		Distance: &distance, Time: collisionTime,
	}
}

// runCollisionCycle trains the braking baselines from reader's history and runs
// one cycle, which evaluates the meetings in the latest batch.
func runCollisionCycle(t *testing.T, reader *mockReader) *mockWriter {
	t.Helper()
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// collisionEvents returns the suspected collision events writer got.
func collisionEvents(writer *mockWriter) []domain.EventRecord {
	var out []domain.EventRecord
	for _, e := range writer.events {
		if e.EventTypeID == suspectedCollisionEventTypeID {
			out = append(out, e)
		}
	}
	return out
}

// Requirement: U2-04-06, U2-04-07, U2-04-08
// WHEN two tracked objects interact and either one brakes above the P99 of its
// braking baseline, THE system SHALL record one suspected collision linked to both
// tracks, with both classes, both positions, the distance, the triggering braking
// and speed, the P99 and the baseline. The test proves it for a Car braking 1 s
// after meeting a Human, while the Human, without a baseline, decides nothing.
func TestU2_04_06_BrakingAboveP99AtAMeetingIsOneCollisionOfBothTracks(t *testing.T) {
	speed := 0.6
	carBraking := braking("Car", "c1", -12, time.Second)
	carBraking.Speed = &speed
	writer := runCollisionCycle(t, &mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{carBraking, braking("Human", "h1", -50, 0)},
		accelHistory:  brakingHistory("Car"),
	})

	events := collisionEvents(writer)
	if len(events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one collision event and anomaly", events, writer.anomalies)
	}
	e, a := events[0], writer.anomalies[0]
	if !e.IsAnomaly || e.ObjectType != "car" || e.TrackID != "c1" || len(e.AssociatedTracks) != 2 ||
		e.AssociatedTracks[0] != (domain.TrackAssociation{SourceTrackID: "c1", ObjectType: "car", Role: "subject"}) ||
		e.AssociatedTracks[1] != (domain.TrackAssociation{SourceTrackID: "h1", ObjectType: "human", Role: "subject"}) {
		t.Fatalf("got = %+v; want a car anomaly event linking c1 and h1 as subjects", e)
	}
	for name, want := range map[string]any{
		"track_id": "c1", "object_type": "car", "track_id_2": "h1", "object_type_2": "human",
		"triggering_track_id": "c1", "acceleration": -12.0, "braking_magnitude": 12.0, "speed": 0.6,
		"distance": 0.04, "baseline_id": a.BaselineID, "near_other_track_event_id": "near-1",
	} {
		if e.Attributes[name] != want {
			t.Errorf("attribute %s = %v; want %v", name, e.Attributes[name], want)
		}
	}
	if p99, _ := e.Attributes["p99"].(float64); math.Abs(p99-9.91) > 1e-9 {
		t.Errorf("attribute p99 = %v; want 9.91", e.Attributes["p99"])
	}
	if e.Attributes["position"] == nil || e.Attributes["position_2"] == nil {
		t.Errorf("attributes = %+v; want both positions", e.Attributes)
	}
	if a.AnomalyType != "suspected_collision" || a.RuleVersion != "v2" || a.ObservedValue != 12 || a.BaselineID == "" ||
		a.ThresholdValue == nil || math.Abs(*a.ThresholdValue-9.91) > 1e-9 || a.Score <= 0 || a.Score > 1 || a.Explanation == "" {
		t.Fatalf("got = %+v; want suspected_collision v2 of 12 above P99 9.91 with a baseline, score and explanation", a)
	}
	if e.CameraID != "camera" || !e.StartTime.Equal(collisionTime) || e.EndTime == nil ||
		!e.EndTime.Equal(collisionTime.Add(time.Second)) || !a.DetectedAt.Equal(collisionTime.Add(time.Second)) {
		t.Errorf("got = %+v / %+v; want camera \"camera\", from the meeting to the braking 1 s later", e, a)
	}
	if len(e.BaselineIDs) != 1 || e.BaselineIDs[0] != a.BaselineID {
		t.Fatalf("baseline IDs = %v; want only the car's baseline %s", e.BaselineIDs, a.BaselineID)
	}
}

// Requirement: U2-04-06
// Either track can trigger, and when both brake above their own P99 the higher
// score fills the anomaly. The Human's -100 is ten times its P99 (9.91) and
// scores 1, the Car's -100 barely above its own (99.1) and scores about 0.51, so
// the Human wins on score. The tie-break at the cap is covered by
// TestCollisionTieAtTheCapGoesToTheLargerRatio.
func TestU2_04_06_WhenBothExceedTheHigherScoreFillsTheAnomaly(t *testing.T) {
	carHistory := brakingHistory("Car")
	for i := range carHistory {
		carHistory[i].Acceleration *= 10
	}
	writer := runCollisionCycle(t, &mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -100, 0), braking("Human", "h1", -100, -time.Second)},
		accelHistory:  append(brakingHistory("Human"), carHistory...),
	})
	if len(writer.anomalies) != 1 || writer.anomalies[0].ObjectType != "human" {
		t.Fatalf("anomalies = %+v; want one, filled from the human", writer.anomalies)
	}
	if e := collisionEvents(writer); len(e) != 1 || e[0].TrackID != "h1" || len(e[0].BaselineIDs) != 2 {
		t.Fatalf("events = %+v; want one event of h1 linked to both baselines", e)
	}
}

// Requirement: U2-04-06
// A meeting with braking at or below P99 is recorded as a normal event of both
// tracks, linked to the baseline it was compared with.
func TestU2_04_06_BrakingAtP99IsANormalEvent(t *testing.T) {
	writer := runCollisionCycle(t, &mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Human", "h1", "Human", "h2")},
		accelerations: []repository.TrackAcceleration{braking("Human", "h2", -9.91, 0)},
		accelHistory:  brakingHistory("Human"),
	})
	events := collisionEvents(writer)
	if len(writer.anomalies) != 0 || len(events) != 1 || events[0].IsAnomaly ||
		len(events[0].AssociatedTracks) != 2 || len(events[0].BaselineIDs) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one normal event of both tracks with its baseline", events, writer.anomalies)
	}
}

// Requirement: U2-04-05, U2-04-06
// Only braking within 2 s of the meeting counts: braking 3 s later and speeding up
// write nothing, and neither does braking without a meeting.
func TestU2_04_06_NoBrakingNearTheMeetingIsNoCollision(t *testing.T) {
	writer := runCollisionCycle(t, &mockReader{
		nearOthers: []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{
			braking("Car", "c1", -50, 3*time.Second),
			braking("Human", "h1", 50, 0),
			braking("Car", "alone", -50, 0),
		},
		accelHistory: append(brakingHistory("Car"), brakingHistory("Human")...),
	})
	if len(collisionEvents(writer)) != 0 || len(writer.anomalies) != 0 {
		t.Fatalf("events = %+v, anomalies = %+v; want none", writer.events, writer.anomalies)
	}
}

// Requirement: U2-04-07
// One meeting is one anomaly: Part 1 reporting it from both tracks and a rerun
// add nothing, and a pair outside Human and Car is not evaluated.
func TestU2_04_07_OneAnomalyPerMeeting(t *testing.T) {
	reader := &mockReader{
		nearOthers: []repository.NearOtherTrack{
			meeting("Car", "c1", "Human", "h1"),
			meeting("Human", "h1", "Car", "c1"),
			meeting("Bus", "b1", "Car", "c1"),
		},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -50, 0)},
		accelHistory:  brakingHistory("Car"),
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{CollisionBrakingRule{}}
	for _, at := range []time.Time{collisionNow, collisionNow.Add(time.Minute)} {
		proc.now = func() time.Time { return at }
		if err := proc.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one for the car and human meeting", writer.anomalies)
	}
}

// Requirement: U2-04-01, U2-04-06, U2-25-01
// Each braking is compared with the baseline of the zone under its box's ground
// point, and the event is placed in that zone. The same -12 is normal in zone A,
// where cars usually brake hard (P99 19.82), and an anomaly in zone B (P99 4.955).
func TestU2_04_06_BrakingIsComparedWithItsZonesBaseline(t *testing.T) {
	const zoneA, zoneAVer, zoneB, zoneBVer = "00000000-0000-0000-0000-000000000a11", "00000000-0000-0000-0000-000000000a12",
		"00000000-0000-0000-0000-000000000b11", "00000000-0000-0000-0000-000000000b12"
	boxA := &repository.BoundingBox{Top: 0.1, Bottom: 0.3, Left: 0.1, Right: 0.3}
	boxB := &repository.BoundingBox{Top: 0.7, Bottom: 0.9, Left: 0.7, Right: 0.9}
	var history []repository.TrackAcceleration
	for i := 1; i <= 10; i++ {
		at := collisionNow.AddDate(0, 0, -7*i)
		history = append(history,
			repository.TrackAcceleration{ChannelID: "1", ObjectType: "Car", TrackID: "ha", Acceleration: -2 * float64(i), BoundingBox: boxA, Time: at},
			repository.TrackAcceleration{ChannelID: "1", ObjectType: "Car", TrackID: "hb", Acceleration: -0.5 * float64(i), BoundingBox: boxB, Time: at})
	}
	inA, inB := braking("Car", "a", -12, 0), braking("Car", "b", -12, 0)
	inA.BoundingBox, inB.BoundingBox = boxA, boxB
	writer := &mockWriter{zoneVersions: []domain.ZoneVersion{
		{ZoneVersionID: zoneAVer, ZoneID: zoneA, VersionNumber: 1, ValidFrom: collisionNow.AddDate(0, -4, 0),
			Polygon: []geometry.Position{{X: 0, Y: 0}, {X: 0.4, Y: 0}, {X: 0.4, Y: 0.4}, {X: 0, Y: 0.4}}},
		{ZoneVersionID: zoneBVer, ZoneID: zoneB, VersionNumber: 1, ValidFrom: collisionNow.AddDate(0, -4, 0),
			Polygon: []geometry.Position{{X: 0.6, Y: 0.6}, {X: 1, Y: 0.6}, {X: 1, Y: 1}, {X: 0.6, Y: 1}}},
	}}
	proc := New(&mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "a", "Human", "ha2"), meeting("Car", "b", "Human", "hb2")},
		accelerations: []repository.TrackAcceleration{inA, inB},
		accelHistory:  history,
	}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	byTrack := map[string]domain.EventRecord{}
	for _, e := range collisionEvents(writer) {
		byTrack[e.TrackID] = e
	}
	if e := byTrack["a"]; e.IsAnomaly || e.ZoneVersionID == nil || *e.ZoneVersionID != zoneAVer || e.Attributes["zone_id"] != zoneA {
		t.Errorf("zone A event = %+v; want a normal event in zone A", e)
	}
	if e := byTrack["b"]; !e.IsAnomaly || e.ZoneVersionID == nil || *e.ZoneVersionID != zoneBVer || e.Attributes["zone_id"] != zoneB {
		t.Errorf("zone B event = %+v; want an anomaly in zone B", e)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want only zone B's", writer.anomalies)
	}
}

// Requirement: U2-04-06
// The window is inclusive: braking exactly 2 s before or after the meeting belongs to it.
func TestU2_04_06_BrakingExactlyTwoSecondsFromTheMeetingCounts(t *testing.T) {
	for _, offset := range []time.Duration{-collisionWindow, collisionWindow} {
		writer := runCollisionCycle(t, &mockReader{
			nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
			accelerations: []repository.TrackAcceleration{braking("Car", "c1", -50, offset)},
			accelHistory:  brakingHistory("Car"),
		})
		if len(writer.anomalies) != 1 {
			t.Errorf("offset %v: anomalies = %+v; want one", offset, writer.anomalies)
		}
	}
}

// Requirement: U2-04-06, U3-24-05
// A user's rule that turns flagging off for the context leaves the meeting a
// normal event, although the braking is above P99.
func TestU2_04_06_AUserRuleCanTurnCollisionFlaggingOff(t *testing.T) {
	writer := newRuleWriter(&domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore})
	proc := New(&mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -50, 0)},
		accelHistory:  brakingHistory("Car"),
	}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := collisionEvents(writer.mockWriter); len(writer.anomalies) != 0 || len(e) != 1 || e[0].IsAnomaly {
		t.Fatalf("events = %+v, anomalies = %+v; want one normal event", e, writer.anomalies)
	}
}

// Requirement: U2-04-07, U3-31-03
// Before any braking baseline exists, a user's own limit decides: braking above it
// is a suspected collision of both tracks, scored as over the user's limit.
func TestU2_04_07_AUserLimitFlagsACollisionBeforeABaselineExists(t *testing.T) {
	writer := newRuleWriter(valueRule(10))
	proc := New(&mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -12, 0)},
	}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one above the user's limit", writer.anomalies)
	}
	a := writer.anomalies[0]
	if a.ScoreMethod != userLimitScoreMethod || a.BaselineID != "" || a.ThresholdValue == nil || *a.ThresholdValue != 10 {
		t.Fatalf("got = %+v; want a user_limit anomaly at limit 10 without a baseline", a)
	}
	if a.ThresholdSource != domain.OverrideValue || a.DefaultThreshold != nil {
		t.Errorf("source = %q, default threshold = %v; want value and none", a.ThresholdSource, a.DefaultThreshold)
	}
	if e := collisionEvents(writer.mockWriter); len(e) != 1 || len(e[0].AssociatedTracks) != 2 {
		t.Fatalf("events = %+v; want one event of both tracks", e)
	}
}

// Requirement: U2-04-06
// With DEMO_BASELINE_STUBS and no history, the braking is compared with the
// cold-start stub (P99 4), which is written for the context, so a demo can
// show a collision before any baseline has been learned.
func TestU2_04_06_DemoStubBaselineIsUsedWithoutHistory(t *testing.T) {
	writer := &mockWriter{}
	proc := New(&mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -5, 0)},
	}, writer, "camera", "UTC", 60, 4, true, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.anomalies) != 1 || writer.anomalies[0].BaselineID == "" {
		t.Fatalf("anomalies = %+v; want one against the stub baseline", writer.anomalies)
	}
	stub := findBaselineByID(t, writer, writer.anomalies[0].BaselineID)
	if stub.MetricName != "braking_magnitude" || stub.CalculationVersion != "demo-stub-v1" || stub.ObjectType != "car" {
		t.Fatalf("got = %+v; want a car braking_magnitude demo stub", stub)
	}
}

// Requirement: U2-04-06
// A human's demo stub fits braking measured on recorded clips (P99 0.25):
// braking of 0.27 at a meeting is an anomaly, 0.20 is a normal event.
func TestU2_04_06_HumanDemoStubFitsRecordedBraking(t *testing.T) {
	for _, tc := range []struct {
		braking     float64
		wantAnomaly bool
	}{{-0.27, true}, {-0.20, false}} {
		writer := &mockWriter{}
		proc := New(&mockReader{
			nearOthers:    []repository.NearOtherTrack{meeting("Human", "h1", "Human", "h2")},
			accelerations: []repository.TrackAcceleration{braking("Human", "h1", tc.braking, 0)},
		}, writer, "camera", "UTC", 60, 4, true, zap.NewNop())
		proc.now = func() time.Time { return collisionNow }
		proc.rules = []Rule{CollisionBrakingRule{}}
		if err := proc.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := len(writer.anomalies) == 1; got != tc.wantAnomaly || len(collisionEvents(writer)) != 1 {
			t.Fatalf("braking %v: anomalies = %+v, events = %d; want anomaly %v and one event",
				tc.braking, writer.anomalies, len(collisionEvents(writer)), tc.wantAnomaly)
		}
	}
}

// Requirement: U2-04-06, U2-04-08
// A meeting in the last 5 s of a batch waits for the next cycle, so the braking
// right after it is part of its first and only evaluation: the strong braking
// 1.5 s after the meeting fills the event, not a weak one before it.
func TestU2_04_06_AMeetingAtTheBatchEndWaitsForItsWholeWindow(t *testing.T) {
	near := meeting("Car", "c1", "Human", "h1")
	near.Time = collisionNow.Add(-time.Second)
	weak, strong := braking("Car", "c1", -1, 0), braking("Car", "c1", -50, 0)
	weak.Time, strong.Time = near.Time.Add(-500*time.Millisecond), near.Time.Add(1500*time.Millisecond)
	writer := &mockWriter{}
	proc := New(&mockReader{
		nearOthers:    []repository.NearOtherTrack{near},
		accelerations: []repository.TrackAcceleration{weak, strong},
		accelHistory:  brakingHistory("Car"),
	}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{CollisionBrakingRule{}}

	proc.now = func() time.Time { return collisionNow }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := collisionEvents(writer); len(e) != 0 {
		t.Fatalf("events = %+v; want none before the meeting's window has passed", e)
	}
	proc.now = func() time.Time { return collisionNow.Add(10 * time.Second) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e := collisionEvents(writer); len(e) != 1 || e[0].Attributes["acceleration"] != -50.0 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one anomaly filled from the -50 braking", e, writer.anomalies)
	}
}

// Requirement: U2-04-06, U2-04-08
// Every cycle reads the last hour again, and the event ID keeps a meeting to one
// event, so the first evaluation writes its details. Moving the meetings back by
// 5 s makes that first evaluation wait until the 2 s after the meeting, and 3 s
// for Part 1's writes to arrive, have passed, and loses no meeting, at every
// PROCESSING_INTERVAL the config allows (the default 1 s, 10 s, 1 h).
func TestU2_04_06_AMeetingIsFirstEvaluatedAfterItsWindowAtAnyInterval(t *testing.T) {
	end := collisionNow
	meetings := map[string]time.Time{
		"c-early": end.Add(-collisionDelay - time.Millisecond),
		"c-edge":  end.Add(-collisionDelay),
		"c-late":  end.Add(-time.Millisecond),
	}
	for _, interval := range []time.Duration{time.Second, 10 * time.Second, time.Hour} {
		reader := &mockReader{accelHistory: brakingHistory("Car")}
		for track, at := range meetings {
			near := meeting("Car", track, "Human", "h"+track)
			near.Time = at
			hard := braking("Car", track, -50, 0)
			hard.Time = at
			reader.nearOthers = append(reader.nearOthers, near)
			reader.accelerations = append(reader.accelerations, hard)
		}
		writer := &mockWriter{}
		proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
		proc.rules = []Rule{CollisionBrakingRule{}}

		firstSeen := map[string]time.Time{}
		for cycle := end; !cycle.After(end.Add(collisionDelay + interval)); cycle = cycle.Add(interval) {
			proc.now = func() time.Time { return cycle }
			if err := proc.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			for _, e := range collisionEvents(writer) {
				if _, seen := firstSeen[e.TrackID]; !seen {
					firstSeen[e.TrackID] = cycle
				}
			}
		}
		for track, at := range meetings {
			first, ok := firstSeen[track]
			if !ok {
				t.Errorf("interval %v: %s was never evaluated", interval, track)
			} else if first.Before(at.Add(collisionDelay)) {
				t.Errorf("interval %v: %s first evaluated at %v; want no earlier than %v", interval, track, first, at.Add(collisionDelay))
			}
		}
	}
}

// Requirement: U2-04-07, U2-04-08
// The pair is stored in a fixed order, smaller track ID first with its own class
// and position, so either of Part 1's two reports of a meeting stores the same event.
func TestU2_04_07_ThePairIsStoredInAFixedOrder(t *testing.T) {
	writer := runCollisionCycle(t, &mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Human", "h1", "Car", "c1")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -50, 0)},
		accelHistory:  brakingHistory("Car"),
	})
	e := collisionEvents(writer)
	if len(e) != 1 {
		t.Fatalf("events = %+v; want one", e)
	}
	pos, _ := e[0].Attributes["position"].(map[string]any)
	if e[0].Attributes["track_id"] != "c1" || e[0].Attributes["object_type"] != "car" || e[0].Attributes["track_id_2"] != "h1" ||
		pos["x"] != 0.43 || e[0].AssociatedTracks[0].SourceTrackID != "c1" {
		t.Fatalf("got = %+v; want c1 (car, at x 0.43) first", e[0])
	}
}

// meetingAt returns a meeting of c1 and h1 offset from collisionTime.
func meetingAt(offset time.Duration) repository.NearOtherTrack {
	n := meeting("Car", "c1", "Human", "h1")
	n.Time = collisionTime.Add(offset)
	return n
}

// Requirement: U2-04-07
// WHEN the same two tracks meet again within 5 s of a suspected collision, THE
// system SHALL record no second collision for them. Part 1 reports c1 and h1 at
// +0, +0.7 and +1.5 s around one braking at +1 s: one collision. A meeting with
// hard braking at +7 s, more than 5 s after the last one, is a new collision.
func TestU2_04_07_RepeatedMeetingsOfAPairWithinFiveSecondsAreOneCollision(t *testing.T) {
	writer := runCollisionCycle(t, &mockReader{
		nearOthers: []repository.NearOtherTrack{
			meetingAt(0), meetingAt(700 * time.Millisecond), meetingAt(1500 * time.Millisecond), meetingAt(7 * time.Second),
		},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -12, time.Second), braking("Car", "c1", -12, 7*time.Second)},
		accelHistory:  brakingHistory("Car"),
	})
	events := collisionEvents(writer)
	if len(events) != 2 || len(writer.anomalies) != 2 ||
		!events[0].StartTime.Equal(collisionTime) || !events[1].StartTime.Equal(collisionTime.Add(7*time.Second)) {
		t.Fatalf("events = %+v, anomalies = %+v; want collisions at +0 s and +7 s only", events, writer.anomalies)
	}
}

// Requirement: U2-04-07
// A repeat stays suppressed when its earlier meeting is no longer in the batch:
// the next cycle, whose batch starts between the two meetings, writes nothing.
func TestU2_04_07_ARepeatInTheNextCycleIsNoSecondCollision(t *testing.T) {
	reader := &mockReader{
		nearOthers:    []repository.NearOtherTrack{meetingAt(0), meetingAt(3 * time.Second)},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -50, 0), braking("Car", "c1", -50, 3*time.Second)},
		accelHistory:  brakingHistory("Car"),
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{CollisionBrakingRule{}}
	// The second cycle's meetings start 1 s after the first meeting.
	for _, at := range []time.Time{collisionNow, collisionTime.Add(queryWindow + collisionDelay + time.Second)} {
		proc.now = func() time.Time { return at }
		if err := proc.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(writer.anomalies) != 1 || !writer.anomalies[0].DetectedAt.Equal(collisionTime) {
		t.Fatalf("anomalies = %+v; want only the first meeting's collision", writer.anomalies)
	}
}

// Requirement: U2-04-07
// A collision is between two objects, so one braking near two others is two
// collisions, one per pair.
func TestU2_04_07_OneTrackMeetingTwoOthersIsTwoCollisions(t *testing.T) {
	writer := runCollisionCycle(t, &mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1"), meeting("Car", "c1", "Human", "h2")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -50, 0)},
		accelHistory:  brakingHistory("Car"),
	})
	if len(writer.anomalies) != 2 {
		t.Fatalf("anomalies = %+v; want one for c1 and h1 and one for c1 and h2", writer.anomalies)
	}
}

// collisionCallReader records the windows of the acceleration and meeting queries.
type collisionCallReader struct {
	mockReader
	accelerationWindows, meetingWindows [][2]time.Time
}

func (r *collisionCallReader) QueryAccelerations(ctx context.Context, start, stop time.Time) ([]repository.TrackAcceleration, error) {
	r.accelerationWindows = append(r.accelerationWindows, [2]time.Time{start, stop})
	return r.mockReader.QueryAccelerations(ctx, start, stop)
}

func (r *collisionCallReader) QueryNearOtherTracks(ctx context.Context, start, stop time.Time) ([]repository.NearOtherTrack, error) {
	r.meetingWindows = append(r.meetingWindows, [2]time.Time{start, stop})
	return r.mockReader.QueryNearOtherTracks(ctx, start, stop)
}

// A cycle reads each of accelerations and meetings once for its latest batch:
// runCollisions' windows lie inside the read the cycle reader makes, so they add
// no InfluxDB query.
func TestU2_04_06_CollisionsAddNoInfluxDBQuery(t *testing.T) {
	reader := &collisionCallReader{mockReader: mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -12, time.Second)},
		accelHistory:  brakingHistory("Car"),
	}}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	latest := func(windows [][2]time.Time) (n int) {
		for _, w := range windows {
			if w[1].Equal(collisionNow) || w[1].Equal(collisionNow.Add(-collisionDelay)) {
				n++
			}
		}
		return n
	}
	if got := latest(reader.accelerationWindows); got != 1 {
		t.Errorf("acceleration queries for the latest batch = %v; want one", reader.accelerationWindows)
	}
	if got := latest(reader.meetingWindows); got != 1 {
		t.Errorf("meeting queries for the latest batch = %v; want one", reader.meetingWindows)
	}
}

// Requirement: U2-04-07
// Normal events chain like collisions: Part 1 reporting c1 and h1 at +0, +0.7
// and +1.5 s around one weak braking gives one normal event.
func TestU2_04_07_RepeatedMeetingsWithWeakBrakingAreOneNormalEvent(t *testing.T) {
	writer := runCollisionCycle(t, &mockReader{
		nearOthers:    []repository.NearOtherTrack{meetingAt(0), meetingAt(700 * time.Millisecond), meetingAt(1500 * time.Millisecond)},
		accelerations: []repository.TrackAcceleration{braking("Car", "c1", -1, time.Second)},
		accelHistory:  brakingHistory("Car"),
	})
	if events := collisionEvents(writer); len(events) != 1 || len(writer.anomalies) != 0 {
		t.Fatalf("events = %+v, anomalies = %+v; want one normal event", events, writer.anomalies)
	}
}

// runZonedCollision runs one cycle in which car c1 brakes with box while
// meeting human h1, with zones and the car's camera-wide braking history.
func runZonedCollision(t *testing.T, box *repository.BoundingBox, zones []domain.ZoneVersion) *mockWriter {
	t.Helper()
	b := braking("Car", "c1", -50, 0)
	b.BoundingBox = box
	writer := &mockWriter{zoneVersions: zones}
	proc := New(&mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Car", "c1", "Human", "h1")},
		accelerations: []repository.TrackAcceleration{b},
		accelHistory:  brakingHistory("Car"),
	}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// zoneOver returns version 1 of zone id, active since before the history,
// covering y from top to bottom (normalised) and reaching past the image's
// sides.
func zoneOver(id, versionID string, top, bottom float64) domain.ZoneVersion {
	return domain.ZoneVersion{
		ZoneVersionID: versionID, ZoneID: id, VersionNumber: 1, ValidFrom: collisionNow.AddDate(0, -4, 0),
		Polygon: []geometry.Position{{X: -0.5, Y: top}, {X: 1.5, Y: top}, {X: 1.5, Y: bottom}, {X: -0.5, Y: bottom}},
	}
}

// Requirement: U2-25-01
// A collision is placed in the zone under the ground point (bottom centre) of
// the braking track's box, not under its centre: this box's centre is in zone
// A and its bottom edge in zone B, so the event gets zone B.
func TestU2_25_01_CollisionUsesGroundPointNotCenterForZones(t *testing.T) {
	const zoneA, zoneAVer, zoneB, zoneBVer = "00000000-0000-0000-0000-000000000a21", "00000000-0000-0000-0000-000000000a22",
		"00000000-0000-0000-0000-000000000b21", "00000000-0000-0000-0000-000000000b22"
	box := &repository.BoundingBox{Top: 0.3, Bottom: 0.6, Left: 0.4, Right: 0.5}
	writer := runZonedCollision(t, box, []domain.ZoneVersion{zoneOver(zoneA, zoneAVer, 0, 0.5), zoneOver(zoneB, zoneBVer, 0.5, 1)})

	events := collisionEvents(writer)
	if len(events) != 1 {
		t.Fatalf("events = %+v; want one collision", events)
	}
	if e := events[0]; e.ZoneVersionID == nil || *e.ZoneVersionID != zoneBVer || e.Attributes["zone_id"] != zoneB || e.Attributes["zone_version_id"] != zoneBVer {
		t.Fatalf("event = %+v; want zone B of the box's ground point", e)
	}
}

// Requirement: U2-25-01
// A collision gets the zone version active at its braking's time: the zone is
// redrawn 30 s after the braking, before the cycle runs, and the event keeps
// the version from before the edit.
func TestU2_25_01_CollisionUsesTheZoneVersionAtItsBrakingTime(t *testing.T) {
	const zone, oldVer, newVer = "00000000-0000-0000-0000-000000000d21", "00000000-0000-0000-0000-000000000d22",
		"00000000-0000-0000-0000-000000000d23"
	editAt := collisionTime.Add(30 * time.Second)
	old := zoneOver(zone, oldVer, 0, 1)
	old.ValidTo = &editAt
	redrawn := zoneOver(zone, newVer, 0, 1)
	redrawn.VersionNumber, redrawn.ValidFrom = 2, editAt
	box := &repository.BoundingBox{Top: 0.3, Bottom: 0.6, Left: 0.4, Right: 0.5}
	writer := runZonedCollision(t, box, []domain.ZoneVersion{old, redrawn})

	events := collisionEvents(writer)
	if len(events) != 1 {
		t.Fatalf("events = %+v; want one collision", events)
	}
	if e := events[0]; e.ZoneVersionID == nil || *e.ZoneVersionID != oldVer || e.Attributes["zone_version_id"] != oldVer {
		t.Fatalf("event = %+v; want the version from before the edit", e)
	}
}

// Requirement: U2-25-01, U2-25-05
// A collision whose braking track has no box, a NaN coordinate or a box below
// the image gets no zone, although a zone reaches past every edge of the image,
// and its braking is compared with the camera-wide baseline instead. A NaN
// point is never inside a polygon, so that case shows the outcome rather than
// the position check in resolveObservationZone.
func TestU2_25_05_CollisionWithoutUsablePositionHasNoZone(t *testing.T) {
	for name, box := range map[string]*repository.BoundingBox{
		"no box":            nil,
		"NaN coordinate":    {Top: 0.3, Bottom: math.NaN(), Left: 0.4, Right: 0.5},
		"outside the image": {Top: 1.1, Bottom: 1.3, Left: 0.4, Right: 0.5},
	} {
		t.Run(name, func(t *testing.T) {
			writer := runZonedCollision(t, box, []domain.ZoneVersion{zoneOver(
				"00000000-0000-0000-0000-000000000c21", "00000000-0000-0000-0000-000000000c22", -0.5, 1.5)})

			events := collisionEvents(writer)
			if len(events) != 1 {
				t.Fatalf("events = %+v; want one collision", events)
			}
			e := events[0]
			_, hasZone := e.Attributes["zone_id"]
			_, hasVersion := e.Attributes["zone_version_id"]
			if e.ZoneVersionID != nil || hasZone || hasVersion {
				t.Fatalf("event = %+v; want no zone", e)
			}
			if !e.IsAnomaly || len(writer.anomalies) != 1 {
				t.Fatalf("event = %+v, anomalies = %+v; want an anomaly against the camera's baseline", e, writer.anomalies)
			}
			var cameraWide bool
			for _, b := range writer.baselines {
				if b.BaselineID == writer.anomalies[0].BaselineID {
					cameraWide = b.ZoneVersionID == nil
				}
			}
			if !cameraWide {
				t.Fatalf("anomaly baseline %q; want the camera-wide braking baseline", writer.anomalies[0].BaselineID)
			}
		})
	}
}
