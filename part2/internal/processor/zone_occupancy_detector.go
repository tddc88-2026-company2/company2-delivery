package processor

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	zoneOccupancyAnomalyType = "unusual_zone_occupancy"
	zoneOccupancyRuleVersion = "v1"
)

// runUnusualZoneOccupancy evaluates T1-18 zone_object_count micro-events for unusually high
// occupancy counts compared against historical P99 baselines (U2-20-01 through U2-20-06),
// or the threshold of the user's rule for the context (T3-24, T3-31).
func (p *Processor) runUnusualZoneOccupancy(ctx context.Context, start, end time.Time) error {
	counts, err := p.zoneCountHistory(ctx, start, end)
	if err != nil {
		return fmt.Errorf("query zone object counts for unusual zone occupancy: %w", err)
	}
	sort.SliceStable(counts, func(i, j int) bool { return counts[i].Time.Before(counts[j].Time) })

	zoneCache := make(map[string][]domain.ZoneVersion)
	baselines := make(map[baselineKey]cachedBaseline)
	previous := make(map[zoneClassKey]int)
	for _, c := range counts {
		if strings.TrimSpace(c.ChannelID) == "" || strings.TrimSpace(c.ZoneID) == "" {
			continue
		}
		if c.Reason == repository.ZoneCountReasonStreamLost {
			// The camera's stream stopped: the objects were not seen to
			// leave, so the count after the outage is compared with the one
			// before it.
			continue
		}
		key := zoneClassKey{channel: c.ChannelID, zone: c.ZoneID, class: normalizedClass(c.ObjectType)}
		prev := previous[key]
		previous[key] = c.Count
		if c.Count <= prev || c.Time.Before(start) || !c.Time.Before(end) {
			continue
		}
		if err := p.assessZoneOccupancyIncrease(ctx, key, c, prev, start, end, zoneCache, baselines); err != nil {
			return err
		}
	}
	return nil
}

func (p *Processor) assessZoneOccupancyIncrease(
	ctx context.Context,
	key zoneClassKey,
	c repository.ZoneObjectCount,
	prev int,
	start, end time.Time,
	zoneCache map[string][]domain.ZoneVersion,
	baselines map[baselineKey]cachedBaseline,
) error {
	versions, ok := zoneCache[key.channel]
	if !ok {
		var err error
		versions, err = p.writer.ZoneVersionsInWindow(ctx, p.cameraID, key.channel, start, end)
		if err != nil {
			return fmt.Errorf("lookup zone version for occupancy: %w", err)
		}
		zoneCache[key.channel] = versions
	}
	zone := zoneVersionAt(versions, key.zone, c.Time)
	if zone == nil {
		return nil
	}

	local := c.Time.In(p.loc)
	k := baselineKey{
		channel: key.channel, zoneVersionID: zone.ZoneVersionID, objectType: key.class,
		eventType: zoneOccupancyEventTypeID, metric: zoneOccupancyMetricName,
		weekday: ISOWeekday(local), slot: TimeSlot(local),
	}
	baseline, found, err := p.zoneOccupancyBaseline(ctx, k, baselines)
	if err != nil {
		return err
	}

	return p.persistZoneOccupancyEvent(ctx, key, k, zone, c, prev, baseline, found)
}

// zoneOccupancyBaseline reads the occupancy baseline of k once per run, like
// the collision rule does: the baselines do not change within a run, since a
// scheduled recalculation runs before the detectors. The default threshold is
// stored on the first read only, as the cached record does not see the update.
func (p *Processor) zoneOccupancyBaseline(ctx context.Context, k baselineKey, baselines map[baselineKey]cachedBaseline) (domain.BaselineRecord, bool, error) {
	if cached, ok := baselines[k]; ok {
		return cached.stored, cached.found, nil
	}
	zoneVersionID := k.zoneVersionID
	stored, found, err := p.writer.LatestBaseline(ctx, repository.BaselineLookup{
		CameraID:      p.cameraID,
		ChannelID:     k.channel,
		ZoneVersionID: &zoneVersionID,
		ObjectType:    k.objectType,
		EventTypeID:   k.eventType,
		MetricName:    k.metric,
		Weekday:       k.weekday,
		TimeSlot:      k.slot,
		Timezone:      p.timezone,
		BufferMinutes: p.bufferMinutes,
		IncludeStubs:  p.demoStubs,
	})
	if err != nil {
		return domain.BaselineRecord{}, false, fmt.Errorf("lookup zone occupancy baseline: %w", err)
	}
	// Only a baseline the detector evaluates gets its P99 stored (U2-20-04).
	if found && stored.Statistics.P99 >= unexpectedClassMaxP99 {
		p.recordDefaultThreshold(ctx, stored, stored.Statistics.P99)
	}
	baselines[k] = cachedBaseline{stored: stored, found: found}
	return stored, found, nil
}

// zoneOccupancyDefaultThreshold is the threshold the detector uses for a zone
// occupancy baseline, its P99, for the baseline row; nil where the detector
// does not evaluate the baseline because its P99 is below 1 (U2-20-04, T2-22).
func zoneOccupancyDefaultThreshold(stats domain.BaselineStatistics) *float64 {
	if !(stats.P99 >= unexpectedClassMaxP99) {
		return nil
	}
	p99 := stats.P99
	return &p99
}

// persistZoneOccupancyEvent compares an occupancy increase with the P99 of its
// baseline, after the user's rule for its context at the count's own time
// (T3-24): the rule can replace the P99 or turn flagging off. Without a
// baseline only a user's own limit can flag it (T3-31).
// Requirement: U2-20-03, U2-20-04, U2-20-06, U3-24-02, U3-24-03, U3-31-03
func (p *Processor) persistZoneOccupancyEvent(
	ctx context.Context,
	key zoneClassKey,
	k baselineKey,
	zone *domain.ZoneVersion,
	c repository.ZoneObjectCount,
	prev int,
	baseline domain.BaselineRecord,
	foundBaseline bool,
) error {
	eventID := StableEventID(p.cameraID, key.channel, "zone_occupancy:"+zone.ZoneVersionID+":"+key.class, c.Time, zoneOccupancyEventTypeID)
	zvID := zone.ZoneVersionID

	attrs := map[string]any{
		"camera_id":          p.cameraID,
		"channel_id":         key.channel,
		"zone_id":            zone.ZoneID,
		"zone_version_id":    zone.ZoneVersionID,
		"object_type":        key.class,
		"occupancy_count":    c.Count,
		"observed_occupancy": c.Count,
	}
	if c.EventID != "" {
		attrs["source_event_id"] = c.EventID
	}

	event := domain.EventRecord{
		EventID:       eventID,
		EventTypeID:   zoneOccupancyEventTypeID,
		CameraID:      p.cameraID,
		ChannelID:     key.channel,
		ZoneVersionID: &zvID,
		ObjectType:    key.class,
		StartTime:     c.Time,
		EndTime:       &c.Time,
		Attributes:    attrs,
		Metrics: []domain.EventMetric{
			{Name: "occupancy_count", Value: float64(c.Count), Unit: zoneOccupancyUnit},
		},
		CreatedAt: c.Time,
	}

	// U2-20-06: When sufficient historical data is unavailable, do not perform a statistical
	// assessment; only a user's own limit for the context applies (T3-31).
	// The demo stub of T2-22 is that rule's own default, not an occupancy
	// baseline: the increase stays a normal event, also with a user's threshold
	// on it, as without the stub. This also skips the U3-31 limit below,
	// which only applies without a baseline; Part 3 offers no such limit for zone
	// occupancy (T3-31 case 01-c), so only a rule made through the API is affected.
	if foundBaseline && isUnexpectedClassStub(baseline) {
		return p.writer.WriteEvent(ctx, event)
	}
	if !foundBaseline {
		limit, ok, err := p.userLimit(ctx, k, c.Time)
		if err != nil {
			return err
		}
		if !ok || float64(c.Count) <= limit {
			return p.writer.WriteEvent(ctx, event)
		}
		return p.writeZoneOccupancyAnomaly(ctx, key, zone, c, event, baseline, limit, userLimitOrigin())
	}

	p99 := baseline.Statistics.P99
	// U2-20-04: Without a user value limit, a P99 below 1 is left to T2-22
	// (unexpected_object_class_in_zone): the class is usually not in the zone.
	// Even with a value limit, T2-22 owns the rise from 0 (prev == 0).
	if p99 < unexpectedClassMaxP99 {
		limit, ok, err := p.userLimit(ctx, k, c.Time)
		if err != nil {
			return err
		}
		if !ok || prev == 0 {
			return nil
		}
		event.BaselineIDs = []string{baseline.BaselineID}
		if float64(c.Count) <= limit {
			return p.writer.WriteEvent(ctx, event)
		}
		learned := p99
		origin := thresholdOrigin{source: domain.OverrideValue, learned: &learned}
		return p.writeZoneOccupancyAnomaly(ctx, key, zone, c, event, baseline, limit, origin)
	}

	attrs["p99_threshold"] = p99
	event.Metrics = append(event.Metrics, domain.EventMetric{
		Name: "p99_threshold", Value: p99, Unit: zoneOccupancyUnit,
	})
	event.BaselineIDs = []string{baseline.BaselineID}

	threshold, origin, flag, err := p.userThreshold(ctx, k, c.Time, p99, baseline.Statistics)
	if err != nil {
		return err
	}
	// Normal event recorded when occupancy increases at or below the threshold,
	// or when the user's rule turns flagging off.
	if !flag || float64(c.Count) <= threshold {
		return p.writer.WriteEvent(ctx, event)
	}

	return p.writeZoneOccupancyAnomaly(ctx, key, zone, c, event, baseline, threshold, origin)
}

// writeZoneOccupancyAnomaly records an occupancy above threshold, which came
// from origin; baseline is empty when a user's limit applied without one.
func (p *Processor) writeZoneOccupancyAnomaly(
	ctx context.Context,
	key zoneClassKey,
	zone *domain.ZoneVersion,
	c repository.ZoneObjectCount,
	event domain.EventRecord,
	baseline domain.BaselineRecord,
	threshold float64,
	origin thresholdOrigin,
) error {
	event.IsAnomaly = true
	thresholdCopy := threshold
	score, scoreMethod := zoneCountScore(float64(c.Count), threshold, baseline.Statistics, origin)
	local := c.Time.In(p.loc)
	slot := TimeSlot(local)

	anomaly := domain.AnomalyRecord{
		AnomalyID:        StableAnomalyID(event.EventID, zoneOccupancyAnomalyType, zoneOccupancyRuleVersion),
		EventID:          event.EventID,
		BaselineID:       baseline.BaselineID,
		ObjectType:       key.class,
		AnomalyType:      zoneOccupancyAnomalyType,
		ObservedValue:    float64(c.Count),
		ThresholdValue:   &thresholdCopy,
		BaselineP95:      baseline.Statistics.P95,
		Score:            score,
		ScoreMethod:      scoreMethod,
		ThresholdSource:  origin.source,
		DefaultThreshold: origin.learned,
		RuleVersion:      zoneOccupancyRuleVersion,
		Explanation: fmt.Sprintf(
			"%s occupancy in zone %s reached %d objects; threshold was %s.",
			capitalizeClassLabel(key.class), zone.ZoneID, c.Count, zoneCountThresholdText(threshold, origin, slot),
		),
		DetectedAt: c.Time,
	}

	inserted, err := p.writer.WriteAnomaly(ctx, event, anomaly)
	if err != nil {
		return fmt.Errorf("write unusual zone occupancy anomaly: %w", err)
	}
	if inserted {
		p.logger.Info("unusual zone occupancy detected and written",
			zap.String("channel", key.channel),
			zap.String("zone_id", zone.ZoneID),
			zap.String("object", key.class),
			zap.Int("occupancy", c.Count),
			zap.Float64("threshold", threshold),
			zap.String("threshold_source", origin.source),
		)
	}
	return nil
}
