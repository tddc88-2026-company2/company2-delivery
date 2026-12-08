package processor

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// DwellRule flags tracks whose observed duration exceeds the learned
// P99 percentile for their context across all object classes (U2-05-02,
// U2-05-04). It reads track_features.duration and writes the
// stationary_duration baseline. It is not a default rule: dwell is measured
// only inside configured zones (ZoneDwellRule, U2-05-07). Tests use it as the
// simplest rule through the processor's shared evaluation.
type DwellRule struct{}

// Name implements Rule.
func (DwellRule) Name() string { return "dwell" }

// RuleVersion implements Rule.
func (DwellRule) RuleVersion() string { return "v1" }

// MetricName implements Rule. The stored metric is the observed track duration in seconds.
func (DwellRule) MetricName() string { return "stationary_duration" }

// Unit implements Rule.
func (DwellRule) Unit() string { return "seconds" }

// EventTypeID implements Rule: every dwell baseline and event is "loitering".
func (DwellRule) EventTypeID(string) int16 { return 1 }

// Observations implements Rule. A track's interval ends at the record time and
// started one duration earlier.
func (DwellRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	durations, err := reader.QueryTrackDurations(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	out := make([]Observation, 0, len(durations))
	for _, d := range durations {
		out = append(out, Observation{
			ChannelID:  d.ChannelID,
			ObjectType: d.ObjectType,
			TrackID:    d.TrackID,
			Value:      d.Duration,
			Start:      d.Time.Add(-time.Duration(d.Duration * float64(time.Second))),
			Time:       d.Time,
		})
	}
	return out, nil
}

// ColdStart implements Rule with class-appropriate demo defaults. Every class
// isVehicleClass accepts gets the vehicle values, so ColdStart and ThresholdFor
// agree on which classes are vehicles.
func (DwellRule) ColdStart(objectType string) domain.BaselineStatistics {
	avg, p95, p99 := 7.5, 20.0, 35.0
	if isVehicleClass(objectType) {
		avg, p95, p99 = 45.0, 120.0, 300.0
	}
	return domain.BaselineStatistics{Avg: avg, P50: avg * 0.7, P95: p95, P99: p99, Min: 1.0, Max: p99 * 1.2}
}

// ThresholdFor implements Rule using P99 across all classes without hardcoded floors.
func (DwellRule) ThresholdFor(objectType string, stats domain.BaselineStatistics) (float64, string, bool) {
	switch {
	case normalizedClass(objectType) == "human":
		return stats.P99, "significant_dwell_time", true
	case isVehicleClass(objectType):
		return stats.P99, "unusual_stationary_vehicle", true
	default:
		return stats.P99, "unusually_long_duration", true
	}
}

// Score implements Rule: how far the value is above the threshold.
func (DwellRule) Score(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return continuousScore(value, threshold, baseline)
}

// Explain implements Rule. The text states how long the track was observed and which threshold applied.
func (DwellRule) Explain(objectType string, value, threshold float64, stats domain.BaselineStatistics, slot int16) string {
	return fmt.Sprintf(
		"%s track observed for %.1fs; threshold was %.1fs (p95=%.1fs, p99=%.1fs) for slot %d.",
		strings.Title(objectType), value, threshold, stats.P95, stats.P99, slot, //nolint:staticcheck
	)
}

// EventAttributes implements Rule.
func (DwellRule) EventAttributes(obs Observation) map[string]any {
	return map[string]any{
		"observed_duration": obs.Value,
		"object_type":       obs.ObjectType,
	}
}
