package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// evaluateGroup runs only event evaluation with the sudden movement rule, as the
// other T2-08 tests do, and returns the group events and anomalies.
func evaluateGroup(t *testing.T, writer *mockWriter, accelerations []repository.TrackAcceleration) ([]domain.EventRecord, []domain.AnomalyRecord) {
	t.Helper()
	proc := New(&mockReader{accelerations: accelerations}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	return groupEventsAndAnomalies(writer)
}

// humanInZoneA is a human with a sudden movement inside Zone A, offset from collisionTime.
func humanInZoneA(trackID string, offset time.Duration) repository.TrackAcceleration {
	return repository.TrackAcceleration{
		ChannelID: "1", ObjectType: "Human", TrackID: trackID, Acceleration: 4.0,
		BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(offset),
	}
}

// Requirement: U2-08-01
// Two tracks exactly 3.0 seconds apart are inside the same rolling 3-second window.
// With P90 = 1.5, the burst of 2 is an anomaly.
func TestU2_08_01_TracksExactlyThreeSecondsApartShareWindow(t *testing.T) {
	_, zoneAVerID, _, _, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}
	seedGroupBaselines(t, writer, zoneAVerID, "human", 2.0, 1.5, 3.0)

	events, anomalies := evaluateGroup(t, writer, []repository.TrackAcceleration{
		humanInZoneA("h1", 0),
		humanInZoneA("h2", 3*time.Second),
	})

	if len(events) != 1 || len(anomalies) != 1 || anomalies[0].ObservedValue != 2 {
		t.Fatalf("events = %+v, anomalies = %+v; want one anomaly with count 2", events, anomalies)
	}
}

// Requirement: U2-08-01
// Two tracks 3.001 seconds apart are not in the same window, so there is no group.
func TestU2_08_01_TracksJustOverThreeSecondsApartDoNotShareWindow(t *testing.T) {
	_, zoneAVerID, _, _, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}
	seedGroupBaselines(t, writer, zoneAVerID, "human", 2.0, 1.5, 3.0)

	events, anomalies := evaluateGroup(t, writer, []repository.TrackAcceleration{
		humanInZoneA("h1", 0),
		humanInZoneA("h2", 3*time.Second+time.Millisecond),
	})

	if len(events) != 0 || len(anomalies) != 0 {
		t.Fatalf("events = %+v, anomalies = %+v; want no group", events, anomalies)
	}
}

// Requirement: U2-08-02, U2-08-03
// A zone with an acceleration baseline but no group-count baseline records the burst
// as a normal event and raises no anomaly.
func TestU2_08_02_NoGroupBaselineGivesNormalEventOnly(t *testing.T) {
	_, zoneAVerID, _, _, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}
	zv := zoneAVerID
	if _, err := writer.WriteBaseline(context.Background(), domain.BaselineRecord{
		CameraID: "camera", ChannelID: "1", ZoneVersionID: &zv, ObjectType: "human",
		EventTypeID: suddenMovementEventTypeID, MetricName: SuddenMovementRule{}.MetricName(),
		Unit: SuddenMovementRule{}.Unit(), Weekday: ISOWeekday(collisionTime), TimeSlot: TimeSlot(collisionTime),
		Timezone: "UTC", BufferMinutes: 60, SampleCount: 20,
		Statistics: domain.BaselineStatistics{Avg: 1, P50: 1, P95: 2.0, P99: 2.4, Min: 0.5, Max: 3},
	}); err != nil {
		t.Fatal(err)
	}

	events, anomalies := evaluateGroup(t, writer, []repository.TrackAcceleration{
		humanInZoneA("h1", 0),
		humanInZoneA("h2", time.Second),
		humanInZoneA("h3", 2*time.Second),
	})

	if len(anomalies) != 0 {
		t.Errorf("anomalies = %+v; want none without a group baseline", anomalies)
	}
	if len(events) != 1 || events[0].IsAnomaly {
		t.Errorf("events = %+v; want one normal group event", events)
	}
}

// Requirement: U2-08-01
// A zone with no sudden movement (acceleration) baseline has no sudden movement events
// to count, so a burst there is ignored.
func TestU2_08_01_ZoneWithoutAccelerationBaselineIsIgnored(t *testing.T) {
	_, _, _, _, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}

	events, anomalies := evaluateGroup(t, writer, []repository.TrackAcceleration{
		humanInZoneA("h1", 0),
		humanInZoneA("h2", time.Second),
		humanInZoneA("h3", 2*time.Second),
	})

	if len(events) != 0 || len(anomalies) != 0 {
		t.Fatalf("events = %+v, anomalies = %+v; want nothing without an acceleration baseline", events, anomalies)
	}
}
