package processor

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// unusualDirectionEventTypeID is the unusual_direction row seeded in migration 000022.
const unusualDirectionEventTypeID int16 = 16

// directionUnit is the unit of every direction and angular deviation the rule stores.
const directionUnit = "degrees"

// DefaultMinDirectionResultantLength is the default direction-dominance guard
// (DIRECTION_MIN_RESULTANT_LENGTH): the smallest mean resultant length of the
// historical directions at which a context has a usual direction. Below it
// the directions are so spread out, as in a corridor used both ways, that the
// circular mean is decided by a few samples or by rounding, and the baseline
// is unsuitable for anomaly assessment.
// Requirement: U2-10-08
const DefaultMinDirectionResultantLength = 0.2

// UnusualDirectionRule identifies an unusual direction of travel when the
// direction at peak velocity from Team 1's velocity_of_object micro-event
// deviates from the historical mean direction by more than the 99th percentile
// of the historical deviations, for the same camera, channel, zone, object
// class, ISO weekday and time slot.
//
// A direction is an angle in degrees in [0, 360), measured in image
// coordinates: 0 is to the right and 90 is downwards, because Part 1's y axis
// points down. The baseline holds the circular mean direction and the
// quantiles of the angular deviations from it, so the rule implements
// BaselineModel. A context whose historical directions have no usual
// direction (MinResultantLength) is recorded but not evaluated.
// Requirement: U2-10-01, U2-10-02, U2-10-03, U2-10-04, U2-10-05, U2-10-06, U2-10-07, U2-10-08
type UnusualDirectionRule struct {
	// MinResultantLength is the configured direction-dominance guard, in
	// (0, 1]. Zero uses DefaultMinDirectionResultantLength.
	MinResultantLength float64
}

// SetDirectionDominance sets the direction-dominance guard of the unusual
// direction rule (DIRECTION_MIN_RESULTANT_LENGTH). A value outside (0, 1]
// keeps the current guard.
// Requirement: U2-10-08
func (p *Processor) SetDirectionDominance(minResultantLength float64) {
	if !(minResultantLength > 0 && minResultantLength <= 1) {
		return
	}
	for i, rule := range p.rules {
		if _, ok := rule.(UnusualDirectionRule); ok {
			p.rules[i] = UnusualDirectionRule{MinResultantLength: minResultantLength}
		}
	}
}

// minResultantLength returns the configured guard or the default.
func (r UnusualDirectionRule) minResultantLength() float64 {
	if r.MinResultantLength > 0 {
		return r.MinResultantLength
	}
	return DefaultMinDirectionResultantLength
}

// Name implements Rule.
func (UnusualDirectionRule) Name() string { return "unusual_direction" }

// RuleVersion implements Rule.
func (UnusualDirectionRule) RuleVersion() string { return "v1" }

// MetricName implements Rule. The observed metric is the direction at peak velocity.
func (UnusualDirectionRule) MetricName() string { return "direction_of_travel" }

// Unit implements Rule.
func (UnusualDirectionRule) Unit() string { return directionUnit }

// EventTypeID implements Rule: every direction baseline and event uses unusual_direction.
func (UnusualDirectionRule) EventTypeID(string) int16 { return unusualDirectionEventTypeID }

// Observations implements Rule. The value of an observation is the direction
// at peak velocity. An event without a usable direction vector is dropped, so
// it neither trains the baseline nor raises an anomaly.
// Requirement: U2-10-01
func (UnusualDirectionRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	velocities, err := reader.QueryVelocities(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	out := make([]Observation, 0, len(velocities))
	for _, v := range velocities {
		if strings.TrimSpace(v.TrackID) == "" || v.VelocityX == nil || v.VelocityY == nil {
			continue
		}
		direction, ok := directionOf(*v.VelocityX, *v.VelocityY)
		if !ok {
			continue
		}
		out = append(out, Observation{
			ChannelID:  v.ChannelID,
			ObjectType: v.ObjectType,
			TrackID:    v.TrackID,
			Value:      direction,
			Start:      v.Time,
			Time:       v.Time,
			// Zones use the bounding-box ground point, like every movement rule;
			// attributes["position"] stays the centre for display.
			Position: fastMovementZonePosition(v),
			Metrics: []domain.EventMetric{{
				Name: UnusualDirectionRule{}.MetricName(), Value: direction, Unit: directionUnit,
			}},
			Attributes: fastMovementAttributes(v),
		})
	}
	return out, nil
}

// Statistics implements BaselineModel. It stores the circular mean of the
// historical directions, how concentrated they are around it, and describes
// the angular deviations from that mean.
// Requirement: U2-10-02, U2-10-03
func (UnusualDirectionRule) Statistics(directions []float64) domain.BaselineStatistics {
	meanDirection, resultantLength := circularMean(directions)
	deviations := make([]float64, len(directions))
	for i, d := range directions {
		deviations[i] = angularDeviation(d, meanDirection)
	}
	stats := percentileStatistics(deviations)
	stats.MeanDirection = &meanDirection
	stats.ResultantLength = &resultantLength
	return stats
}

// ColdStart implements Rule. Without history no direction is known to be
// usual: the stub has the resultant length 0, so nothing is evaluated against
// it, and its threshold is the largest possible deviation.
func (UnusualDirectionRule) ColdStart(string) domain.BaselineStatistics {
	meanDirection, resultantLength := 0.0, 0.0
	return domain.BaselineStatistics{
		Avg: 90, P50: 90, P95: 180, P99: 180, Min: 0, Max: 180,
		MeanDirection: &meanDirection, ResultantLength: &resultantLength,
	}
}

// ThresholdFor implements Rule. Every class triggers strictly above the P99 of
// its historical angular deviations. ok is false when the baseline has no
// usual direction to deviate from: the mean direction is missing, or the
// historical directions are too spread out for it to mean anything: the
// baseline does not meet the direction-dominance guard and is unsuitable for
// anomaly assessment, so no incoming direction is evaluated against it.
//
// A baseline whose P99 is 0 is unsuitable too. It comes from too little
// history, such as a single track: its resultant length is 1, so it passes
// the guard, but every other direction would deviate from it and be
// identified. The minimum amount of history (U2-14-10) is the full fix.
// Requirement: U2-10-05, U2-10-08
func (r UnusualDirectionRule) ThresholdFor(_ string, stats domain.BaselineStatistics) (float64, string, bool) {
	if stats.MeanDirection == nil || stats.ResultantLength == nil || *stats.ResultantLength < r.minResultantLength() {
		return 0, "", false
	}
	if !(stats.P99 > 0) { // also rejects NaN
		return 0, "", false
	}
	return stats.P99, "unusual_direction", true
}

// Measure implements BaselineModel. It replaces the observed direction with
// its angular deviation from the baseline's mean direction and stores what the
// decision was based on beside the event.
// Requirement: U2-10-04, U2-10-07
func (UnusualDirectionRule) Measure(obs Observation, stats domain.BaselineStatistics, threshold float64) Observation {
	if stats.MeanDirection == nil {
		return obs
	}
	direction, meanDirection := obs.Value, *stats.MeanDirection
	deviation := angularDeviation(direction, meanDirection)

	attributes := maps.Clone(obs.Attributes)
	if attributes == nil {
		attributes = map[string]any{}
	}
	attributes["direction"] = direction
	attributes["mean_direction"] = meanDirection
	attributes["angular_deviation"] = deviation
	attributes["angular_deviation_threshold"] = threshold

	obs.Value = deviation
	obs.Attributes = attributes
	obs.Metrics = append(slices.Clone(obs.Metrics),
		domain.EventMetric{Name: "mean_direction", Value: meanDirection, Unit: directionUnit},
		domain.EventMetric{Name: "angular_deviation", Value: deviation, Unit: directionUnit},
		domain.EventMetric{Name: "angular_deviation_threshold", Value: threshold, Unit: directionUnit},
	)
	return obs
}

// Score implements Rule: how far the deviation is above the threshold.
func (UnusualDirectionRule) Score(value, threshold float64, _ *domain.BaselineStatistics) float64 {
	return directionScore(value, threshold)
}

// Explain implements Rule. The value is the angular deviation from the mean direction.
func (UnusualDirectionRule) Explain(objectType string, value, threshold float64, stats domain.BaselineStatistics, slot int16) string {
	meanDirection := 0.0
	if stats.MeanDirection != nil {
		meanDirection = *stats.MeanDirection
	}
	return fmt.Sprintf(
		"%s track travelled %.1f° from the usual direction %.1f°; threshold was %.1f° (p99) for slot %d.",
		capitalizeClassLabel(objectType), value, meanDirection, threshold, slot,
	)
}

// EventAttributes implements Rule. An event that was compared with a baseline
// already carries its direction from Measure; an event without a baseline
// still stores the direction it was observed with.
// Requirement: U2-10-07
func (UnusualDirectionRule) EventAttributes(obs Observation) map[string]any {
	attributes := map[string]any{
		"direction":   obs.Value,
		"object_type": obs.ObjectType,
	}
	maps.Copy(attributes, obs.Attributes)
	return attributes
}

// directionOf returns the direction of the vector (x, y) in degrees in
// [0, 360). ok is false when the vector has no direction: it is zero or not finite.
func directionOf(x, y float64) (direction float64, ok bool) {
	if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) || (x == 0 && y == 0) {
		return 0, false
	}
	return normalizeDegrees(math.Atan2(y, x) * 180 / math.Pi), true
}

// normalizeDegrees maps an angle in degrees to [0, 360).
func normalizeDegrees(degrees float64) float64 {
	degrees = math.Mod(degrees, 360)
	if degrees < 0 {
		degrees += 360
	}
	if degrees >= 360 { // a tiny negative angle rounds up to exactly 360
		return 0
	}
	return degrees
}

// circularMean returns the mean direction of directions in degrees in
// [0, 360): the direction of the sum of their unit vectors. Unlike the
// arithmetic mean it is correct across the 0/360 boundary, so 350 and 10 give
// 0 and not 180.
//
// resultantLength is the length of that sum divided by the number of
// directions, from 0 to 1. It is 1 when all directions are the same and near 0
// when they cancel each other out. The mean direction is then arbitrary: it
// follows rounding errors and can turn by 90 degrees with one more sample, so
// the caller must not treat it as a usual direction.
// Requirement: U2-10-02
func circularMean(directions []float64) (meanDirection, resultantLength float64) {
	if len(directions) == 0 {
		return 0, 0
	}
	var sumSin, sumCos float64
	for _, d := range directions {
		radians := d * math.Pi / 180
		sumSin += math.Sin(radians)
		sumCos += math.Cos(radians)
	}
	meanDirection = normalizeDegrees(math.Atan2(sumSin, sumCos) * 180 / math.Pi)
	resultantLength = math.Hypot(sumSin, sumCos) / float64(len(directions))
	return meanDirection, resultantLength
}

// angularDeviation returns the smallest angle between two directions in
// degrees, in [0, 180].
// Requirement: U2-10-04
func angularDeviation(a, b float64) float64 {
	d := math.Mod(math.Abs(a-b), 360)
	if d > 180 {
		d = 360 - d
	}
	return d
}
