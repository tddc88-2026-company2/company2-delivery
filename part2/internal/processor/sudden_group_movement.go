package processor

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	// suddenGroupEventTypeID is the sudden_group_movement row seeded in migration 000014.
	suddenGroupEventTypeID int16 = 10

	suddenGroupMetricName  = "group_sudden_movement_count"
	suddenGroupUnit        = "tracks_per_3s_window"
	suddenGroupWindow      = 3 * time.Second
	suddenGroupEndGuard    = suddenGroupWindow + 2*time.Second
	suddenGroupMinTracks   = 2
	suddenGroupAnomalyType = "sudden_group_movement"
	suddenGroupRuleVersion = "v1"
)

type suddenZoneObservation struct {
	obs            Observation
	zoneID         string
	zoneVersionID  string
	accelThreshold float64
}

type suddenGroupWindowMatch struct {
	start          time.Time
	end            time.Time
	tracks         []string
	count          int
	accelThreshold float64
}

type suddenGroupBurst struct {
	clusterStart time.Time
	clusterEnd   time.Time
	peak         suddenGroupWindowMatch
}

type suddenGroupKey struct {
	channel       string
	zoneVersionID string
	zoneID        string
	objectType    string
}

type suddenBaselineCacheKey struct {
	channel       string
	zoneVersionID string
	objectType    string
	eventTypeID   int16
	metricName    string
	weekday       int16
	slot          int16
}

type cachedSuddenBaseline struct {
	rec   domain.BaselineRecord
	found bool
}

func hasSuddenMovementRule(rules []Rule) bool {
	for _, r := range rules {
		if _, ok := r.(SuddenMovementRule); ok {
			return true
		}
	}
	return false
}

// appendSuddenGroupBaselines builds P90 historical group-count baseline records
// from historical SuddenMovementRule observations inside active zones (U2-08-02).
func (p *Processor) appendSuddenGroupBaselines(
	zoneObsByContext map[baselineKey][]suddenZoneObservation,
	accelP95ByContext map[baselineKey]float64,
	recalcNow, trainingStart, trainingEnd time.Time,
	recs *[]domain.BaselineRecord,
) {
	if len(zoneObsByContext) == 0 {
		return
	}
	keys := make([]baselineKey, 0, len(zoneObsByContext))
	for k := range zoneObsByContext {
		keys = append(keys, k)
	}
	sortBaselineKeys(keys)

	for _, k := range keys {
		accelP95, ok := accelP95ByContext[k]
		if !ok {
			continue
		}
		var suddenEvents []suddenZoneObservation
		for _, item := range zoneObsByContext[k] {
			if item.obs.Value > accelP95 {
				suddenEvents = append(suddenEvents, item)
			}
		}
		bursts := coalesceGroupWindows(rollingGroupWindows(suddenEvents))
		var sampleCount int64
		var stats domain.BaselineStatistics
		if len(bursts) == 0 {
			// History had acceleration data for this zone/slot, but no 2+ track bursts yet:
			// seed P90 = 1 with SampleCount = 0 so any group of >= 2 tracks is flagged.
			p90 := 1.0
			stats = domain.BaselineStatistics{P90: &p90, P95: 1, P99: 1}
		} else {
			counts := make([]float64, len(bursts))
			for i, b := range bursts {
				counts[i] = float64(b.peak.count)
			}
			p90 := percentile(counts, 90)
			stats = percentileStatistics(counts)
			stats.P90 = &p90
			sampleCount = int64(len(counts))
		}
		validIntervals := int64(1)
		zvID := k.zoneVersionID
		*recs = append(*recs, domain.BaselineRecord{
			CameraID:           p.cameraID,
			ChannelID:          k.channel,
			ZoneVersionID:      &zvID,
			ObjectType:         k.objectType,
			EventTypeID:        suddenGroupEventTypeID,
			MetricName:         suddenGroupMetricName,
			Unit:               suddenGroupUnit,
			Weekday:            k.weekday,
			TimeSlot:           k.slot,
			Timezone:           p.timezone,
			BufferMinutes:      p.bufferMinutes,
			TrainingStart:      trainingStart,
			TrainingEnd:        trainingEnd,
			SampleCount:        sampleCount,
			ValidIntervalCount: &validIntervals,
			Statistics:         stats,
			CalculationVersion: "v1",
			ComputedAt:         recalcNow,
			ValidFrom:          recalcNow,
		})
	}
}

// runSuddenGroupMovement evaluates sudden movement events inside active camera
// zones over rolling 3-second windows and persists sudden_group_movement events
// and anomalies when distinct track counts >= 2 exceed the zone/class/slot P90
// baseline (U2-08-01 through U2-08-05).
func (p *Processor) runSuddenGroupMovement(ctx context.Context, observationStart, end time.Time) error {
	raw, err := (SuddenMovementRule{}).Observations(ctx, p.reader, observationStart, end)
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}

	baselineCache := make(map[suddenBaselineCacheKey]cachedSuddenBaseline)
	grouped, err := p.collectZoneSuddenEvents(ctx, raw, observationStart, end, baselineCache)
	if err != nil {
		return err
	}
	if len(grouped) == 0 {
		return nil
	}

	keys := sortedSuddenGroupKeys(grouped)
	for _, gk := range keys {
		bursts := coalesceGroupWindows(rollingGroupWindows(grouped[gk]))
		for _, burst := range bursts {
			// Evaluate a burst only after its full 3s neighborhood has settled inside
			// [observationStart, end): skips head-truncated bursts as observationStart
			// slides past earlier tracks, and skips still-open bursts near end until
			// the next tick sees all tracks in full.
			if burst.clusterStart.Sub(observationStart) <= suddenGroupWindow || end.Sub(burst.clusterEnd) <= suddenGroupEndGuard {
				continue
			}
			if err := p.persistSuddenGroupBurst(ctx, gk, burst.peak, observationStart, end, baselineCache); err != nil {
				return err
			}
		}
	}
	return nil
}

func (p *Processor) lookupSuddenBaseline(
	ctx context.Context,
	cache map[suddenBaselineCacheKey]cachedSuddenBaseline,
	channel, zvID, objectType string,
	eventTypeID int16,
	metricName string,
	weekday, slot int16,
) (domain.BaselineRecord, bool, error) {
	lk := suddenBaselineCacheKey{
		channel: channel, zoneVersionID: zvID, objectType: objectType,
		eventTypeID: eventTypeID, metricName: metricName, weekday: weekday, slot: slot,
	}
	if c, ok := cache[lk]; ok {
		return c.rec, c.found, nil
	}
	rec, found, err := p.writer.LatestBaseline(ctx, repository.BaselineLookup{
		CameraID:      p.cameraID,
		ChannelID:     channel,
		ZoneVersionID: &zvID,
		ObjectType:    objectType,
		EventTypeID:   eventTypeID,
		MetricName:    metricName,
		Weekday:       weekday,
		TimeSlot:      slot,
		Timezone:      p.timezone,
		BufferMinutes: p.bufferMinutes,
		IncludeStubs:  p.demoStubs,
	})
	if err != nil {
		return domain.BaselineRecord{}, false, err
	}
	cache[lk] = cachedSuddenBaseline{rec: rec, found: found}
	return rec, found, nil
}

func (p *Processor) collectZoneSuddenEvents(
	ctx context.Context,
	raw []Observation,
	observationStart, end time.Time,
	baselineCache map[suddenBaselineCacheKey]cachedSuddenBaseline,
) (map[suddenGroupKey][]suddenZoneObservation, error) {
	zoneCache := make(map[string][]domain.ZoneVersion)
	grouped := make(map[suddenGroupKey][]suddenZoneObservation)

	for _, o := range raw {
		if o.Time.Before(observationStart) || !o.Time.Before(end) {
			continue
		}
		if strings.TrimSpace(o.ChannelID) == "" || strings.TrimSpace(o.TrackID) == "" {
			continue
		}
		o.ObjectType = normalizedClass(o.ObjectType)
		zv, err := p.resolveObservationZone(ctx, o.ChannelID, observationStart, end, o.Time, o.Position, zoneCache)
		if err != nil {
			return nil, err
		}
		if zv == nil {
			continue
		}

		local := o.Time.In(p.loc)
		weekday, slot := ISOWeekday(local), TimeSlot(local)
		accelKey := baselineKey{
			channel:       o.ChannelID,
			zoneVersionID: zv.ZoneVersionID,
			objectType:    o.ObjectType,
			eventType:     suddenMovementEventTypeID,
			metric:        SuddenMovementRule{}.MetricName(),
			weekday:       weekday,
			slot:          slot,
		}
		accelBaseline, found, err := p.lookupSuddenBaseline(
			ctx, baselineCache,
			o.ChannelID, zv.ZoneVersionID, o.ObjectType,
			suddenMovementEventTypeID, SuddenMovementRule{}.MetricName(),
			weekday, slot,
		)
		if err != nil {
			return nil, fmt.Errorf("read sudden movement baseline: %w", err)
		}
		var accelThreshold float64
		if found {
			var ok bool
			accelThreshold, _, ok = SuddenMovementRule{}.ThresholdFor(o.ObjectType, accelBaseline.Statistics)
			if !ok {
				continue
			}
			if override, hasRule, err := p.thresholdOverride(ctx, accelKey, o.Time); err != nil {
				return nil, fmt.Errorf("read sudden movement threshold rule: %w", err)
			} else if hasRule {
				var flag bool
				accelThreshold, _, flag = overriddenThreshold(override, accelThreshold, accelBaseline.Statistics)
				if !flag {
					continue
				}
			}
		} else {
			limit, _, ok, err := p.userLimitWithoutBaseline(ctx, accelKey, o.Time, SuddenMovementRule{})
			if err != nil {
				return nil, fmt.Errorf("read sudden movement threshold rule: %w", err)
			}
			if !ok {
				continue
			}
			accelThreshold = limit
		}
		if o.Value <= accelThreshold {
			continue
		}

		gk := suddenGroupKey{
			channel:       o.ChannelID,
			zoneVersionID: zv.ZoneVersionID,
			zoneID:        zv.ZoneID,
			objectType:    o.ObjectType,
		}
		grouped[gk] = append(grouped[gk], suddenZoneObservation{
			obs:            o,
			zoneID:         zv.ZoneID,
			zoneVersionID:  zv.ZoneVersionID,
			accelThreshold: accelThreshold,
		})
	}
	return grouped, nil
}

func (p *Processor) ensureSuddenGroupDemoStub(
	ctx context.Context,
	gk suddenGroupKey,
	weekday, slot int16,
	observationStart, end time.Time,
	baselineCache map[suddenBaselineCacheKey]cachedSuddenBaseline,
) (domain.BaselineRecord, error) {
	p90 := 1.0
	validIntervals := int64(1)
	zvCopy := gk.zoneVersionID
	stub := domain.BaselineRecord{
		CameraID:           p.cameraID,
		ChannelID:          gk.channel,
		ZoneVersionID:      &zvCopy,
		ObjectType:         gk.objectType,
		EventTypeID:        suddenGroupEventTypeID,
		MetricName:         suddenGroupMetricName,
		Unit:               suddenGroupUnit,
		Weekday:            weekday,
		TimeSlot:           slot,
		Timezone:           p.timezone,
		BufferMinutes:      p.bufferMinutes,
		TrainingStart:      end.AddDate(0, -p.trainingMonths, 0),
		TrainingEnd:        observationStart,
		SampleCount:        0,
		ValidIntervalCount: &validIntervals,
		Statistics:         domain.BaselineStatistics{Avg: 1, P50: 1, P90: &p90, P95: 2, P99: 3, Min: 1, Max: 3},
		DefaultThreshold:   &p90,
		CalculationVersion: "demo-stub-v1",
		ComputedAt:         end.UTC(),
		ValidFrom:          end.UTC(),
	}
	baselineID, err := p.writer.WriteBaseline(ctx, stub)
	if err != nil {
		return domain.BaselineRecord{}, fmt.Errorf("write group movement demo stub baseline: %w", err)
	}
	stub.BaselineID = baselineID
	baselineCache[suddenBaselineCacheKey{
		channel: gk.channel, zoneVersionID: gk.zoneVersionID, objectType: gk.objectType,
		eventTypeID: suddenGroupEventTypeID, metricName: suddenGroupMetricName, weekday: weekday, slot: slot,
	}] = cachedSuddenBaseline{rec: stub, found: true}
	return stub, nil
}

func (p *Processor) writeSuddenGroupWithoutBaseline(
	ctx context.Context,
	gk suddenGroupKey,
	burst suddenGroupWindowMatch,
	event domain.EventRecord,
	override domain.ThresholdOverride,
	hasRule bool,
) error {
	limit := 0.0
	if hasRule {
		limit, _ = userValueLimit(override)
	}
	if limit <= 0 {
		if err := p.writer.WriteEvent(ctx, event); err != nil {
			return fmt.Errorf("write group movement event: %w", err)
		}
		return nil
	}
	event.Attributes["group_count_threshold"] = limit
	event.Metrics = append(event.Metrics, domain.EventMetric{
		Name: "group_count_threshold", Value: limit, Unit: "tracks",
	})
	if float64(burst.count) <= limit {
		if err := p.writer.WriteEvent(ctx, event); err != nil {
			return fmt.Errorf("write group movement event: %w", err)
		}
		return nil
	}
	event.IsAnomaly = true
	thresholdCopy := limit
	anomaly := domain.AnomalyRecord{
		AnomalyID:       StableAnomalyID(event.EventID, suddenGroupAnomalyType, suddenGroupRuleVersion),
		EventID:         event.EventID,
		BaselineID:      "",
		ObjectType:      gk.objectType,
		AnomalyType:     suddenGroupAnomalyType,
		ObservedValue:   float64(burst.count),
		ThresholdValue:  &thresholdCopy,
		Score:           countScore(float64(burst.count), limit, nil),
		ScoreMethod:     userLimitScoreMethod,
		ThresholdSource: userLimitOrigin().source,
		RuleVersion:     suddenGroupRuleVersion,
		Explanation:     userLimitExplanation(gk.objectType, float64(burst.count), limit, suddenGroupUnit),
		DetectedAt:      burst.end,
	}
	if _, err := p.writer.WriteAnomaly(ctx, event, anomaly); err != nil {
		return fmt.Errorf("write group movement anomaly: %w", err)
	}
	return nil
}

func (p *Processor) persistSuddenGroupBurst(
	ctx context.Context,
	gk suddenGroupKey,
	burst suddenGroupWindowMatch,
	observationStart, end time.Time,
	baselineCache map[suddenBaselineCacheKey]cachedSuddenBaseline,
) error {
	local := burst.end.In(p.loc)
	weekday, slot := ISOWeekday(local), TimeSlot(local)
	groupBaseline, found, err := p.lookupSuddenBaseline(
		ctx, baselineCache,
		gk.channel, gk.zoneVersionID, gk.objectType,
		suddenGroupEventTypeID, suddenGroupMetricName,
		weekday, slot,
	)
	if err != nil {
		return fmt.Errorf("read group movement baseline: %w", err)
	}
	if !found && p.demoStubs {
		groupBaseline, err = p.ensureSuddenGroupDemoStub(ctx, gk, weekday, slot, observationStart, end, baselineCache)
		if err != nil {
			return err
		}
		found = true
	}

	eventID := StableEventID(p.cameraID, gk.channel, gk.zoneVersionID+":"+gk.objectType, burst.start, suddenGroupEventTypeID)
	zvID := gk.zoneVersionID
	endCopy := burst.end
	assocTracks := make([]domain.TrackAssociation, len(burst.tracks))
	for i, tid := range burst.tracks {
		assocTracks[i] = domain.TrackAssociation{
			SourceTrackID: tid,
			ObjectType:    gk.objectType,
			Role:          "subject",
		}
	}

	attrs := map[string]any{
		"object_type":            gk.objectType,
		"zone_id":                gk.zoneID,
		"zone_version_id":        gk.zoneVersionID,
		"affected_object_count":  burst.count,
		"affected_track_ids":     burst.tracks,
		"acceleration_threshold": burst.accelThreshold,
	}
	metrics := []domain.EventMetric{
		{Name: "affected_object_count", Value: float64(burst.count), Unit: "tracks"},
		{Name: "acceleration_threshold", Value: burst.accelThreshold, Unit: SuddenMovementRule{}.Unit()},
	}

	event := domain.EventRecord{
		EventID:          eventID,
		EventTypeID:      suddenGroupEventTypeID,
		CameraID:         p.cameraID,
		ChannelID:        gk.channel,
		ZoneVersionID:    &zvID,
		ObjectType:       gk.objectType,
		AssociatedTracks: assocTracks,
		StartTime:        burst.start,
		EndTime:          &endCopy,
		Attributes:       attrs,
		Metrics:          metrics,
		CreatedAt:        burst.end,
	}

	groupKey := baselineKey{
		channel:       gk.channel,
		zoneVersionID: gk.zoneVersionID,
		objectType:    gk.objectType,
		eventType:     suddenGroupEventTypeID,
		metric:        suddenGroupMetricName,
		weekday:       weekday,
		slot:          slot,
	}
	override, hasRule, err := p.thresholdOverride(ctx, groupKey, burst.end)
	if err != nil {
		return fmt.Errorf("read group movement threshold rule: %w", err)
	}

	if !found || groupBaseline.Statistics.P90 == nil {
		return p.writeSuddenGroupWithoutBaseline(ctx, gk, burst, event, override, hasRule)
	}

	p90Threshold := *groupBaseline.Statistics.P90
	origin := defaultOrigin(p90Threshold)
	event.BaselineIDs = []string{groupBaseline.BaselineID}
	if hasRule {
		var changed, flag bool
		p90Threshold, changed, flag = overriddenThreshold(override, p90Threshold, groupBaseline.Statistics)
		if !flag {
			if err := p.writer.WriteEvent(ctx, event); err != nil {
				return fmt.Errorf("write group movement event: %w", err)
			}
			return nil
		}
		origin = originOf(override, changed, *origin.learned)
	}

	attrs["group_count_threshold"] = p90Threshold
	event.Metrics = append(metrics, domain.EventMetric{
		Name: "group_count_threshold", Value: p90Threshold, Unit: "tracks",
	})

	if float64(burst.count) <= p90Threshold {
		if err := p.writer.WriteEvent(ctx, event); err != nil {
			return fmt.Errorf("write group movement event: %w", err)
		}
		return nil
	}

	event.IsAnomaly = true
	thresholdCopy := p90Threshold
	score := countScore(float64(burst.count), p90Threshold, &groupBaseline.Statistics)
	explanation := fmt.Sprintf(
		"%d %s tracks had sudden movement within 3s in zone %s; group threshold was %.2f (p90) with acceleration threshold %.2f (p95) for slot %d.",
		burst.count, gk.objectType, gk.zoneID, p90Threshold, burst.accelThreshold, slot,
	)
	if origin.userRule() {
		explanation = userThresholdExplanation(gk.objectType, float64(burst.count), p90Threshold, suddenGroupUnit, groupBaseline.Statistics)
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID:        StableAnomalyID(eventID, suddenGroupAnomalyType, suddenGroupRuleVersion),
		EventID:          eventID,
		BaselineID:       groupBaseline.BaselineID,
		ObjectType:       gk.objectType,
		AnomalyType:      suddenGroupAnomalyType,
		ObservedValue:    float64(burst.count),
		ThresholdValue:   &thresholdCopy,
		BaselineP95:      groupBaseline.Statistics.P95,
		Score:            score,
		ScoreMethod:      "percentile",
		ThresholdSource:  origin.source,
		DefaultThreshold: origin.learned,
		RuleVersion:      suddenGroupRuleVersion,
		Explanation:      explanation,
		DetectedAt:       burst.end,
	}
	inserted, err := p.writer.WriteAnomaly(ctx, event, anomaly)
	if err != nil {
		return fmt.Errorf("write group movement anomaly: %w", err)
	}
	if inserted {
		p.logger.Info("sudden group movement detected and written",
			zap.String("channel", gk.channel),
			zap.String("zone_id", gk.zoneID),
			zap.String("object", gk.objectType),
			zap.Int("affected_tracks", burst.count),
			zap.Float64("threshold", p90Threshold),
		)
	}
	return nil
}

func sortedSuddenGroupKeys(grouped map[suddenGroupKey][]suddenZoneObservation) []suddenGroupKey {
	keys := make([]suddenGroupKey, 0, len(grouped))
	for k := range grouped {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.channel != b.channel {
			return a.channel < b.channel
		}
		if a.zoneVersionID != b.zoneVersionID {
			return a.zoneVersionID < b.zoneVersionID
		}
		return a.objectType < b.objectType
	})
	return keys
}

// rollingGroupWindows computes distinct-track counts for every trailing
// 3-second window ending at each sudden movement event (U2-08-01, U2-08-02).
func rollingGroupWindows(events []suddenZoneObservation) []suddenGroupWindowMatch {
	if len(events) == 0 {
		return nil
	}
	sorted := slices.Clone(events)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].obs.Time.Equal(sorted[j].obs.Time) {
			return sorted[i].obs.Time.Before(sorted[j].obs.Time)
		}
		return sorted[i].obs.TrackID < sorted[j].obs.TrackID
	})

	out := make([]suddenGroupWindowMatch, 0, len(sorted))
	left := 0
	for right := range sorted {
		end := sorted[right].obs.Time
		for left < right && end.Sub(sorted[left].obs.Time) > suddenGroupWindow {
			left++
		}
		seen := make(map[string]struct{}, right-left+1)
		tracks := make([]string, 0, right-left+1)
		for idx := left; idx <= right; idx++ {
			tid := sorted[idx].obs.TrackID
			if _, ok := seen[tid]; !ok {
				seen[tid] = struct{}{}
				tracks = append(tracks, tid)
			}
		}
		sort.Strings(tracks)
		out = append(out, suddenGroupWindowMatch{
			start:          sorted[left].obs.Time,
			end:            end,
			tracks:         tracks,
			count:          len(tracks),
			accelThreshold: sorted[right].accelThreshold,
		})
	}
	return out
}

// coalesceGroupWindows keeps multi-track windows (>= 2 distinct tracks) and
// merges overlapping bursts into their highest-count peak window while tracking
// the outer [clusterStart, clusterEnd] bounds for boundary stability (U2-08-03).
func coalesceGroupWindows(windows []suddenGroupWindowMatch) []suddenGroupBurst {
	var bursts []suddenGroupBurst
	hasCurrent := false
	var current suddenGroupBurst

	for _, w := range windows {
		if w.count < suddenGroupMinTracks {
			continue
		}
		if !hasCurrent {
			hasCurrent = true
			current = suddenGroupBurst{clusterStart: w.start, clusterEnd: w.end, peak: w}
			continue
		}
		if !w.start.After(current.clusterEnd) {
			if w.start.Before(current.clusterStart) {
				current.clusterStart = w.start
			}
			if w.end.After(current.clusterEnd) {
				current.clusterEnd = w.end
			}
			if w.count > current.peak.count {
				current.peak = w
			}
			continue
		}
		bursts = append(bursts, current)
		current = suddenGroupBurst{clusterStart: w.start, clusterEnd: w.end, peak: w}
	}
	if hasCurrent {
		bursts = append(bursts, current)
	}
	return bursts
}
