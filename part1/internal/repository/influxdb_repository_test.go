package repository

import (
	"maps"
	"testing"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

var detectionFieldNames = []string{
	"class_score",
	"bounding_box_top",
	"bounding_box_bottom",
	"bounding_box_left",
	"bounding_box_right",
}

func TestU1_02_03_EventFieldsWithDetection(t *testing.T) {
	// Distinct values so that swapped fields are caught.
	got := eventFields(domain.EventRecord{
		EventID:   "event-1",
		EventType: "track_started",
		Detection: &domain.Detection{
			ClassType:         "Human",
			ClassScore:        0.5,
			BoundingBoxTop:    0.1,
			BoundingBoxBottom: 0.9,
			BoundingBoxLeft:   0.2,
			BoundingBoxRight:  0.4,
		},
	})

	want := map[string]interface{}{
		"event_id":            "event-1",
		"class_score":         float32(0.5),
		"bounding_box_top":    float32(0.1),
		"bounding_box_bottom": float32(0.9),
		"bounding_box_left":   float32(0.2),
		"bounding_box_right":  float32(0.4),
	}
	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v", len(got), len(want), got)
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %v (%T), want %v (%T)", name, got[name], got[name], w, w)
		}
	}
}

func TestU1_02_03_EventFieldsWithoutDetection(t *testing.T) {
	got := eventFields(domain.EventRecord{
		EventID:   "event-2",
		EventType: "track_ended",
	})

	if got["event_id"] != "event-2" {
		t.Errorf("event_id = %v, want event-2", got["event_id"])
	}
	if len(got) != 1 {
		t.Errorf("got %d fields, want only event_id: %v", len(got), got)
	}
	for _, name := range detectionFieldNames {
		if _, ok := got[name]; ok {
			t.Errorf("%s present without a detection", name)
		}
	}
}

func TestU1_10_02_EventFieldsWithVelocity(t *testing.T) {
	// Arrange
	velocity := 0.15
	event := domain.EventRecord{
		EventID:   "event-3",
		EventType: "motion_start",
		Detection: &domain.Detection{
			ClassType:         "Human",
			ClassScore:        0.5,
			BoundingBoxTop:    0.1,
			BoundingBoxBottom: 0.9,
			BoundingBoxLeft:   0.2,
			BoundingBoxRight:  0.4,
		},
		Velocity: &velocity,
	}

	// Act
	got := eventFields(event)

	// Assert
	want := map[string]interface{}{
		"event_id":            "event-3",
		"class_score":         float32(0.5),
		"bounding_box_top":    float32(0.1),
		"bounding_box_bottom": float32(0.9),
		"bounding_box_left":   float32(0.2),
		"bounding_box_right":  float32(0.4),
		"velocity":            0.15,
	}
	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v", len(got), len(want), got)
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %v (%T), want %v (%T)", name, got[name], got[name], w, w)
		}
	}
}

func TestU1_15_02_EventFieldsPickupPosition(t *testing.T) {
	// Act
	got := eventFields(domain.EventRecord{
		EventID:        "event-4",
		EventType:      "bag_picked_up",
		PickupPosition: &domain.Position{X: 0.3, Y: 0.6},
	})

	// Assert
	if got["pickup_position_x"] != 0.3 || got["pickup_position_y"] != 0.6 {
		t.Errorf("unexpected pickup position fields: %v", got)
	}
	if _, ok := got["detachment_position_x"]; ok {
		t.Errorf("detachment position present on bag_picked_up: %v", got)
	}
	if _, ok := got["detachment_time"]; ok {
		t.Errorf("detachment time present on bag_picked_up: %v", got)
	}
}

func TestU1_09_03_EventFieldsBagLeftPositions(t *testing.T) {
	// Act
	got := eventFields(domain.EventRecord{
		EventID:              "event-5",
		EventType:            "bag_left",
		DetachmentPosition:   &domain.Position{X: 0.2, Y: 0.4},
		CurrentHumanPosition: &domain.Position{X: 0.7, Y: 0.5},
		DetachmentTime:       "2026-11-04T10:00:00Z",
	})

	// Assert
	want := map[string]float64{
		"detachment_position_x":    0.2,
		"detachment_position_y":    0.4,
		"current_human_position_x": 0.7,
		"current_human_position_y": 0.5,
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %v, want %v", name, got[name], w)
		}
	}
	if got["detachment_time"] != "2026-11-04T10:00:00Z" {
		t.Errorf("detachment_time = %v", got["detachment_time"])
	}
	if _, ok := got["pickup_position_x"]; ok {
		t.Errorf("pickup position present on bag_left: %v", got)
	}
}

func TestU1_09_03_EventFieldsBagLeftDetachmentBoundingBox(t *testing.T) {
	// Arrange: the triggering frame and the detachment frame have different boxes
	event := domain.EventRecord{
		EventID:   "event-bag-left-box",
		EventType: "bag_left",
		Detection: &domain.Detection{
			BoundingBoxTop:    0.25,
			BoundingBoxBottom: 0.75,
			BoundingBoxLeft:   0.625,
			BoundingBoxRight:  0.75,
		},
		DetachmentDetection: &domain.Detection{
			BoundingBoxTop:    0.125,
			BoundingBoxBottom: 0.875,
			BoundingBoxLeft:   0.1875,
			BoundingBoxRight:  0.3125,
		},
	}

	// Act
	got := eventFields(event)

	// Assert: bounding_box_* stays the triggering frame's box
	want := map[string]float32{
		"bounding_box_top":               0.25,
		"bounding_box_bottom":            0.75,
		"bounding_box_left":              0.625,
		"bounding_box_right":             0.75,
		"detachment_bounding_box_top":    0.125,
		"detachment_bounding_box_bottom": 0.875,
		"detachment_bounding_box_left":   0.1875,
		"detachment_bounding_box_right":  0.3125,
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %v, want %v", name, got[name], w)
		}
	}
}

func TestDetectionFieldsCarriesBag(t *testing.T) {
	tests := []struct {
		name       string
		detection  domain.Detection
		wantStored bool
		want       bool
	}{
		{"human with bag", domain.Detection{ClassType: "Human", CarriesBag: true}, true, true},
		{"human without bag", domain.Detection{ClassType: "Human"}, true, false},
		{"unclassified detection", domain.Detection{ClassType: "unknown"}, false, false},
		{"non-human detection", domain.Detection{ClassType: "Head"}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Act
			got, stored := detectionFields(tt.detection)["carries_bag"]

			// Assert
			if stored != tt.wantStored {
				t.Fatalf("carries_bag stored = %v, want %v", stored, tt.wantStored)
			}
			if stored && got != tt.want {
				t.Errorf("carries_bag = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestU1_16_02_EventFieldsWithAccelerationAndVelocity(t *testing.T) {
	// Arrange
	acceleration := 0.8
	velocity := 0.6

	event := domain.EventRecord{
		EventID:      "event-acceleration",
		EventType:    "acceleration_of_object",
		Acceleration: &acceleration,
		Velocity:     &velocity,
	}

	// Act
	got := eventFields(event)

	// Assert
	want := map[string]interface{}{
		"event_id":     "event-acceleration",
		"acceleration": 0.8,
		"velocity":     0.6,
	}

	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v",
			len(got), len(want), got)
	}

	for name, expected := range want {
		if got[name] != expected {
			t.Errorf("%s = %v, want %v",
				name, got[name], expected)
		}
	}
}

func TestU1_07_02_EventFieldsWithAngularChange(t *testing.T) {
	// Arrange
	angle := 90.0

	event := domain.EventRecord{
		EventID:         "event-direction",
		EventType:       "sharp_turn",
		DirectionChange: &angle,
	}

	// Act
	got := eventFields(event)

	// Assert
	want := map[string]interface{}{
		"event_id":       "event-direction",
		"angular_change": 90.0,
	}

	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v",
			len(got), len(want), got)
	}

	for name, expected := range want {
		if got[name] != expected {
			t.Errorf("%s = %v, want %v",
				name, got[name], expected)
		}
	}
}

func TestU1_07_02_EventFieldsWithEnrichedSharpTurnFields(t *testing.T) {
	// Arrange
	angle := 45.0
	velocity := 0.6
	initialVelocity := 0.4
	interval := 0.5
	latAccel := 1.2
	latJerk := 2.4

	event := domain.EventRecord{
		EventID:             "event-sharp-turn-enriched",
		EventType:           "sharp_turn",
		DirectionChange:     &angle,
		Velocity:            &velocity,
		InitialVelocity:     &initialVelocity,
		MeasurementInterval: &interval,
		LateralAcceleration: &latAccel,
		LateralJerk:         &latJerk,
	}

	// Act
	got := eventFields(event)

	// Assert
	want := map[string]interface{}{
		"event_id":             "event-sharp-turn-enriched",
		"angular_change":       45.0,
		"velocity":             0.6,
		"initial_velocity":     0.4,
		"measurement_interval": 0.5,
		"lateral_acceleration": 1.2,
		"lateral_jerk":         2.4,
	}

	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v", len(got), len(want), got)
	}

	for name, expected := range want {
		if got[name] != expected {
			t.Errorf("%s = %v, want %v", name, got[name], expected)
		}
	}
}

func TestU1_07_02_EventFieldsWithTotalAngularChange(t *testing.T) {
	// Arrange: the update written when a turn ends carries only the
	// event's identity and total_angular_change, so that it adds that one
	// field to the sharp_turn point.
	total := 90.0

	event := domain.EventRecord{
		EventID:              "event-sharp-turn",
		ChannelID:            "1",
		TrackID:              "track-1",
		ObjectType:           "Human",
		EventType:            "sharp_turn",
		TotalDirectionChange: &total,
	}

	// Act
	gotFields := eventFields(event)
	gotTags := eventTags(event)

	// Assert
	wantFields := map[string]interface{}{
		"event_id":             "event-sharp-turn",
		"total_angular_change": 90.0,
	}
	if len(gotFields) != len(wantFields) {
		t.Errorf("got %d fields, want %d: %v",
			len(gotFields), len(wantFields), gotFields)
	}
	for name, expected := range wantFields {
		if gotFields[name] != expected {
			t.Errorf("%s = %v, want %v", name, gotFields[name], expected)
		}
	}

	wantTags := map[string]string{
		"channel_id":  "1",
		"track_id":    "track-1",
		"object_type": "Human",
		"event_type":  "sharp_turn",
	}
	if len(gotTags) != len(wantTags) {
		t.Errorf("got %d tags, want %d: %v",
			len(gotTags), len(wantTags), gotTags)
	}
	for name, expected := range wantTags {
		if gotTags[name] != expected {
			t.Errorf("tag %s = %q, want %q", name, gotTags[name], expected)
		}
	}
}

func TestEventFieldsWithZeroValues(t *testing.T) {
	// Arrange
	acceleration := 0.0
	angle := 0.0

	event := domain.EventRecord{
		EventID:         "event-zero",
		Acceleration:    &acceleration,
		DirectionChange: &angle,
	}

	// Act
	got := eventFields(event)

	// Assert
	if value, exists := got["acceleration"]; !exists || value != 0.0 {
		t.Errorf("acceleration = %v, want 0.0", value)
	}

	if value, exists := got["angular_change"]; !exists || value != 0.0 {
		t.Errorf("angular_change = %v, want 0.0", value)
	}
}

func TestU1_06_02_EventFieldsNearOtherTrack(t *testing.T) {
	// Arrange: distinct values so that swapped fields are caught
	distance := 0.125
	event := domain.EventRecord{
		EventID:         "event-near",
		EventType:       "near_other_track",
		TrackID:         "track-a",
		OtherTrackID:    "track-b",
		OtherObjectType: "Car",
		Position:        &domain.Position{X: 0.625, Y: 0.5},
		OtherPosition:   &domain.Position{X: 0.5, Y: 0.25},
		Distance:        &distance,
	}

	// Act
	got := eventFields(event)

	// Assert
	want := map[string]interface{}{
		"event_id":     "event-near",
		"position_1_x": 0.625,
		"position_1_y": 0.5,
		"position_2_x": 0.5,
		"position_2_y": 0.25,
		"distance":     0.125,
	}
	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v", len(got), len(want), got)
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %v (%T), want %v (%T)", name, got[name], got[name], w, w)
		}
	}
}

func TestU1_12_02_EventFieldsPostureChange(t *testing.T) {
	// Arrange: distinct values so that swapped fields are caught
	ratio, ratioBefore := 0.5, 6.0
	event := domain.EventRecord{
		EventID:   "event-posture",
		EventType: "posture_change",
		TrackID:   "track-a",
		Detection: &domain.Detection{
			ClassScore:        0.75,
			BoundingBoxTop:    0.625,
			BoundingBoxBottom: 0.875,
			BoundingBoxLeft:   0.25,
			BoundingBoxRight:  0.75,
		},
		DetectionBefore: &domain.Detection{
			BoundingBoxTop:    0.125,
			BoundingBoxBottom: 0.875,
			BoundingBoxLeft:   0.4375,
			BoundingBoxRight:  0.5625,
		},
		Position:          &domain.Position{X: 0.5, Y: 0.75},
		AspectRatio:       &ratio,
		AspectRatioBefore: &ratioBefore,
	}

	// Act
	got := eventFields(event)

	// Assert
	want := map[string]interface{}{
		"event_id":                   "event-posture",
		"class_score":                float32(0.75),
		"bounding_box_top":           float32(0.625),
		"bounding_box_bottom":        float32(0.875),
		"bounding_box_left":          float32(0.25),
		"bounding_box_right":         float32(0.75),
		"bounding_box_before_top":    float32(0.125),
		"bounding_box_before_bottom": float32(0.875),
		"bounding_box_before_left":   float32(0.4375),
		"bounding_box_before_right":  float32(0.5625),
		"position_1_x":               0.5,
		"position_1_y":               0.75,
		"aspect_ratio":               0.5,
		"aspect_ratio_before":        6.0,
	}
	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v", len(got), len(want), got)
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %v (%T), want %v (%T)", name, got[name], got[name], w, w)
		}
	}
}

func TestU1_06_02_EventFieldsNearOtherTrackAtDistanceZero(t *testing.T) {
	// Arrange: two objects at the same place
	distance := 0.0
	event := domain.EventRecord{
		EventID:       "event-near-zero",
		EventType:     "near_other_track",
		OtherTrackID:  "track-b",
		Position:      &domain.Position{X: 0, Y: 0},
		OtherPosition: &domain.Position{X: 0, Y: 0},
		Distance:      &distance,
	}

	// Act
	got := eventFields(event)

	// Assert: a value of 0 is written, not left out
	for _, name := range []string{"distance", "position_1_x", "position_1_y", "position_2_x", "position_2_y"} {
		if value, exists := got[name]; !exists || value != 0.0 {
			t.Errorf("%s = %v (present %v), want 0", name, value, exists)
		}
	}
}

func TestU1_06_02_OtherEventsHaveNoPairFields(t *testing.T) {
	// Arrange
	event := domain.EventRecord{EventID: "event-start", EventType: "track_started", TrackID: "track-a"}

	// Act
	got := eventFields(event)

	// Assert
	for _, name := range []string{"position_1_x", "position_2_x", "distance"} {
		if _, exists := got[name]; exists {
			t.Errorf("%s present on track_started: %v", name, got)
		}
	}
}

func TestU1_06_02_EventTagsNearOtherTrack(t *testing.T) {
	// Arrange
	event := domain.EventRecord{
		ChannelID:       "1",
		TrackID:         "track-a",
		ObjectType:      "Human",
		EventType:       "near_other_track",
		OtherTrackID:    "track-b",
		OtherObjectType: "Car",
	}

	// Act
	got := eventTags(event)

	// Assert: both tracks are tags, so that a track near several others in
	// one frame gets one point per pair and none overwrites another
	want := map[string]string{
		"channel_id":    "1",
		"track_id":      "track-a",
		"object_type":   "Human",
		"event_type":    "near_other_track",
		"track_id_2":    "track-b",
		"object_type_2": "Car",
	}
	if len(got) != len(want) {
		t.Errorf("got %d tags, want %d: %v", len(got), len(want), got)
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %q, want %q", name, got[name], w)
		}
	}
}

func TestEventTagsCameraID(t *testing.T) {
	// Arrange: cameras share channel 1, so the camera is a tag of its own
	event := domain.EventRecord{
		CameraID: "00000000-0000-0000-0000-0000000000c2", ChannelID: "1",
		TrackID: "track-a", ObjectType: "Human", EventType: "track_started",
	}

	// Act
	got := eventTags(event)

	// Assert
	if got["camera_id"] != event.CameraID {
		t.Errorf("camera_id tag = %q, want %q", got["camera_id"], event.CameraID)
	}
}

func TestWithCameraLeavesOutAnEmptyCameraID(t *testing.T) {
	// Act
	got := withCamera(map[string]string{"channel_id": "1"}, "")

	// Assert
	if _, ok := got["camera_id"]; ok {
		t.Errorf("tags = %v, want no camera_id tag for a sender without one", got)
	}
}

func TestEventTagsOtherEventsHaveNoSecondTrack(t *testing.T) {
	// Arrange
	event := domain.EventRecord{ChannelID: "1", TrackID: "track-a", ObjectType: "Human", EventType: "track_started"}

	// Act
	got := eventTags(event)

	// Assert
	if len(got) != 4 {
		t.Errorf("tags = %v, want only channel_id, track_id, object_type and event_type", got)
	}
}

func TestU1_17_02_EventFieldsVelocityOfObject(t *testing.T) {
	// Arrange
	velocity := 0.5
	vx, vy := 0.3, -0.4

	event := domain.EventRecord{
		EventID:   "event-velocity",
		EventType: "velocity_of_object",
		Velocity:  &velocity,
		VelocityX: &vx,
		VelocityY: &vy,
		Position:  &domain.Position{X: 0.25, Y: 0.75},
	}

	// Act
	got := eventFields(event)

	// Assert
	want := map[string]interface{}{
		"event_id":     "event-velocity",
		"velocity":     0.5,
		"velocity_x":   0.3,
		"velocity_y":   -0.4,
		"position_1_x": 0.25,
		"position_1_y": 0.75,
	}

	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v",
			len(got), len(want), got)
	}

	for name, expected := range want {
		if got[name] != expected {
			t.Errorf("%s = %v, want %v",
				name, got[name], expected)
		}
	}
}

func TestU1_04_02_EventTagsAndFieldsZone(t *testing.T) {
	// Arrange
	event := domain.EventRecord{
		EventID:    "e-1",
		ChannelID:  "1",
		TrackID:    "track-a",
		ObjectType: "Human",
		EventType:  "entered_zone",
		ZoneID:     "zone-a",
		Position:   &domain.Position{X: 0.5, Y: 0.7},
	}

	// Act
	tags := eventTags(event)
	fields := eventFields(event)

	// Assert: the zone is a tag, so that a track entering several
	// overlapping zones in one frame gets one point per zone
	if tags["zone_id"] != "zone-a" {
		t.Errorf("zone_id tag = %q, want zone-a: %v", tags["zone_id"], tags)
	}
	if fields["position_1_x"] != 0.5 || fields["position_1_y"] != 0.7 {
		t.Errorf("position_1 = (%v, %v), want (0.5, 0.7)", fields["position_1_x"], fields["position_1_y"])
	}
	if _, exists := fields["zone_id"]; exists {
		t.Errorf("zone_id is a field, want only a tag: %v", fields)
	}
}

func TestU1_18_02_EventTagsAndFieldsZoneObjectCount(t *testing.T) {
	// Arrange
	objectCount := int64(3)
	event := domain.EventRecord{
		EventID:     "e-1",
		CameraID:    "cam-a",
		ChannelID:   "1",
		ObjectType:  "Human",
		EventType:   "zone_object_count",
		ZoneID:      "zone-a",
		ObjectCount: &objectCount,
	}

	// Act
	tags := eventTags(event)
	fields := eventFields(event)

	// Assert: the zone and class are tags, so that the counts changed in
	// one frame are one point each
	want := map[string]string{
		"camera_id":   "cam-a",
		"channel_id":  "1",
		"object_type": "Human",
		"event_type":  "zone_object_count",
		"zone_id":     "zone-a",
	}
	if !maps.Equal(tags, want) {
		t.Errorf("tags = %v, want %v: no track_id, since it describes the zone", tags, want)
	}
	if n, ok := fields["object_count"].(int64); !ok || n != 3 {
		t.Errorf("object_count = %#v, want int64 3", fields["object_count"])
	}
	if _, exists := fields["class_score"]; exists {
		t.Errorf("fields = %v, want no detection fields", fields)
	}
}

func TestStreamLostZoneObjectCountHasAReasonFieldAndTheSameTags(t *testing.T) {
	// Arrange: a count written after the channel stopped sending
	objectCount := int64(0)
	event := domain.EventRecord{
		EventID: "e-2", CameraID: "cam-a", ChannelID: "1", ObjectType: "Human",
		EventType: "zone_object_count", ZoneID: "zone-a", ObjectCount: &objectCount,
		Reason: domain.ReasonStreamLost,
	}
	plain := event
	plain.Reason = ""

	// Act
	tags, fields := eventTags(event), eventFields(event)

	// Assert: a field, so the count stays in the zone's series
	if fields["reason"] != domain.ReasonStreamLost {
		t.Errorf("reason field = %#v, want %q", fields["reason"], domain.ReasonStreamLost)
	}
	if !maps.Equal(tags, eventTags(plain)) {
		t.Errorf("tags = %v, want the same as a count from a frame, %v", tags, eventTags(plain))
	}
	if _, exists := eventFields(plain)["reason"]; exists {
		t.Errorf("a count from a frame has a reason field")
	}
}

func TestEventTagsOtherEventsHaveTrackIDAndNoObjectCount(t *testing.T) {
	// Arrange
	event := domain.EventRecord{ChannelID: "1", TrackID: "track-a", ObjectType: "Human", EventType: "entered_zone", ZoneID: "zone-a"}

	// Act
	tags := eventTags(event)
	fields := eventFields(event)

	// Assert
	if tags["track_id"] != "track-a" {
		t.Errorf("track_id tag = %q, want track-a", tags["track_id"])
	}
	if _, exists := fields["object_count"]; exists {
		t.Errorf("fields = %v, want no object_count", fields)
	}
}

func TestEventTagsOtherEventsHaveNoZone(t *testing.T) {
	// Arrange
	event := domain.EventRecord{ChannelID: "1", TrackID: "track-a", ObjectType: "Human", EventType: "track_started"}

	// Act
	got := eventTags(event)

	// Assert
	if _, exists := got["zone_id"]; exists {
		t.Errorf("tags = %v, want no zone_id", got)
	}
}

func TestU1_11_02_EventTagsAndFieldsLineCrossed(t *testing.T) {
	// Arrange
	event := domain.EventRecord{
		EventID:    "e-1",
		ChannelID:  "1",
		TrackID:    "track-a",
		ObjectType: "Human",
		EventType:  "line_crossed",
		LineID:     "line-a",
		Direction:  domain.DirectionAToB,
		Position:   &domain.Position{X: 0.5, Y: 0.7},
	}

	// Act
	tags := eventTags(event)
	fields := eventFields(event)

	// Assert: the line is a tag, so that a track crossing two lines in one
	// frame gets one point per line
	if tags["line_id"] != "line-a" {
		t.Errorf("line_id tag = %q, want line-a: %v", tags["line_id"], tags)
	}
	if fields["direction"] != "a_to_b" {
		t.Errorf("direction = %v, want a_to_b", fields["direction"])
	}
	if fields["position_1_x"] != 0.5 || fields["position_1_y"] != 0.7 {
		t.Errorf("position_1 = (%v, %v), want (0.5, 0.7)", fields["position_1_x"], fields["position_1_y"])
	}
	if _, exists := fields["line_id"]; exists {
		t.Errorf("line_id is a field, want only a tag: %v", fields)
	}
}

func TestEventTagsAndFieldsOtherEventsHaveNoLine(t *testing.T) {
	// Arrange
	event := domain.EventRecord{ChannelID: "1", TrackID: "track-a", ObjectType: "Human", EventType: "track_started"}

	// Act
	tags := eventTags(event)
	fields := eventFields(event)

	// Assert
	if _, exists := tags["line_id"]; exists {
		t.Errorf("tags = %v, want no line_id", tags)
	}
	if _, exists := fields["direction"]; exists {
		t.Errorf("fields = %v, want no direction", fields)
	}
}

func TestU1_20_02_EventTagsAndFieldsUnusualSoundLevel(t *testing.T) {
	// Arrange
	level, duration, reached := 68.354507, 27.541, false
	event := domain.EventRecord{
		EventID:          "event-sound",
		CameraID:         "00000000-0000-0000-0000-0000000000c2",
		EventType:        "unusual_sound_level",
		Timestamp:        "2026-11-23T13:40:32.890Z",
		AudioSource:      "AudioDevice0Input0",
		SoundLevelDBA:    &level,
		SoundDuration:    &duration,
		ReachedMaxLength: &reached,
	}

	// Act
	gotTags := eventTags(event)
	gotFields := eventFields(event)

	// Assert: no channel, track or class tags, since the event has none,
	// and an empty tag value is not valid line protocol
	wantTags := map[string]string{
		"event_type": "unusual_sound_level",
		"camera_id":  "00000000-0000-0000-0000-0000000000c2",
	}
	if len(gotTags) != len(wantTags) {
		t.Errorf("got tags %v, want %v", gotTags, wantTags)
	}
	for name, expected := range wantTags {
		if gotTags[name] != expected {
			t.Errorf("tag %s = %q, want %q", name, gotTags[name], expected)
		}
	}
	wantFields := map[string]interface{}{
		"event_id":           "event-sound",
		"audio_source":       "AudioDevice0Input0",
		"max_level_dba":      68.354507,
		"duration_seconds":   27.541,
		"reached_max_length": false,
	}
	if len(gotFields) != len(wantFields) {
		t.Errorf("got fields %v, want %v", gotFields, wantFields)
	}
	for name, expected := range wantFields {
		if gotFields[name] != expected {
			t.Errorf("field %s = %v, want %v", name, gotFields[name], expected)
		}
	}
}

func TestU1_20_02_EventFieldsUnusualSoundLevelWithoutLevel(t *testing.T) {
	// Arrange: a sound that reached the maximum length before the camera
	// reported a level
	duration, reached := 30.0, true
	event := domain.EventRecord{
		EventID:          "event-sound",
		EventType:        "unusual_sound_level",
		SoundDuration:    &duration,
		ReachedMaxLength: &reached,
	}

	// Act
	got := eventFields(event)

	// Assert
	if _, ok := got["max_level_dba"]; ok {
		t.Errorf("max_level_dba = %v, want no field", got["max_level_dba"])
	}
	if got["reached_max_length"] != true || got["duration_seconds"] != 30.0 {
		t.Errorf("fields = %v, want reached_max_length true and duration 30", got)
	}
}

func TestEventFieldsOtherEventsHaveNoSoundFields(t *testing.T) {
	// Arrange
	event := domain.EventRecord{EventID: "e", ChannelID: "1", TrackID: "t", ObjectType: "Human", EventType: "track_started"}

	// Act
	got := eventFields(event)

	// Assert
	for _, name := range []string{"audio_source", "max_level_dba", "duration_seconds", "reached_max_length"} {
		if _, ok := got[name]; ok {
			t.Errorf("track_started has field %s", name)
		}
	}
}
