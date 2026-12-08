package processor

import (
	"context"
	"math"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// brakingHistory returns collisionHistory's samples 1..10 for the class as braking
// (negative) accelerations. Their magnitudes' P99 is 9.91.
func brakingHistory(class string) []repository.TrackAcceleration {
	out := collisionHistory(class)
	for i := range out {
		out[i].Acceleration = -out[i].Acceleration
	}
	return out
}

// Requirement: U2-04-05
// WHEN training the collision baseline, THE system SHALL use the P99 of the
// magnitudes of historical braking (negative acceleration) events for the same
// context. The test proves that speeding up and classes outside Human and Car do
// not train it, and that braking in the current batch writes no event or anomaly
// on its own, because braking alone is not a collision.
func TestU2_04_05_BrakingBaselineIsTheP99OfBrakingOnly(t *testing.T) {
	history := brakingHistory("Human")
	for _, a := range collisionHistory("Human") {
		a.Acceleration *= 100 // speeding up, far above every braking value
		history = append(history, a)
	}
	history = append(history, brakingHistory("Car")...)
	history = append(history, brakingHistory("Bus")...)

	writer := &mockWriter{}
	proc := New(&mockReader{
		accelerations: []repository.TrackAcceleration{acceleration("Human", "braking", -50)},
		accelHistory:  history,
	}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	trained := map[string]int{}
	for _, b := range writer.baselines {
		if b.MetricName != "braking_magnitude" || b.EventTypeID != suspectedCollisionEventTypeID {
			t.Fatalf("got = %+v; want only braking_magnitude baselines of event type 8", b)
		}
		if b.ObjectType != "human" && b.ObjectType != "car" {
			t.Fatalf("got = %+v; want no baseline for a class other than Human and Car", b)
		}
		if math.Abs(b.Statistics.P99-9.91) > 1e-9 {
			t.Fatalf("got = %+v; want P99 9.91 from braking only", b)
		}
		trained[b.ObjectType]++
	}
	if trained["human"] == 0 || trained["car"] == 0 {
		t.Fatalf("baselines = %+v; want a human and a car braking baseline", writer.baselines)
	}
	if len(writer.events) != 0 || len(writer.anomalies) != 0 {
		t.Fatalf("events = %+v, anomalies = %+v; want none from braking alone", writer.events, writer.anomalies)
	}
}

// Requirement: U2-04-05, U2-14-09
// WHEN calculating the collision baseline, THE system SHALL use the relevant
// baseline parameters, including the zone. The test proves that braking inside a
// zone trains that zone's own baseline from that braking only (magnitudes 1..10,
// P99 9.91), while the whole camera's baseline keeps all braking on the camera,
// including 100..1000 outside the zone (P99 981).
func TestU2_04_05_BrakingInsideAZoneTrainsTheZonesBaseline(t *testing.T) {
	var history []repository.TrackAcceleration
	for _, sample := range brakingHistory("Human") {
		history = append(history, inBox(sample, 0.2, 0.2))
		outside := inBox(sample, 0.8, 0.8)
		outside.Acceleration *= 100
		history = append(history, outside)
	}
	writer := &mockWriter{zoneVersions: suddenZone()}
	proc := New(&mockReader{accelHistory: history}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{CollisionBrakingRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	p99 := map[string]float64{}
	for _, b := range writer.baselines {
		zone := ""
		if b.ZoneVersionID != nil {
			zone = *b.ZoneVersionID
		}
		p99[zone] = b.Statistics.P99
	}
	if got, ok := p99[suddenZoneVersionID]; !ok || math.Abs(got-9.91) > 1e-9 {
		t.Errorf("zone baseline P99 = %v (found %v); want 9.91 from the braking inside the zone", got, ok)
	}
	if got, ok := p99[""]; !ok || math.Abs(got-981) > 1e-9 {
		t.Errorf("camera baseline P99 = %v (found %v); want 981 from all braking on the camera", got, ok)
	}
}

// Requirement: U2-04-05
// WHEN calculating the collision baseline, THE system SHALL calculate the 99th
// percentile of absolute acceleration values from historical T1-16 events where
// acceleration is negative. The test proves that the production rule set trains
// that baseline, so a deployed processor calculates it.
func TestU2_04_05_CollisionBrakingRuleIsRegistered(t *testing.T) {
	for _, r := range DefaultRules() {
		if _, ok := r.(CollisionBrakingRule); ok {
			return
		}
	}
	t.Fatalf("DefaultRules() = %v; want it to contain CollisionBrakingRule", DefaultRules())
}
