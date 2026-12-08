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

const (
	suddenZoneID        = "33333333-3333-3333-3333-3333333333a1"
	suddenZoneVersionID = "44444444-4444-4444-4444-4444444444a2"
)

// suddenZone covers the upper-left part of the image, x and y in [0, 0.45]. It is
// valid long before the oldest history sample, so every sample inside it trains
// the zone's baseline.
func suddenZone() []domain.ZoneVersion {
	return []domain.ZoneVersion{{
		ZoneVersionID: suddenZoneVersionID,
		ZoneID:        suddenZoneID,
		VersionNumber: 1,
		ValidFrom:     collisionNow.AddDate(-1, 0, 0),
		Polygon:       []geometry.Position{{X: 0, Y: 0}, {X: 0.45, Y: 0}, {X: 0.45, Y: 0.45}, {X: 0, Y: 0.45}},
	}}
}

// runSuddenMovementWithZones runs the sudden movement rule with suddenZone configured.
func runSuddenMovementWithZones(t *testing.T, reader *mockReader) *mockWriter {
	t.Helper()
	writer := &mockWriter{zoneVersions: suddenZone()}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// inBox places an acceleration at the bounding box centred on (x, y).
func inBox(a repository.TrackAcceleration, x, y float64) repository.TrackAcceleration {
	a.BoundingBox = zoneBox(x, y)
	return a
}

// Requirement: U2-16-02, U2-16-05
// An object inside a zone is compared with the zone's P95, not the whole camera's,
// and the anomaly stores the zone. The zone's history is 1..10 (P95 9.55). The same
// weeks also have values 100..1000 outside the zone, so the camera's P95 is far
// above 20. An acceleration of 20 inside the zone is therefore an anomaly only if
// the zone's baseline is used.
func TestU2_16_02_ObjectInZoneUsesZoneP95(t *testing.T) {
	var history []repository.TrackAcceleration
	for _, sample := range collisionHistory("Human") {
		history = append(history, inBox(sample, 0.2, 0.2))
		outside := inBox(sample, 0.8, 0.8)
		outside.Acceleration *= 100
		history = append(history, outside)
	}

	writer := runSuddenMovementWithZones(t, &mockReader{
		accelerations: []repository.TrackAcceleration{inBox(acceleration("Human", "in-zone", 20), 0.2, 0.2)},
		accelHistory:  history,
	})

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one of each", writer.events, writer.anomalies)
	}
	event, anomaly := writer.events[0], writer.anomalies[0]
	if anomaly.ThresholdValue == nil || math.Abs(*anomaly.ThresholdValue-suddenMovementP95) > 1e-9 {
		t.Errorf("threshold = %v; want the zone's P95 %v", anomaly.ThresholdValue, suddenMovementP95)
	}
	if anomaly.ObservedValue != 20 {
		t.Errorf("observed = %v; want 20", anomaly.ObservedValue)
	}
	if event.ZoneVersionID == nil || *event.ZoneVersionID != suddenZoneVersionID {
		t.Errorf("zone_version_id = %v; want %s", event.ZoneVersionID, suddenZoneVersionID)
	}
	if event.Attributes["zone_id"] != suddenZoneID || event.Attributes["zone_version_id"] != suddenZoneVersionID {
		t.Errorf("zone attributes = %v, %v; want %s, %s",
			event.Attributes["zone_id"], event.Attributes["zone_version_id"], suddenZoneID, suddenZoneVersionID)
	}
}

// Requirement: U2-16-02, U2-25-05
// An object inside a zone that has no baseline of its own is not compared with the
// camera's baseline. All history lies outside the zone, so only the camera has a
// baseline, and an acceleration of 20 inside the zone records no anomaly.
func TestU2_16_02_ZoneWithoutBaselineDoesNotFallBackToCamera(t *testing.T) {
	var history []repository.TrackAcceleration
	for _, sample := range collisionHistory("Human") {
		history = append(history, inBox(sample, 0.8, 0.8))
	}

	writer := runSuddenMovementWithZones(t, &mockReader{
		accelerations: []repository.TrackAcceleration{inBox(acceleration("Human", "in-zone", 20), 0.2, 0.2)},
		accelHistory:  history,
	})

	if len(writer.anomalies) != 0 {
		t.Errorf("anomalies = %+v; want none without a zone baseline", writer.anomalies)
	}
	if len(writer.events) != 1 || writer.events[0].IsAnomaly {
		t.Errorf("events = %+v; want one normal event", writer.events)
	}
}

// Requirement: U2-16-05, U2-25-05
// An object outside every zone stores no zone and is compared with the camera's
// baseline, so an acceleration of 20 against history 1..10 at the same place is an
// anomaly with the camera's P95 and zone_version_id NULL.
func TestU2_16_05_OutsideEveryZoneStoresNoZoneAndUsesCameraBaseline(t *testing.T) {
	var history []repository.TrackAcceleration
	for _, sample := range collisionHistory("Human") {
		history = append(history, inBox(sample, 0.8, 0.8))
	}

	writer := runSuddenMovementWithZones(t, &mockReader{
		accelerations: []repository.TrackAcceleration{inBox(acceleration("Human", "outside", 20), 0.8, 0.8)},
		accelHistory:  history,
	})

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one of each", writer.events, writer.anomalies)
	}
	event, anomaly := writer.events[0], writer.anomalies[0]
	if event.ZoneVersionID != nil {
		t.Errorf("zone_version_id = %v; want NULL outside every zone", *event.ZoneVersionID)
	}
	if _, ok := event.Attributes["zone_id"]; ok {
		t.Errorf("zone_id stored outside every zone: %v", event.Attributes["zone_id"])
	}
	if anomaly.ThresholdValue == nil || math.Abs(*anomaly.ThresholdValue-suddenMovementP95) > 1e-9 {
		t.Errorf("threshold = %v; want the camera's P95 %v", anomaly.ThresholdValue, suddenMovementP95)
	}
}

// Requirement: U2-16-01, U2-16-02
// Only history from the same weekday and time slot is used. All history is from the
// day before, so there is no baseline for the observation's context and an
// acceleration of 20 records no anomaly.
func TestU2_16_02_HistoryFromAnotherWeekdayIsNotUsed(t *testing.T) {
	var history []repository.TrackAcceleration
	for _, sample := range collisionHistory("Human") {
		sample.Time = sample.Time.AddDate(0, 0, -1)
		history = append(history, sample)
	}

	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{acceleration("Human", "fast", 20)},
		accelHistory:  history,
	}, SuddenMovementRule{})

	if len(writer.anomalies) != 0 {
		t.Errorf("anomalies = %+v; want none from another weekday's history", writer.anomalies)
	}
}

// Requirement: U2-16-02
// Without any history there is no baseline, so nothing is flagged, however large
// the acceleration is.
func TestU2_16_02_NoHistoryGivesNoAnomaly(t *testing.T) {
	writer := runSuddenMovementWithZones(t, &mockReader{
		accelerations: []repository.TrackAcceleration{inBox(acceleration("Human", "fast", 1000), 0.2, 0.2)},
	})

	if len(writer.anomalies) != 0 {
		t.Errorf("anomalies = %+v; want none without history", writer.anomalies)
	}
}

// Requirement: U2-14-09, U2-16-02, U2-08-01
// SuddenMovementRule and sudden_group_movement must resolve zones via the bounding
// box's ground point ((left+right)/2, bottom) while preserving bounding-box centre in
// events.attributes["position"].
func TestU2_14_09_SuddenMovementAndGroupUseGroundPointNotCenterForZones(t *testing.T) {
	const (
		floorZoneID    = "33333333-3333-3333-3333-333333333f01"
		floorZoneVerID = "44444444-4444-4444-4444-444444444f02"
	)
	standingBox := &repository.BoundingBox{Left: 0.45, Right: 0.55, Top: 0.3, Bottom: 0.7}

	var history []repository.TrackAcceleration
	for _, sample := range collisionHistory("Human") {
		sample.BoundingBox = standingBox
		history = append(history, sample)
	}

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{{
			ZoneVersionID: floorZoneVerID, ZoneID: floorZoneID, VersionNumber: 1,
			ValidFrom: collisionNow.AddDate(-1, 0, 0),
			Polygon:   []geometry.Position{{X: 0, Y: 0.6}, {X: 1, Y: 0.6}, {X: 1, Y: 1}, {X: 0, Y: 1}},
		}},
	}
	reader := &mockReader{
		accelHistory: history,
		accelerations: []repository.TrackAcceleration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "feet-in-1", Acceleration: 20, BoundingBox: standingBox, Time: collisionTime.Add(-2 * time.Second)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "feet-in-2", Acceleration: 20, BoundingBox: standingBox, Time: collisionTime.Add(-time.Second)},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var suddenCount, groupCount int
	for _, ev := range writer.events {
		switch ev.EventTypeID {
		case suddenMovementEventTypeID:
			suddenCount++
			if ev.ZoneVersionID == nil || *ev.ZoneVersionID != floorZoneVerID {
				t.Fatalf("sudden event %s zone_version_id = %v; want %s", ev.TrackID, ev.ZoneVersionID, floorZoneVerID)
			}
			pos, ok := ev.Attributes["position"].(map[string]any)
			if !ok || pos["x"] != 0.5 || pos["y"] != 0.5 {
				t.Errorf("sudden event %s attributes.position = %v; want centre (0.5, 0.5)", ev.TrackID, ev.Attributes["position"])
			}
		case suddenGroupEventTypeID:
			groupCount++
			if ev.ZoneVersionID == nil || *ev.ZoneVersionID != floorZoneVerID || !ev.IsAnomaly {
				t.Errorf("group event = %+v; want anomaly in %s", ev, floorZoneVerID)
			}
		}
	}
	if suddenCount != 2 || groupCount != 1 {
		t.Errorf("got %d sudden events and %d group events; want 2 and 1", suddenCount, groupCount)
	}
}
