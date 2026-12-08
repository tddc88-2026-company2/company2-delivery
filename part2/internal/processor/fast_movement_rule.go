package processor

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// fastMovementEventTypeID is the fast_movement row seeded in migration 000008.
const fastMovementEventTypeID int16 = 7

// FastMovementRule flags fast movement when a tracked object's episode top speed
// from Team 1's velocity_of_object micro-event exceeds the historical P95 for
// the same camera, channel, object class, ISO weekday, and time slot. Every
// class Part 1 sends trains its own baseline and is evaluated against it;
// configured spatial zones are resolved via bounding-box ground point
// (U2-14-09), while peak centre coordinates are stored on each event.
// Requirement: U2-13-02, U2-13-03, U2-13-04
type FastMovementRule struct{}

// Name implements Rule.
func (FastMovementRule) Name() string { return "fast_movement" }

// RuleVersion implements Rule.
func (FastMovementRule) RuleVersion() string { return "v1" }

// MetricName implements Rule. The stored metric is the episode peak speed.
func (FastMovementRule) MetricName() string { return "top_speed" }

// Unit implements Rule. Speed is measured in normalised image dimensions per second.
func (FastMovementRule) Unit() string { return "normalised_image_units_per_s" }

// EventTypeID implements Rule: every fast movement baseline and event uses fast_movement.
func (FastMovementRule) EventTypeID(string) int16 { return fastMovementEventTypeID }

// Observations implements Rule. Non-positive speeds are dropped so invalid
// values neither train the baseline nor raise an anomaly.
// Requirement: U2-13-02
func (FastMovementRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	velocities, err := reader.QueryVelocities(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	out := make([]Observation, 0, len(velocities))
	for _, v := range velocities {
		if v.Velocity <= 0 || strings.TrimSpace(v.TrackID) == "" {
			continue
		}
		out = append(out, Observation{
			ChannelID:  v.ChannelID,
			ObjectType: v.ObjectType,
			TrackID:    v.TrackID,
			Value:      v.Velocity,
			Start:      v.Time,
			Time:       v.Time,
			Position:   fastMovementZonePosition(v),
			Metrics:    fastMovementMetrics(v),
			Attributes: fastMovementAttributes(v),
		})
	}
	return out, nil
}

// fastMovementMetrics builds event_metrics rows persisted beside the event.
func fastMovementMetrics(v repository.TrackVelocity) []domain.EventMetric {
	return []domain.EventMetric{{
		Name:  FastMovementRule{}.MetricName(),
		Value: v.Velocity,
		Unit:  FastMovementRule{}.Unit(),
	}}
}

// fastMovementPosition returns Part 1's reported peak-speed centre, falling
// back to the peak frame bounding-box centre when position_1_* was omitted.
func fastMovementPosition(v repository.TrackVelocity) *repository.Position {
	if v.Position != nil {
		return v.Position
	}
	if b := v.BoundingBox; b != nil {
		return &repository.Position{
			X: (b.Left + b.Right) / 2,
			Y: (b.Top + b.Bottom) / 2,
		}
	}
	return nil
}

// fastMovementZonePosition returns the bounding-box ground point (bottom centre)
// for zone membership, falling back to Part 1's position_1_* when no
// bounding box was stored.
func fastMovementZonePosition(v repository.TrackVelocity) *geometry.Position {
	if gp := boundingBoxGroundPoint(v.BoundingBox); gp != nil {
		return gp
	}
	if v.Position != nil {
		return &geometry.Position{X: v.Position.X, Y: v.Position.Y}
	}
	return nil
}

// fastMovementAttributes collects event details stored in events.attributes.
func fastMovementAttributes(v repository.TrackVelocity) map[string]any {
	attributes := map[string]any{}
	if v.EventID != "" {
		attributes["velocity_event_id"] = v.EventID
	}
	if v.VelocityX != nil && v.VelocityY != nil {
		attributes["velocity_x"] = *v.VelocityX
		attributes["velocity_y"] = *v.VelocityY
	}
	if pos := fastMovementPosition(v); pos != nil {
		attributes["position"] = map[string]any{"x": pos.X, "y": pos.Y}
	}
	if v.ClassScore != nil {
		attributes["class_score"] = *v.ClassScore
	}
	if b := v.BoundingBox; b != nil {
		attributes["bounding_box"] = map[string]any{
			"top": b.Top, "bottom": b.Bottom, "left": b.Left, "right": b.Right,
		}
	}
	return attributes
}

// ColdStart implements Rule with demo-only defaults when no history exists.
// Humans use speeds calibrated to normalised Axis camera recordings
// (normal walking ~0.20-0.42 image units/s, fast movement ~0.50-0.66+);
// vehicle classes retain higher defaults so staging traffic is not flagged.
func (FastMovementRule) ColdStart(objectType string) domain.BaselineStatistics {
	if isVehicleClass(objectType) {
		return domain.BaselineStatistics{Avg: 0.5, P50: 0.45, P95: 1.5, P99: 2.5, Min: 0.2, Max: 3.0}
	}
	return domain.BaselineStatistics{Avg: 0.28, P50: 0.26, P95: 0.45, P99: 0.60, Min: 0.20, Max: 0.80}
}

// ThresholdFor implements Rule. Every class triggers strictly above its P95.
// Requirement: U2-13-02, U2-13-03
func (FastMovementRule) ThresholdFor(_ string, stats domain.BaselineStatistics) (float64, string, bool) {
	return stats.P95, "fast_movement", true
}

// Score implements Rule: how far the value is above the threshold.
func (FastMovementRule) Score(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return continuousScore(value, threshold, baseline)
}

func capitalizeClassLabel(s string) string {
	if s == "" || s == "unknown" {
		return "Object"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Explain implements Rule.
func (FastMovementRule) Explain(objectType string, value, threshold float64, _ domain.BaselineStatistics, slot int16) string {
	return fmt.Sprintf(
		"%s track reached top speed %.2f image units/s; threshold was %.2f (p95) for slot %d.",
		capitalizeClassLabel(objectType), value, threshold, slot,
	)
}

// EventAttributes implements Rule.
// Requirement: U2-13-04
func (FastMovementRule) EventAttributes(obs Observation) map[string]any {
	attributes := map[string]any{
		"top_speed":   obs.Value,
		"object_type": obs.ObjectType,
	}
	maps.Copy(attributes, obs.Attributes)
	return attributes
}
