package processor

import (
	"context"
	"fmt"
	"maps"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// suddenMovementEventTypeID is the sudden_movement row seeded in migration 000011.
const suddenMovementEventTypeID int16 = 9

// SuddenMovementRule identifies sudden movement when a tracked object's positive
// acceleration exceeds the P95 of historical positive accelerations for the same
// camera, class, weekday and time slot. Every class Part 1 sends gets a baseline
// and is evaluated against it. Braking is left out of the baseline; it trains the
// collision baseline (CollisionBrakingRule) instead.
// Requirement: U2-16-01, U2-16-02, U2-16-03, U2-16-04
type SuddenMovementRule struct{}

// Name implements Rule.
func (SuddenMovementRule) Name() string { return "sudden_movement" }

// RuleVersion implements Rule.
func (SuddenMovementRule) RuleVersion() string { return "v1" }

// MetricName implements Rule. The stored metric is the positive acceleration of one event.
func (SuddenMovementRule) MetricName() string { return "positive_acceleration" }

// Unit implements Rule. The value is relative to the image, not metres.
func (SuddenMovementRule) Unit() string { return "normalised_image_units_per_s2" }

// EventTypeID implements Rule: every sudden movement baseline and event uses sudden_movement.
func (SuddenMovementRule) EventTypeID(string) int16 { return suddenMovementEventTypeID }

// Observations implements Rule. Filtering here keeps braking out of both the
// baseline and the comparison, because the processor reads both through this method.
// Requirement: U2-16-01
func (SuddenMovementRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	accelerations, err := reader.QueryAccelerations(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	out := make([]Observation, 0, len(accelerations))
	for _, a := range accelerations {
		if a.Acceleration <= 0 {
			continue
		}
		out = append(out, Observation{
			ChannelID:  a.ChannelID,
			ObjectType: a.ObjectType,
			TrackID:    a.TrackID,
			Value:      a.Acceleration,
			Start:      a.Time,
			Time:       a.Time,
			Position:   boundingBoxGroundPoint(a.BoundingBox),
			Metrics:    suddenMovementMetrics(a),
			Attributes: suddenMovementAttributes(a),
		})
	}
	return out, nil
}

// suddenMovementMetrics returns the values stored in event_metrics. Part 3 shows
// every row to the operator, so only values an operator can read belong here.
func suddenMovementMetrics(a repository.TrackAcceleration) []domain.EventMetric {
	metrics := []domain.EventMetric{{
		Name: "positive_acceleration", Value: a.Acceleration, Unit: "normalised_image_units_per_s2",
	}}
	if a.Speed != nil {
		metrics = append(metrics, domain.EventMetric{
			Name: "speed", Value: *a.Speed, Unit: "normalised_image_units_per_s",
		})
	}
	return metrics
}

// suddenMovementAttributes returns the details stored on the event row. Position
// is the centre of the bounding box, under the same key as the bag rules.
func suddenMovementAttributes(a repository.TrackAcceleration) map[string]any {
	attributes := map[string]any{}
	if a.EventID != "" {
		attributes["acceleration_event_id"] = a.EventID
	}
	if a.ClassScore != nil {
		attributes["class_score"] = *a.ClassScore
	}
	addBoundingBoxAttributes(attributes, a.BoundingBox)
	return attributes
}

// ColdStart implements Rule with demo defaults that are not measured. P95 0.13
// is on Part 1's feet-point scale, where real dashes in the recorded
// clips give 0.13-0.16; the other values are the earlier stub's shape
// scaled to that P95.
func (SuddenMovementRule) ColdStart(string) domain.BaselineStatistics {
	return domain.BaselineStatistics{Avg: 0.065, P50: 0.05, P95: 0.13, P99: 0.17, Min: 0.04, Max: 0.22}
}

// ThresholdFor implements Rule. Every class is evaluated against its own P95.
// Requirement: U2-16-02
func (SuddenMovementRule) ThresholdFor(_ string, stats domain.BaselineStatistics) (float64, string, bool) {
	return stats.P95, "sudden_movement", true
}

// Score implements Rule: how far the value is above the threshold.
func (SuddenMovementRule) Score(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return continuousScore(value, threshold, baseline)
}

// Explain implements Rule. The text states the observed value and the threshold that applied.
func (SuddenMovementRule) Explain(objectType string, value, threshold float64, _ domain.BaselineStatistics, slot int16) string {
	return fmt.Sprintf(
		"%s track accelerated at %.2f image units/s²; threshold was %.2f (p95) for slot %d.",
		capitalizeClassLabel(objectType), value, threshold, slot,
	)
}

// EventAttributes implements Rule.
func (SuddenMovementRule) EventAttributes(obs Observation) map[string]any {
	attributes := map[string]any{
		"positive_acceleration": obs.Value,
		"object_type":           obs.ObjectType,
	}
	maps.Copy(attributes, obs.Attributes)
	return attributes
}
