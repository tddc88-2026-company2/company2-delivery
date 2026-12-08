package processor

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	// unexpectedClassEventTypeID is the event type of an unexpected-class anomaly.
	unexpectedClassEventTypeID int16 = 12
	// unexpectedClassAnomalyType is the anomaly category stored for this rule.
	unexpectedClassAnomalyType = "unexpected_object_class_in_zone"

	// zoneCountLookback is how long before the training window the zone occupancy
	// training reads every count. Before that it reads only the last count of each
	// series, however old (withHeldCounts).
	zoneCountLookback = 24 * time.Hour

	// sameTrackReturn is how soon a track that Part 1 lost inside a zone can come
	// back with the same ID and still be the same episode.
	sameTrackReturn = 10 * time.Second

	// minClassScore is the median camera class score a track needs to count as
	// an object of its class entering a zone. In the recorded clips the camera's
	// wrong labels (a table called Bike, a wall called Truck) have medians of
	// 0.13 to 0.49 and real objects 0.5 to 0.8.
	minClassScore = 0.5
	// unexpectedClassMaxP99 is the zone occupancy P99 from which a class is
	// usual in a zone: below it an entry is an unexpected class (T2-22), from it
	// on a count above the P99 is unusual zone occupancy (T2-20).
	unexpectedClassMaxP99 = 1.0
)

// classScoreReader reads the median camera class score of tracks
// (QueryTrackClassScores of the InfluxDB reader).
type classScoreReader interface {
	QueryTrackClassScores(ctx context.Context, start, stop time.Time, trackIDs []string) ([]repository.TrackClassScore, error)
}

type zoneClassKey struct{ channel, zone, class string }

// runUnexpectedClassesInZone records one anomaly each time the T1-18 count of a class
// in a zone rises from 0 while the matching P99 baseline is 0, or while the count is
// above the user's threshold for that baseline. Only rises inside
// [start+sameTrackReturn, end) are decided, so the track ends a rise is compared with
// lie inside the window read; earlier counts just establish the previous value. A rise
// made only by tracks that Part 1 lost inside the zone and that came back with the same
// ID is not a new entry, and neither is a rise made only by tracks whose median camera
// class score is below minClassScore. The user can turn the flagging off for a context
// like for any boolean event (U3-24-05).
// Each processing cycle calls it once, so a rise is decided by the first cycle
// whose batch holds it (U2-22-06); a rise held back by its score is decided again
// by later cycles, which see more of its tracks' detections.
// Requirement: U2-22-01, U2-22-03, U2-22-05, U2-22-06, U2-22-07, U3-24-05
func (p *Processor) runUnexpectedClassesInZone(ctx context.Context, start, end time.Time) error {
	counts, err := p.zoneCountHistory(ctx, start, end)
	if err != nil {
		return err
	}
	sort.SliceStable(counts, func(i, j int) bool { return counts[i].Time.Before(counts[j].Time) })

	// One zone version and baseline lookup per channel and context and run,
	// like the occupancy detector. Its own baseline map, since the two
	// detectors treat the demo stubs differently.
	zoneCache := make(map[string][]domain.ZoneVersion)
	baselines := make(map[baselineKey]cachedBaseline)
	previous := make(map[zoneClassKey]int)
	emptiedAt := make(map[zoneClassKey]time.Time)
	var tracks *returningTracks
	var scores map[[2]string]float64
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
		key := zoneClassKey{c.ChannelID, c.ZoneID, normalizedClass(c.ObjectType)}
		// A zone and class starts at 0 (T1-18), so no earlier count means 0.
		rise := previous[key] == 0 && c.Count > 0
		previous[key] = c.Count
		if c.Count == 0 {
			emptiedAt[key] = c.Time
		}
		if !rise || c.Time.Before(start.Add(sameTrackReturn)) {
			continue
		}
		if tracks == nil {
			if tracks, err = p.readReturningTracks(ctx, start, end); err != nil {
				return err
			}
		}
		entering, returned := tracks.entering(key, c.Time, emptiedAt[key])
		if returned {
			continue
		}
		if scores == nil {
			if scores, err = p.readClassScores(ctx, tracks, start, end); err != nil {
				// Without scores every rise counts, and T2-20 and T2-21 still run.
				p.logger.Warn("read class scores; every rise counts as an entry this cycle", zap.Error(err))
				scores = map[[2]string]float64{}
			}
		}
		confident := confidentEntry(entering, key.class, scores)
		if err := p.assessUnexpectedClass(ctx, key, c, entering, confident, start, end, zoneCache, baselines); err != nil {
			return err
		}
	}
	return nil
}

// returningTracks are the zone entries and track ends of a window. They are
// read over the windows of the zone-crossing and dwell rules, so the cycle's
// cached reads serve them.
type returningTracks struct {
	entries []repository.ZoneEvent
	// ended holds the end times of each channel and track ID.
	ended map[[2]string][]time.Time
}

func (p *Processor) readReturningTracks(ctx context.Context, start, end time.Time) (*returningTracks, error) {
	zoneEvents, err := p.reader.QueryZoneEvents(ctx, start, end)
	if err != nil {
		return nil, fmt.Errorf("read zone entries: %w", err)
	}
	durations, err := p.reader.QueryTrackDurations(ctx, start, end)
	if err != nil {
		return nil, fmt.Errorf("read track ends: %w", err)
	}
	t := &returningTracks{ended: make(map[[2]string][]time.Time)}
	for _, ze := range zoneEvents {
		if ze.Entered {
			t.entries = append(t.entries, ze)
		}
	}
	for _, d := range durations {
		id := [2]string{d.ChannelID, d.TrackID}
		t.ended[id] = append(t.ended[id], d.Time)
	}
	return t, nil
}

// entering returns the IDs of the tracks that entered key's zone as key's class
// at the rise at, and whether every one of them ended at most sameTrackReturn
// before with the zone emptied at or after that end: Part 1 lost the track
// inside the zone and the camera kept its ID, so it is the same episode. A
// track that walked out first emptied the zone before it ended.
// Requirement: U2-22-07
func (t *returningTracks) entering(key zoneClassKey, at, emptied time.Time) ([]string, bool) {
	var ids []string
	returned := true
	for _, ze := range t.entries {
		if ze.ChannelID != key.channel || ze.ZoneID != key.zone || normalizedClass(ze.ObjectType) != key.class || !ze.Time.Equal(at) {
			continue
		}
		ids = append(ids, ze.TrackID)
		returned = returned && slices.ContainsFunc(t.ended[[2]string{ze.ChannelID, ze.TrackID}], func(ended time.Time) bool {
			return !ended.After(at) && at.Sub(ended) <= sameTrackReturn && !emptied.Before(ended)
		})
	}
	return ids, returned && len(ids) > 0
}

// readClassScores reads the median class score of every track that entered a
// zone in the window, in one query, keyed by track ID and class. It is empty
// when the reader cannot read class scores.
func (p *Processor) readClassScores(ctx context.Context, tracks *returningTracks, start, end time.Time) (map[[2]string]float64, error) {
	scores := make(map[[2]string]float64)
	reader, ok := p.reader.(classScoreReader)
	if !ok || len(tracks.entries) == 0 {
		return scores, nil
	}
	ids := make([]string, 0, len(tracks.entries))
	for _, ze := range tracks.entries {
		ids = append(ids, ze.TrackID)
	}
	slices.Sort(ids)
	rows, err := reader.QueryTrackClassScores(ctx, start, end, slices.Compact(ids))
	if err != nil {
		return nil, fmt.Errorf("read class scores: %w", err)
	}
	for _, row := range rows {
		scores[[2]string{row.TrackID, normalizedClass(row.ObjectType)}] = row.Median
	}
	return scores, nil
}

// confidentEntry says whether a rise of class counts as an entry: at least one
// entering track has a median class score of at least minClassScore. A track
// without scores counts, and so does a rise without known entering tracks, so
// missing data never hides an entry.
func confidentEntry(entering []string, class string, scores map[[2]string]float64) bool {
	if len(entering) == 0 {
		return true
	}
	for _, id := range entering {
		if median, ok := scores[[2]string{id, class}]; !ok || median >= minClassScore {
			return true
		}
	}
	return false
}

func (p *Processor) assessUnexpectedClass(
	ctx context.Context,
	key zoneClassKey,
	c repository.ZoneObjectCount,
	entering []string,
	confident bool,
	start, end time.Time,
	zoneCache map[string][]domain.ZoneVersion,
	baselines map[baselineKey]cachedBaseline,
) error {
	versions, ok := zoneCache[key.channel]
	if !ok {
		var err error
		versions, err = p.writer.ZoneVersionsInWindow(ctx, p.cameraID, key.channel, start, end)
		if err != nil {
			return fmt.Errorf("query zone versions: %w", err)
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
	cached, ok := baselines[k]
	if !ok {
		var err error
		cached.stored, cached.found, err = p.writer.LatestBaseline(ctx, repository.BaselineLookup{
			CameraID: p.cameraID, ChannelID: key.channel, ZoneVersionID: &zone.ZoneVersionID,
			ObjectType: key.class, EventTypeID: zoneOccupancyEventTypeID, MetricName: zoneOccupancyMetricName,
			Weekday: k.weekday, TimeSlot: k.slot, Timezone: p.timezone, BufferMinutes: p.bufferMinutes,
			IncludeStubs: p.demoStubs,
		})
		if err != nil {
			return fmt.Errorf("read baseline: %w", err)
		}
		// Every counted class gets a demo stub of P99 1 where none is learned, so
		// nothing is flagged until a P99 of 0 is learned or the user lowers the threshold.
		if !cached.found && p.demoStubs {
			if cached.stored, err = p.writeUnexpectedClassStub(ctx, k, start, end); err != nil {
				return err
			}
			cached.found = true
		}
		baselines[k] = cached
	}
	stored, found := cached.stored, cached.found
	// A rise with too low a class score is not an entry. It is checked after the
	// demo stub is written, so T2-20 finds the stub and ignores it as for any rise,
	// instead of applying a user's limit as it does without a baseline.
	if !found || !confident {
		return nil
	}

	// A user's threshold on the demo stub replaces its P99: a count above it is
	// flagged, so 0.5 flags every entry. Without one a P99 below 1 flags: the class
	// is usually not in the zone. From 1 up a rise is T2-20's (U2-22-06).
	// A rule on a learned baseline is T2-20's, so it does not make T2-22 flag the
	// same increase, and a rule left from the stub stops once a P99 is learned.
	// Don't flag is the boolean event's own rule, applied by writeBooleanEvent.
	p99 := stored.Statistics.P99
	threshold, origin := p99, defaultOrigin(p99)
	o, hasRule, err := p.thresholdOverride(ctx, k, c.Time)
	if err != nil {
		return fmt.Errorf("read threshold rule: %w", err)
	}
	// A threshold the user chose on the stub counts even when it equals the P99.
	// With NaN as the fallback, applied says the rule gave a threshold of its own,
	// so a rule without a usable value leaves the stub's default and its source.
	if hasRule && isUnexpectedClassStub(stored) && (o.Mode == domain.OverrideValue || o.Mode == domain.OverrideP95 || o.Mode == domain.OverrideP99) {
		if custom, applied, _ := overriddenThreshold(o, math.NaN(), stored.Statistics); applied {
			threshold, origin.source = custom, o.Mode
		}
	}
	if float64(c.Count) <= threshold || (!origin.userRule() && p99 >= unexpectedClassMaxP99) {
		return nil
	}

	eventID := StableEventID(p.cameraID, key.channel, "zone:"+key.zone+":"+key.class, c.Time, unexpectedClassEventTypeID)
	event := domain.EventRecord{
		EventID: eventID, EventTypeID: unexpectedClassEventTypeID, CameraID: p.cameraID, ChannelID: key.channel,
		ZoneVersionID: &zone.ZoneVersionID, ObjectType: key.class, StartTime: c.Time, EndTime: &c.Time,
		Attributes: map[string]any{
			"zone_id": zone.ZoneID, "zone_version_id": zone.ZoneVersionID, "object_type": key.class,
			"object_count": c.Count, "zone_object_count_event_id": c.EventID,
		},
		CreatedAt: c.Time, IsAnomaly: true, BaselineIDs: []string{stored.BaselineID},
	}
	for _, id := range entering {
		event.AssociatedTracks = append(event.AssociatedTracks, domain.TrackAssociation{SourceTrackID: id, ObjectType: key.class, Role: "subject"})
	}
	explanation := fmt.Sprintf("Unexpected object class: %s entered zone %s; its P99 baseline for this interval is %.2f, below 1", key.class, zone.ZoneID, p99)
	if origin.userRule() {
		explanation = fmt.Sprintf("Unexpected object class: %d %s entered zone %s, above the threshold %.2f set by a user (baseline P99 %.2f)",
			c.Count, key.class, zone.ZoneID, threshold, p99)
	}
	const ruleVersion = "v1"
	anomaly := domain.AnomalyRecord{
		AnomalyID: StableAnomalyID(eventID, unexpectedClassAnomalyType, ruleVersion), EventID: eventID,
		BaselineID: stored.BaselineID, ObjectType: key.class, AnomalyType: unexpectedClassAnomalyType,
		ObservedValue: float64(c.Count), ThresholdValue: &threshold, BaselineP95: stored.Statistics.P95,
		ThresholdSource: origin.source, DefaultThreshold: origin.learned,
		Score: 1.0, ScoreMethod: "rule_trigger", RuleVersion: ruleVersion, DetectedAt: c.Time,
		Explanation: explanation,
	}
	// A boolean event since migration 000034: the user's rule for its camera, zone, class,
	// weekday and time can turn flagging off, and then it is stored as a normal event (T3-24).
	if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
		return fmt.Errorf("write unexpected class anomaly: %w", err)
	}
	return nil
}

// isUnexpectedClassStub says whether b is the demo stub writeUnexpectedClassStub
// writes: no other code writes a demo stub zone occupancy baseline, so T2-20
// can tell it from a learned one and ignore it.
func isUnexpectedClassStub(b domain.BaselineRecord) bool {
	return b.EventTypeID == zoneOccupancyEventTypeID && b.CalculationVersion == "demo-stub-v1"
}

// writeUnexpectedClassStub writes the demo stub zone occupancy baseline of k,
// P99 1 with that as its default threshold, so the dashboard shows it as
// adjustable. WriteBaseline reuses a stub that already exists. T2-20 ignores
// it (isUnexpectedClassStub).
// Requirement: U2-22-06
func (p *Processor) writeUnexpectedClassStub(ctx context.Context, k baselineKey, start, end time.Time) (domain.BaselineRecord, error) {
	threshold := 1.0
	validIntervals := int64(1)
	zvID := k.zoneVersionID
	stub := domain.BaselineRecord{
		CameraID: p.cameraID, ChannelID: k.channel, ZoneVersionID: &zvID, ObjectType: k.objectType,
		EventTypeID: zoneOccupancyEventTypeID, MetricName: zoneOccupancyMetricName, Unit: zoneOccupancyUnit,
		Weekday: k.weekday, TimeSlot: k.slot, Timezone: p.timezone, BufferMinutes: p.bufferMinutes,
		TrainingStart: end.AddDate(0, -p.trainingMonths, 0), TrainingEnd: start,
		ValidIntervalCount: &validIntervals,
		Statistics:         domain.BaselineStatistics{Avg: 1, P50: 1, P95: 1, P99: 1, Min: 1, Max: 1},
		DefaultThreshold:   &threshold,
		CalculationVersion: "demo-stub-v1",
		ComputedAt:         end.UTC(),
		ValidFrom:          end.UTC(),
	}
	id, err := p.writer.WriteBaseline(ctx, stub)
	if err != nil {
		return domain.BaselineRecord{}, fmt.Errorf("write unexpected class demo stub baseline: %w", err)
	}
	stub.BaselineID = id
	return stub, nil
}
