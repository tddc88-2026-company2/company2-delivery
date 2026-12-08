package processor

import (
	"math"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// The score of an anomaly says how far above normal its value is, so the
// dashboard can show a severity: below 0.75 is Low, below 1 Medium and
// 1 High. The distance to the applied threshold is measured in units of the
// baseline's own spread above P50, and at least in units of a minimum scale so
// that a baseline with hardly any spread does not make everything High.
const (
	// minRelativeScale is the minimum scale of a continuous measure, as a
	// share of the threshold.
	minRelativeScale = 0.25
	// minCountScale is the minimum scale of a count: with the threshold 1, the
	// counts 2, 3 and 4 are Low, Medium and High.
	minCountScale = 3.0
	// maxAngularDeviation is the largest deviation from a direction, in degrees.
	maxAngularDeviation = 180.0
	// directionScaleShare is the share of the way from the threshold to
	// maxAngularDeviation that is one scale, so High is reachable below it.
	directionScaleShare = 0.8
	// minDirectionScale is the smallest scale of a deviation, in degrees, for
	// a threshold close to maxAngularDeviation.
	minDirectionScale = 1.0
)

// continuousScore is the score of a measure such as a duration, speed or
// acceleration. A nil baseline means that the threshold is a user's own limit.
func continuousScore(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return scoreAbove(value, threshold, baselineScale(threshold, minRelativeScale*threshold, baseline))
}

// countScore is the score of a number of objects or tracks. A nil baseline
// means that the threshold is a user's own limit.
func countScore(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return scoreAbove(value, threshold, baselineScale(threshold, minCountScale, baseline))
}

// directionScore is the score of an angular deviation, which cannot be more
// than 180 degrees.
func directionScore(deviation, threshold float64) float64 {
	return scoreAbove(deviation, threshold,
		math.Max(directionScaleShare*(maxAngularDeviation-threshold), minDirectionScale))
}

// baselineScale is the distance from the baseline's P50 to the threshold, at
// least minScale. Without a usable P50 it is minScale.
func baselineScale(threshold, minScale float64, baseline *domain.BaselineStatistics) float64 {
	if baseline == nil || math.IsNaN(baseline.P50) || math.IsInf(baseline.P50, 0) {
		return minScale
	}
	return math.Max(threshold-baseline.P50, minScale)
}

// scoreAbove scores a value in 0.5..1 by how many scales it is above the
// threshold: 0.5 at the threshold or below it, 1 from one scale above it. A
// value or threshold that is not a number scores 0.5, since nothing is above
// it. Without a scale, such as at the threshold 0, any value above the threshold
// scores 1.
func scoreAbove(value, threshold, scale float64) float64 {
	if !(value > threshold) {
		return 0.5
	}
	excess := (value - threshold) / scale
	// A NaN excess, from a missing scale, is as far above as can be said.
	if !(scale > 0) || !(excess < 1) {
		return 1
	}
	return 0.5 + 0.5*excess
}
