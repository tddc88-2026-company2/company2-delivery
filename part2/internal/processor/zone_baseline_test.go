package processor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Requirement: U2-14-09
// THE anomaly detection system SHALL use the active zone configuration when evaluating
// observations and SHALL compare each observation against the statistical baseline
// associated with the zone in which the observation occurs.
func TestU2_14_09_EvaluatesObservationAgainstZoneBaseline(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Stockholm")
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	local := obsTime.In(loc)
	weekday := ISOWeekday(local)
	slot := TimeSlot(local)

	zoneAID := "00000000-0000-0000-0000-0000000000a1"
	zoneAVerID := "00000000-0000-0000-0000-0000000000a2"
	zoneAPolygon := []geometry.Position{
		{X: 0.0, Y: 0.0},
		{X: 0.4, Y: 0.0},
		{X: 0.4, Y: 0.4},
		{X: 0.0, Y: 0.4},
	}

	zoneBID := "00000000-0000-0000-0000-0000000000b1"
	zoneBVerID := "00000000-0000-0000-0000-0000000000b2"
	zoneBPolygon := []geometry.Position{
		{X: 0.6, Y: 0.6},
		{X: 1.0, Y: 0.6},
		{X: 1.0, Y: 1.0},
		{X: 0.6, Y: 1.0},
	}

	zoneVersions := []domain.ZoneVersion{
		{
			ZoneVersionID: zoneAVerID,
			ZoneID:        zoneAID,
			VersionNumber: 1,
			Polygon:       zoneAPolygon,
			ValidFrom:     now.AddDate(0, -1, 0),
		},
		{
			ZoneVersionID: zoneBVerID,
			ZoneID:        zoneBID,
			VersionNumber: 1,
			Polygon:       zoneBPolygon,
			ValidFrom:     now.AddDate(0, -1, 0),
		},
	}

	// Two observations with identical speed (4.5), but in different zones:
	// Zone A baseline P95 is 3.0 -> speed 4.5 is anomalous.
	// Zone B baseline P95 is 6.0 -> speed 4.5 is normal.
	reader := &mockReader{
		velocities: []repository.TrackVelocity{
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "car-zone-a",
				Velocity:   4.5,
				Position:   &repository.Position{X: 0.2, Y: 0.2}, // Inside Zone A
				Time:       obsTime,
			},
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "car-zone-b",
				Velocity:   4.5,
				Position:   &repository.Position{X: 0.8, Y: 0.8}, // Inside Zone B
				Time:       obsTime,
			},
		},
	}

	writer := &mockWriter{
		zoneVersions: zoneVersions,
	}

	// Pre-seed baselines for Zone A (P95 = 3.0) and Zone B (P95 = 6.0)
	baselineA := domain.BaselineRecord{
		CameraID:      "00000000-0000-0000-0000-0000000000c1",
		ChannelID:     "1",
		ZoneVersionID: &zoneAVerID,
		ObjectType:    "car",
		EventTypeID:   fastMovementEventTypeID,
		MetricName:    "top_speed",
		Unit:          "normalised_image_units_per_s",
		Weekday:       weekday,
		TimeSlot:      slot,
		Timezone:      "Europe/Stockholm",
		BufferMinutes: 60,
		Statistics: domain.BaselineStatistics{
			Avg: 2.0, P50: 2.0, P95: 3.0, P99: 4.0, Min: 1.0, Max: 5.0,
		},
		CalculationVersion: "v1",
		ValidFrom:          now.AddDate(0, -1, 0),
	}
	baselineB := domain.BaselineRecord{
		CameraID:      "00000000-0000-0000-0000-0000000000c1",
		ChannelID:     "1",
		ZoneVersionID: &zoneBVerID,
		ObjectType:    "car",
		EventTypeID:   fastMovementEventTypeID,
		MetricName:    "top_speed",
		Unit:          "normalised_image_units_per_s",
		Weekday:       weekday,
		TimeSlot:      slot,
		Timezone:      "Europe/Stockholm",
		BufferMinutes: 60,
		Statistics: domain.BaselineStatistics{
			Avg: 4.0, P50: 4.0, P95: 6.0, P99: 8.0, Min: 2.0, Max: 10.0,
		},
		CalculationVersion: "v1",
		ValidFrom:          now.AddDate(0, -1, 0),
	}

	if _, err := writer.WriteBaseline(context.Background(), baselineA); err != nil {
		t.Fatalf("failed to seed baseline A: %v", err)
	}
	if _, err := writer.WriteBaseline(context.Background(), baselineB); err != nil {
		t.Fatalf("failed to seed baseline B: %v", err)
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents failed: %v", err)
	}
	if writer.zoneQueryCount != 1 {
		t.Errorf("EvaluateEvents queried zones %d times for 1 channel with distinct timestamps, want 1", writer.zoneQueryCount)
	}

	// Only car in Zone A should trigger an anomaly
	if len(writer.anomalies) != 1 {
		t.Fatalf("expected exactly 1 anomaly for Zone A car, got %d", len(writer.anomalies))
	}

	anomaly := writer.anomalies[0]
	if anomaly.ObservedValue != 4.5 {
		t.Errorf("observed value = %v, want 4.5", anomaly.ObservedValue)
	}
	if anomaly.BaselineP95 != 3.0 {
		t.Errorf("baseline P95 = %v, want 3.0 (Zone A)", anomaly.BaselineP95)
	}

	if len(writer.events) != 2 {
		t.Fatalf("expected 2 events (1 anomalous + 1 normal), got %d", len(writer.events))
	}
	var zoneAEvent *domain.EventRecord
	for i := range writer.events {
		if writer.events[i].TrackID == "car-zone-a" {
			zoneAEvent = &writer.events[i]
		}
	}
	if zoneAEvent == nil {
		t.Fatalf("missing event for car-zone-a")
	}
	if !zoneAEvent.IsAnomaly {
		t.Errorf("expected car-zone-a event IsAnomaly=true")
	}
	if zoneAEvent.ZoneVersionID == nil || *zoneAEvent.ZoneVersionID != zoneAVerID {
		t.Errorf("event zone_version_id = %v, want %s", zoneAEvent.ZoneVersionID, zoneAVerID)
	}
	if zoneAEvent.Attributes["zone_id"] != zoneAID {
		t.Errorf("event attributes zone_id = %v, want %s", zoneAEvent.Attributes["zone_id"], zoneAID)
	}
}

// Requirement: U2-14-09 (Review Focus 1)
// If an observation's position falls outside all active zones, it must fall back to
// whole-camera channel baseline evaluation without crashing or recording invalid zone foreign keys.
func TestU2_14_09_FallbackWhenOutsideAllZones(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Stockholm")
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	local := obsTime.In(loc)
	weekday := ISOWeekday(local)
	slot := TimeSlot(local)

	zoneAID := "00000000-0000-0000-0000-0000000000a1"
	zoneAVerID := "00000000-0000-0000-0000-0000000000a2"
	zoneVersions := []domain.ZoneVersion{
		{
			ZoneVersionID: zoneAVerID,
			ZoneID:        zoneAID,
			VersionNumber: 1,
			Polygon: []geometry.Position{
				{X: 0.0, Y: 0.0}, {X: 0.3, Y: 0.0}, {X: 0.3, Y: 0.3}, {X: 0.0, Y: 0.3},
			},
			ValidFrom: now.AddDate(0, -1, 0),
		},
	}

	// Position (0.7, 0.7) is outside Zone A
	reader := &mockReader{
		velocities: []repository.TrackVelocity{
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "car-outside-zones",
				Velocity:   7.0,
				Position:   &repository.Position{X: 0.7, Y: 0.7},
				Time:       obsTime,
			},
		},
	}

	writer := &mockWriter{
		zoneVersions: zoneVersions,
	}

	// Whole-camera baseline (ZoneVersionID = nil) has P95 = 5.0
	cameraBaseline := domain.BaselineRecord{
		CameraID:      "00000000-0000-0000-0000-0000000000c1",
		ChannelID:     "1",
		ZoneVersionID: nil,
		ObjectType:    "car",
		EventTypeID:   fastMovementEventTypeID,
		MetricName:    "top_speed",
		Unit:          "normalised_image_units_per_s",
		Weekday:       weekday,
		TimeSlot:      slot,
		Timezone:      "Europe/Stockholm",
		BufferMinutes: 60,
		Statistics: domain.BaselineStatistics{
			Avg: 3.0, P50: 3.0, P95: 5.0, P99: 6.0, Min: 1.0, Max: 8.0,
		},
		CalculationVersion: "v1",
		ValidFrom:          now.AddDate(0, -1, 0),
	}
	if _, err := writer.WriteBaseline(context.Background(), cameraBaseline); err != nil {
		t.Fatalf("failed to seed camera baseline: %v", err)
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents failed: %v", err)
	}
	if writer.zoneQueryCount != 1 {
		t.Errorf("EvaluateEvents queried zones %d times for 1 channel with distinct timestamps, want 1", writer.zoneQueryCount)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly against camera baseline, got %d", len(writer.anomalies))
	}
	if writer.anomalies[0].BaselineP95 != 5.0 {
		t.Errorf("baseline P95 = %v, want 5.0", writer.anomalies[0].BaselineP95)
	}
	if writer.events[0].ZoneVersionID != nil {
		t.Errorf("expected nil zone_version_id for observation outside zones, got %v", *writer.events[0].ZoneVersionID)
	}
}

// Requirement: U2-14-09
// When an observation falls inside nested/overlapping zones, the most specific
// (smallest polygon area) zone must win regardless of version UUID ordering.
func TestU2_14_09_OverlappingZones_MostSpecificZoneWins(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Stockholm")
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	local := obsTime.In(loc)
	weekday := ISOWeekday(local)
	slot := TimeSlot(local)

	for _, tc := range []struct {
		name       string
		innerVerID string
		outerVerID string
	}{
		{
			name:       "outer has smaller UUID than inner",
			outerVerID: "00000000-0000-0000-0000-000000000001",
			innerVerID: "00000000-0000-0000-0000-000000000002",
		},
		{
			name:       "inner has smaller UUID than outer",
			innerVerID: "00000000-0000-0000-0000-000000000001",
			outerVerID: "00000000-0000-0000-0000-000000000002",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zoneVersions := []domain.ZoneVersion{
				{
					ZoneVersionID: tc.outerVerID,
					ZoneID:        "zone-outer",
					VersionNumber: 1,
					Polygon: []geometry.Position{
						{X: 0.1, Y: 0.1}, {X: 0.9, Y: 0.1}, {X: 0.9, Y: 0.9}, {X: 0.1, Y: 0.9},
					},
					ValidFrom: now.AddDate(0, -1, 0),
				},
				{
					ZoneVersionID: tc.innerVerID,
					ZoneID:        "zone-inner",
					VersionNumber: 1,
					Polygon: []geometry.Position{
						{X: 0.2, Y: 0.2}, {X: 0.8, Y: 0.2}, {X: 0.8, Y: 0.8}, {X: 0.2, Y: 0.8},
					},
					ValidFrom: now.AddDate(0, -1, 0),
				},
			}

			reader := &mockReader{
				velocities: []repository.TrackVelocity{
					{
						ChannelID:  "1",
						ObjectType: "car",
						TrackID:    "car-in-overlap",
						Velocity:   3.0,
						Position:   &repository.Position{X: 0.5, Y: 0.5},
						Time:       obsTime,
					},
				},
			}
			writer := &mockWriter{zoneVersions: zoneVersions}

			// Inner zone has P95 = 2.0 (velocity 3.0 triggers anomaly);
			// outer zone has P95 = 5.0 (would not trigger).
			innerBaseline := domain.BaselineRecord{
				CameraID:      "00000000-0000-0000-0000-0000000000c1",
				ChannelID:     "1",
				ZoneVersionID: &tc.innerVerID,
				ObjectType:    "car",
				EventTypeID:   fastMovementEventTypeID,
				MetricName:    "top_speed",
				Unit:          "normalised_image_units_per_s",
				Weekday:       weekday,
				TimeSlot:      slot,
				Timezone:      "Europe/Stockholm",
				BufferMinutes: 60,
				Statistics:    domain.BaselineStatistics{Avg: 1.5, P50: 1.5, P95: 2.0, P99: 2.5, Min: 1.0, Max: 3.0},
				ValidFrom:     now.AddDate(0, -1, 0),
			}
			outerBaseline := domain.BaselineRecord{
				CameraID:      "00000000-0000-0000-0000-0000000000c1",
				ChannelID:     "1",
				ZoneVersionID: &tc.outerVerID,
				ObjectType:    "car",
				EventTypeID:   fastMovementEventTypeID,
				MetricName:    "top_speed",
				Unit:          "normalised_image_units_per_s",
				Weekday:       weekday,
				TimeSlot:      slot,
				Timezone:      "Europe/Stockholm",
				BufferMinutes: 60,
				Statistics:    domain.BaselineStatistics{Avg: 3.0, P50: 3.0, P95: 5.0, P99: 6.0, Min: 1.0, Max: 8.0},
				ValidFrom:     now.AddDate(0, -1, 0),
			}

			if _, err := writer.WriteBaseline(context.Background(), innerBaseline); err != nil {
				t.Fatalf("failed to seed inner baseline: %v", err)
			}
			if _, err := writer.WriteBaseline(context.Background(), outerBaseline); err != nil {
				t.Fatalf("failed to seed outer baseline: %v", err)
			}

			proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
			proc.now = func() time.Time { return now }
			proc.rules = []Rule{FastMovementRule{}}

			if err := proc.EvaluateEvents(context.Background()); err != nil {
				t.Fatalf("EvaluateEvents failed: %v", err)
			}
			if writer.zoneQueryCount != 1 {
				t.Errorf("EvaluateEvents queried zones %d times for 1 channel, want 1", writer.zoneQueryCount)
			}
			if len(writer.anomalies) != 1 {
				t.Fatalf("expected inner zone to trigger 1 anomaly, got %d", len(writer.anomalies))
			}
			if *writer.events[0].ZoneVersionID != tc.innerVerID {
				t.Errorf("selected zone_version_id = %s, want inner %s", *writer.events[0].ZoneVersionID, tc.innerVerID)
			}
		})
	}
}

// Requirement: U2-14-09
// Redrawing an inner zone (new version UUID that flips UUID ordering) must keep
// resolving observations inside it to the inner zone.
func TestU2_14_09_OverlappingZones_RedrawPreservesSelection(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	outerVerID := "55555555-0000-0000-0000-000000000001"

	for _, innerVerID := range []string{
		"11111111-0000-0000-0000-000000000001", // smaller than outer
		"ffffffff-0000-0000-0000-000000000001", // larger than outer after redraw
	} {
		writer := &mockWriter{
			zoneVersions: []domain.ZoneVersion{
				{
					ZoneVersionID: outerVerID,
					ZoneID:        "zone-outer",
					Polygon: []geometry.Position{
						{X: 0.1, Y: 0.1}, {X: 0.9, Y: 0.1}, {X: 0.9, Y: 0.9}, {X: 0.1, Y: 0.9},
					},
					ValidFrom: now.AddDate(0, -1, 0),
				},
				{
					ZoneVersionID: innerVerID,
					ZoneID:        "zone-inner",
					Polygon: []geometry.Position{
						{X: 0.3, Y: 0.3}, {X: 0.7, Y: 0.3}, {X: 0.7, Y: 0.7}, {X: 0.3, Y: 0.7},
					},
					ValidFrom: now.AddDate(0, -1, 0),
				},
			},
		}
		proc := New(&mockReader{}, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
		zv, err := proc.resolveObservationZone(context.Background(), "1", now.Add(-time.Hour), now, now.Add(-time.Minute), &geometry.Position{X: 0.5, Y: 0.5}, map[string][]domain.ZoneVersion{})
		if err != nil {
			t.Fatalf("resolveObservationZone: %v", err)
		}
		if zv == nil || zv.ZoneVersionID != innerVerID {
			t.Fatalf("got zone %v; want inner %s", zv, innerVerID)
		}
	}
}

// Requirement: U2-14-09
// Training and evaluation must use the same most-specific-zone rule when the outer
// zone has a smaller UUID than the inner zone.
func TestU2_14_09_OverlappingZones_TrainingAndEvaluationMatch(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	outerVerID := "00000000-0000-0000-0000-000000000001"
	innerVerID := "00000000-0000-0000-0000-000000000002"

	histTime := now.AddDate(0, 0, -7)
	evalTime := now.Add(-10 * time.Minute)

	velHistory := make([]repository.TrackVelocity, 0, 8)
	for i := range 4 {
		// 4 historical samples inside inner zone (fast: 10.0)
		velHistory = append(velHistory, repository.TrackVelocity{
			ChannelID: "1", ObjectType: "car", TrackID: fmt.Sprintf("hist-inner-%d", i),
			Velocity: 10.0, Position: &repository.Position{X: 0.5, Y: 0.5}, Time: histTime.Add(time.Duration(i) * time.Second),
		})
		// 4 historical samples in outer-only area (slow: 1.0)
		velHistory = append(velHistory, repository.TrackVelocity{
			ChannelID: "1", ObjectType: "car", TrackID: fmt.Sprintf("hist-outer-%d", i),
			Velocity: 1.0, Position: &repository.Position{X: 0.15, Y: 0.15}, Time: histTime.Add(time.Duration(i) * time.Second),
		})
	}

	reader := &mockReader{
		velHistory: velHistory,
		velocities: []repository.TrackVelocity{
			// Evaluation sample inside inner zone (velocity 5.0 < inner P95 10.0, > outer P95 1.0)
			{
				ChannelID: "1", ObjectType: "car", TrackID: "eval-inner",
				Velocity: 5.0, Position: &repository.Position{X: 0.5, Y: 0.5}, Time: evalTime,
			},
		},
	}
	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{
			{
				ZoneVersionID: outerVerID,
				ZoneID:        "zone-outer",
				Polygon:       []geometry.Position{{X: 0.1, Y: 0.1}, {X: 0.9, Y: 0.1}, {X: 0.9, Y: 0.9}, {X: 0.1, Y: 0.9}},
				ValidFrom:     now.AddDate(0, -1, 0),
			},
			{
				ZoneVersionID: innerVerID,
				ZoneID:        "zone-inner",
				Polygon:       []geometry.Position{{X: 0.3, Y: 0.3}, {X: 0.7, Y: 0.3}, {X: 0.7, Y: 0.7}, {X: 0.3, Y: 0.7}},
				ValidFrom:     now.AddDate(0, -1, 0),
			},
		},
	}

	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines: %v", err)
	}
	var gotInnerP95, gotOuterP95 float64
	for _, b := range writer.baselines {
		if b.ZoneVersionID != nil && *b.ZoneVersionID == innerVerID {
			gotInnerP95 = b.Statistics.P95
		} else if b.ZoneVersionID != nil && *b.ZoneVersionID == outerVerID {
			gotOuterP95 = b.Statistics.P95
		}
	}
	if gotInnerP95 != 10.0 || gotOuterP95 != 1.0 {
		t.Fatalf("trained P95s: inner=%v (want 10.0), outer=%v (want 1.0)", gotInnerP95, gotOuterP95)
	}
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents: %v", err)
	}

	if len(writer.events) != 1 || writer.events[0].ZoneVersionID == nil || *writer.events[0].ZoneVersionID != innerVerID {
		t.Fatalf("evaluated event zone = %v; want inner %s", writer.events, innerVerID)
	}
	if len(writer.anomalies) != 0 {
		t.Errorf("expected 0 anomalies against inner baseline (P95=10.0), got %d", len(writer.anomalies))
	}
}

type innerIgnoreWriter struct {
	*mockWriter
	innerVerID string
}

func (w *innerIgnoreWriter) ThresholdOverride(_ context.Context, q repository.OverrideLookup) (domain.ThresholdOverride, bool, error) {
	if q.ZoneVersionID != nil && *q.ZoneVersionID == w.innerVerID {
		return domain.ThresholdOverride{OverrideID: "ignore-inner", Mode: domain.OverrideIgnore}, true, nil
	}
	return domain.ThresholdOverride{}, false, nil
}

// Requirement: U2-14-09
// Boolean events (e.g. bag_left) inside nested zones resolve to the smallest zone
// so its ThresholdOverride applies even when the outer zone has a smaller UUID.
func TestU2_14_09_OverlappingZones_BooleanEventUsesMostSpecificZone(t *testing.T) {
	now := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)
	outerVerID := "00000000-0000-0000-0000-000000000001"
	innerVerID := "00000000-0000-0000-0000-000000000002"

	reader := &mockReader{
		lefts: []repository.BagLeft{{
			ChannelID: "1", ObjectType: "Human", TrackID: "person_1",
			EventID: "e1112222-3333-4444-5555-666677778888",
			X:       0.5, Y: 0.5, Time: now.Add(-5 * time.Minute),
		}},
	}
	baseWriter := &mockWriter{
		zoneVersions: []domain.ZoneVersion{
			{
				ZoneVersionID: outerVerID,
				ZoneID:        "zone-outer",
				Polygon:       []geometry.Position{{X: 0.1, Y: 0.1}, {X: 0.9, Y: 0.1}, {X: 0.9, Y: 0.9}, {X: 0.1, Y: 0.9}},
				ValidFrom:     now.AddDate(0, -1, 0),
			},
			{
				ZoneVersionID: innerVerID,
				ZoneID:        "zone-inner",
				Polygon:       []geometry.Position{{X: 0.3, Y: 0.3}, {X: 0.7, Y: 0.3}, {X: 0.7, Y: 0.7}, {X: 0.3, Y: 0.7}},
				ValidFrom:     now.AddDate(0, -1, 0),
			},
		},
	}
	writer := &innerIgnoreWriter{mockWriter: baseWriter, innerVerID: innerVerID}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(baseWriter.events) != 1 || baseWriter.events[0].ZoneVersionID == nil || *baseWriter.events[0].ZoneVersionID != innerVerID {
		t.Fatalf("bag_left event zone = %v; want inner %s", baseWriter.events, innerVerID)
	}
	if len(baseWriter.anomalies) != 0 {
		t.Errorf("expected inner zone ignore rule to suppress anomaly, got %d", len(baseWriter.anomalies))
	}
}

// Requirement: U2-14-09
// RecalculateBaselines generates separate statistical baselines partitioned by zone.
func TestU2_14_09_RecalculateBaselines_PartitionsByZone(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	historyTime := now.AddDate(0, 0, -7)

	zoneVerID := "00000000-0000-0000-0000-0000000000z1"
	zoneVersions := []domain.ZoneVersion{
		{
			ZoneVersionID: zoneVerID,
			ZoneID:        "zone-z",
			VersionNumber: 1,
			Polygon: []geometry.Position{
				{X: 0.1, Y: 0.1}, {X: 0.5, Y: 0.1}, {X: 0.5, Y: 0.5}, {X: 0.1, Y: 0.5},
			},
			ValidFrom: now.AddDate(0, -2, 0),
		},
	}

	reader := &mockReader{
		velHistory: []repository.TrackVelocity{
			// Sample 1 inside zone
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "h-car-1",
				Velocity:   2.5,
				Position:   &repository.Position{X: 0.3, Y: 0.3},
				Time:       historyTime,
			},
			// Sample 2 outside zone
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "h-car-2",
				Velocity:   5.0,
				Position:   &repository.Position{X: 0.8, Y: 0.8},
				Time:       historyTime,
			},
		},
	}

	writer := &mockWriter{
		zoneVersions: zoneVersions,
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines failed: %v", err)
	}

	// Verify that baselines were generated for both whole-camera (nil zone) and zone-specific
	var hasCameraBaseline, hasZoneBaseline bool
	for _, b := range writer.baselines {
		if b.ZoneVersionID == nil {
			hasCameraBaseline = true
		} else if *b.ZoneVersionID == zoneVerID {
			hasZoneBaseline = true
			if b.Statistics.P95 != 2.5 {
				t.Errorf("zone baseline P95 = %v, want 2.5 (from sample 1)", b.Statistics.P95)
			}
		}
	}

	if !hasCameraBaseline {
		t.Errorf("expected whole-camera baseline to be written")
	}
	if !hasZoneBaseline {
		t.Errorf("expected zone-specific baseline to be written")
	}
}

// Requirement: U2-14-09
// When a zone configuration changes during the same UTC day, observations on either
// side of the configuration change must resolve to the zone version active at their
// exact timestamp during both baseline recalculation and event evaluation.
func TestU2_14_09_IntradayZoneConfigurationChange(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	changeAt := now.Add(-20 * time.Minute) // 12:10 UTC (same UTC day)
	beforeChange := now.Add(-30 * time.Minute)
	afterChange := now.Add(-10 * time.Minute)

	histDay := now.AddDate(0, 0, -7)
	histChange := histDay.Add(-20 * time.Minute)
	histBefore := histDay.Add(-30 * time.Minute)
	histAfter := histDay.Add(-10 * time.Minute)

	zv1ID := "00000000-0000-0000-0000-000000000011"
	zv2ID := "00000000-0000-0000-0000-000000000022"
	zvHist1ID := "00000000-0000-0000-0000-000000000031"
	zvHist2ID := "00000000-0000-0000-0000-000000000032"
	poly := []geometry.Position{
		{X: 0.1, Y: 0.1}, {X: 0.9, Y: 0.1}, {X: 0.9, Y: 0.9}, {X: 0.1, Y: 0.9},
	}

	zoneVersions := []domain.ZoneVersion{
		{
			ZoneVersionID: zvHist1ID,
			ZoneID:        "zone-intraday",
			VersionNumber: 1,
			Polygon:       poly,
			ValidFrom:     histDay.Add(-2 * time.Hour),
			ValidTo:       &histChange,
		},
		{
			ZoneVersionID: zvHist2ID,
			ZoneID:        "zone-intraday",
			VersionNumber: 2,
			Polygon:       poly,
			ValidFrom:     histChange,
			ValidTo:       &changeAt,
		},
		{
			ZoneVersionID: zv1ID,
			ZoneID:        "zone-intraday-eval",
			VersionNumber: 1,
			Polygon:       poly,
			ValidFrom:     now.Add(-2 * time.Hour),
			ValidTo:       &changeAt,
		},
		{
			ZoneVersionID: zv2ID,
			ZoneID:        "zone-intraday-eval",
			VersionNumber: 2,
			Polygon:       poly,
			ValidFrom:     changeAt,
			ValidTo:       nil,
		},
	}

	reader := &mockReader{
		velHistory: []repository.TrackVelocity{
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "hist-before",
				Velocity:   2.0,
				Position:   &repository.Position{X: 0.5, Y: 0.5},
				Time:       histBefore,
			},
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "hist-after",
				Velocity:   6.0,
				Position:   &repository.Position{X: 0.5, Y: 0.5},
				Time:       histAfter,
			},
		},
		velocities: []repository.TrackVelocity{
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "eval-before",
				Velocity:   4.0,
				Position:   &repository.Position{X: 0.5, Y: 0.5},
				Time:       beforeChange,
			},
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "eval-after",
				Velocity:   4.0,
				Position:   &repository.Position{X: 0.5, Y: 0.5},
				Time:       afterChange,
			},
		},
	}

	writer := &mockWriter{zoneVersions: zoneVersions}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines failed: %v", err)
	}

	var sawHist1, sawHist2 bool
	for _, b := range writer.baselines {
		if b.ZoneVersionID != nil && *b.ZoneVersionID == zvHist1ID && b.Statistics.P95 == 2.0 {
			sawHist1 = true
		}
		if b.ZoneVersionID != nil && *b.ZoneVersionID == zvHist2ID && b.Statistics.P95 == 6.0 {
			sawHist2 = true
		}
	}
	if !sawHist1 || !sawHist2 {
		t.Fatalf("expected intraday historical observations to partition into both zone versions (sawHist1=%v, sawHist2=%v)", sawHist1, sawHist2)
	}
	if writer.zoneQueryCount != 1 {
		t.Errorf("RecalculateBaselines queried zones %d times for 1 channel with distinct timestamps, want 1", writer.zoneQueryCount)
	}
	writer.zoneQueryCount = 0

	// For evaluation, remove the overlapping historical versions so only zv1ID (before changeAt)
	// and zv2ID (after changeAt) apply on the evaluation day.
	writer.zoneVersions = zoneVersions[2:]
	loc, _ := time.LoadLocation("Europe/Stockholm")
	for _, tc := range []struct {
		zvID string
		tm   time.Time
		p95  float64
	}{
		{zvID: zv1ID, tm: beforeChange, p95: 3.0}, // velocity 4.0 > 3.0 -> anomaly
		{zvID: zv2ID, tm: afterChange, p95: 5.0},  // velocity 4.0 <= 5.0 -> normal
	} {
		local := tc.tm.In(loc)
		zvCopy := tc.zvID
		if _, err := writer.WriteBaseline(context.Background(), domain.BaselineRecord{
			CameraID:      "00000000-0000-0000-0000-0000000000c1",
			ChannelID:     "1",
			ZoneVersionID: &zvCopy,
			ObjectType:    "car",
			EventTypeID:   fastMovementEventTypeID,
			MetricName:    "top_speed",
			Unit:          "normalised_image_units_per_s",
			Weekday:       ISOWeekday(local),
			TimeSlot:      TimeSlot(local),
			Timezone:      "Europe/Stockholm",
			BufferMinutes: 60,
			Statistics:    domain.BaselineStatistics{Avg: 2.0, P50: 2.0, P95: tc.p95, P99: tc.p95 + 1.0, Min: 1.0, Max: 8.0},
			ValidFrom:     now.AddDate(0, -1, 0),
		}); err != nil {
			t.Fatalf("seed eval baseline %s: %v", tc.zvID, err)
		}
	}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents failed: %v", err)
	}
	if writer.zoneQueryCount != 1 {
		t.Errorf("EvaluateEvents queried zones %d times for 1 channel with distinct timestamps, want 1", writer.zoneQueryCount)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("expected only pre-change observation (zv1 P95=3.0) to trigger anomaly, got %d anomalies", len(writer.anomalies))
	}
	if len(writer.events) != 2 {
		t.Fatalf("expected 2 events (1 anomalous + 1 normal), got %d", len(writer.events))
	}
	var anomalousEvent *domain.EventRecord
	for i := range writer.events {
		if writer.events[i].IsAnomaly {
			anomalousEvent = &writer.events[i]
		}
	}
	if anomalousEvent == nil || anomalousEvent.TrackID != "eval-before" || anomalousEvent.ZoneVersionID == nil || *anomalousEvent.ZoneVersionID != zv1ID {
		t.Errorf("unexpected anomalous event: %+v", anomalousEvent)
	}
}

// Requirement: U2-14-09
// Observations inside an active zone must be evaluated strictly against that zone's
// baseline and must not fall back to the whole-camera baseline when no zone baseline exists.
func TestU2_14_09_ZoneObservationDoesNotFallbackToCameraBaseline(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Stockholm")
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	local := obsTime.In(loc)

	zoneAVerID := "00000000-0000-0000-0000-0000000000a2"
	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{
			{
				ZoneVersionID: zoneAVerID,
				ZoneID:        "zone-a",
				VersionNumber: 1,
				Polygon: []geometry.Position{
					{X: 0.0, Y: 0.0}, {X: 0.5, Y: 0.0}, {X: 0.5, Y: 0.5}, {X: 0.0, Y: 0.5},
				},
				ValidFrom: now.AddDate(0, -1, 0),
			},
		},
	}

	// Only whole-camera baseline exists (P95 = 2.0); no baseline exists for Zone A.
	if _, err := writer.WriteBaseline(context.Background(), domain.BaselineRecord{
		CameraID:      "00000000-0000-0000-0000-0000000000c1",
		ChannelID:     "1",
		ZoneVersionID: nil,
		ObjectType:    "car",
		EventTypeID:   fastMovementEventTypeID,
		MetricName:    "top_speed",
		Unit:          "normalised_image_units_per_s",
		Weekday:       ISOWeekday(local),
		TimeSlot:      TimeSlot(local),
		Timezone:      "Europe/Stockholm",
		BufferMinutes: 60,
		Statistics:    domain.BaselineStatistics{Avg: 1.0, P50: 1.0, P95: 2.0, P99: 3.0, Min: 0.5, Max: 4.0},
		ValidFrom:     now.AddDate(0, -1, 0),
	}); err != nil {
		t.Fatalf("seed whole-camera baseline: %v", err)
	}

	reader := &mockReader{
		velocities: []repository.TrackVelocity{
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "car-inside-untrained-zone",
				Velocity:   5.0,
				Position:   &repository.Position{X: 0.25, Y: 0.25}, // Inside Zone A
				Time:       obsTime,
			},
		},
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents failed: %v", err)
	}
	if writer.zoneQueryCount != 1 {
		t.Errorf("EvaluateEvents queried zones %d times for 1 channel with distinct timestamps, want 1", writer.zoneQueryCount)
	}
	if len(writer.anomalies) != 0 {
		t.Errorf("expected 0 anomalies when zone baseline is missing (must not fall back to camera baseline), got %d", len(writer.anomalies))
	}
}

// Requirement: U2-14-09
// Zone lookup database errors must propagate rather than silently falling back to camera baselines.
func TestU2_14_09_ZoneLookupErrorPropagates(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	reader := &mockReader{
		velocities: []repository.TrackVelocity{
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "car-err",
				Velocity:   5.0,
				Position:   &repository.Position{X: 0.25, Y: 0.25},
				Time:       obsTime,
			},
		},
		velHistory: []repository.TrackVelocity{
			{
				ChannelID:  "1",
				ObjectType: "car",
				TrackID:    "car-hist-err",
				Velocity:   5.0,
				Position:   &repository.Position{X: 0.25, Y: 0.25},
				Time:       now.AddDate(0, 0, -7),
			},
		},
	}
	writer := &mockWriter{activeZoneErr: context.DeadlineExceeded}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{FastMovementRule{}}

	if err := proc.EvaluateEvents(context.Background()); err == nil {
		t.Errorf("EvaluateEvents succeeded on zone lookup error, want propagated error")
	}
	if err := proc.RecalculateBaselines(context.Background()); err == nil {
		t.Errorf("RecalculateBaselines succeeded on zone lookup error, want propagated error")
	}
}
