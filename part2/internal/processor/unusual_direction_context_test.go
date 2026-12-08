package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// runDirections recalculates the baselines from history and evaluates the
// latest velocities with only the unusual direction rule.
func runDirections(t *testing.T, writer *mockWriter, reader *mockReader, now time.Time) {
	t.Helper()
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{UnusualDirectionRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// at places a velocity event at a position, for the zone lookup.
func at(v repository.TrackVelocity, x, y float64) repository.TrackVelocity {
	v.Position = &repository.Position{X: x, Y: y}
	return v
}

// Requirement: U2-10-02, U2-10-04
// A zone has its own baseline. In the zone (the left half of the image) people head
// 80 to 100, so the zone's P99 deviation is 10. Outside it some also head 260 to 280, and
// the camera's baseline (all of the camera's history) has a P99 deviation near 180. A
// person heading 120 deviates 30 from the mean 90: an anomaly inside the zone, a normal
// event outside it.
func TestU2_10_02_ZoneHasItsOwnBaseline(t *testing.T) {
	const zoneID, zoneVersionID = "33333333-3333-3333-3333-333333333333", "44444444-4444-4444-4444-444444444444"
	writer := &mockWriter{zoneVersions: []domain.ZoneVersion{{
		ZoneVersionID: zoneVersionID, ZoneID: zoneID, VersionNumber: 1, ValidFrom: collisionNow.AddDate(0, -1, 0),
		Polygon: []geometry.Position{{X: 0, Y: 0}, {X: 0.5, Y: 0}, {X: 0.5, Y: 1}, {X: 0, Y: 1}},
	}}}
	var history []repository.TrackVelocity
	for _, v := range directionHistory("Human", around90()...) {
		history = append(history, at(v, 0.25, 0.5))
	}
	for i, v := range directionHistory("Human", repeatDirections(1, 260, 265, 270, 275, 280)...) {
		v.TrackID = "outside-" + v.TrackID + string(rune('a'+i))
		history = append(history, at(v, 0.75, 0.5))
	}
	reader := &mockReader{
		velHistory: history,
		velocities: []repository.TrackVelocity{
			at(travelling("Human", "up-in-zone", 120), 0.25, 0.5),
			at(travelling("Human", "up-outside", 120), 0.75, 0.5),
		},
	}

	runDirections(t, writer, reader, collisionNow)

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one, for the track in the zone", writer.anomalies)
	}
	events := eventsByTrack(writer)
	inZone := events["up-in-zone"]
	if !inZone.IsAnomaly || inZone.ZoneVersionID == nil || *inZone.ZoneVersionID != zoneVersionID {
		t.Errorf("track in zone = %+v; want an anomaly against the zone's baseline", inZone)
	}
	outside := events["up-outside"]
	if outside.IsAnomaly || outside.ZoneVersionID != nil {
		t.Errorf("track outside = %+v; want a normal event with no zone", outside)
	}
	if len(inZone.BaselineIDs) != 1 || len(outside.BaselineIDs) != 1 || inZone.BaselineIDs[0] == outside.BaselineIDs[0] {
		t.Errorf("baselines: in zone %v, outside %v; want one each, not the same", inZone.BaselineIDs, outside.BaselineIDs)
	}
}

// Requirement: U2-10-02
// Only history from the same weekday and time slot counts. With history heading 90 only
// on another weekday, there is no baseline for the context, so a track heading 270 is a
// normal event.
func TestU2_10_02_HistoryFromAnotherWeekdayIsNotUsed(t *testing.T) {
	history := directionHistory("Human", around90()...)
	for i := range history {
		history[i].Time = history[i].Time.AddDate(0, 0, 1) // Wednesday instead of Tuesday
	}
	writer := &mockWriter{}
	runDirections(t, writer, &mockReader{velHistory: history, velocities: []repository.TrackVelocity{travelling("Human", "up", 270)}}, collisionNow)

	if len(writer.anomalies) != 0 || len(writer.events) != 1 {
		t.Errorf("events = %d, anomalies = %+v; want one normal event", len(writer.events), writer.anomalies)
	}
}

// Requirement: U2-10-08
// A baseline whose resultant length is exactly the guard meets it and is evaluated; one
// just below the guard is unsuitable.
func TestU2_10_08_ResultantLengthAtTheGuardIsEvaluated(t *testing.T) {
	mean := 90.0
	for _, tc := range []struct {
		length float64
		wantOK bool
	}{
		{0.5, true},
		{0.4999, false},
	} {
		length := tc.length
		stats := domain.BaselineStatistics{P99: 30, MeanDirection: &mean, ResultantLength: &length}
		threshold, _, ok := UnusualDirectionRule{MinResultantLength: 0.5}.ThresholdFor("human", stats)
		if ok != tc.wantOK || (ok && threshold != 30) {
			t.Errorf("resultant length %v with guard 0.5: ok = %v, threshold = %v; want ok %v", tc.length, ok, threshold, tc.wantOK)
		}
	}
}

// Requirement: U2-10-06
// The processor reruns the last hour every minute. A rerun over the same velocity event
// adds no new event or anomaly.
func TestU2_10_06_RerunAddsNothing(t *testing.T) {
	writer := &mockWriter{}
	storedDirectionBaseline(t, writer, 90, 10)
	evaluateDirections(t, writer, travelling("Human", "against", 270))
	evaluateDirections(t, writer, travelling("Human", "against", 270))

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Errorf("after rerun: events = %d, anomalies = %d; want 1 and 1", len(writer.events), len(writer.anomalies))
	}
}
