package processor

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// timeInterval is one stretch of time [Start, End) that a track spent in a zone.
type timeInterval struct {
	Start, End time.Time
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// zoneIntervals turns one track's zone events into the intervals it spent in each
// zone, keyed by zone ID. Each visit to the same zone is kept as its own interval.
// Part 1 writes no exited_zone when a track ends inside
// a zone, so an open visit closes at end. A zone's first event being an exit means
// its entry was not recorded, so that visit counts from start; any later exit
// without an entry adds nothing, so the time is never counted twice. Event times are
// clamped to the track's [start, end].
// Requirement: U2-05-02
func zoneIntervals(events []repository.ZoneEvent, start, end time.Time) map[string][]timeInterval {
	sorted := slices.Clone(events)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })
	clamp := func(t time.Time) time.Time { return maxTime(start, minTime(end, t)) }

	out := make(map[string][]timeInterval)
	open := make(map[string]time.Time)
	seen := make(map[string]bool)
	add := func(zone string, from, to time.Time) {
		if to.After(from) {
			out[zone] = append(out[zone], timeInterval{Start: from, End: to})
		}
	}
	for _, ev := range sorted {
		at := clamp(ev.Time)
		from, inside := open[ev.ZoneID]
		switch {
		case ev.Entered && !inside:
			open[ev.ZoneID] = at
		case !ev.Entered && inside:
			add(ev.ZoneID, from, at)
			delete(open, ev.ZoneID)
		case !ev.Entered && !seen[ev.ZoneID]:
			add(ev.ZoneID, start, at)
		}
		seen[ev.ZoneID] = true
	}
	for zone, from := range open {
		add(zone, from, end)
	}
	return out
}

// zoneVisit is the time one track spent in one zone over its whole life.
type zoneVisit struct {
	track     repository.TrackDuration
	zoneID    string
	intervals []timeInterval
}

// zoneVisits joins the track durations that end in [start, stop) with Part 1's
// zone events for the same channel and track. Zone events happen before the track
// ends, so they are read from the earliest track start. Axis uses a track ID again
// after the track has ended, so each track only takes the events between its own
// start and end. A camera or track without zone events gives no visits.
// Requirement: U2-05-02, U2-12-01
func zoneVisits(ctx context.Context, reader repository.InfluxReader, durations []repository.TrackDuration, start, stop time.Time) ([]zoneVisit, error) {
	if len(durations) == 0 {
		return nil, nil
	}
	from := start
	for _, d := range durations {
		if s := trackStartOf(d); s.Before(from) {
			from = s
		}
	}
	events, err := reader.QueryZoneEvents(ctx, from, stop)
	if err != nil {
		return nil, fmt.Errorf("query zone events: %w", err)
	}
	if len(events) == 0 {
		return nil, nil
	}
	byTrack := make(map[[2]string][]repository.ZoneEvent)
	for _, ev := range events {
		key := [2]string{strings.TrimSpace(ev.ChannelID), ev.TrackID}
		byTrack[key] = append(byTrack[key], ev)
	}

	var visits []zoneVisit
	for _, d := range durations {
		// The start is rebuilt from a float duration, so allow a millisecond of rounding.
		first, last := trackStartOf(d).Add(-time.Millisecond), d.Time.Add(time.Millisecond)
		var trackEvents []repository.ZoneEvent
		for _, ev := range byTrack[[2]string{d.ChannelID, d.TrackID}] {
			if !ev.Time.Before(first) && !ev.Time.After(last) {
				trackEvents = append(trackEvents, ev)
			}
		}
		if len(trackEvents) == 0 {
			continue
		}
		perZone := zoneIntervals(trackEvents, trackStartOf(d), d.Time)
		for _, zone := range slices.Sorted(maps.Keys(perZone)) {
			visits = append(visits, zoneVisit{track: d, zoneID: zone, intervals: perZone[zone]})
		}
	}
	return visits, nil
}

// trackStartOf returns when a track began: its end minus its duration.
func trackStartOf(d repository.TrackDuration) time.Time {
	return d.Time.Add(-time.Duration(d.Duration * float64(time.Second)))
}

// ZoneDwellRule flags tracks whose time inside one configured zone exceeds the
// learned P99 percentile of that zone across all object classes. Dwell time
// is continuous: the value is the track's longest single visit to the zone, so
// leaving and coming back starts a new visit instead of adding to the old one.
// The value is known when the track ends. It is the only dwell rule evaluated: time
// outside all zones, or on a camera without zones, gives no dwell anomaly
// (U2-05-07). Each zone trains its own zone_dwell_duration baseline. With operating
// hours set, only a visit's time inside them counts; its time outside them is
// after-hours loitering (AfterHoursLoiteringRule), so the same second is never judged
// by both rules.
// Requirement: U2-05-02, U2-05-03, U2-05-04, U2-14-09, U2-14-15
type ZoneDwellRule struct {
	// Hours are the operating hours set by SetOperatingHours; nil counts every visit fully.
	Hours *AfterHoursLoiteringRule
}

// Name implements Rule.
func (ZoneDwellRule) Name() string { return "zone_dwell" }

// RuleVersion implements Rule.
func (ZoneDwellRule) RuleVersion() string { return "v1" }

// MetricName implements Rule. The stored metric is the time inside one zone in seconds.
func (ZoneDwellRule) MetricName() string { return "zone_dwell_duration" }

// Unit implements Rule.
func (ZoneDwellRule) Unit() string { return "seconds" }

// EventTypeID implements Rule: zone dwell events are "loitering", as whole-camera dwell.
func (ZoneDwellRule) EventTypeID(string) int16 { return dwellEventTypeID }

// Observations implements Rule with one observation per track and visited zone,
// valued by its longest visit, counting only the time inside the operating hours: that
// visit exceeds the threshold whenever any visit does. Visits are never added up, as
// dwell time is continuous within a zone. Start is that visit's start, and Time is the
// track's end, so it falls in the same weekday and slot as the whole-camera dwell and
// keeps its event ID. A zone with no time inside the operating hours gives nothing.
// Requirement: U2-05-02, U2-05-03
func (r ZoneDwellRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	durations, err := reader.QueryTrackDurations(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	visits, err := zoneVisits(ctx, reader, durations, start, stop)
	if err != nil {
		return nil, err
	}
	out := make([]Observation, 0, len(visits))
	for _, v := range visits {
		var longest timeInterval
		var inside time.Duration
		for _, iv := range v.intervals {
			d := iv.End.Sub(iv.Start)
			if r.Hours != nil {
				d -= r.Hours.afterHours(iv.Start, iv.End)
			}
			if d > inside {
				longest, inside = iv, d
			}
		}
		if inside <= 0 {
			continue
		}
		out = append(out, Observation{
			ChannelID:  v.track.ChannelID,
			ObjectType: v.track.ObjectType,
			TrackID:    v.track.TrackID,
			Value:      inside.Seconds(),
			Start:      longest.Start,
			Time:       v.track.Time,
			ZoneID:     v.zoneID,
			Attributes: map[string]any{
				"zone_visits":    len(v.intervals),
				"track_duration": v.track.Duration,
			},
		})
	}
	return out, nil
}

// ColdStart implements Rule with the whole-camera dwell defaults.
func (ZoneDwellRule) ColdStart(objectType string) domain.BaselineStatistics {
	return DwellRule{}.ColdStart(objectType)
}

// ThresholdFor implements Rule with the dwell percentiles and categories.
// Requirement: U2-05-02, U2-05-04, U2-14-15
func (ZoneDwellRule) ThresholdFor(objectType string, stats domain.BaselineStatistics) (float64, string, bool) {
	return DwellRule{}.ThresholdFor(objectType, stats)
}

// Score implements Rule: how far the value is above the threshold.
func (ZoneDwellRule) Score(value, threshold float64, baseline *domain.BaselineStatistics) float64 {
	return continuousScore(value, threshold, baseline)
}

// Explain implements Rule. The text states the longest visit to the zone and the threshold.
func (ZoneDwellRule) Explain(objectType string, value, threshold float64, stats domain.BaselineStatistics, slot int16) string {
	return fmt.Sprintf(
		"%s track stayed %.1fs in the zone in one visit; threshold was %.1fs (p95=%.1fs, p99=%.1fs) for slot %d.",
		capitalizeClassLabel(objectType), value, threshold, stats.P95, stats.P99, slot,
	)
}

// EventAttributes implements Rule. The processor adds zone_id and zone_version_id.
func (ZoneDwellRule) EventAttributes(obs Observation) map[string]any {
	attributes := map[string]any{
		"zone_dwell_seconds": obs.Value,
		"object_type":        obs.ObjectType,
	}
	maps.Copy(attributes, obs.Attributes)
	return attributes
}
