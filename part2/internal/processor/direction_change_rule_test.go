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

var turnNow = time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)

func turnHistory(class string) []repository.TrackSharpTurn {
	var out []repository.TrackSharpTurn
	// 20 samples from 1.0 to 20.0; P95 is 19.05
	for i := 1; i <= 20; i++ {
		out = append(out, repository.TrackSharpTurn{
			EventID:       "hist",
			ChannelID:     "1",
			ObjectType:    class,
			TrackID:       "h",
			AngularChange: 45.0,
			LateralJerk:   float64(i),
			Time:          turnNow.AddDate(0, 0, -7*i),
		})
	}
	return out
}

func sharpTurn(class, trackID string, jerk, angle float64) repository.TrackSharpTurn {
	total := angle + 5.0
	accel := 3.5
	return repository.TrackSharpTurn{
		EventID:             "evt-" + trackID,
		ChannelID:           "1",
		ObjectType:          class,
		TrackID:             trackID,
		AngularChange:       angle,
		TotalAngularChange:  &total,
		LateralAcceleration: &accel,
		LateralJerk:         jerk,
		Time:                turnNow.Add(-time.Minute),
	}
}

func runDirectionChange(t *testing.T, reader *mockReader) *mockWriter {
	t.Helper()
	writer := &mockWriter{}
	proc := New(reader, writer, "camera-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return turnNow }
	proc.rules = []Rule{DirectionChangeRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// Requirement: U2-17-01, U2-17-02, U2-17-03, U2-17-04, U2-17-05
// Acceptance criteria:
// - Given a tracked object generates a sharp_turn micro-event
// - When its lateral jerk exceeds the historical 95th percentile
// - Then the system records a "sudden direction change" anomaly.
func TestU2_17_03_LateralJerkAboveP95FlagsSuddenDirectionChange(t *testing.T) {
	writer := runDirectionChange(t, &mockReader{
		sharpTurns: []repository.TrackSharpTurn{
			sharpTurn("Car", "extreme-turn", 25.0, 90.0), // Above P95 (~19.05) -> anomaly
			sharpTurn("Car", "normal-turn", 5.0, 30.0),   // Below P95 -> no anomaly
		},
		turnHistory: turnHistory("Car"),
	})

	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies; want 1", len(writer.anomalies))
	}
	anomaly := writer.anomalies[0]
	if anomaly.AnomalyType != "sudden_direction_change" {
		t.Errorf("anomaly type = %q; want sudden_direction_change", anomaly.AnomalyType)
	}
	if anomaly.ObservedValue != 25.0 {
		t.Errorf("observed value = %v; want 25.0", anomaly.ObservedValue)
	}

	if len(writer.events) != 2 {
		t.Fatalf("got %d events; want 2 (1 anomaly and 1 normal)", len(writer.events))
	}
	var extremeEvent, normalEvent *domain.EventRecord
	for i := range writer.events {
		switch writer.events[i].TrackID {
		case "extreme-turn":
			extremeEvent = &writer.events[i]
		case "normal-turn":
			normalEvent = &writer.events[i]
		}
	}
	if extremeEvent == nil || !extremeEvent.IsAnomaly {
		t.Fatalf("extremeEvent = %+v; want track extreme-turn with is_anomaly=true", extremeEvent)
	}
	if normalEvent == nil || normalEvent.IsAnomaly {
		t.Fatalf("normalEvent = %+v; want track normal-turn with is_anomaly=false", normalEvent)
	}
	event := *extremeEvent
	if event.EventTypeID != 11 {
		t.Errorf("event type id = %d; want 11", event.EventTypeID)
	}
	if event.Attributes["source_event_id"] != "evt-extreme-turn" {
		t.Errorf("source_event_id = %v; want evt-extreme-turn", event.Attributes["source_event_id"])
	}
	if event.Attributes["lateral_jerk"] != 25.0 {
		t.Errorf("lateral_jerk = %v; want 25.0", event.Attributes["lateral_jerk"])
	}
	if event.Attributes["total_angular_change"] != 95.0 {
		t.Errorf("total_angular_change = %v; want 95.0", event.Attributes["total_angular_change"])
	}
	if event.Attributes["angular_change"] != 90.0 {
		t.Errorf("angular_change = %v; want 90.0", event.Attributes["angular_change"])
	}
	if event.Attributes["lateral_acceleration"] != 3.5 {
		t.Errorf("lateral_acceleration = %v; want 3.5", event.Attributes["lateral_acceleration"])
	}

	// Verify metrics contains lateral_jerk, total_angular_change, lateral_acceleration
	metricMap := make(map[string]float64)
	for _, m := range event.Metrics {
		metricMap[m.Name] = m.Value
	}
	if metricMap["lateral_jerk"] != 25.0 {
		t.Errorf("metric lateral_jerk = %v; want 25.0", metricMap["lateral_jerk"])
	}
	if metricMap["total_angular_change"] != 95.0 {
		t.Errorf("metric total_angular_change = %v; want 95.0", metricMap["total_angular_change"])
	}
	if metricMap["lateral_acceleration"] != 3.5 {
		t.Errorf("metric lateral_acceleration = %v; want 3.5", metricMap["lateral_acceleration"])
	}
}

// When a turn is still in progress and total_angular_change has not been written by Part 1,
// total_angular_change is omitted from metrics and attributes rather than storing the partial
// angular_change as the total.
func TestDirectionChangeRule_OmitMissingTotalAngularChange(t *testing.T) {
	writer := runDirectionChange(t, &mockReader{
		sharpTurns: []repository.TrackSharpTurn{
			{
				EventID:       "in-progress-turn",
				ChannelID:     "1",
				ObjectType:    "Car",
				TrackID:       "track-mid-turn",
				AngularChange: 45.0,
				LateralJerk:   25.0, // Above P95
				Time:          turnNow.Add(-time.Minute),
			},
		},
		turnHistory: turnHistory("Car"),
	})

	if len(writer.events) != 1 {
		t.Fatalf("got %d events; want 1", len(writer.events))
	}
	event := writer.events[0]
	if _, ok := event.Attributes["total_angular_change"]; ok {
		t.Errorf("expected total_angular_change to be omitted from attributes when turn is in progress")
	}
	for _, m := range event.Metrics {
		if m.Name == "total_angular_change" {
			t.Errorf("expected total_angular_change to be omitted from metrics when turn is in progress")
		}
	}
	if event.Attributes["angular_change"] != 45.0 {
		t.Errorf("angular_change = %v; want 45.0", event.Attributes["angular_change"])
	}
}

// Requirement: U2-25-02, U2-25-04, U2-25-05
// DirectionChangeRule derives the centre from sharp_turn bounding boxes, stores
// position/bounding_box in attributes, evaluates against the matching zone version's
// baseline (including zone edits across valid_from/valid_to), and falls back to
// camera-wide handling outside zones or when the bounding box is absent.
func TestU2_25_02_DirectionChangeZoneResolutionAndFallback(t *testing.T) {
	zoneAID := "00000000-0000-0000-0000-000000000c11"
	zoneAV1 := "00000000-0000-0000-0000-000000000c12"
	zoneAV2 := "00000000-0000-0000-0000-000000000c13"

	boxA := &repository.BoundingBox{Top: 0.1, Bottom: 0.3, Left: 0.1, Right: 0.3}   // centre (0.2, 0.2)
	boxOut := &repository.BoundingBox{Top: 0.7, Bottom: 0.9, Left: 0.7, Right: 0.9} // centre (0.8, 0.8)
	editAt := turnNow.Add(-2 * time.Minute)

	var hist []repository.TrackSharpTurn
	for i := 1; i <= 20; i++ {
		ts := turnNow.AddDate(0, 0, -7*i)
		hist = append(hist,
			repository.TrackSharpTurn{EventID: "ha", ChannelID: "1", ObjectType: "Car", TrackID: "ha", AngularChange: 45, LateralJerk: float64(2 * i), BoundingBox: boxA, Time: ts}, // Zone A v1 P95=38.1
			repository.TrackSharpTurn{EventID: "ho", ChannelID: "1", ObjectType: "Car", TrackID: "ho", AngularChange: 45, LateralJerk: float64(i) * 0.5, BoundingBox: boxOut, Time: ts},
		)
	}

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{
			{
				ZoneVersionID: zoneAV1, ZoneID: zoneAID, VersionNumber: 1,
				Polygon:   []geometry.Position{{X: 0, Y: 0}, {X: 0.4, Y: 0}, {X: 0.4, Y: 0.4}, {X: 0, Y: 0.4}},
				ValidFrom: turnNow.AddDate(0, -4, 0),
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
		sharpTurns: []repository.TrackSharpTurn{
			{EventID: "e-v1", ChannelID: "1", ObjectType: "Car", TrackID: "turn-v1", AngularChange: 50, LateralJerk: 25, BoundingBox: boxA, Time: editAt.Add(-time.Minute)},
			{EventID: "e-v2", ChannelID: "1", ObjectType: "Car", TrackID: "turn-v2", AngularChange: 50, LateralJerk: 45, BoundingBox: boxA, Time: editAt.Add(time.Minute)},
			{EventID: "e-out", ChannelID: "1", ObjectType: "Car", TrackID: "turn-out", AngularChange: 50, LateralJerk: 45, BoundingBox: boxOut, Time: turnNow.Add(-time.Minute)},
			{EventID: "e-nil", ChannelID: "1", ObjectType: "Car", TrackID: "turn-nil", AngularChange: 50, LateralJerk: 45, Time: turnNow.Add(-time.Minute)},
		},
		turnHistory: hist,
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return turnNow }
	proc.rules = []Rule{DirectionChangeRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	byTrack := make(map[string]domain.EventRecord, len(writer.events))
	for _, ev := range writer.events {
		byTrack[ev.TrackID] = ev
	}

	// turn-v1 happened before editAt, so it evaluates against zoneAV1's P95=38.1 (not anomalous at 25) and records zone attrs.
	v1 := byTrack["turn-v1"]
	if v1.IsAnomaly || v1.ZoneVersionID == nil || *v1.ZoneVersionID != zoneAV1 ||
		v1.Attributes["zone_id"] != zoneAID || v1.Attributes["zone_version_id"] != zoneAV1 {
		t.Errorf("turn-v1 = %+v; want normal event in %s", v1, zoneAV1)
	}
	pos, ok := v1.Attributes["position"].(map[string]any)
	if !ok || pos["x"] != 0.2 || pos["y"] != 0.2 {
		t.Errorf("turn-v1 position = %v; want (0.2, 0.2)", v1.Attributes["position"])
	}

	// turn-v2 happened after editAt in new version zoneAV2 with no baseline yet -> normal event without baseline.
	v2 := byTrack["turn-v2"]
	if v2.IsAnomaly || v2.ZoneVersionID == nil || *v2.ZoneVersionID != zoneAV2 || len(v2.BaselineIDs) != 0 ||
		v2.Attributes["zone_version_id"] != zoneAV2 {
		t.Errorf("turn-v2 = %+v; want normal unbaselined event in %s", v2, zoneAV2)
	}

	// Outside zones & missing bounding box stay camera-wide (zone_version_id = nil) and flag against camera P95.
	for _, id := range []string{"turn-out", "turn-nil"} {
		ev := byTrack[id]
		if !ev.IsAnomaly || ev.ZoneVersionID != nil {
			t.Errorf("%s = %+v; want camera-wide anomaly with nil zone_version_id", id, ev)
		}
		if _, ok := ev.Attributes["zone_id"]; ok {
			t.Errorf("%s attributes unexpectedly contain zone_id: %v", id, ev.Attributes)
		}
	}
	if _, ok := byTrack["turn-nil"].Attributes["position"]; ok {
		t.Errorf("turn-nil attributes unexpectedly contain position: %v", byTrack["turn-nil"].Attributes)
	}
}

// Requirement: U2-25-02, U2-14-09
// DirectionChangeRule resolves zones from the sharp_turn bounding box's ground point
// ((left+right)/2, bottom) while storing box centre in events.attributes["position"].
func TestU2_25_02_DirectionChangeUsesGroundPointNotCenterForZones(t *testing.T) {
	const (
		floorZoneID    = "00000000-0000-0000-0000-000000000d11"
		floorZoneVerID = "00000000-0000-0000-0000-000000000d12"
	)
	standingBox := &repository.BoundingBox{Top: 0.3, Bottom: 0.7, Left: 0.45, Right: 0.55}

	var hist []repository.TrackSharpTurn
	for _, sample := range turnHistory("Human") {
		sample.BoundingBox = standingBox
		hist = append(hist, sample)
	}

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{{
			ZoneVersionID: floorZoneVerID, ZoneID: floorZoneID, VersionNumber: 1,
			ValidFrom: turnNow.AddDate(-1, 0, 0),
			Polygon:   []geometry.Position{{X: 0, Y: 0.6}, {X: 1, Y: 0.6}, {X: 1, Y: 1}, {X: 0, Y: 1}},
		}},
	}
	reader := &mockReader{
		sharpTurns: []repository.TrackSharpTurn{{
			EventID: "st-feet", ChannelID: "1", ObjectType: "Human", TrackID: "feet-turn",
			AngularChange: 50, LateralJerk: 25.0, BoundingBox: standingBox, Time: turnNow.Add(-time.Minute),
		}},
		turnHistory: hist,
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return turnNow }
	proc.rules = []Rule{DirectionChangeRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events=%d anomalies=%d; want 1 anomaly in floor zone", len(writer.events), len(writer.anomalies))
	}
	ev := writer.events[0]
	if ev.ZoneVersionID == nil || *ev.ZoneVersionID != floorZoneVerID {
		t.Fatalf("zone_version_id = %v; want %s", ev.ZoneVersionID, floorZoneVerID)
	}
	if ev.Attributes["zone_id"] != floorZoneID {
		t.Errorf("attributes.zone_id = %v; want %s", ev.Attributes["zone_id"], floorZoneID)
	}
	pos, ok := ev.Attributes["position"].(map[string]any)
	if !ok || pos["x"] != 0.5 || pos["y"] != 0.5 {
		t.Errorf("attributes.position = %v; want centre (0.5, 0.5)", ev.Attributes["position"])
	}
}
