package processor

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Requirement: U2-23-01
// WHEN a human's posture_change event is emitted, THE system SHALL identify it
// as an anomaly without any threshold assessment (no P95/P99 baseline check).
func TestU2_23_01_PostureChangeNoThresholdAssessment(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC) // Tuesday 10:35
	obsTime := now.Add(-5 * time.Minute)

	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{
			{
				ChannelID:         "gate-1",
				ObjectType:        "Human",
				TrackID:           "h-below",
				EventID:           "event-h-below",
				AspectRatio:       3.50,
				AspectRatioBefore: 4.50,
				Time:              obsTime,
			},
			{
				ChannelID:         "gate-1",
				ObjectType:        "Human",
				TrackID:           "h-at-p95",
				EventID:           "event-h-at-p95",
				AspectRatio:       5.00,
				AspectRatioBefore: 6.00,
				Time:              obsTime,
			},
			{
				ChannelID:         "gate-1",
				ObjectType:        "Human",
				TrackID:           "h-above",
				EventID:           "event-h-above",
				AspectRatio:       5.01,
				AspectRatioBefore: 6.01,
				Time:              obsTime.Add(time.Second),
			},
		},
		velocities: nil,
	}

	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// All three human events should trigger anomalies (no P95 threshold).
	eventByID := map[string]domain.EventRecord{}
	for _, e := range writer.events {
		eventByID[e.EventID] = e
	}
	gotTracks := make([]string, len(writer.anomalies))
	for i, a := range writer.anomalies {
		e, ok := eventByID[a.EventID]
		if !ok {
			t.Fatalf("event %s not found for anomaly", a.EventID)
		}
		gotTracks[i] = e.TrackID
		if a.AnomalyType != "posture_change" {
			t.Errorf("anomaly[%d] type = %q; want posture_change", i, a.AnomalyType)
		}
	}
	slices.Sort(gotTracks)
	wantTracks := []string{"h-above", "h-at-p95", "h-below"}
	if !reflect.DeepEqual(gotTracks, wantTracks) {
		t.Fatalf("flagged tracks = %v; want %v", gotTracks, wantTracks)
	}

	// No baselines should be created for posture_change events.
	if len(writer.baselines) != 0 {
		t.Errorf("baselines = %d; want 0 (no baselines for boolean events)", len(writer.baselines))
	}
}

// Requirement: U2-23-02
// WHEN a "posture_change" anomaly is recorded, THE system SHALL store a link to
// the source event (source_event_id in attributes).
func TestU2_23_02_PostureChangeLinksSourceEvent(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)
	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{
			{
				ChannelID:         "1",
				ObjectType:        "Human",
				TrackID:           "falling",
				EventID:           "event-falling",
				AspectRatio:       5.50,
				AspectRatioBefore: 6.50,
				Time:              obsTime,
			},
		},
	}

	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Check event has source_event_id attribute linking to Part 1's event
	if len(writer.events) != 1 {
		t.Fatalf("events = %d; want 1", len(writer.events))
	}
	e := writer.events[0]
	if e.Attributes["source_event_id"] != "event-falling" {
		t.Errorf("source_event_id = %v; want event-falling", e.Attributes["source_event_id"])
	}
	if e.EventTypeID != postureChangeEventTypeID {
		t.Errorf("event_type_id = %d; want %d", e.EventTypeID, postureChangeEventTypeID)
	}
}

// Requirement: U2-23-03
// WHEN a posture change event is identified, THE system SHALL record a "posture_change"
// anomaly, and reruns over the same window produce no duplicates.
func TestU2_23_03_PostureChangeRecordsAnomalyAndIdempotentRerun(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)
	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{
			{
				ChannelID:         "1",
				ObjectType:        "Human",
				TrackID:           "falling",
				EventID:           "event-falling",
				AspectRatio:       5.50,
				AspectRatioBefore: 6.50,
				Time:              obsTime,
			},
		},
	}

	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	for range 2 {
		if err := proc.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	// No baselines, one event, one anomaly on rerun.
	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 0 || len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("counts on rerun = slotBaselines:%d events:%d anomalies:%d; want 0, 1, 1",
			len(slotRows), len(writer.events), len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.AnomalyType != "posture_change" || a.ScoreMethod != "rule_trigger" || a.Score != 1.0 {
		t.Errorf("anomaly = %+v; want posture_change, rule_trigger, score=1.0", a)
	}
	if !strings.Contains(a.Explanation, "5.50") || !strings.Contains(a.Explanation, "6.50") {
		t.Errorf("explanation = %q; want aspect ratio before and after", a.Explanation)
	}
	if writer.events[0].EventTypeID != postureChangeEventTypeID {
		t.Errorf("event_type_id = %d; want %d", writer.events[0].EventTypeID, postureChangeEventTypeID)
	}
}

// Requirement: U2-23-03
// WHEN a "posture_change" anomaly is recorded, THE system SHALL store the camera ID,
// track ID, class, aspect ratio, position, and timestamps.
func TestU2_23_03_PostureChangeStoresAllRequiredFields(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)
	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{},
	}
	reader.postureChanges = append(reader.postureChanges,
		repository.TrackPostureChange{
			ChannelID:         "1",
			ObjectType:        "Human",
			TrackID:           "fall-track",
			EventID:           "event-fall",
			AspectRatio:       5.50,
			AspectRatioBefore: 6.50,
			ClassScore:        func() *float64 { v := 0.95; return &v }(),
			BoundingBox:       &repository.BoundingBox{Top: 0.60, Bottom: 0.80, Left: 0.35, Right: 0.65},
			BoundingBoxBefore: &repository.BoundingBox{Top: 0.20, Bottom: 0.80, Left: 0.45, Right: 0.55},
			Position:          &repository.Position{X: 0.50, Y: 0.70},
			Time:              obsTime,
		},
	)

	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	e := writer.events[0]

	// Check anomaly fields
	if a.AnomalyType != "posture_change" {
		t.Errorf("anomaly type = %q; want posture_change", a.AnomalyType)
	}
	if a.ObjectType != "human" {
		t.Errorf("object type = %q; want human", a.ObjectType)
	}
	if a.ThresholdValue != nil {
		t.Errorf("threshold = %v; want nil (no threshold for boolean events)", a.ThresholdValue)
	}
	if a.ObservedValue != 5.50 {
		t.Errorf("observed value = %v; want 5.50", a.ObservedValue)
	}
	if a.Score != 1.0 {
		t.Errorf("score = %v; want 1.0", a.Score)
	}
	if a.RuleVersion != "v1" {
		t.Errorf("rule version = %q; want v1", a.RuleVersion)
	}
	if a.ScoreMethod != "rule_trigger" {
		t.Errorf("score method = %q; want rule_trigger", a.ScoreMethod)
	}
	if a.BaselineID != "" {
		t.Errorf("baseline_id = %q; want empty (NULL)", a.BaselineID)
	}

	// Check event fields
	if e.EventTypeID != postureChangeEventTypeID {
		t.Errorf("event_type_id = %d; want %d", e.EventTypeID, postureChangeEventTypeID)
	}
	if e.TrackID != "fall-track" {
		t.Errorf("track_id = %q; want fall-track", e.TrackID)
	}
	if e.CameraID != "cam-1" {
		t.Errorf("camera_id = %q; want cam-1", e.CameraID)
	}
	if e.StartTime != obsTime {
		t.Errorf("start_time = %v; want %v", e.StartTime, obsTime)
	}
	// ObjectType is normalized to lowercase in the processor
	if e.ObjectType != "human" {
		t.Errorf("object_type = %q; want human", e.ObjectType)
	}
	if e.IsAnomaly != true {
		t.Error("is_anomaly = false; want true")
	}
	if len(e.BaselineIDs) != 0 {
		t.Errorf("baseline_ids = %v; want 0 (no baselines)", e.BaselineIDs)
	}

	// Check event attributes (object_type is normalized to lowercase)
	attrs := e.Attributes
	if attrs["aspect_ratio"] != 5.50 {
		t.Errorf("attributes.aspect_ratio = %v; want 5.50", attrs["aspect_ratio"])
	}
	if attrs["object_type"] != "human" {
		t.Errorf("attributes.object_type = %v; want human", attrs["object_type"])
	}
	if attrs["source_event_id"] != "event-fall" {
		t.Errorf("attributes.source_event_id = %v; want event-fall", attrs["source_event_id"])
	}
	if attrs["aspect_ratio_before"] != 6.50 {
		t.Errorf("attributes.aspect_ratio_before = %v; want 6.50", attrs["aspect_ratio_before"])
	}
	if attrs["class_score"] != 0.95 {
		t.Errorf("attributes.class_score = %v; want 0.95", attrs["class_score"])
	}
	// Check position is stored in attributes
	pos, ok := attrs["position"].(map[string]any)
	if !ok {
		t.Error("attributes.position missing or not a map")
	} else {
		if pos["x"] != 0.50 {
			t.Errorf("attributes.position.x = %v; want 0.50", pos["x"])
		}
		if pos["y"] != 0.70 {
			t.Errorf("attributes.position.y = %v; want 0.70", pos["y"])
		}
	}
}

// Requirement: U2-23-04
// WHEN a posture change event has a Position, THE system SHALL resolve and store
// the zone_version_id for the active zone covering that position.
func TestU2_23_04_PostureChangeStoresZoneVersionID(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)

	// Create a zone that covers position (0.5, 0.7)
	zone := domain.ZoneVersion{
		ZoneVersionID: "zv-123",
		ZoneID:        "z-1",
		VersionNumber: 1,
		Polygon: []geometry.Position{
			{X: 0.4, Y: 0.6}, {X: 0.6, Y: 0.6}, {X: 0.6, Y: 0.8}, {X: 0.4, Y: 0.8},
		},
		ValidFrom: now.Add(-time.Hour),
		ValidTo:   nil,
	}

	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{},
	}
	reader.postureChanges = append(reader.postureChanges,
		repository.TrackPostureChange{
			ChannelID:         "1",
			ObjectType:        "Human",
			TrackID:           "fall-track",
			EventID:           "event-fall",
			AspectRatio:       5.50,
			AspectRatioBefore: 6.50,
			// Box with bottom (ground point) inside zone at Y=0.7, but centre at Y=0.55 (outside zone, above).
			// Tests that zone resolution uses ground point (Top < Bottom in normalised coords).
			BoundingBox: &repository.BoundingBox{Left: 0.45, Right: 0.55, Top: 0.4, Bottom: 0.7},
			Position:    &repository.Position{X: 0.50, Y: 0.55}, // Box centre, outside zone
			Time:        obsTime,
		},
	)

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{zone},
	}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	e := writer.events[0]
	if e.ZoneVersionID == nil || *e.ZoneVersionID != "zv-123" {
		t.Errorf("zone_version_id = %v; want zv-123", e.ZoneVersionID)
	}
}

// Requirement: U2-23-04
// WHEN a posture change event has NO Position, THE system SHALL NOT attempt
// zone resolution and zone_version_id SHALL be NULL.
func TestU2_23_04_PostureChangeNoPositionSkipsZoneLookup(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)

	// Create a zone at (0,0) top-left corner that would incorrectly match if we passed (0,0)
	zone := domain.ZoneVersion{
		ZoneVersionID: "zv-top-left",
		ZoneID:        "z-tl",
		VersionNumber: 1,
		Polygon: []geometry.Position{
			{X: 0.0, Y: 0.0}, {X: 0.1, Y: 0.0}, {X: 0.1, Y: 0.1}, {X: 0.0, Y: 0.1},
		},
		ValidFrom: now.Add(-time.Hour),
		ValidTo:   nil,
	}

	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{},
	}
	reader.postureChanges = append(reader.postureChanges,
		repository.TrackPostureChange{
			ChannelID:         "1",
			ObjectType:        "Human",
			TrackID:           "fall-track",
			EventID:           "event-fall",
			AspectRatio:       5.50,
			AspectRatioBefore: 6.50,
			Position:          nil, // No position - should skip zone lookup
			Time:              obsTime,
		},
	)

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{zone},
	}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	e := writer.events[0]
	if e.ZoneVersionID != nil {
		t.Errorf("zone_version_id = %v; want nil (no position)", e.ZoneVersionID)
	}
}

// Requirement: U2-23-04
// Test with BoundingBox set but Position nil - zone should resolve from ground point,
// attributes["position"] should not be set (no panic).
func TestU2_23_04_PostureChangeBoxOnlyNoPosition(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)

	zone := domain.ZoneVersion{
		ZoneVersionID: "zv-box-only",
		ZoneID:        "z-box",
		VersionNumber: 1,
		Polygon: []geometry.Position{
			{X: 0.4, Y: 0.6}, {X: 0.6, Y: 0.6}, {X: 0.6, Y: 0.8}, {X: 0.4, Y: 0.8},
		},
		ValidFrom: now.Add(-time.Hour),
		ValidTo:   nil,
	}

	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{},
	}
	reader.postureChanges = append(reader.postureChanges,
		repository.TrackPostureChange{
			ChannelID:         "1",
			ObjectType:        "Human",
			TrackID:           "box-only-track",
			EventID:           "event-box-only",
			AspectRatio:       5.50,
			AspectRatioBefore: 6.50,
			// Box with ground point at Y=0.7 (inside zone), but no Position.
			BoundingBox: &repository.BoundingBox{Left: 0.45, Right: 0.55, Top: 0.4, Bottom: 0.7},
			Position:    nil,
			Time:        obsTime,
		},
	)

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{zone},
	}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1", len(writer.anomalies))
	}
	e := writer.events[0]
	if e.ZoneVersionID == nil || *e.ZoneVersionID != "zv-box-only" {
		t.Errorf("zone_version_id = %v; want zv-box-only", e.ZoneVersionID)
	}
	// attributes["position"] should not be set when Position is nil
	if _, ok := e.Attributes["position"]; ok {
		t.Errorf("attributes.position should not be set when Position is nil")
	}
}

// Non-human objects should not trigger posture_change anomalies.
func TestU2_23_PostureChangeOnlyHumanTriggers(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)
	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{},
	}
	reader.postureChanges = append(reader.postureChanges,
		repository.TrackPostureChange{
			ChannelID:         "1",
			ObjectType:        "Car",
			TrackID:           "car-fall",
			EventID:           "event-car-fall",
			AspectRatio:       5.50, // Would trigger for Human
			AspectRatioBefore: 6.50,
			Time:              obsTime,
		},
		repository.TrackPostureChange{
			ChannelID:         "1",
			ObjectType:        "Human",
			TrackID:           "human-fall",
			EventID:           "event-human-fall",
			AspectRatio:       5.50,
			AspectRatioBefore: 6.50,
			Time:              obsTime,
		},
	)

	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Only human should trigger
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d; want 1 (only human)", len(writer.anomalies))
	}
	if writer.anomalies[0].ObjectType != "human" {
		t.Errorf("anomaly object_type = %q; want human", writer.anomalies[0].ObjectType)
	}
}
