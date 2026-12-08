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

// Requirement: U2-15-01
// Every bag_picked_up event from Part 1 records one "bag picked up" anomaly,
// without a baseline, in the shape the repository stores (U2-15-02).
func TestU2_15_01_RecordBagPickedUpAnomaly(t *testing.T) {
	now := time.Date(2026, 11, 5, 10, 35, 0, 0, time.UTC)
	pickupTime := now.Add(-5 * time.Minute)
	reader := &mockReader{pickups: []repository.BagPickup{
		{ChannelID: "1", ObjectType: "Human", TrackID: "person_999", X: 0.52, Y: 0.38, Time: pickupTime},
	}}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(writer.anomalies) != 1 || len(writer.events) != 1 {
		t.Fatalf("got %d anomalies and %d events; want 1 of each", len(writer.anomalies), len(writer.events))
	}
	if len(writer.baselines) != 0 {
		t.Errorf("wrote %d baselines; a bag pickup needs none", len(writer.baselines))
	}

	a, e := writer.anomalies[0], writer.events[0]
	if a.AnomalyType != "bag_picked_up" || a.BaselineID != "" || a.ScoreMethod != "rule_trigger" ||
		a.Score != 1.0 || a.ObservedValue != 1.0 || a.RuleVersion != "v1" || !a.DetectedAt.Equal(pickupTime) {
		t.Errorf("unexpected anomaly: %+v", a)
	}
	if a.EventID != e.EventID {
		t.Errorf("anomaly event ID %s does not match event %s", a.EventID, e.EventID)
	}
	want := "Bag picked up: object retrieved at pickup position (0.52, 0.38) by track person_999"
	if a.Explanation != want {
		t.Errorf("explanation = %q; want %q", a.Explanation, want)
	}
	if e.EventTypeID != 6 || e.ChannelID != "1" || !e.StartTime.Equal(pickupTime) {
		t.Errorf("unexpected event: %+v", e)
	}
	pos, ok := e.Attributes["pickup_position"].(map[string]any)
	if !ok || pos["x"] != 0.52 || pos["y"] != 0.38 {
		t.Errorf("pickup_position = %v; want x=0.52 y=0.38", e.Attributes["pickup_position"])
	}
	if e.Attributes["human_track_id"] != "person_999" {
		t.Errorf("human_track_id = %v; want person_999", e.Attributes["human_track_id"])
	}
	if len(e.AssociatedTracks) != 1 || e.AssociatedTracks[0].SourceTrackID != "person_999" ||
		e.AssociatedTracks[0].Role != "subject" {
		t.Errorf("associated tracks = %+v; want person_999 as subject", e.AssociatedTracks)
	}

	// The processor rereads the last hour every cycle: a rerun must not add a second anomaly.
	proc.now = func() time.Time { return now.Add(time.Minute) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(writer.anomalies) != 1 {
		t.Errorf("rerun produced %d anomalies; want 1", len(writer.anomalies))
	}
}

// Two pickups by different people, and a pickup outside the query window, give
// one anomaly per pickup inside the window. Non-human classes are ignored.
func TestBagPickedUpOnePerEventInWindow(t *testing.T) {
	now := time.Date(2026, 11, 5, 10, 35, 0, 0, time.UTC)
	reader := &mockReader{pickups: []repository.BagPickup{
		{ChannelID: "1", ObjectType: "Human", TrackID: "a", X: 0.1, Y: 0.1, Time: now.Add(-10 * time.Minute)},
		{ChannelID: "1", ObjectType: "Human", TrackID: "b", X: 0.2, Y: 0.2, Time: now.Add(-9 * time.Minute)},
		{ChannelID: "1", ObjectType: "Human", TrackID: "old", X: 0.3, Y: 0.3, Time: now.Add(-2 * time.Hour)},
		{ChannelID: "1", ObjectType: "Head", TrackID: "head", X: 0.4, Y: 0.4, Time: now.Add(-8 * time.Minute)},
	}}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(writer.anomalies) != 2 {
		t.Fatalf("got %d anomalies; want 2 (tracks a and b)", len(writer.anomalies))
	}
	if writer.anomalies[0].AnomalyID == writer.anomalies[1].AnomalyID {
		t.Error("two different pickups got the same anomaly ID")
	}
}

// Requirement: U2-25-03, U2-25-04, U2-25-05
// bag_picked_up resolves zone_version_id and writes zone_id/zone_version_id in attributes
// when pu.X/Y at pickupTime falls in an active zone, and leaves zone_version_id nil
// outside configured zones or on out-of-bounds coordinates.
func TestU2_25_03_BagPickedUpZoneResolutionAndFallback(t *testing.T) {
	now := time.Date(2026, 11, 5, 10, 35, 0, 0, time.UTC)
	zoneAID := "00000000-0000-0000-0000-000000000e11"
	zoneAVerID := "00000000-0000-0000-0000-000000000e12"

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{
			{
				ZoneVersionID: zoneAVerID, ZoneID: zoneAID, VersionNumber: 1,
				Polygon:   []geometry.Position{{X: 0.4, Y: 0.3}, {X: 0.7, Y: 0.3}, {X: 0.7, Y: 0.6}, {X: 0.4, Y: 0.6}},
				ValidFrom: now.AddDate(0, -1, 0),
			},
		},
	}
	reader := &mockReader{
		pickups: []repository.BagPickup{
			{ChannelID: "1", ObjectType: "Human", TrackID: "in-zone", X: 0.52, Y: 0.42, Time: now.Add(-5 * time.Minute)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "outside", X: 0.1, Y: 0.1, Time: now.Add(-4 * time.Minute)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "oob", X: 1.2, Y: 0.4, Time: now.Add(-3 * time.Minute)},
		},
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = nil

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(writer.events) != 3 {
		t.Fatalf("got %d events; want 3", len(writer.events))
	}

	byTrack := make(map[string]domain.EventRecord, 3)
	for _, ev := range writer.events {
		byTrack[ev.Attributes["human_track_id"].(string)] = ev
	}
	inZone := byTrack["in-zone"]
	if inZone.ZoneVersionID == nil || *inZone.ZoneVersionID != zoneAVerID ||
		inZone.Attributes["zone_id"] != zoneAID || inZone.Attributes["zone_version_id"] != zoneAVerID {
		t.Errorf("in-zone = %+v; want zone %s/%s", inZone, zoneAID, zoneAVerID)
	}
	for _, id := range []string{"outside", "oob"} {
		ev := byTrack[id]
		if ev.ZoneVersionID != nil {
			t.Errorf("%s zone_version_id = %v; want nil", id, ev.ZoneVersionID)
		}
		if _, ok := ev.Attributes["zone_id"]; ok {
			t.Errorf("%s attributes unexpectedly contain zone_id: %v", id, ev.Attributes)
		}
	}
}

// Requirement: U2-25-03
// A pickup is placed in the zone by the ground point of its box, not by the box
// centre. A pickup without a box falls back to its position.
func TestU2_25_03_BagPickedUpUsesGroundPointForZone(t *testing.T) {
	now := time.Date(2026, 11, 5, 10, 35, 0, 0, time.UTC)
	writer := floorZoneWriter(now)
	reader := &mockReader{
		pickups: []repository.BagPickup{
			{ChannelID: "1", ObjectType: "Human", TrackID: "standing", X: 0.5, Y: 0.5,
				BoundingBox: standingBox(), Time: now.Add(-5 * time.Minute)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "no-box", X: 0.5, Y: 0.5,
				Time: now.Add(-4 * time.Minute)},
		},
	}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = nil

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	byTrack := make(map[string]domain.EventRecord)
	for _, ev := range writer.events {
		byTrack[ev.Attributes["human_track_id"].(string)] = ev
	}
	assertInFloorZone(t, "standing", byTrack["standing"])
	if ev := byTrack["no-box"]; ev.ZoneVersionID != nil {
		t.Errorf("no-box zone = %v; want nil, from the box centre", *ev.ZoneVersionID)
	}
}
