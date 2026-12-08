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

// Requirement: U2-03-01
// Every bag_left event from Part 1 records one "unattended item" anomaly,
// without a baseline, in the shape the repository stores (U2-03-02).
func TestU2_03_01_RecordUnattendedItemAnomaly(t *testing.T) {
	now := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)
	leftTime := now.Add(-15 * time.Minute)
	reader := &mockReader{lefts: []repository.BagLeft{{
		ChannelID: "1", ObjectType: "Human", TrackID: "person_777",
		EventID: "e1112222-3333-4444-5555-666677778888",
		X:       0.45, Y: 0.67, HumanX: 0.72, HumanY: 0.81, HasHumanPosition: true,
		DetachmentTime: "2026-11-04T15:44:50Z", Time: leftTime,
	}}}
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
		t.Errorf("wrote %d baselines; an unattended item needs none", len(writer.baselines))
	}

	a, e := writer.anomalies[0], writer.events[0]
	if a.AnomalyType != "unattended_item" || a.BaselineID != "" || a.ScoreMethod != "rule_trigger" ||
		a.Score != 1.0 || a.ObservedValue != 1.0 || a.RuleVersion != "v1" || !a.DetectedAt.Equal(leftTime) {
		t.Errorf("unexpected anomaly: %+v", a)
	}
	want := "Unattended item detected: bag left at detachment position (0.45, 0.67) by track person_777"
	if a.Explanation != want {
		t.Errorf("explanation = %q; want %q", a.Explanation, want)
	}
	if e.EventTypeID != 2 || e.ChannelID != "1" || !e.StartTime.Equal(leftTime) || a.EventID != e.EventID {
		t.Errorf("unexpected event: %+v", e)
	}
	for key, wantPos := range map[string][2]float64{
		"detachment_position":    {0.45, 0.67},
		"position":               {0.45, 0.67},
		"current_human_position": {0.72, 0.81},
	} {
		pos, ok := e.Attributes[key].(map[string]any)
		if !ok || pos["x"] != wantPos[0] || pos["y"] != wantPos[1] {
			t.Errorf("%s = %v; want x=%v y=%v", key, e.Attributes[key], wantPos[0], wantPos[1])
		}
	}
	for key, wantVal := range map[string]string{
		"bag_left_event_id": "e1112222-3333-4444-5555-666677778888",
		"human_track_id":    "person_777",
		"detachment_time":   "2026-11-04T15:44:50Z",
	} {
		if e.Attributes[key] != wantVal {
			t.Errorf("%s = %v; want %s", key, e.Attributes[key], wantVal)
		}
	}
	if len(e.AssociatedTracks) != 1 || e.AssociatedTracks[0].SourceTrackID != "person_777" ||
		e.AssociatedTracks[0].Role != "subject" {
		t.Errorf("associated tracks = %+v; want person_777 as subject", e.AssociatedTracks)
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

// A bag pickup and a bag_left in the same window give one anomaly each, with
// distinct identities; a bag_left without the person's position is still
// recorded, and non-human classes are ignored.
func TestUnattendedItemBesideBagPickup(t *testing.T) {
	now := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)
	same := now.Add(-10 * time.Minute)
	reader := &mockReader{
		pickups: []repository.BagPickup{{ChannelID: "1", ObjectType: "Human", TrackID: "a", X: 0.1, Y: 0.1, Time: same}},
		lefts: []repository.BagLeft{
			{ChannelID: "1", ObjectType: "Human", TrackID: "a", X: 0.1, Y: 0.1, Time: same},
			{ChannelID: "1", ObjectType: "Head", TrackID: "head", X: 0.3, Y: 0.3, Time: same},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(writer.anomalies) != 2 {
		t.Fatalf("got %d anomalies; want a bag_picked_up and an unattended_item", len(writer.anomalies))
	}
	if writer.anomalies[0].EventID == writer.anomalies[1].EventID {
		t.Error("pickup and bag_left on the same track and time share an event ID")
	}
	left := writer.events[1]
	if _, ok := left.Attributes["current_human_position"]; ok {
		t.Errorf("current_human_position stored without a position from Part 1: %v", left.Attributes)
	}
}

// Requirement: U2-25-03, U2-25-04, U2-25-05
// bag_left resolves its zone version at detachment_time (falling back to bl.Time when
// missing), including when detachment occurred shortly before observationStart across
// a zone edit, and leaves zone_version_id nil outside zones or on unusable coordinates.
func TestU2_25_03_BagLeftZoneResolutionAndFallback(t *testing.T) {
	now := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)
	obsStart := now.Add(-time.Hour)
	editAt := obsStart.Add(-5 * time.Second)
	detachmentBeforeStart := obsStart.Add(-15 * time.Second)

	zoneAID := "00000000-0000-0000-0000-000000000d11"
	zoneAV1 := "00000000-0000-0000-0000-000000000d12"
	zoneAV2 := "00000000-0000-0000-0000-000000000d13"

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{
			{
				ZoneVersionID: zoneAV1, ZoneID: zoneAID, VersionNumber: 1,
				Polygon:   []geometry.Position{{X: 0, Y: 0}, {X: 0.4, Y: 0}, {X: 0.4, Y: 0.4}, {X: 0, Y: 0.4}},
				ValidFrom: now.AddDate(0, -1, 0),
				ValidTo:   &editAt,
			},
			{
				ZoneVersionID: zoneAV2, ZoneID: zoneAID, VersionNumber: 2,
				Polygon:   []geometry.Position{{X: 0, Y: 0}, {X: 0.4, Y: 0}, {X: 0.4, Y: 0.4}, {X: 0, Y: 0.4}},
				ValidFrom: editAt,
			},
		},
	}
	reader := &mockReader{
		lefts: []repository.BagLeft{
			{
				ChannelID: "1", ObjectType: "Human", TrackID: "detach-v1", EventID: "bl-1",
				X: 0.2, Y: 0.2, DetachmentTime: detachmentBeforeStart.Format(time.RFC3339Nano),
				Time: obsStart.Add(2 * time.Second),
			},
			{
				ChannelID: "1", ObjectType: "Human", TrackID: "fallback-v2", EventID: "bl-2",
				X: 0.2, Y: 0.2, DetachmentTime: "not-a-timestamp",
				Time: now.Add(-10 * time.Minute),
			},
			{
				ChannelID: "1", ObjectType: "Human", TrackID: "outside", EventID: "bl-3",
				X: 0.8, Y: 0.8, Time: now.Add(-8 * time.Minute),
			},
			{
				ChannelID: "1", ObjectType: "Human", TrackID: "invalid-pos", EventID: "bl-4",
				X: math.NaN(), Y: 0.2, Time: now.Add(-6 * time.Minute),
			},
		},
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = nil

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(writer.events) != 4 {
		t.Fatalf("got %d events; want 4", len(writer.events))
	}
	if writer.zoneQueryCount != 1 {
		t.Errorf("zoneQueryCount = %d; want 1 cached query for channel 1", writer.zoneQueryCount)
	}

	byBagEvt := make(map[string]domain.EventRecord, 4)
	for _, ev := range writer.events {
		byBagEvt[ev.Attributes["bag_left_event_id"].(string)] = ev
	}

	ev1 := byBagEvt["bl-1"]
	if ev1.ZoneVersionID == nil || *ev1.ZoneVersionID != zoneAV1 ||
		ev1.Attributes["zone_id"] != zoneAID || ev1.Attributes["zone_version_id"] != zoneAV1 {
		t.Errorf("bl-1 event = %+v; want zone version %s active at detachment_time", ev1, zoneAV1)
	}
	ev2 := byBagEvt["bl-2"]
	if ev2.ZoneVersionID == nil || *ev2.ZoneVersionID != zoneAV2 ||
		ev2.Attributes["zone_id"] != zoneAID || ev2.Attributes["zone_version_id"] != zoneAV2 {
		t.Errorf("bl-2 event = %+v; want zone version %s active at bl.Time", ev2, zoneAV2)
	}
	for _, id := range []string{"bl-3", "bl-4"} {
		ev := byBagEvt[id]
		if ev.ZoneVersionID != nil {
			t.Errorf("%s zone_version_id = %v; want nil", id, ev.ZoneVersionID)
		}
		if _, ok := ev.Attributes["zone_id"]; ok {
			t.Errorf("%s attributes unexpectedly contain zone_id: %v", id, ev.Attributes)
		}
	}
}

// Requirement: U2-25-03
// A bag_left is placed in the zone by the ground point of the box where the bag
// was left, not by the box centre. One without that box falls back to its
// detachment position.
func TestU2_25_03_BagLeftUsesGroundPointForZone(t *testing.T) {
	now := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)
	writer := floorZoneWriter(now)
	reader := &mockReader{
		lefts: []repository.BagLeft{
			{ChannelID: "1", ObjectType: "Human", TrackID: "standing", EventID: "bl-standing", X: 0.5, Y: 0.5,
				DetachmentBoundingBox: standingBox(), Time: now.Add(-10 * time.Minute)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "no-box", EventID: "bl-no-box", X: 0.5, Y: 0.5,
				Time: now.Add(-8 * time.Minute)},
		},
	}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = nil

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	byBagEvt := make(map[string]domain.EventRecord)
	for _, ev := range writer.events {
		byBagEvt[ev.Attributes["bag_left_event_id"].(string)] = ev
	}
	assertInFloorZone(t, "standing", byBagEvt["bl-standing"])
	if ev := byBagEvt["bl-no-box"]; ev.ZoneVersionID != nil {
		t.Errorf("no-box zone = %v; want nil, from the detachment position", *ev.ZoneVersionID)
	}
}
