package processor

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	// zoneOccupancyEventTypeID is the event type (migration 000017) and zoneOccupancyMetricName
	// the metric of the zone occupancy baseline. The unexpected-class detector (T2-22) reads
	// the same rows.
	zoneOccupancyEventTypeID int16 = 13
	zoneOccupancyMetricName        = "max_zone_occupancy"
	zoneOccupancyUnit              = "objects"

	// zoneOccupancyInterval is the baseline interval (U2-14-06).
	zoneOccupancyInterval = 30 * time.Minute
)

// zoneOccupancyClasses are the classes every zone gets a baseline for, so that a class which
// was never counted in a zone has a P99 of 0 instead of no baseline. They are the object
// classes of the baseline context (anomaly-detection-algorithm.md); a class Part 1 counts
// that is not listed gets its rows once it has been counted somewhere on the channel.
var zoneOccupancyClasses = []string{"human", "car", "bus", "truck", "bike", "vehicleother"}

// occupancySample is the highest count held during the interval starting at Start.
type occupancySample struct {
	Start time.Time
	Max   int
}

// intervalMaxima returns the highest count of one zone and class in each 30-minute interval
// of [from, to). counts must be sorted by time. A count holds from its event until the next
// one and the series starts at 0, so an interval nobody was in is 0 and a count that does
// not change carries into the following intervals.
// Requirement: U2-20-02
func intervalMaxima(counts []repository.ZoneObjectCount, from, to time.Time) []occupancySample {
	var out []occupancySample
	current, next := 0, 0
	for start := from; start.Before(to); start = start.Add(zoneOccupancyInterval) {
		end := start.Add(zoneOccupancyInterval)
		for next < len(counts) && !counts[next].Time.After(start) {
			current = counts[next].Count
			next++
		}
		highest := current
		for i := next; i < len(counts) && counts[i].Time.Before(end); i++ {
			if counts[i].Count > highest {
				highest = counts[i].Count
			}
		}
		out = append(out, occupancySample{Start: start, Max: highest})
	}
	return out
}

// addZoneOccupancySamples adds the zone occupancy samples of the training window to buckets:
// for every zone version and class, the maximum count of each 30-minute interval, spread over
// the weekday and time slot contexts like every other observation. Sampling on a channel
// starts at its first T1-18 count, because before it nobody was counting, and a channel
// with no counts gets no baseline (U2-20-06).
// Requirement: U2-20-02, U2-20-06
func (p *Processor) addZoneOccupancySamples(ctx context.Context, buckets map[baselineKey][]float64, units map[baselineKey]string, trainingStart, trainingEnd time.Time, clippedByZoom bool) error {
	readStart := trainingStart.Add(-zoneCountLookback)
	counts, err := p.reader.QueryZoneObjectCounts(ctx, readStart, trainingEnd)
	if err == nil {
		counts, err = p.withHeldCounts(ctx, counts, readStart)
	}
	if err != nil {
		return fmt.Errorf("recalculate baselines zone occupancy: %w", err)
	}
	sort.SliceStable(counts, func(i, j int) bool { return counts[i].Time.Before(counts[j].Time) })

	series := make(map[zoneClassKey][]repository.ZoneObjectCount)
	firstCount := make(map[string]time.Time)
	seenClasses := make(map[string]map[string]bool)
	for _, c := range counts {
		if c.ChannelID == "" || c.ZoneID == "" {
			continue
		}
		if clippedByZoom && c.Time.Before(trainingStart) {
			continue
		}
		class := normalizedClass(c.ObjectType)
		key := zoneClassKey{c.ChannelID, c.ZoneID, class}
		series[key] = append(series[key], c)
		if _, ok := firstCount[c.ChannelID]; !ok {
			firstCount[c.ChannelID] = c.Time
			seenClasses[c.ChannelID] = make(map[string]bool)
		}
		seenClasses[c.ChannelID][class] = true
	}

	channels := make([]string, 0, len(firstCount))
	for channel := range firstCount {
		channels = append(channels, channel)
	}
	sort.Strings(channels)

	to := trainingEnd.Truncate(zoneOccupancyInterval)
	for _, channel := range channels {
		from := firstCount[channel].Truncate(zoneOccupancyInterval)
		minFrom := trainingStart.Truncate(zoneOccupancyInterval)
		if trainingStart.After(minFrom) {
			minFrom = minFrom.Add(zoneOccupancyInterval)
		}
		if from.Before(minFrom) {
			from = minFrom
		}
		versions, err := p.writer.ZoneVersionsInWindow(ctx, p.cameraID, channel, trainingStart, trainingEnd)
		if err != nil {
			return fmt.Errorf("query zone versions for channel %s: %w", channel, err)
		}
		classes := slices.Clone(zoneOccupancyClasses)
		for class := range seenClasses[channel] {
			if !slices.Contains(classes, class) {
				classes = append(classes, class)
			}
		}
		sort.Strings(classes)

		for _, zv := range versions {
			for _, class := range classes {
				for _, s := range intervalMaxima(series[zoneClassKey{channel, zv.ZoneID, class}], from, to) {
					// The version only describes the intervals in which it was the zone's polygon.
					if !zv.ActiveAt(s.Start) {
						continue
					}
					for _, pair := range p.baselineContexts(s.Start) {
						k := baselineKey{
							channel: channel, zoneVersionID: zv.ZoneVersionID, objectType: class,
							eventType: zoneOccupancyEventTypeID, metric: zoneOccupancyMetricName,
							weekday: pair[0], slot: pair[1],
						}
						buckets[k] = append(buckets[k], float64(s.Max))
						units[k] = zoneOccupancyUnit
					}
				}
			}
		}
	}
	return nil
}
