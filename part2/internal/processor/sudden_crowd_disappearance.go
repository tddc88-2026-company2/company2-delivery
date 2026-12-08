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
	// suddenCrowdEventTypeID is the sudden_crowd_disappearance row seeded in migration 000018.
	suddenCrowdEventTypeID int16 = 14

	suddenCrowdMetricName  = "crowd_disappearance_decrease"
	suddenCrowdUnit        = "objects_per_20s_window"
	suddenCrowdWindow      = 20 * time.Second
	suddenCrowdLookback    = 24 * time.Hour
	suddenCrowdAnomalyType = "sudden_crowd_disappearance"
	suddenCrowdRuleVersion = "v1"
)

type suddenCrowdKey struct {
	channel    string
	zoneID     string
	objectType string
}

type suddenCrowdBaselineCacheKey struct {
	channel       string
	zoneVersionID string
	objectType    string
	weekday       int16
	slot          int16
}

type cachedSuddenCrowdBaseline struct {
	rec   domain.BaselineRecord
	found bool
}

// calculate20sDecrease computes the count decrease ending at event idx within a trailing 20s window.
// The window is [events[idx].Time - 20s, events[idx].Time].
// It returns:
// - decrease: max count in window minus events[idx].Count (or 0 if count did not decrease)
// - maxCount: highest count active in the window
// - windowStart: events[idx].Time - 20s
// A count that Part 1 wrote because the camera's stream stopped is not a
// decrease: the objects were not seen to leave. It counts as no
// decrease for anomalies, prior decreases and baselines alike.
// Requirement: U2-21-01
func calculate20sDecrease(events []repository.ZoneObjectCount, idx int) (decrease int, maxCount int, windowStart time.Time) {
	if idx < 0 || idx >= len(events) {
		return 0, 0, time.Time{}
	}
	latest := events[idx]
	windowStart = latest.Time.Add(-suddenCrowdWindow)
	maxCount = latest.Count
	if latest.Reason == repository.ZoneCountReasonStreamLost {
		return 0, maxCount, windowStart
	}

	// Scan backwards through events within [windowStart, latest.Time]
	// and include the event immediately preceding windowStart (the active count at windowStart).
	for j := idx - 1; j >= 0; j-- {
		if events[j].Count > maxCount {
			maxCount = events[j].Count
		}
		if events[j].Time.Before(windowStart) {
			break
		}
	}

	if maxCount > latest.Count {
		decrease = maxCount - latest.Count
	}
	return decrease, maxCount, windowStart
}

// groupAndSortSuddenCrowdEvents organizes raw counts by channel, zone, and normalized class.
func groupAndSortSuddenCrowdEvents(raw []repository.ZoneObjectCount) (map[suddenCrowdKey][]repository.ZoneObjectCount, []suddenCrowdKey) {
	grouped := make(map[suddenCrowdKey][]repository.ZoneObjectCount)
	for _, c := range raw {
		if strings.TrimSpace(c.ChannelID) == "" || strings.TrimSpace(c.ZoneID) == "" {
			continue
		}
		c.ObjectType = normalizedClass(c.ObjectType)
		k := suddenCrowdKey{channel: c.ChannelID, zoneID: c.ZoneID, objectType: c.ObjectType}
		grouped[k] = append(grouped[k], c)
	}
	keys := make([]suddenCrowdKey, 0, len(grouped))
	for k := range grouped {
		keys = append(keys, k)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		if keys[i].channel != keys[j].channel {
			return keys[i].channel < keys[j].channel
		}
		if keys[i].zoneID != keys[j].zoneID {
			return keys[i].zoneID < keys[j].zoneID
		}
		return keys[i].objectType < keys[j].objectType
	})
	return grouped, keys
}

// runSuddenCrowdDisappearance evaluates T1-18 zone_object_count micro-events for unusual
// count decreases within rolling 20-second windows and records events and anomalies when
// the decrease exceeds the zone/class/slot P99 baseline (U2-21-01 through U2-21-06), or the
// threshold of the user's rule for the context (T3-24, T3-31).
func (p *Processor) runSuddenCrowdDisappearance(ctx context.Context, observationStart, end time.Time) error {
	// The counts before observationStart give the active count at the start of each window.
	raw, err := p.zoneCountHistory(ctx, observationStart, end)
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}

	grouped, keys := groupAndSortSuddenCrowdEvents(raw)
	baselineCache := make(map[suddenCrowdBaselineCacheKey]cachedSuddenCrowdBaseline)
	zoneCache := make(map[string][]domain.ZoneVersion)

	for _, k := range keys {
		if err := p.evaluateSuddenCrowdKey(ctx, k, grouped[k], observationStart, end, zoneCache, baselineCache); err != nil {
			return err
		}
	}
	return nil
}

func (p *Processor) evaluateSuddenCrowdKey(
	ctx context.Context,
	k suddenCrowdKey,
	events []repository.ZoneObjectCount,
	observationStart, end time.Time,
	zoneCache map[string][]domain.ZoneVersion,
	baselineCache map[suddenCrowdBaselineCacheKey]cachedSuddenCrowdBaseline,
) error {
	sort.SliceStable(events, func(i, j int) bool {
		return events[i].Time.Before(events[j].Time)
	})

	zones, err := p.getChannelZonesInWindow(ctx, k.channel, observationStart, end, zoneCache)
	if err != nil {
		return err
	}

	for i := range events {
		if err := p.evaluateSuddenCrowdEvent(ctx, k, events, i, zones, observationStart, end, baselineCache); err != nil {
			return err
		}
	}
	return nil
}

func (p *Processor) evaluateSuddenCrowdEvent(
	ctx context.Context,
	k suddenCrowdKey,
	events []repository.ZoneObjectCount,
	i int,
	zones []domain.ZoneVersion,
	observationStart, end time.Time,
	baselineCache map[suddenCrowdBaselineCacheKey]cachedSuddenCrowdBaseline,
) error {
	e := events[i]
	if e.Time.Before(observationStart) || !e.Time.Before(end) {
		return nil
	}
	// U2-21-03: Count increases (e.g. 2 -> 3) do not represent a disappearance.
	if i > 0 && events[i].Count >= events[i-1].Count {
		return nil
	}

	decrease, maxCount, windowStart := calculate20sDecrease(events, i)
	if decrease <= 0 {
		return nil
	}
	priorMax := maxPriorDecreaseInWindow(events, i, windowStart)
	if decrease <= priorMax {
		return nil
	}

	zv := zoneVersionAt(zones, k.zoneID, e.Time)
	if zv == nil {
		return nil
	}

	return p.persistSuddenCrowdEvent(ctx, k, zv, e, decrease, maxCount, priorMax, windowStart, baselineCache)
}

// maxPriorDecreaseInWindow returns the highest decrease recorded in [windowStart, events[idx].Time).
func maxPriorDecreaseInWindow(events []repository.ZoneObjectCount, idx int, windowStart time.Time) int {
	prevMax := 0
	for j := idx - 1; j >= 0; j-- {
		if events[j].Time.Before(windowStart) {
			break
		}
		d, _, _ := calculate20sDecrease(events, j)
		if d > prevMax {
			prevMax = d
		}
	}
	return prevMax
}

func (p *Processor) lookupSuddenCrowdBaseline(
	ctx context.Context,
	cache map[suddenCrowdBaselineCacheKey]cachedSuddenCrowdBaseline,
	channel, zvID, objectType string,
	weekday, slot int16,
) (domain.BaselineRecord, bool, error) {
	lk := suddenCrowdBaselineCacheKey{
		channel:       channel,
		zoneVersionID: zvID,
		objectType:    objectType,
		weekday:       weekday,
		slot:          slot,
	}
	if cached, ok := cache[lk]; ok {
		return cached.rec, cached.found, nil
	}
	rec, found, err := p.writer.LatestBaseline(ctx, repository.BaselineLookup{
		CameraID:      p.cameraID,
		ChannelID:     channel,
		ZoneVersionID: &zvID,
		ObjectType:    objectType,
		EventTypeID:   suddenCrowdEventTypeID,
		MetricName:    suddenCrowdMetricName,
		Weekday:       weekday,
		TimeSlot:      slot,
		Timezone:      p.timezone,
		BufferMinutes: p.bufferMinutes,
		IncludeStubs:  p.demoStubs,
	})
	if err != nil {
		return domain.BaselineRecord{}, false, err
	}
	cache[lk] = cachedSuddenCrowdBaseline{rec: rec, found: found}
	return rec, found, nil
}

func (p *Processor) persistSuddenCrowdEvent(
	ctx context.Context,
	k suddenCrowdKey,
	zv *domain.ZoneVersion,
	e repository.ZoneObjectCount,
	decrease, maxCount, priorMax int,
	windowStart time.Time,
	baselineCache map[suddenCrowdBaselineCacheKey]cachedSuddenCrowdBaseline,
) error {
	local := e.Time.In(p.loc)
	slot := TimeSlot(local)
	weekday := ISOWeekday(local)

	baseline, found, err := p.lookupSuddenCrowdBaseline(
		ctx, baselineCache, k.channel, zv.ZoneVersionID, k.objectType, weekday, slot,
	)
	if err != nil {
		return err
	}

	eventID := StableEventID(p.cameraID, k.channel, zv.ZoneVersionID+":"+k.objectType, e.Time, suddenCrowdEventTypeID)
	zvID := zv.ZoneVersionID

	attrs := map[string]any{
		"camera_id":       p.cameraID,
		"channel_id":      k.channel,
		"zone_id":         k.zoneID,
		"zone_version_id": zv.ZoneVersionID,
		"object_type":     k.objectType,
		"count_decrease":  decrease,
		"highest_count":   maxCount,
		"latest_count":    e.Count,
		"window_seconds":  20,
		"window_start":    windowStart.Format(time.RFC3339Nano),
		"window_end":      e.Time.Format(time.RFC3339Nano),
	}
	if e.EventID != "" {
		attrs["source_event_id"] = e.EventID
	}

	metrics := []domain.EventMetric{
		{Name: "count_decrease", Value: float64(decrease), Unit: "objects"},
		{Name: "highest_count", Value: float64(maxCount), Unit: "objects"},
		{Name: "latest_count", Value: float64(e.Count), Unit: "objects"},
		{Name: "window_seconds", Value: 20.0, Unit: "seconds"},
	}

	event := domain.EventRecord{
		EventID:       eventID,
		EventTypeID:   suddenCrowdEventTypeID,
		CameraID:      p.cameraID,
		ChannelID:     k.channel,
		ZoneVersionID: &zvID,
		ObjectType:    k.objectType,
		StartTime:     windowStart,
		EndTime:       &e.Time,
		Attributes:    attrs,
		Metrics:       metrics,
		CreatedAt:     e.Time,
	}

	ruleKey := baselineKey{
		channel: k.channel, zoneVersionID: zv.ZoneVersionID, objectType: k.objectType,
		eventType: suddenCrowdEventTypeID, metric: suddenCrowdMetricName, weekday: weekday, slot: slot,
	}
	var limit crowdLimit
	if !found {
		// U2-21-06: When sufficient historical data is unavailable, do not perform a statistical
		// anomaly assessment; only a user's own limit for the context applies (T3-31).
		own, ok, err := p.userLimit(ctx, ruleKey, e.Time)
		if err != nil {
			return err
		}
		if !ok {
			return p.writer.WriteEvent(ctx, event)
		}
		limit = crowdLimit{threshold: own, origin: userLimitOrigin(), slot: slot}
	} else {
		p99Threshold := baseline.Statistics.P99
		p.recordDefaultThreshold(ctx, baseline, p99Threshold)
		attrs["p99_threshold"] = p99Threshold
		event.Metrics = append(event.Metrics, domain.EventMetric{
			Name: "p99_threshold", Value: p99Threshold, Unit: "objects",
		})
		event.BaselineIDs = []string{baseline.BaselineID}

		// The user's rule for the context at the count's own time can replace the P99 or turn
		// flagging off (T3-24).
		threshold, origin, flag, err := p.userThreshold(ctx, ruleKey, e.Time, p99Threshold, baseline.Statistics)
		if err != nil {
			return err
		}
		if !flag {
			return p.writer.WriteEvent(ctx, event)
		}
		limit = crowdLimit{threshold: threshold, origin: origin, slot: slot}
	}

	// If decrease does not exceed the threshold, record normal event with is_anomaly = false
	if float64(decrease) <= limit.threshold {
		return p.writer.WriteEvent(ctx, event)
	}

	// U2-21-04: Only record an anomaly when the 20-second count decrease increases above
	// the threshold. If an earlier event in the same 20-second window already exceeded it,
	// update the existing anomaly to record the peak count decrease.
	// Across a :00 or :30 slot boundary where the previous slot had a higher threshold, priorMax
	// can exceed this slot's threshold even though no anomaly was created yet; fall back to
	// creating one if UpdateSuddenCrowdAnomaly finds no active anomaly in the window.
	if float64(priorMax) > limit.threshold {
		return p.updateOrCreateSuddenCrowdAnomaly(ctx, k, e, zv, event, baseline, decrease, maxCount, limit, windowStart)
	}

	return p.createSuddenCrowdAnomaly(ctx, k, e, zv, event, baseline, decrease, maxCount, limit)
}

// crowdLimit is what a count drop is compared with: the threshold, where it came from (the
// baseline's P99 or a user's rule, T3-24 and T3-31) and the half-hour slot it belongs to.
type crowdLimit struct {
	threshold float64
	origin    thresholdOrigin
	slot      int16
}

func (p *Processor) updateOrCreateSuddenCrowdAnomaly(
	ctx context.Context,
	k suddenCrowdKey,
	e repository.ZoneObjectCount,
	zv *domain.ZoneVersion,
	event domain.EventRecord,
	baseline domain.BaselineRecord,
	decrease, maxCount int,
	limit crowdLimit,
	windowStart time.Time,
) error {
	score, scoreMethod := zoneCountScore(float64(decrease), limit.threshold, baseline.Statistics, limit.origin)
	explanation := formatSuddenCrowdExplanation(k.objectType, k.zoneID, decrease, maxCount, e.Count, limit)
	thresholdCopy := limit.threshold
	sourceCopy := limit.origin.source
	var baselineIDPtr *string
	if baseline.BaselineID != "" {
		bID := baseline.BaselineID
		baselineIDPtr = &bID
	}
	update := repository.SuddenCrowdUpdate{
		EventTypeID:      suddenCrowdEventTypeID,
		CameraID:         p.cameraID,
		ChannelID:        k.channel,
		ZoneVersionID:    zv.ZoneVersionID,
		ObjectType:       k.objectType,
		WindowStart:      windowStart,
		WindowEnd:        e.Time,
		PeakDecrease:     decrease,
		HighestCount:     maxCount,
		LatestCount:      e.Count,
		Score:            score,
		Explanation:      explanation,
		ThresholdValue:   &thresholdCopy,
		ThresholdSource:  &sourceCopy,
		DefaultThreshold: limit.origin.learned,
		BaselineID:       baselineIDPtr,
		ScoreMethod:      scoreMethod,
		BaselineP95:      baseline.Statistics.P95,
	}
	res, err := p.writer.UpdateSuddenCrowdAnomaly(ctx, update)
	if err != nil {
		return fmt.Errorf("update sudden crowd disappearance anomaly: %w", err)
	}
	if !res.Found {
		return p.createSuddenCrowdAnomaly(ctx, k, e, zv, event, baseline, decrease, maxCount, limit)
	}
	if res.Updated {
		p.logger.Info("sudden crowd disappearance anomaly updated to new peak decrease",
			zap.String("channel", k.channel),
			zap.String("zone_id", k.zoneID),
			zap.String("object", k.objectType),
			zap.Int("peak_decrease", decrease),
		)
	}
	return nil
}

func (p *Processor) createSuddenCrowdAnomaly(
	ctx context.Context,
	k suddenCrowdKey,
	e repository.ZoneObjectCount,
	zv *domain.ZoneVersion,
	event domain.EventRecord,
	baseline domain.BaselineRecord,
	decrease, maxCount int,
	limit crowdLimit,
) error {
	event.IsAnomaly = true
	thresholdCopy := limit.threshold
	score, scoreMethod := zoneCountScore(float64(decrease), limit.threshold, baseline.Statistics, limit.origin)
	anomaly := domain.AnomalyRecord{
		AnomalyID:        StableAnomalyID(event.EventID, suddenCrowdAnomalyType, suddenCrowdRuleVersion),
		EventID:          event.EventID,
		BaselineID:       baseline.BaselineID,
		ObjectType:       k.objectType,
		AnomalyType:      suddenCrowdAnomalyType,
		ObservedValue:    float64(decrease),
		ThresholdValue:   &thresholdCopy,
		BaselineP95:      baseline.Statistics.P95,
		Score:            score,
		ScoreMethod:      scoreMethod,
		ThresholdSource:  limit.origin.source,
		DefaultThreshold: limit.origin.learned,
		RuleVersion:      suddenCrowdRuleVersion,
		Explanation:      formatSuddenCrowdExplanation(k.objectType, k.zoneID, decrease, maxCount, e.Count, limit),
		DetectedAt:       e.Time,
	}

	inserted, err := p.writer.WriteAnomaly(ctx, event, anomaly)
	if err != nil {
		return fmt.Errorf("write sudden crowd disappearance anomaly: %w", err)
	}
	if inserted {
		p.logger.Info("sudden crowd disappearance detected and written",
			zap.String("channel", k.channel),
			zap.String("zone_id", k.zoneID),
			zap.String("object", k.objectType),
			zap.Int("decrease", decrease),
			zap.Float64("threshold", limit.threshold),
			zap.String("threshold_source", limit.origin.source),
		)
	}
	return nil
}

func formatSuddenCrowdExplanation(objectType, zoneID string, decrease, maxCount, latestCount int, limit crowdLimit) string {
	return fmt.Sprintf(
		"%s count in zone %s dropped by %d objects within 20s (from %d to %d); threshold was %s.",
		capitalizeClassLabel(objectType), zoneID, decrease, maxCount, latestCount,
		zoneCountThresholdText(limit.threshold, limit.origin, limit.slot),
	)
}

// appendSuddenCrowdDisappearanceBaselines computes P99 historical 20s count-decrease baselines
// per historical 30-minute interval across the training window (U2-21-02).
func (p *Processor) appendSuddenCrowdDisappearanceBaselines(
	ctx context.Context,
	recalcNow, trainingStart, trainingEnd time.Time,
	clippedByZoom bool,
	recs *[]domain.BaselineRecord,
) error {
	readStart := trainingStart.Add(-suddenCrowdLookback)
	raw, err := p.reader.QueryZoneObjectCounts(ctx, readStart, trainingEnd)
	if err == nil {
		raw, err = p.withHeldCounts(ctx, raw, readStart)
	}
	if err != nil {
		return fmt.Errorf("query historical zone object counts: %w", err)
	}
	if clippedByZoom {
		filtered := raw[:0]
		for _, e := range raw {
			if !e.Time.Before(trainingStart) {
				filtered = append(filtered, e)
			}
		}
		raw = filtered
	}
	if len(raw) == 0 {
		return nil
	}

	grouped, keys := groupAndSortSuddenCrowdEvents(raw)
	zoneCache := make(map[string][]domain.ZoneVersion)
	buckets := make(map[baselineKey][]float64)

	from := trainingStart.Truncate(30 * time.Minute)
	if trainingStart.After(from) {
		from = from.Add(30 * time.Minute)
	}
	to := trainingEnd.Truncate(30 * time.Minute)
	if to.Before(trainingEnd) {
		to = to.Add(30 * time.Minute)
	}

	for _, k := range keys {
		events := grouped[k]
		sort.SliceStable(events, func(i, j int) bool { return events[i].Time.Before(events[j].Time) })

		zones, err := p.getChannelZonesInWindow(ctx, k.channel, trainingStart, trainingEnd, zoneCache)
		if err != nil {
			return err
		}

		maxDecreases := calculateMaxIntervalDecreases(events, from, to)
		p.populateSuddenCrowdBuckets(k, zones, maxDecreases, from, to, buckets)
	}

	records := p.buildSuddenCrowdBaselineRecords(buckets, recalcNow, trainingStart, trainingEnd)
	*recs = append(*recs, records...)
	return nil
}

func calculateMaxIntervalDecreases(events []repository.ZoneObjectCount, trainingStart, trainingEnd time.Time) []float64 {
	const intervalDuration = 30 * time.Minute
	numIntervals := 0
	for t := trainingStart; t.Before(trainingEnd); t = t.Add(intervalDuration) {
		numIntervals++
	}
	if numIntervals == 0 {
		return nil
	}
	maxDecreases := make([]float64, numIntervals)
	for idx, e := range events {
		if e.Time.Before(trainingStart) || !e.Time.Before(trainingEnd) {
			continue
		}
		intervalIdx := int(e.Time.Sub(trainingStart) / intervalDuration)
		if intervalIdx < 0 || intervalIdx >= numIntervals {
			continue
		}
		decrease, _, _ := calculate20sDecrease(events, idx)
		if float64(decrease) > maxDecreases[intervalIdx] {
			maxDecreases[intervalIdx] = float64(decrease)
		}
	}
	return maxDecreases
}

func (p *Processor) populateSuddenCrowdBuckets(
	k suddenCrowdKey,
	zones []domain.ZoneVersion,
	maxDecreases []float64,
	trainingStart, trainingEnd time.Time,
	buckets map[baselineKey][]float64,
) {
	const intervalDuration = 30 * time.Minute
	intervalIdx := 0
	for intervalStart := trainingStart; intervalStart.Before(trainingEnd); intervalStart = intervalStart.Add(intervalDuration) {
		if intervalIdx >= len(maxDecreases) {
			break
		}
		maxDecrease := maxDecreases[intervalIdx]
		intervalIdx++

		// U2-21-02: Non-decrease intervals (maxDecrease <= 0) are excluded so that normal
		// quiet intervals do not dilute the positive count-decrease distribution and collapse
		// P99 to 0 (which would prevent meaningful exceedance evaluation).
		if maxDecrease <= 0 {
			continue
		}

		zv := zoneVersionAt(zones, k.zoneID, intervalStart)
		if zv == nil {
			continue
		}
		p.addIntervalDecreaseToSlots(k, zv.ZoneVersionID, intervalStart, maxDecrease, buckets)
	}
}

func (p *Processor) addIntervalDecreaseToSlots(
	k suddenCrowdKey,
	zvID string,
	intervalStart time.Time,
	maxDecrease float64,
	buckets map[baselineKey][]float64,
) {
	for _, ctx := range p.baselineContexts(intervalStart) {
		bk := baselineKey{
			channel:       k.channel,
			zoneVersionID: zvID,
			objectType:    k.objectType,
			eventType:     suddenCrowdEventTypeID,
			metric:        suddenCrowdMetricName,
			weekday:       ctx[0],
			slot:          ctx[1],
		}
		buckets[bk] = append(buckets[bk], maxDecrease)
	}
}

func (p *Processor) buildSuddenCrowdBaselineRecords(
	buckets map[baselineKey][]float64,
	recalcNow, trainingStart, trainingEnd time.Time,
) []domain.BaselineRecord {
	bKeys := make([]baselineKey, 0, len(buckets))
	for bk := range buckets {
		bKeys = append(bKeys, bk)
	}
	sortBaselineKeys(bKeys)

	var recs []domain.BaselineRecord
	for _, bk := range bKeys {
		vals := buckets[bk]
		if len(vals) == 0 {
			continue
		}
		stats := percentileStatistics(vals)
		validIntervals := int64(1)
		zvID := bk.zoneVersionID
		// The detector's own threshold is the P99, which a user's rule can replace (T3-24).
		p99 := stats.P99
		recs = append(recs, domain.BaselineRecord{
			CameraID:           p.cameraID,
			ChannelID:          bk.channel,
			ZoneVersionID:      &zvID,
			ObjectType:         bk.objectType,
			EventTypeID:        suddenCrowdEventTypeID,
			MetricName:         suddenCrowdMetricName,
			Unit:               suddenCrowdUnit,
			Weekday:            bk.weekday,
			TimeSlot:           bk.slot,
			Timezone:           p.timezone,
			BufferMinutes:      p.bufferMinutes,
			TrainingStart:      trainingStart,
			TrainingEnd:        trainingEnd,
			SampleCount:        int64(len(vals)),
			ValidIntervalCount: &validIntervals,
			Statistics:         stats,
			DefaultThreshold:   &p99,
			CalculationVersion: "v1",
			ComputedAt:         recalcNow,
			ValidFrom:          recalcNow,
		})
	}
	return recs
}

func (p *Processor) getChannelZonesInWindow(
	ctx context.Context,
	channelID string,
	windowStart, windowEnd time.Time,
	cache map[string][]domain.ZoneVersion,
) ([]domain.ZoneVersion, error) {
	if zones, ok := cache[channelID]; ok {
		return zones, nil
	}
	active, err := p.writer.ZoneVersionsInWindow(ctx, p.cameraID, channelID, windowStart, windowEnd)
	if err != nil {
		return nil, fmt.Errorf("query zone versions for channel %s: %w", channelID, err)
	}
	cache[channelID] = active
	return active, nil
}
