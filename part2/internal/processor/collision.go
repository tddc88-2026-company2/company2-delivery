package processor

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// collisionWindow is how far before or after a near_other_track event a braking
// may be and still belong to that interaction (T2-04 v2, decided 17 Nov).
const collisionWindow = 2 * time.Second

// collisionDelay is how long after a meeting it is first evaluated: its whole
// braking window, plus time for Part 1's asynchronous InfluxDB writer (batches
// of 100, flushed at least every second) to store the last braking in it.
const collisionDelay = collisionWindow + 3*time.Second

// collisionRepeatGap is how soon after the pair's previous meeting of the same kind
// (above threshold, or not) the same two tracks may meet again without a second
// event being recorded, so a chain of such meetings no more than this apart is one
// event, however long it runs. Part 1
// reports a pair again each time they come back within PROXIMITY_DISTANCE, so one
// incident can give several meetings (decided 24 Nov in a review). Collisions
// of one track with several others are separate, since each is between two objects.
const collisionRepeatGap = 5 * time.Second

// collisionRuleVersion is stored on every suspected collision of the two-track
// definition. v1 was CollisionRule, one track's |acceleration| of any sign.
const collisionRuleVersion = "v2"

// collisionLookback is how far before the batch runCollisions reads: the repeat
// gap and the braking window before the first meeting it evaluates, which lies
// collisionDelay before the batch. The cycle reader reads it once for all.
const collisionLookback = collisionDelay + collisionRepeatGap + collisionWindow

// collisionSide is one of the two tracks of an interaction and its strongest
// braking within collisionWindow, compared with its own braking baseline.
type collisionSide struct {
	trackID, class string
	braking        repository.TrackAcceleration
	value          float64
	zoneVersion    *domain.ZoneVersion
	baselineID     string
	stats          domain.BaselineStatistics
	threshold      float64
	origin         thresholdOrigin
	exceeded       bool
	score          float64
}

// runCollisions records one suspected collision for every near_other_track
// between two Human or Car tracks where at least one of them brakes within
// collisionWindow harder than the P99 of its own braking baseline
// (CollisionBrakingRule: same class, zone, weekday and slot). Each track is
// compared by its strongest braking in the window, and a track without a
// baseline leaves the decision to the other one. When both exceed, the side
// furthest above its own normal fills the anomaly, also when one of them is
// flagged by a user's limit only (fillsBefore). A meeting with braking that
// exceeds no threshold is written as a normal event; one without braking is not
// written.
//
// The meetings evaluated are those of [start, end) moved back by
// collisionDelay, so the braking up to 2 s after a meeting has always arrived
// when it is evaluated: an event's details are written once, by its first
// evaluation. Consecutive cycles still cover every meeting, and reruns write
// nothing new, because the event ID comes from the pair and the meeting time.
//
// A meeting within collisionRepeatGap after the pair's previous meeting of the same
// kind (above threshold, or not) belongs to that one and writes nothing. The
// meetings of the collisionRepeatGap before the batch are evaluated again, without
// writing, so this holds across cycles and reruns without stored state.
// Requirement: U2-04-05, U2-04-06, U2-04-07, U2-04-08
func (p *Processor) runCollisions(ctx context.Context, start, end time.Time) error {
	meetingStart, meetingEnd := start.Add(-collisionDelay), end.Add(-collisionDelay)
	lookbackStart := meetingStart.Add(-collisionRepeatGap)
	nears, err := p.reader.QueryNearOtherTracks(ctx, lookbackStart, meetingEnd)
	if err != nil {
		return err
	}
	if len(nears) == 0 {
		return nil
	}
	windowStart := lookbackStart.Add(-collisionWindow)
	accelerations, err := p.reader.QueryAccelerations(ctx, windowStart, end)
	if err != nil {
		return err
	}
	// Part 1 may report one meeting from each track's side; in a fixed order
	// both reports are the same, so either one stores the same event.
	for i := range nears {
		nears[i] = canonicalPair(nears[i])
	}
	sort.SliceStable(nears, func(i, j int) bool {
		if !nears[i].Time.Equal(nears[j].Time) {
			return nears[i].Time.Before(nears[j].Time)
		}
		return pairKey(nears[i]) < pairKey(nears[j])
	})
	seen := make(map[string]bool)
	lastMeeting := make(map[string]time.Time)
	zoneCache := make(map[string][]domain.ZoneVersion)
	baselines := make(map[baselineKey]cachedBaseline)
	for _, n := range nears {
		if n.TrackID == n.TrackID2 || !collisionClass(n.ObjectType) || !collisionClass(n.ObjectType2) {
			continue
		}
		pair := n.ChannelID + "|" + pairKey(n)
		key := pair + "|" + n.Time.UTC().Format(time.RFC3339Nano)
		if seen[key] {
			continue
		}
		seen[key] = true
		event, anomaly, err := p.evaluateCollision(ctx, n, accelerations, windowStart, end, zoneCache, baselines)
		if err != nil {
			return err
		}
		if event == nil {
			continue
		}
		// Anomalies and normal events chain separately, so a hard braking
		// right after a weak one is still a collision.
		chain := pair + "|normal"
		if anomaly != nil {
			chain = pair + "|anomaly"
		}
		last, seenBefore := lastMeeting[chain]
		lastMeeting[chain] = n.Time
		if seenBefore && n.Time.Sub(last) <= collisionRepeatGap {
			continue
		}
		// Lookback meetings were written, or left out, by an earlier cycle.
		if n.Time.Before(meetingStart) {
			continue
		}
		if err := p.writeCollision(ctx, n, *event, anomaly); err != nil {
			return err
		}
	}
	return nil
}

// writeCollision writes one interaction's event, with its anomaly when it has one.
func (p *Processor) writeCollision(ctx context.Context, n repository.NearOtherTrack, event domain.EventRecord, anomaly *domain.AnomalyRecord) error {
	if anomaly == nil {
		if err := p.writer.WriteEvent(ctx, event); err != nil {
			return fmt.Errorf("write collision event: %w", err)
		}
		return nil
	}
	inserted, err := p.writer.WriteAnomaly(ctx, event, *anomaly)
	if err != nil {
		return fmt.Errorf("write collision anomaly: %w", err)
	}
	if inserted {
		p.logger.Info("anomaly detected and written",
			zap.String("rule", "collision"), zap.String("channel", n.ChannelID),
			zap.String("object", anomaly.ObjectType), zap.String("track_id", event.TrackID),
			zap.String("track_id_2", otherTrack(n, event.TrackID)),
			zap.Float64("value", anomaly.ObservedValue), zap.Float64("threshold", *anomaly.ThresholdValue),
			zap.Float64("score", anomaly.Score))
	}
	return nil
}

// canonicalPair returns n with the smaller track ID first, swapping the
// second track's class and position with it.
func canonicalPair(n repository.NearOtherTrack) repository.NearOtherTrack {
	if n.TrackID2 < n.TrackID {
		n.TrackID, n.TrackID2 = n.TrackID2, n.TrackID
		n.ObjectType, n.ObjectType2 = n.ObjectType2, n.ObjectType
		n.Position, n.Position2 = n.Position2, n.Position
	}
	return n
}

// pairKey names the two tracks of n in a fixed order.
func pairKey(n repository.NearOtherTrack) string {
	a, b := n.TrackID, n.TrackID2
	if b < a {
		a, b = b, a
	}
	return a + "|" + b
}

// evaluateCollision compares both tracks of one interaction with their braking
// baselines and returns its event, and its anomaly when a threshold is exceeded;
// no event when neither track brakes.
func (p *Processor) evaluateCollision(ctx context.Context, n repository.NearOtherTrack, accelerations []repository.TrackAcceleration, start, end time.Time, zoneCache map[string][]domain.ZoneVersion, baselines map[baselineKey]cachedBaseline) (*domain.EventRecord, *domain.AnomalyRecord, error) {
	var sides []collisionSide
	for _, track := range [][2]string{{n.TrackID, n.ObjectType}, {n.TrackID2, n.ObjectType2}} {
		braking, ok := strongestBraking(accelerations, n.ChannelID, track[0], n.Time)
		if !ok {
			continue
		}
		side, err := p.collisionSide(ctx, n.ChannelID, track[0], normalizedClass(track[1]), braking, start, end, zoneCache, baselines)
		if err != nil {
			return nil, nil, err
		}
		sides = append(sides, side)
	}
	if len(sides) == 0 {
		return nil, nil, nil
	}

	lead := 0
	for i, s := range sides[1:] {
		if fillsBefore(s, sides[lead]) {
			lead = i + 1
		}
	}
	trigger := sides[lead]

	var baselineIDs []string
	for _, s := range sides {
		if s.baselineID != "" {
			baselineIDs = append(baselineIDs, s.baselineID)
		}
	}
	event := p.collisionEvent(n, trigger, baselineIDs)
	if !trigger.exceeded {
		event.IsAnomaly = false
		return &event, nil, nil
	}

	const anomalyType = "suspected_collision"
	unit := CollisionBrakingRule{}.Unit()
	scoreMethod := "percentile"
	explanation := fmt.Sprintf("Suspected collision: %s %s braked %.2f image units/s² within %ds of meeting %s, above its P99 (%.2f image units/s²).",
		capitalizeClassLabel(trigger.class), trigger.trackID, trigger.value, int(collisionWindow.Seconds()),
		otherTrack(n, trigger.trackID), trigger.threshold)
	switch {
	case trigger.origin.userRule() && trigger.baselineID == "":
		scoreMethod = userLimitScoreMethod
		explanation = userLimitExplanation(trigger.class, trigger.value, trigger.threshold, unit)
	case trigger.origin.userRule():
		explanation = userThresholdExplanation(trigger.class, trigger.value, trigger.threshold, unit, trigger.stats)
	}
	threshold := trigger.threshold
	anomaly := domain.AnomalyRecord{
		AnomalyID:        StableAnomalyID(event.EventID, anomalyType, collisionRuleVersion),
		EventID:          event.EventID,
		BaselineID:       trigger.baselineID,
		ObjectType:       trigger.class,
		AnomalyType:      anomalyType,
		ObservedValue:    trigger.value,
		ThresholdValue:   &threshold,
		BaselineP95:      trigger.stats.P95,
		Score:            trigger.score,
		ScoreMethod:      scoreMethod,
		ThresholdSource:  trigger.origin.source,
		DefaultThreshold: trigger.origin.learned,
		RuleVersion:      collisionRuleVersion,
		Explanation:      explanation,
		DetectedAt:       trigger.braking.Time,
	}
	return &event, &anomaly, nil
}

// strongestBraking returns the braking (negative acceleration) of trackID on
// channel within collisionWindow of at with the largest magnitude; on a tie the
// earliest.
func strongestBraking(accelerations []repository.TrackAcceleration, channel, trackID string, at time.Time) (repository.TrackAcceleration, bool) {
	var best repository.TrackAcceleration
	found := false
	for _, a := range accelerations {
		if a.ChannelID != channel || a.TrackID != trackID || a.Acceleration >= 0 ||
			absDuration(a.Time.Sub(at)) > collisionWindow {
			continue
		}
		if !found || -a.Acceleration > -best.Acceleration ||
			(a.Acceleration == best.Acceleration && a.Time.Before(best.Time)) {
			best, found = a, true
		}
	}
	return best, found
}

// collisionSide compares one track's braking with the braking baseline of its
// class, zone, weekday and slot, after the user's rule for that context (T3-24).
// Without a baseline only a user's own limit can flag it (T3-31).
// Requirement: U2-04-05, U2-04-06
func (p *Processor) collisionSide(ctx context.Context, channel, trackID, class string, braking repository.TrackAcceleration, start, end time.Time, zoneCache map[string][]domain.ZoneVersion, baselines map[baselineKey]cachedBaseline) (collisionSide, error) {
	rule := CollisionBrakingRule{}
	side := collisionSide{trackID: trackID, class: class, braking: braking, value: math.Abs(braking.Acceleration)}
	zv, err := p.resolveObservationZone(ctx, channel, start, end, braking.Time, boundingBoxGroundPoint(braking.BoundingBox), zoneCache)
	if err != nil {
		return side, err
	}
	side.zoneVersion = zv
	local := braking.Time.In(p.loc)
	k := baselineKey{
		channel: channel, objectType: class, eventType: rule.EventTypeID(class), metric: rule.MetricName(),
		weekday: ISOWeekday(local), slot: TimeSlot(local),
	}
	var zoneVersionID *string
	if zv != nil {
		k.zoneVersionID = zv.ZoneVersionID
		zoneVersionID = &zv.ZoneVersionID
	}
	// One baseline lookup per context and run, like the Rule loop's one per group.
	cached, ok := baselines[k]
	if !ok {
		if cached.stored, cached.found, err = p.collisionBaseline(ctx, k, zoneVersionID, rule, start, end); err != nil {
			return side, err
		}
		baselines[k] = cached
	}
	stored, found := cached.stored, cached.found
	if !found {
		limit, _, ok, err := p.userLimitWithoutBaseline(ctx, k, braking.Time, rule)
		if err != nil {
			return side, fmt.Errorf("read threshold rule: %w", err)
		}
		if ok {
			side.threshold, side.origin, side.exceeded = limit, userLimitOrigin(), side.value > limit
			side.score = rule.Score(side.value, limit, nil)
		}
		return side, nil
	}

	side.baselineID, side.stats = stored.BaselineID, stored.Statistics
	threshold, _, _ := rule.ThresholdFor(class, stored.Statistics)
	flag := true
	side.origin = defaultOrigin(threshold)
	if override, hasRule, err := p.thresholdOverride(ctx, k, braking.Time); err != nil {
		return side, err
	} else if hasRule {
		var changed bool
		learned := threshold
		threshold, changed, flag = overriddenThreshold(override, threshold, stored.Statistics)
		side.origin = originOf(override, changed, learned)
	}
	side.threshold = threshold
	side.exceeded = flag && side.value > threshold
	side.score = rule.Score(side.value, threshold, &stored.Statistics)
	return side, nil
}

// cachedBaseline is a context's baseline as a detector looked it up once per run.
type cachedBaseline struct {
	stored domain.BaselineRecord
	found  bool
}

// collisionBaseline reads the latest braking baseline of k, or writes its demo stub.
func (p *Processor) collisionBaseline(ctx context.Context, k baselineKey, zoneVersionID *string, rule CollisionBrakingRule, start, end time.Time) (domain.BaselineRecord, bool, error) {
	stored, found, err := p.writer.LatestBaseline(ctx, repository.BaselineLookup{
		CameraID: p.cameraID, ChannelID: k.channel, ZoneVersionID: zoneVersionID,
		ObjectType: k.objectType, EventTypeID: k.eventType, MetricName: k.metric,
		Weekday: k.weekday, TimeSlot: k.slot, Timezone: p.timezone, BufferMinutes: p.bufferMinutes,
		IncludeStubs: p.demoStubs,
	})
	if err != nil {
		return stored, false, fmt.Errorf("read collision baseline: %w", err)
	}
	if !found && p.demoStubs {
		// The Rule loop never evaluates the training-only braking rule, so
		// its demo stub is written here, where the baseline is read.
		stored.BaselineID, stored.Statistics, err = p.writeColdStartBaseline(ctx, k, rule, start, end, end)
		return stored, err == nil, err
	}
	return stored, found, nil
}

// collisionEvent builds the event of one interaction, linked to both tracks as
// subjects and filled from trigger, the side whose braking decided it.
// Requirement: U2-04-07, U2-04-08
func (p *Processor) collisionEvent(n repository.NearOtherTrack, trigger collisionSide, baselineIDs []string) domain.EventRecord {
	startTime, endTime := n.Time, trigger.braking.Time
	if endTime.Before(startTime) {
		startTime, endTime = endTime, startTime
	}
	attributes := map[string]any{
		"track_id":                  n.TrackID,
		"object_type":               normalizedClass(n.ObjectType),
		"track_id_2":                n.TrackID2,
		"object_type_2":             normalizedClass(n.ObjectType2),
		"triggering_track_id":       trigger.trackID,
		"acceleration":              trigger.braking.Acceleration,
		"braking_magnitude":         trigger.value,
		"near_other_track_event_id": n.EventID,
		"acceleration_event_id":     trigger.braking.EventID,
	}
	if n.Position != nil {
		attributes["position"] = map[string]any{"x": n.Position.X, "y": n.Position.Y}
	}
	if n.Position2 != nil {
		attributes["position_2"] = map[string]any{"x": n.Position2.X, "y": n.Position2.Y}
	}
	if n.Distance != nil {
		attributes["distance"] = *n.Distance
	}
	if trigger.braking.Speed != nil {
		attributes["speed"] = *trigger.braking.Speed
	}
	if trigger.baselineID != "" {
		attributes["p99"] = trigger.stats.P99
		attributes["baseline_id"] = trigger.baselineID
	}
	var zoneVersionID *string
	if trigger.zoneVersion != nil {
		attributes["zone_id"] = trigger.zoneVersion.ZoneID
		attributes["zone_version_id"] = trigger.zoneVersion.ZoneVersionID
		zoneVersionID = &trigger.zoneVersion.ZoneVersionID
	}
	metrics := []domain.EventMetric{{Name: CollisionBrakingRule{}.MetricName(), Value: trigger.value, Unit: CollisionBrakingRule{}.Unit()}}
	if trigger.braking.Speed != nil {
		metrics = append(metrics, domain.EventMetric{Name: "speed", Value: *trigger.braking.Speed, Unit: FastMovementRule{}.Unit()})
	}
	return domain.EventRecord{
		EventID:       StableEventID(p.cameraID, n.ChannelID, pairKey(n), n.Time, suspectedCollisionEventTypeID),
		EventTypeID:   suspectedCollisionEventTypeID,
		CameraID:      p.cameraID,
		ChannelID:     n.ChannelID,
		ZoneVersionID: zoneVersionID,
		ObjectType:    trigger.class,
		TrackID:       trigger.trackID,
		StartTime:     startTime,
		EndTime:       &endTime,
		Attributes:    attributes,
		Metrics:       metrics,
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: n.TrackID, ObjectType: normalizedClass(n.ObjectType), Role: "subject"},
			{SourceTrackID: n.TrackID2, ObjectType: normalizedClass(n.ObjectType2), Role: "subject"},
		},
		CreatedAt:   trigger.braking.Time,
		IsAnomaly:   trigger.exceeded,
		BaselineIDs: baselineIDs,
	}
}

// excessRatio is how many times its threshold a side's braking is, or 0 without one.
// fillsBefore reports whether side s rather than l fills a collision's event and
// anomaly. A side that exceeds its threshold comes first. Between two that
// exceed, the higher score: the side furthest above its own normal, whether it
// was flagged against a baseline or by a user's limit only. Scores are
// capped at 1, so equal scores go to the side furthest above its own threshold
// by ratio, and then to a side with a baseline. Between two that do not exceed,
// a side with a baseline comes first, then the higher score.
func fillsBefore(s, l collisionSide) bool {
	if s.exceeded != l.exceeded {
		return s.exceeded
	}
	hasBaseline := func(c collisionSide) bool { return c.baselineID != "" }
	if !s.exceeded && hasBaseline(s) != hasBaseline(l) {
		return hasBaseline(s)
	}
	if s.score != l.score {
		return s.score > l.score
	}
	if rs, rl := excessRatio(s), excessRatio(l); rs != rl {
		return rs > rl
	}
	return hasBaseline(s) && !hasBaseline(l)
}

func excessRatio(s collisionSide) float64 {
	if !(s.threshold > 0) {
		return 0
	}
	return s.value / s.threshold
}

// otherTrack returns the track of n that is not trackID.
func otherTrack(n repository.NearOtherTrack, trackID string) string {
	if n.TrackID == trackID {
		return n.TrackID2
	}
	return n.TrackID
}
