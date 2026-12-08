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

// zoneValidBetween is the upper-left zone used by the sudden movement zone tests,
// active from validFrom until validTo (nil: still active).
func zoneValidBetween(validFrom time.Time, validTo *time.Time) []domain.ZoneVersion {
	return []domain.ZoneVersion{{
		ZoneVersionID: suddenZoneVersionID,
		ZoneID:        suddenZoneID,
		VersionNumber: 1,
		ValidFrom:     validFrom,
		ValidTo:       validTo,
		Polygon:       []geometry.Position{{X: 0, Y: 0}, {X: 0.45, Y: 0}, {X: 0.45, Y: 0.45}, {X: 0, Y: 0.45}},
	}}
}

// runSuddenMovementWithZoneVersions runs the sudden movement rule with the given zones.
func runSuddenMovementWithZoneVersions(t *testing.T, zones []domain.ZoneVersion, reader *mockReader) *mockWriter {
	t.Helper()
	writer := &mockWriter{zoneVersions: zones}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// historyInZone is collisionHistory (1..10, P95 9.55) placed inside the zone.
func historyInZone() []repository.TrackAcceleration {
	var history []repository.TrackAcceleration
	for _, sample := range collisionHistory("Human") {
		history = append(history, inBox(sample, 0.2, 0.2))
	}
	return history
}

// assertCameraBaselineWithoutZone checks one anomaly against the camera's P95, with no zone stored.
func assertCameraBaselineWithoutZone(t *testing.T, writer *mockWriter) {
	t.Helper()
	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one of each", writer.events, writer.anomalies)
	}
	event, anomaly := writer.events[0], writer.anomalies[0]
	if event.ZoneVersionID != nil {
		t.Errorf("zone_version_id = %v; want NULL when no zone is active", *event.ZoneVersionID)
	}
	if _, ok := event.Attributes["zone_id"]; ok {
		t.Errorf("zone_id stored although no zone is active: %v", event.Attributes["zone_id"])
	}
	if anomaly.ThresholdValue == nil || math.Abs(*anomaly.ThresholdValue-suddenMovementP95) > 1e-9 {
		t.Errorf("threshold = %v; want the camera's P95 %v", anomaly.ThresholdValue, suddenMovementP95)
	}
}

// Requirement: U2-14-09
// A zone that was removed (its version closed with valid_to and no new version) is no
// longer active. An observation inside its old polygon after the removal is not
// associated with it and is evaluated against the camera's baseline.
func TestU2_14_09_RemovedZoneIsNotUsedAfterRemoval(t *testing.T) {
	removedAt := collisionTime.Add(-5 * time.Minute)
	zones := zoneValidBetween(collisionNow.AddDate(-1, 0, 0), &removedAt)

	writer := runSuddenMovementWithZoneVersions(t, zones, &mockReader{
		accelerations: []repository.TrackAcceleration{inBox(acceleration("Human", "after-removal", 20), 0.2, 0.2)},
		accelHistory:  historyInZone(),
	})

	assertCameraBaselineWithoutZone(t, writer)
}

// Requirement: U2-14-09
// A zone drawn after the observation was not active when it occurred. The observation
// is not associated with the zone and is evaluated against the camera's baseline.
func TestU2_14_09_ZoneCreatedAfterObservationIsNotUsed(t *testing.T) {
	zones := zoneValidBetween(collisionTime.Add(time.Minute), nil)

	writer := runSuddenMovementWithZoneVersions(t, zones, &mockReader{
		accelerations: []repository.TrackAcceleration{inBox(acceleration("Human", "before-zone", 20), 0.2, 0.2)},
		accelHistory:  historyInZone(),
	})

	assertCameraBaselineWithoutZone(t, writer)
}

// Requirement: U2-14-09
// Control for the two tests above: with the same history and observation, a zone that
// is active at the observation's time is used.
func TestU2_14_09_ActiveZoneIsUsed(t *testing.T) {
	zones := zoneValidBetween(collisionNow.AddDate(-1, 0, 0), nil)

	writer := runSuddenMovementWithZoneVersions(t, zones, &mockReader{
		accelerations: []repository.TrackAcceleration{inBox(acceleration("Human", "in-zone", 20), 0.2, 0.2)},
		accelHistory:  historyInZone(),
	})

	if len(writer.events) != 1 || writer.events[0].ZoneVersionID == nil || *writer.events[0].ZoneVersionID != suddenZoneVersionID {
		t.Fatalf("events = %+v; want one event in zone version %s", writer.events, suddenZoneVersionID)
	}
}
