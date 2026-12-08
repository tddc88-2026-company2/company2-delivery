package processor

import (
	"context"
	"fmt"
	"maps"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// afterHoursLoiteringEventTypeID is the after_hours_loitering row seeded in migration 000019.
const afterHoursLoiteringEventTypeID int16 = 15

// AfterHoursLoiteringRule identifies after-hours loitering: the time a track spent
// in a zone outside the normal operating hours exceeds the P95 of historical
// after-hours dwell for that zone. Only zones are checked: time outside every zone,
// or on a camera without zones, gives nothing, as for dwell (U2-05-07). As in
// ZoneDwellRule, a zone's visits are never added up: the visit with the most time
// outside the operating hours counts. A visit is split by the operating hours:
// this rule measures only its time outside them, and ZoneDwellRule only its
// time inside them, so the same second is never judged by both.
// Open and Close are the operating hours as local clock times after midnight; a
// Close before Open crosses midnight. One set of hours applies to all zones.
// Requirement: U2-05-03, U2-12-01
type AfterHoursLoiteringRule struct {
	Open, Close time.Duration
	Loc         *time.Location
}

// SetOperatingHours registers the after-hours loitering rule with the operating
// hours [open, closeAt) in the processor's time zone, replacing an earlier one, and
// gives the zone dwell rule the same hours so that it measures only the time inside
// them.
// Requirement: U2-05-03, U2-12-01
func (p *Processor) SetOperatingHours(open, closeAt time.Duration) {
	hours := AfterHoursLoiteringRule{Open: open, Close: closeAt, Loc: p.loc}
	rules := make([]Rule, 0, len(p.rules)+1)
	for _, r := range p.rules {
		switch r.(type) {
		case AfterHoursLoiteringRule:
			continue
		case ZoneDwellRule:
			r = ZoneDwellRule{Hours: &hours}
		}
		rules = append(rules, r)
	}
	p.rules = append(rules, hours)
}

// Name implements Rule.
func (AfterHoursLoiteringRule) Name() string { return "after_hours_loitering" }

// RuleVersion implements Rule.
func (AfterHoursLoiteringRule) RuleVersion() string { return "v1" }

// MetricName implements Rule. The stored metric is the time outside the operating hours,
// named with those hours: a baseline learned with other hours does not match, so after a
// change no after-hours anomaly is recorded until the next scheduled recalculation.
// Requirement: U2-12-01, U2-14-18, U2-14-20
func (r AfterHoursLoiteringRule) MetricName() string {
	return "after_hours_dwell_duration_" + r.hours()
}

// Unit implements Rule.
func (AfterHoursLoiteringRule) Unit() string { return "seconds" }

// EventTypeID implements Rule: every baseline and event of this rule is after_hours_loitering.
func (AfterHoursLoiteringRule) EventTypeID(string) int16 { return afterHoursLoiteringEventTypeID }

// Observations implements Rule: one observation per track and visited zone, valued by
// its time outside the operating hours. A zone whose visits are all inside the
// operating hours is dropped, so it enters neither the baseline nor the comparison.
// Requirement: U2-12-01
func (r AfterHoursLoiteringRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	durations, err := reader.QueryTrackDurations(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	visits, err := zoneVisits(ctx, reader, durations, start, stop)
	if err != nil {
		return nil, err
	}
	var out []Observation
	for _, v := range visits {
		var best timeInterval
		var after time.Duration
		for _, iv := range v.intervals {
			if a := r.afterHours(iv.Start, iv.End); a > after {
				best, after = iv, a
			}
		}
		if after <= 0 {
			continue
		}
		out = append(out, Observation{
			ChannelID:  v.track.ChannelID,
			ObjectType: v.track.ObjectType,
			TrackID:    v.track.TrackID,
			Value:      after.Seconds(),
			Start:      best.Start,
			Time:       v.track.Time,
			ZoneID:     v.zoneID,
			Attributes: map[string]any{
				"zone_dwell_seconds": best.End.Sub(best.Start).Seconds(),
				"operating_hours":    r.hours(),
				"track_duration":     v.track.Duration,
			},
		})
	}
	return out, nil
}

// afterHours returns how much of [from, to) lies outside the operating hours. Each
// local day's opening and closing are built from the wall clock, so a night with a
// daylight-saving change counts its real length.
func (r AfterHoursLoiteringRule) afterHours(from, to time.Time) time.Duration {
	if !to.After(from) {
		return 0
	}
	clock := func(day time.Time, offset time.Duration) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), int(offset/time.Hour), int(offset%time.Hour/time.Minute), 0, 0, r.Loc)
	}
	var inside time.Duration
	first := from.In(r.Loc)
	for day := time.Date(first.Year(), first.Month(), first.Day()-1, 0, 0, 0, 0, r.Loc); !day.After(to); day = day.AddDate(0, 0, 1) {
		open, closeAt := clock(day, r.Open), clock(day, r.Close)
		if r.Close <= r.Open {
			closeAt = clock(day.AddDate(0, 0, 1), r.Close)
		}
		if a, b := maxTime(open, from), minTime(closeAt, to); b.After(a) {
			inside += b.Sub(a)
		}
	}
	return to.Sub(from) - inside
}

// hours formats the operating hours as configured, for example 08:00-17:00.
func (r AfterHoursLoiteringRule) hours() string {
	hm := func(d time.Duration) string {
		return fmt.Sprintf("%02d:%02d", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return hm(r.Open) + "-" + hm(r.Close)
}

// ColdStart implements Rule with demo defaults that are not measured.
func (AfterHoursLoiteringRule) ColdStart(string) domain.BaselineStatistics {
	return domain.BaselineStatistics{Avg: 60, P50: 45, P95: 300, P99: 600, Min: 1, Max: 720}
}

// ThresholdFor implements Rule. Every class is evaluated against its own P95.
// Requirement: U2-12-01
func (AfterHoursLoiteringRule) ThresholdFor(_ string, stats domain.BaselineStatistics) (float64, string, bool) {
	return stats.P95, "after_hours_loitering", true
}

// Score implements Rule: how far the value is above the threshold.
func (AfterHoursLoiteringRule) Score(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return continuousScore(value, threshold, baseline)
}

// Explain implements Rule. The text states the after-hours time, the operating hours and the threshold.
func (r AfterHoursLoiteringRule) Explain(objectType string, value, threshold float64, _ domain.BaselineStatistics, slot int16) string {
	return fmt.Sprintf(
		"%s track stayed %.1fs after hours (open %s); threshold was %.1fs (p95) for slot %d.",
		capitalizeClassLabel(objectType), value, r.hours(), threshold, slot,
	)
}

// EventAttributes implements Rule. The processor adds zone_id and zone_version_id; the
// anomaly row carries the threshold value.
// Requirement: U2-12-01
func (AfterHoursLoiteringRule) EventAttributes(obs Observation) map[string]any {
	attributes := map[string]any{
		"after_hours_dwell_seconds": obs.Value,
		"object_type":               obs.ObjectType,
	}
	maps.Copy(attributes, obs.Attributes)
	return attributes
}
