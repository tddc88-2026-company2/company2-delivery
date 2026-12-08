package processor

import (
	"context"
	"fmt"
	"math"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// suspectedCollisionEventTypeID is the suspected_collision event type seeded in migration 000009.
const suspectedCollisionEventTypeID int16 = 8

// CollisionBrakingRule trains the baseline that a suspected collision between two
// tracks is compared with: the P99 of |acceleration| over the braking (negative)
// acceleration_of_object events of Human and Car tracks, per camera, zone, class,
// weekday and time slot. It only trains: braking on its own is not a collision
// (T2-04 v2), so the processor never evaluates it in the Rule loop; runCollisions
// reads its baselines. Its own metric name keeps these baselines apart from the
// acceleration_magnitude baselines of the first collision rule, which counted
// every acceleration of a single track.
// Requirement: U2-04-05
type CollisionBrakingRule struct{}

// Name implements Rule.
func (CollisionBrakingRule) Name() string { return "collision_braking" }

// RuleVersion implements Rule.
func (CollisionBrakingRule) RuleVersion() string { return "v2" }

// MetricName implements Rule. The stored metric is |acceleration| of one braking event.
func (CollisionBrakingRule) MetricName() string { return "braking_magnitude" }

// Unit implements Rule. The value is relative to the image, not metres.
func (CollisionBrakingRule) Unit() string { return "normalised_image_units_per_s2" }

// EventTypeID implements Rule: braking baselines belong to "suspected_collision".
func (CollisionBrakingRule) EventTypeID(string) int16 { return suspectedCollisionEventTypeID }

// Observations implements Rule. Only braking by the classes a collision involves
// trains the baseline; Part 1 also sends acceleration_of_object for other classes
// in MICRO_EVENT_CLASSES, so the class check keeps only Human and Car.
// Requirement: U2-04-05
func (CollisionBrakingRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	accelerations, err := reader.QueryAccelerations(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	var out []Observation
	for _, a := range accelerations {
		if a.Acceleration >= 0 || !collisionClass(a.ObjectType) {
			continue
		}
		out = append(out, Observation{
			ChannelID:  a.ChannelID,
			ObjectType: a.ObjectType,
			TrackID:    a.TrackID,
			Value:      math.Abs(a.Acceleration),
			Start:      a.Time,
			Time:       a.Time,
			Position:   boundingBoxGroundPoint(a.BoundingBox),
		})
	}
	return out, nil
}

// collisionClass reports whether a class takes part in collisions: Human and Car (T2-04 v2).
func collisionClass(class string) bool {
	c := normalizedClass(class)
	return c == "human" || c == "car"
}

// trainOnly implements trainingOnlyRule.
func (CollisionBrakingRule) trainOnly() {}

// ColdStart implements Rule with demo defaults. Humans use braking measured
// on recorded Axis clips (braking at a meeting 0.27-0.29 image units/s²,
// Part 1 reports nothing below 0.21); vehicles keep the higher defaults.
func (CollisionBrakingRule) ColdStart(objectType string) domain.BaselineStatistics {
	if isVehicleClass(objectType) {
		return domain.BaselineStatistics{Avg: 1.5, P50: 1.2, P95: 3.0, P99: 4.0, Min: 1.0, Max: 5.0}
	}
	return domain.BaselineStatistics{Avg: 0.15, P50: 0.15, P95: 0.22, P99: 0.25, Min: 0.05, Max: 0.45}
}

// ThresholdFor implements Rule: braking above its own class's P99 suspects a collision.
func (CollisionBrakingRule) ThresholdFor(_ string, stats domain.BaselineStatistics) (float64, string, bool) {
	return stats.P99, "suspected_collision", true
}

// Score implements Rule: how far the value is above the threshold.
func (CollisionBrakingRule) Score(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return continuousScore(value, threshold, baseline)
}

// Explain implements Rule.
func (CollisionBrakingRule) Explain(class string, value, threshold float64, _ domain.BaselineStatistics, _ int16) string {
	return fmt.Sprintf("%s braking %.2f exceeded P99 (%.2f).", capitalizeClassLabel(class), value, threshold)
}

// EventAttributes implements Rule.
func (CollisionBrakingRule) EventAttributes(obs Observation) map[string]any {
	return map[string]any{"braking_magnitude": obs.Value, "object_type": obs.ObjectType}
}
