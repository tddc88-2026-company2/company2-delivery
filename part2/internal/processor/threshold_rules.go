package processor

import (
	"context"
	"fmt"
	"math"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// A user can change the threshold of the baselines in the dashboard (T3-24).
// Part 3 stores each change as a rule in threshold_overrides and Part 2 applies
// it on top of the calculated baseline when it evaluates an observation; the
// baseline itself is never changed (design decision AD-16). Without a rule,
// every observation is evaluated exactly as before.

// booleanRateMetric and booleanRateUnit name the occurrence-rate baseline of a
// boolean event: its avg is the expected number of events per half hour (T2-18).
const (
	booleanRateMetric = "occurrence_rate"
	booleanRateUnit   = "events_per_30min"
)

// thresholdOverrideReader reads the user's threshold rules. The PostgreSQL
// repository implements it; a writer without it applies no rules.
type thresholdOverrideReader interface {
	ThresholdOverride(ctx context.Context, q repository.OverrideLookup) (domain.ThresholdOverride, bool, error)
}

// defaultThresholdWriter stores the rule's own threshold on a baseline that was
// written without one. The PostgreSQL repository implements it.
type defaultThresholdWriter interface {
	SetDefaultThreshold(ctx context.Context, baselineID string, threshold float64) error
}

// thresholdOverride returns the user's rule for the context of an observation
// group at time at, if there is one and the writer can read rules.
func (p *Processor) thresholdOverride(ctx context.Context, k baselineKey, at time.Time) (domain.ThresholdOverride, bool, error) {
	reader, ok := p.writer.(thresholdOverrideReader)
	if !ok {
		return domain.ThresholdOverride{}, false, nil
	}
	var zoneVersionID *string
	if k.zoneVersionID != "" {
		zvID := k.zoneVersionID
		zoneVersionID = &zvID
	}
	return reader.ThresholdOverride(ctx, repository.OverrideLookup{
		CameraID:      p.cameraID,
		ChannelID:     k.channel,
		ZoneVersionID: zoneVersionID,
		ObjectType:    k.objectType,
		EventTypeID:   k.eventType,
		MetricName:    k.metric,
		Weekday:       k.weekday,
		TimeSlot:      k.slot,
		At:            at,
	})
}

// overriddenThreshold applies a user's rule to the rule's own threshold. It
// returns the threshold to use, whether the rule changed it, and false for flag
// when the rule turns flagging off. A percentile the baseline lacks, or that is
// not a positive number, leaves the rule's own threshold. A user's value may be
// 0, which flags every value above 0.
// Requirement: U3-24-02, U3-24-03
func overriddenThreshold(o domain.ThresholdOverride, threshold float64, stats domain.BaselineStatistics) (float64, bool, bool) {
	var custom float64
	switch o.Mode {
	case domain.OverrideIgnore:
		return threshold, false, false
	case domain.OverrideP95:
		custom = stats.P95
	case domain.OverrideP99:
		custom = stats.P99
	case domain.OverrideValue:
		if o.Value == nil || !(*o.Value >= 0) || math.IsInf(*o.Value, 0) {
			return threshold, false, true
		}
		return *o.Value, *o.Value != threshold, true
	default:
		// default and flag keep the rule's own threshold.
		return threshold, false, true
	}
	if !(custom > 0) || math.IsInf(custom, 0) {
		return threshold, false, true
	}
	return custom, custom != threshold, true
}

// thresholdOrigin is where the threshold of an evaluation came from, stored
// with the anomaly so the dashboard can tell a user's threshold from the usual
// maximum.
type thresholdOrigin struct {
	// source is domain.OverrideDefault for the rule's own threshold, or the
	// mode of the user's rule that replaced it.
	source string
	// learned is the rule's own threshold for the baseline; nil when no
	// baseline had been learned.
	learned *float64
}

// originOf describes a threshold that started as the rule's own (learned) and
// went through the user's rule o; changed is what overriddenThreshold said.
func originOf(o domain.ThresholdOverride, changed bool, learned float64) thresholdOrigin {
	origin := thresholdOrigin{source: domain.OverrideDefault, learned: &learned}
	if changed {
		origin.source = o.Mode
	}
	return origin
}

// defaultOrigin describes the rule's own threshold, without a user's rule.
func defaultOrigin(learned float64) thresholdOrigin {
	return thresholdOrigin{source: domain.OverrideDefault, learned: &learned}
}

// userLimitOrigin describes a user's own limit where no baseline exists.
func userLimitOrigin() thresholdOrigin {
	return thresholdOrigin{source: domain.OverrideValue}
}

// userRule says whether a user's rule set the threshold.
func (o thresholdOrigin) userRule() bool {
	return o.source != "" && o.source != domain.OverrideDefault
}

// userThresholdExplanation explains an anomaly whose threshold a user's rule
// set. It names the threshold as the user's and gives the baseline's
// percentiles for comparison, since the rule's own text would call the
// threshold its P95 or P99.
func userThresholdExplanation(objectType string, value, threshold float64, unit string, stats domain.BaselineStatistics) string {
	return fmt.Sprintf("%s value %.2f %s exceeded the threshold %.2f %s set by a user (baseline p95=%.2f, p99=%.2f).",
		capitalizeClassLabel(objectType), value, unit, threshold, unit, stats.P95, stats.P99)
}

// recordDefaultThreshold stores the rule's own threshold on a stored baseline
// that lacks it, such as one written before migration 000023. A failure is
// only logged: the threshold is shown in the dashboard, not used for detection.
func (p *Processor) recordDefaultThreshold(ctx context.Context, stored domain.BaselineRecord, threshold float64) {
	if stored.DefaultThreshold != nil && *stored.DefaultThreshold == threshold {
		return
	}
	writer, ok := p.writer.(defaultThresholdWriter)
	if !ok || stored.BaselineID == "" {
		return
	}
	if err := writer.SetDefaultThreshold(ctx, stored.BaselineID, threshold); err != nil {
		p.logger.Warn("could not store the default threshold of a baseline",
			zap.String("baseline_id", stored.BaselineID), zap.Error(err))
	}
}

// defaultThreshold is the threshold rule uses for stats, for the baseline row,
// or nil when the rule does not evaluate them.
func defaultThreshold(rule Rule, objectType string, stats domain.BaselineStatistics) *float64 {
	if rule == nil {
		return nil
	}
	threshold, _, ok := rule.ThresholdFor(objectType, stats)
	if !ok {
		return nil
	}
	return &threshold
}

// userValueLimit extracts a finite limit of 0 or more from a value override rule,
// returning false when o does not specify a valid user limit.
func userValueLimit(o domain.ThresholdOverride) (float64, bool) {
	if o.Mode != domain.OverrideValue || o.Value == nil {
		return 0, false
	}
	limit := *o.Value
	if !(limit >= 0) || math.IsInf(limit, 0) {
		return 0, false
	}
	return limit, true
}

// observationThreshold is what the user's rule at one observation's time makes
// of a detector's own threshold: the threshold to use, where it came from, and
// false for flag when the rule turns flagging off.
type observationThreshold struct {
	threshold float64
	origin    thresholdOrigin
	flag      bool
}

// userThreshold applies the user's rule for k at time at to learned, a
// detector's own threshold for a baseline with stats (T3-24). It returns the
// threshold to use, where it came from, and false when the rule turns flagging
// off. Without a rule it returns learned as the default.
// Requirement: U3-24-02, U3-24-03
func (p *Processor) userThreshold(ctx context.Context, k baselineKey, at time.Time, learned float64, stats domain.BaselineStatistics) (float64, thresholdOrigin, bool, error) {
	o, found, err := p.thresholdOverride(ctx, k, at)
	if err != nil {
		return 0, thresholdOrigin{}, false, fmt.Errorf("read threshold rule: %w", err)
	}
	if !found {
		return learned, defaultOrigin(learned), true, nil
	}
	threshold, changed, flag := overriddenThreshold(o, learned, stats)
	return threshold, originOf(o, changed, learned), flag, nil
}

// userLimit returns the user's own limit (a value rule) for k at time at, for
// a detector that is not a Rule and has no baseline for k yet (T3-31), or
// false when none applies.
// Requirement: U3-31-03
func (p *Processor) userLimit(ctx context.Context, k baselineKey, at time.Time) (float64, bool, error) {
	o, found, err := p.thresholdOverride(ctx, k, at)
	if err != nil {
		return 0, false, fmt.Errorf("read threshold rule: %w", err)
	}
	if !found {
		return 0, false, nil
	}
	limit, ok := userValueLimit(o)
	return limit, ok, nil
}

// zoneCountScore scores a zone count (occupancy or the size of a drop) by
// its distance above the applied threshold: on the baseline's scale, or
// on the minimum count scale above a user's own limit where no baseline exists
// (origin without a learned threshold). It returns the score and its method.
func zoneCountScore(value, threshold float64, stats domain.BaselineStatistics, origin thresholdOrigin) (float64, string) {
	if origin.learned == nil {
		return countScore(value, threshold, nil), userLimitScoreMethod
	}
	return countScore(value, threshold, &stats), "percentile"
}

// zoneCountThresholdText says what a zone count was compared with, for the
// explanation: "5.00 (P99) for slot 24" for the detector's own threshold, or
// the user's threshold or limit with the baseline's P99 beside it.
func zoneCountThresholdText(threshold float64, origin thresholdOrigin, slot int16) string {
	switch {
	case origin.userRule() && origin.learned == nil:
		return fmt.Sprintf("%.2f set by a user; no baseline has been learned for slot %d yet", threshold, slot)
	case origin.userRule():
		return fmt.Sprintf("%.2f set by a user (baseline P99 %.2f) for slot %d", threshold, *origin.learned, slot)
	default:
		return fmt.Sprintf("%.2f (P99) for slot %d", threshold, slot)
	}
}

// userLimitWithoutBaseline returns the user's own limit (a value rule) for an
// observation group that has no baseline yet, or false when none applies. A
// rule whose measure needs the baseline, such as a direction's deviation from
// the usual direction, cannot use a limit without one, and neither can a class
// the rule does not evaluate.
// Requirement: U3-31-03
func (p *Processor) userLimitWithoutBaseline(ctx context.Context, k baselineKey, at time.Time, rule Rule) (float64, string, bool, error) {
	if _, ok := rule.(BaselineModel); ok {
		return 0, "", false, nil
	}
	_, anomalyType, ok := rule.ThresholdFor(k.objectType, domain.BaselineStatistics{})
	if !ok {
		return 0, "", false, nil
	}
	o, found, err := p.thresholdOverride(ctx, k, at)
	if err != nil || !found {
		return 0, "", false, err
	}
	limit, ok := userValueLimit(o)
	if !ok {
		return 0, "", false, nil
	}
	return limit, anomalyType, true, nil
}

// evaluateWithoutBaseline compares an observation group that has no baseline
// with the user's own limit for its context (T3-31), the limit valid at each
// observation's own time. It returns false, and writes nothing, when no
// limit applies to any of them. Above the limit an observation is an anomaly,
// scored by its distance to the limit; at or below it, or without a limit at
// its time, a normal event. Neither is linked to a baseline.
// Requirement: U3-31-03, U3-31-04
func (p *Processor) evaluateWithoutBaseline(ctx context.Context, k baselineKey, batch []Observation, rule Rule) (bool, error) {
	limits := make([]float64, len(batch))
	limited := make([]bool, len(batch))
	var anomalyType string
	var anyLimit bool
	for i, o := range batch {
		limit, aType, ok, err := p.userLimitWithoutBaseline(ctx, k, o.Time, rule)
		if err != nil {
			return false, fmt.Errorf("read threshold rule: %w", err)
		}
		limits[i], limited[i] = limit, ok
		if ok {
			anomalyType, anyLimit = aType, true
		}
	}
	if !anyLimit {
		return false, nil
	}
	for i, o := range batch {
		eventID := p.observationEventID(k.channel, o, k.eventType)
		limit := limits[i]
		if !limited[i] || o.Value <= limit {
			if err := p.writer.WriteEvent(ctx, p.buildEventRecord(k, o, eventID, false, nil, rule)); err != nil {
				return false, fmt.Errorf("write event: %w", err)
			}
			continue
		}
		threshold := limit
		event := p.buildEventRecord(k, o, eventID, true, nil, rule)
		anomaly := domain.AnomalyRecord{
			AnomalyID:       StableAnomalyID(eventID, anomalyType, rule.RuleVersion()),
			EventID:         eventID,
			BaselineID:      "", // stored as NULL: no baseline has been learned yet
			ObjectType:      k.objectType,
			AnomalyType:     anomalyType,
			ObservedValue:   o.Value,
			ThresholdValue:  &threshold,
			Score:           rule.Score(o.Value, limit, nil),
			ScoreMethod:     userLimitScoreMethod,
			ThresholdSource: userLimitOrigin().source,
			RuleVersion:     rule.RuleVersion(),
			Explanation:     userLimitExplanation(k.objectType, o.Value, limit, rule.Unit()),
			DetectedAt:      o.Time,
		}
		inserted, err := p.writer.WriteAnomaly(ctx, event, anomaly)
		if err != nil {
			return false, fmt.Errorf("write anomaly: %w", err)
		}
		if inserted {
			p.logger.Info("anomaly above a user's limit without a baseline",
				zap.String("rule", rule.Name()), zap.String("channel", k.channel),
				zap.String("object", k.objectType), zap.Float64("value", o.Value),
				zap.Float64("limit", limit))
		}
	}
	return true, nil
}

// userLimitScoreMethod marks an anomaly flagged by a user's own limit where no
// baseline exists; the dashboard explains it as over the user's limit.
const userLimitScoreMethod = "user_limit"

// userLimitExplanation explains an anomaly above a user's own limit where no
// baseline has been learned.
func userLimitExplanation(objectType string, value, limit float64, unit string) string {
	return fmt.Sprintf("%s value %.2f %s exceeded the limit %.2f %s set by a user; no baseline has been learned for this context yet.",
		capitalizeClassLabel(objectType), value, unit, limit, unit)
}

// booleanEventFlagged says whether a boolean event, such as a bag left behind,
// is flagged as an anomaly, and with which severity. It is flagged, unless the
// user's rule for its camera, zone, weekday and time turns flagging off
// (U3-24-05). The severity is the one the user's Flag rule sets, or
// empty when none does; the dashboard then shows the event type's default.
// Requirement: U3-24-05
func (p *Processor) booleanEventFlagged(ctx context.Context, event domain.EventRecord, objectType string) (bool, string, error) {
	reader, ok := p.writer.(thresholdOverrideReader)
	if !ok {
		return true, "", nil
	}
	local := event.StartTime.In(p.loc)
	o, found, err := reader.ThresholdOverride(ctx, repository.OverrideLookup{
		CameraID:      event.CameraID,
		ChannelID:     event.ChannelID,
		ZoneVersionID: event.ZoneVersionID,
		ObjectType:    objectType,
		EventTypeID:   event.EventTypeID,
		MetricName:    booleanRateMetric,
		Weekday:       ISOWeekday(local),
		TimeSlot:      TimeSlot(local),
		At:            event.StartTime,
	})
	if err != nil {
		return false, "", fmt.Errorf("read threshold rule: %w", err)
	}
	if !found {
		return true, "", nil
	}
	return o.Mode != domain.OverrideIgnore, o.Severity, nil
}

// writeBooleanEvent stores a boolean event with its anomaly, or as a normal
// event when the user has turned flagging off for its context. Every boolean
// anomaly, such as posture change or line crossed, is written through it, so
// the user's Flag or Don't flag, and the severity of a Flag rule,
// apply to all of them.
// Requirement: U3-24-05
func (p *Processor) writeBooleanEvent(ctx context.Context, event domain.EventRecord, anomaly domain.AnomalyRecord) error {
	flagged, severity, err := p.booleanEventFlagged(ctx, event, anomaly.ObjectType)
	if err != nil {
		return err
	}
	if !flagged {
		event.IsAnomaly = false
		return p.writer.WriteEvent(ctx, event)
	}
	anomaly.Severity = severity
	if _, err := p.writer.WriteAnomaly(ctx, event, anomaly); err != nil {
		return err
	}
	return nil
}
