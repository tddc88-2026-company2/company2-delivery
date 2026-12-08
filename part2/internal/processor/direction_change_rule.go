package processor

import (
	"context"
	"fmt"
	"maps"
	"math"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// suddenDirectionChangeEventTypeID is the sudden_direction_change row seeded in migration 000015.
const suddenDirectionChangeEventTypeID int16 = 11

// DirectionChangeRule identifies an unusual sudden change of direction when a
// tracked object's lateral jerk from Team 1's sharp_turn micro-event exceeds the
// historical P95 for the same camera, channel, object class, ISO weekday, and time slot.
// Requirement: U2-17-01, U2-17-02, U2-17-03, U2-17-04, U2-17-05
type DirectionChangeRule struct{}

// Name implements Rule.
func (DirectionChangeRule) Name() string { return "direction_change" }

// RuleVersion implements Rule.
func (DirectionChangeRule) RuleVersion() string { return "v1" }

// MetricName implements Rule. The stored metric is lateral jerk.
func (DirectionChangeRule) MetricName() string { return "lateral_jerk" }

// Unit implements Rule. Lateral jerk is measured in normalized image units per s³.
func (DirectionChangeRule) Unit() string { return "normalised_image_units_per_s3" }

// EventTypeID implements Rule: every sudden direction change baseline and event uses sudden_direction_change (id 11).
func (DirectionChangeRule) EventTypeID(string) int16 { return suddenDirectionChangeEventTypeID }

// Observations implements Rule. Queries sharp_turn events and emits an observation per turn.
// Non-positive lateral jerk values are dropped.
// Requirement: U2-17-01
func (DirectionChangeRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	turns, err := reader.QuerySharpTurns(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	out := make([]Observation, 0, len(turns))
	for _, t := range turns {
		if t.LateralJerk <= 0 || math.IsNaN(t.LateralJerk) {
			continue
		}
		metrics := []domain.EventMetric{
			{Name: DirectionChangeRule{}.MetricName(), Value: t.LateralJerk, Unit: DirectionChangeRule{}.Unit()},
		}
		if t.TotalAngularChange != nil {
			metrics = append(metrics, domain.EventMetric{
				Name:  "total_angular_change",
				Value: *t.TotalAngularChange,
				Unit:  "degrees",
			})
		}
		if t.LateralAcceleration != nil {
			metrics = append(metrics, domain.EventMetric{
				Name:  "lateral_acceleration",
				Value: *t.LateralAcceleration,
				Unit:  "normalised_image_units_per_s2",
			})
		}
		attributes := map[string]any{
			"source_event_id": t.EventID,
		}
		if t.TotalAngularChange != nil {
			attributes["total_angular_change"] = *t.TotalAngularChange
		}
		if t.AngularChange != 0 {
			attributes["angular_change"] = t.AngularChange
		}
		if t.LateralAcceleration != nil {
			attributes["lateral_acceleration"] = *t.LateralAcceleration
		}
		addBoundingBoxAttributes(attributes, t.BoundingBox)
		out = append(out, Observation{
			ChannelID:  t.ChannelID,
			ObjectType: t.ObjectType,
			TrackID:    t.TrackID,
			Value:      t.LateralJerk,
			Start:      t.Time,
			Time:       t.Time,
			Position:   boundingBoxGroundPoint(t.BoundingBox),
			Metrics:    metrics,
			Attributes: attributes,
		})
	}
	return out, nil
}

// ColdStart implements Rule with demo-only defaults when no history exists.
func (DirectionChangeRule) ColdStart(string) domain.BaselineStatistics {
	return domain.BaselineStatistics{Avg: 0.8, P50: 0.6, P95: 1.8, P99: 2.8, Min: 0.1, Max: 4.0}
}

// ThresholdFor implements Rule. Triggers when lateral jerk exceeds the historical P95.
// Requirement: U2-17-02, U2-17-03
func (DirectionChangeRule) ThresholdFor(_ string, stats domain.BaselineStatistics) (float64, string, bool) {
	return stats.P95, "sudden_direction_change", true
}

// Score implements Rule: how far the value is above the threshold.
func (DirectionChangeRule) Score(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return continuousScore(value, threshold, baseline)
}

// Explain implements Rule.
func (DirectionChangeRule) Explain(objectType string, value, threshold float64, _ domain.BaselineStatistics, slot int16) string {
	return fmt.Sprintf(
		"%s track made a sharp turn with lateral jerk %.2f image units/s³; threshold was %.2f (P95) for slot %d.",
		capitalizeClassLabel(objectType), value, threshold, slot,
	)
}

// EventAttributes implements Rule.
// Requirement: U2-17-05
func (DirectionChangeRule) EventAttributes(obs Observation) map[string]any {
	attributes := map[string]any{
		"lateral_jerk": obs.Value,
		"object_type":  obs.ObjectType,
	}
	maps.Copy(attributes, obs.Attributes)
	return attributes
}
