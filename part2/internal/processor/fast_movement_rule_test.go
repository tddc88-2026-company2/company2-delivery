package processor

import (
	"context"
	"fmt"
	"math"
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

func f64Ptr(v float64) *float64 { return &v }

// historicalSpeeds creates 21 weekday-matching top_speed observations 0.25..5.25
// (exact IEEE-754 binary floats; index 19 -> P95 = 5.0*scale, index 10 -> P50 = 2.75*scale)
// plus wrong-weekday and non-positive values that filtering must exclude.
func historicalSpeeds(now time.Time, channel, class string, scale float64) []repository.TrackVelocity {
	hist := make([]repository.TrackVelocity, 0, 24)
	for i := 1; i <= 21; i++ {
		hist = append(hist, repository.TrackVelocity{
			ChannelID:  channel,
			ObjectType: class,
			TrackID:    fmt.Sprintf("hist-%s-%d", class, i),
			Velocity:   float64(i) * 0.25 * scale,
			Time:       now.AddDate(0, 0, -7).Add(-10 * time.Minute),
		})
	}
	// Wrong weekday & outside time buffer: would skew P95 up if not filtered out.
	hist = append(hist,
		repository.TrackVelocity{
			ChannelID:  channel,
			ObjectType: class,
			TrackID:    fmt.Sprintf("hist-%s-skew", class),
			Velocity:   50.0 * scale,
			Time:       now.AddDate(0, 0, -6),
		},
		// Non-positive speed must never enter training history.
		repository.TrackVelocity{
			ChannelID:  channel,
			ObjectType: class,
			TrackID:    fmt.Sprintf("hist-%s-zero", class),
			Velocity:   0,
			Time:       now.AddDate(0, 0, -7),
		},
		repository.TrackVelocity{
			ChannelID:  channel,
			ObjectType: class,
			TrackID:    fmt.Sprintf("hist-%s-neg", class),
			Velocity:   -3.0 * scale,
			Time:       now.AddDate(0, 0, -7),
		},
	)
	return hist
}

// Requirement: U2-13-02
// WHEN an object's top_speed exceeds the 95th percentile of historical top speeds
// for the relevant baseline parameters, THE system SHALL identify it as fast movement.
func TestU2_13_02_TopSpeedAboveP95FlagsFastMovement(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC) // Tuesday 10:35
	obsTime := now.Add(-5 * time.Minute)
	hist := append(historicalSpeeds(now, "gate-1", "Human", 1.0), historicalSpeeds(now, "gate-1", "Car", 2.0)...)

	reader := &mockReader{
		velHistory: hist,
		velocities: []repository.TrackVelocity{
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "h-zero", Velocity: 0, Time: obsTime},
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "h-neg", Velocity: -0.5, Time: obsTime},
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "h-below", Velocity: 3.50, Time: obsTime},
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "h-at-p95", Velocity: 5.00, Time: obsTime},
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "h-above", Velocity: 5.01, Time: obsTime.Add(time.Second)},
			{ChannelID: "gate-1", ObjectType: "Car", TrackID: "c-below-car", Velocity: 7.50, Time: obsTime},
			{ChannelID: "gate-1", ObjectType: "Car", TrackID: "c-above-car", Velocity: 10.50, Time: obsTime.Add(2 * time.Second)},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Only h-above (> Human P95=5.00) and c-above-car (> Car P95=10.00) trigger.
	// c-below-car (7.50) exceeds Human P95 (5.00) but is below Car P95 (10.00).
	_ = findBaseline(t, writer, "gate-1", "human")
	_ = findBaseline(t, writer, "gate-1", "car")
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
		if a.AnomalyType != "fast_movement" {
			t.Errorf("anomaly[%d] type = %q; want fast_movement", i, a.AnomalyType)
		}
	}
	slices.Sort(gotTracks)
	wantTracks := []string{"c-above-car", "h-above"}
	if !reflect.DeepEqual(gotTracks, wantTracks) {
		t.Fatalf("flagged tracks = %v; want %v", gotTracks, wantTracks)
	}
}

// Requirement: U2-13-03
// WHEN a fast movement event is identified, THE system SHALL record a "fast movement"
// anomaly, and reruns over the same window produce no duplicates.
func TestU2_13_03_FastMovementRecordsAnomalyAndIdempotentRerun(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)
	reader := &mockReader{
		velHistory: historicalSpeeds(now, "1", "Human", 1.0), // P50=2.75, P95=5.00, P99=5.20
		velocities: []repository.TrackVelocity{
			{ChannelID: "1", ObjectType: "Human", TrackID: "sprinter", Velocity: 5.50, Time: obsTime},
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

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 1 || len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("counts on rerun = slotBaselines:%d events:%d anomalies:%d; want 1, 1, 1",
			len(slotRows), len(writer.events), len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.AnomalyType != "fast_movement" || a.ScoreMethod != "percentile" || math.Abs(a.Score-(0.5+0.5*0.5/2.25)) > 1e-9 {
		t.Errorf("anomaly = %+v; want fast_movement, percentile, 0.5 above a scale of 2.25 (P50 2.75 to P95 5)", a)
	}
	if !strings.Contains(a.Explanation, "5.50 image units/s") || !strings.Contains(a.Explanation, "5.00 (p95)") {
		t.Errorf("explanation = %q; want top speed and p95 threshold", a.Explanation)
	}
	if writer.events[0].EventTypeID != fastMovementEventTypeID {
		t.Errorf("event_type_id = %d; want %d", writer.events[0].EventTypeID, fastMovementEventTypeID)
	}
}

// Requirement: U2-13-04
// WHEN a "fast movement" anomaly is recorded, THE system SHALL store the camera ID,
// track ID, class, top speed, P95 threshold used, peak-speed position, and timestamps
// (with zone deferred to configured-zone implementation).
func TestU2_13_04_FastMovementStoresAllRequiredFields(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	peakAt := now.Add(-4 * time.Minute)
	reader := &mockReader{
		velHistory: historicalSpeeds(now, "gate-2", "Human", 1.0),
		velocities: []repository.TrackVelocity{
			{
				ChannelID:   "gate-2",
				ObjectType:  "Human",
				TrackID:     "t-fast-1",
				EventID:     "ev-part1-1",
				Velocity:    5.25,
				VelocityX:   f64Ptr(5.0),
				VelocityY:   f64Ptr(-0.5),
				Position:    &repository.Position{X: 0.62, Y: 0.41},
				ClassScore:  f64Ptr(0.94),
				BoundingBox: &repository.BoundingBox{Top: 0.2, Bottom: 0.6, Left: 0.5, Right: 0.7},
				Time:        peakAt,
			},
			// Missing explicit position_1_*: position falls back to bounding box centre (0.375, 0.5).
			{
				ChannelID:   "gate-2",
				ObjectType:  "Human",
				TrackID:     "t-fast-fallback",
				Velocity:    5.10,
				BoundingBox: &repository.BoundingBox{Top: 0.25, Bottom: 0.75, Left: 0.25, Right: 0.5},
				Time:        peakAt.Add(time.Second),
			},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c2", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.events) != 2 || len(writer.anomalies) != 2 {
		t.Fatalf("got events=%d anomalies=%d; want 2, 2", len(writer.events), len(writer.anomalies))
	}

	assertStoredFastMovementFirst(t, writer.events[0], writer.anomalies[0], peakAt)
	assertFallbackPosition(t, writer.events[1].Attributes["position"], 0.375, 0.5)
}

func assertStoredFastMovementFirst(t *testing.T, e domain.EventRecord, a domain.AnomalyRecord, peakAt time.Time) {
	t.Helper()
	gotIdentity := []any{e.CameraID, e.ChannelID, e.TrackID, e.ObjectType, e.EventTypeID}
	wantIdentity := []any{"00000000-0000-0000-0000-0000000000c2", "gate-2", "t-fast-1", "human", fastMovementEventTypeID}
	if !reflect.DeepEqual(gotIdentity, wantIdentity) {
		t.Fatalf("event identity = %v; want %v", gotIdentity, wantIdentity)
	}
	if !e.StartTime.Equal(peakAt) || e.EndTime == nil || !e.EndTime.Equal(peakAt) || !a.DetectedAt.Equal(peakAt) {
		t.Errorf("timestamps mismatch: start=%v end=%v detected=%v want=%v", e.StartTime, e.EndTime, a.DetectedAt, peakAt)
	}
	assertStoredMetricsAndAttributes(t, e, a)
}

func assertStoredMetricsAndAttributes(t *testing.T, e domain.EventRecord, a domain.AnomalyRecord) {
	t.Helper()
	if a.ObservedValue != 5.25 || a.ThresholdValue == nil || *a.ThresholdValue != 5.0 || a.BaselineP95 != 5.0 {
		t.Errorf("threshold/observed mismatch: %+v", a)
	}
	wantMetrics := []domain.EventMetric{{Name: "top_speed", Value: 5.25, Unit: "normalised_image_units_per_s"}}
	if !reflect.DeepEqual(e.Metrics, wantMetrics) {
		t.Errorf("event metrics = %+v; want %+v", e.Metrics, wantMetrics)
	}
	if e.Attributes["velocity_event_id"] != "ev-part1-1" || e.Attributes["top_speed"] != 5.25 || e.Attributes["class_score"] != 0.94 {
		t.Errorf("missing expected attributes: %+v", e.Attributes)
	}
	assertFallbackPosition(t, e.Attributes["position"], 0.62, 0.41)
}

func assertFallbackPosition(t *testing.T, raw any, wantX, wantY float64) {
	t.Helper()
	pos, ok := raw.(map[string]any)
	if !ok || pos["x"] != wantX || pos["y"] != wantY {
		t.Errorf("position = %+v; want {x:%v y:%v}", raw, wantX, wantY)
	}
}

func TestDefaultRulesIncludesFastMovement(t *testing.T) {
	var names []string
	for _, r := range DefaultRules() {
		names = append(names, r.Name())
	}
	if !slices.Contains(names, "zone_dwell") || !slices.Contains(names, "fast_movement") {
		t.Fatalf("DefaultRules = %v; want zone_dwell and fast_movement", names)
	}
}

func TestFastMovementRuleColdStartStubs(t *testing.T) {
	reader := &mockReader{}
	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, true, zap.NewNop())
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.baselines) != 2 || writer.baselines[0].MetricName != "top_speed" || writer.baselines[0].EventTypeID != fastMovementEventTypeID {
		t.Fatalf("cold-start stubs = %+v; want 2 top_speed stubs", writer.baselines)
	}
}

// An event without a track_id does not produce an observation or an anomaly with empty track_id (U2-13-04).
func TestGL252_ObservationsSkipsEmptyTrackID(t *testing.T) {
	rule := FastMovementRule{}
	now := time.Now().UTC()
	obsTime := now.Add(-5 * time.Minute)
	reader := &mockReader{
		velocities: []repository.TrackVelocity{
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "", Velocity: 3.0, Time: obsTime},
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "   ", Velocity: 4.0, Time: obsTime},
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "valid-1", Velocity: 5.0, Time: obsTime},
		},
	}
	obs, err := rule.Observations(context.Background(), reader, now.Add(-time.Hour), now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(obs) != 1 || obs[0].TrackID != "valid-1" {
		t.Errorf("got %d observations (%+v); want 1 with TrackID valid-1", len(obs), obs)
	}
}

// WHEN a velocity event exceeds the threshold but lacks a track_id,
// THE system SHALL NOT produce an anomaly with an empty track_id (U2-13-04).
func TestGL252_FastMovementAnomalyNeverCreatedWithEmptyTrackID(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-5 * time.Minute)
	hist := historicalSpeeds(now, "gate-1", "Human", 1.0)

	reader := &mockReader{
		velHistory: hist,
		velocities: []repository.TrackVelocity{
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "", Velocity: 9.99, Time: obsTime},
			{ChannelID: "gate-1", ObjectType: "Human", TrackID: "valid-fast", Velocity: 9.99, Time: obsTime},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("got %d anomalies; want 1 (event without track_id must be skipped)", len(writer.anomalies))
	}
	if len(writer.events) != 1 || writer.events[0].TrackID != "valid-fast" {
		t.Errorf("event track_id = %q; want valid-fast", writer.events[0].TrackID)
	}
}

// Requirement: U2-14-09
// FastMovementRule must place observations in zones using the bounding box's ground
// point ((left+right)/2, bottom), even when Part 1 also sends position_1_* as the
// bounding-box centre, while keeping attributes["position"] as the centre for image display.
func TestU2_14_09_FastMovementUsesGroundPointNotCenterForZones(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-5 * time.Minute)
	histTime := now.AddDate(0, 0, -7)

	const (
		floorZoneID    = "11111111-1111-1111-1111-111111111f01"
		floorZoneVerID = "22222222-2222-2222-2222-222222222f02"
		upperZoneID    = "11111111-1111-1111-1111-111111111u01"
		upperZoneVerID = "22222222-2222-2222-2222-222222222u02"
	)

	// Feet at (0.5, 0.7) stand inside floorZone [0.6, 1.0]; centre at (0.5, 0.5) is inside upperZone [0.0, 0.55].
	standingBox := &repository.BoundingBox{Top: 0.3, Bottom: 0.7, Left: 0.45, Right: 0.55}
	centerPos := &repository.Position{X: 0.5, Y: 0.5}

	var hist []repository.TrackVelocity
	for i := 1; i <= 20; i++ {
		hist = append(hist,
			repository.TrackVelocity{
				ChannelID: "1", ObjectType: "Human", TrackID: fmt.Sprintf("hf-%d", i),
				Velocity: float64(i) * 0.2, BoundingBox: standingBox, Position: centerPos, Time: histTime,
			},
			repository.TrackVelocity{
				ChannelID: "1", ObjectType: "Human", TrackID: fmt.Sprintf("hu-%d", i),
				Velocity:    float64(i) * 2.0,
				BoundingBox: &repository.BoundingBox{Top: 0.1, Bottom: 0.3, Left: 0.45, Right: 0.55},
				Time:        histTime,
			},
		)
	}

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{
			{
				ZoneVersionID: floorZoneVerID, ZoneID: floorZoneID, VersionNumber: 1,
				ValidFrom: now.AddDate(-1, 0, 0),
				Polygon:   []geometry.Position{{X: 0, Y: 0.6}, {X: 1, Y: 0.6}, {X: 1, Y: 1}, {X: 0, Y: 1}},
			},
			{
				ZoneVersionID: upperZoneVerID, ZoneID: upperZoneID, VersionNumber: 1,
				ValidFrom: now.AddDate(-1, 0, 0),
				Polygon:   []geometry.Position{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 0.55}, {X: 0, Y: 0.55}},
			},
		},
	}
	reader := &mockReader{
		velHistory: hist,
		velocities: []repository.TrackVelocity{{
			ChannelID: "1", ObjectType: "Human", TrackID: "standing-fast",
			Velocity: 5.0, BoundingBox: standingBox, Position: centerPos, Time: obsTime,
		}},
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events=%d anomalies=%d; want 1 anomaly against floor zone baseline", len(writer.events), len(writer.anomalies))
	}
	ev := writer.events[0]
	if ev.ZoneVersionID == nil || *ev.ZoneVersionID != floorZoneVerID {
		t.Fatalf("zone_version_id = %v; want floor zone %s (ground point)", ev.ZoneVersionID, floorZoneVerID)
	}
	if ev.Attributes["zone_id"] != floorZoneID {
		t.Errorf("attributes.zone_id = %v; want %s", ev.Attributes["zone_id"], floorZoneID)
	}
	assertFallbackPosition(t, ev.Attributes["position"], 0.5, 0.5)
}

// Requirement: U2-13-02, U2-13-03
// Cold-start demo stubs must separate normal indoor walking speeds (<= 0.45)
// from fast movement / running speeds (> 0.45, such as 0.51 and 0.66 observed
// on Axis camera recordings), while vehicles keep higher demo thresholds.
func TestU2_13_02_FastMovementDemoStubSeparatesWalkingAndRunning(t *testing.T) {
	now := time.Date(2026, 11, 24, 15, 30, 0, 0, time.UTC)
	obsTime := now.Add(-5 * time.Minute)
	reader := &mockReader{
		velocities: []repository.TrackVelocity{
			{ChannelID: "1", ObjectType: "Human", TrackID: "walker", Velocity: 0.42, Time: obsTime},
			{ChannelID: "1", ObjectType: "Human", TrackID: "at-p95", Velocity: 0.45, Time: obsTime.Add(time.Second)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "runner", Velocity: 0.66, Time: obsTime.Add(2 * time.Second)},
			{ChannelID: "1", ObjectType: "Car", TrackID: "car-normal", Velocity: 0.66, Time: obsTime.Add(3 * time.Second)},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, true, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents: %v", err)
	}
	if len(writer.events) != 4 {
		t.Fatalf("events = %d; want 4 evaluated events", len(writer.events))
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d (%+v); want 1 anomaly for human runner only", len(writer.anomalies), writer.anomalies)
	}
	if writer.anomalies[0].ObservedValue != 0.66 || writer.anomalies[0].ThresholdValue == nil || *writer.anomalies[0].ThresholdValue != 0.45 {
		t.Errorf("anomaly = %+v; want observed=0.66 threshold=0.45", writer.anomalies[0])
	}
}
