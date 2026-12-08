package processor

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// handoverEventTypeID is the handover event type seeded in migration 000004.
const handoverEventTypeID int16 = 4

// handoverMatching decides when a bag_left and another person's bag_picked_up
// are one bag handover: the pickup is at most MaxDistance (normalised image
// units) from where the giver last had the bag, and confirmed at most Window
// before or after that moment.
type handoverMatching struct {
	MaxDistance float64
	Window      time.Duration
}

var defaultHandoverMatching = handoverMatching{MaxDistance: 0.2, Window: 20 * time.Second}

// handoverArrivalGuard is how long after its window a bag_left is decided, for
// Part 1's asynchronous InfluxDB writer (batches of 100, flushed at least every
// second) to store the pickups at the end of the window.
const handoverArrivalGuard = 3 * time.Second

// SetHandoverMatching sets the bag handover distance and time window
// (BAG_HANDOVER_MAX_DISTANCE, BAG_HANDOVER_WINDOW_SECONDS). Non-positive
// values keep the defaults.
func (p *Processor) SetHandoverMatching(maxDistance float64, window time.Duration) {
	if maxDistance > 0 {
		p.handover.MaxDistance = maxDistance
	}
	if window > 0 {
		p.handover.Window = window
	}
}

// runBagHandovers records one "bag handover" anomaly for every bag_left in
// [start, end) that matches a bag_picked_up by another person on the same
// channel. Team 1 reports only drops and pickups, so Part 2 pairs them.
// Each bag_left and each pickup is used in at most one handover; a bag_left
// takes the matching pickup closest in time. The bag_left and the pickup keep
// their own unattended item and bag picked up anomalies. Reruns over the same
// window write nothing new, because the IDs are derived from the bag_left alone,
// so a later, different pickup for the same drop cannot add a second handover.
// A bag_left is decided once its window and handoverArrivalGuard have passed,
// so every pickup in the window has arrived. Drops are decided in the order of
// handedAt, so a pickup that a decided drop took stays with it in later cycles.
// A drop whose giver got the bag back (regainedBag) is no handover.
// Requirement: U2-11-01
func (p *Processor) runBagHandovers(ctx context.Context, start, end time.Time) error {
	lefts, err := p.reader.QueryBagLefts(ctx, start, end)
	if err != nil {
		return err
	}
	pickups, err := p.reader.QueryBagPickups(ctx, start, end)
	if err != nil {
		return err
	}
	// Match in (handedAt, track) order so ties do not depend on the order InfluxDB returns.
	sort.Slice(lefts, func(i, j int) bool {
		if hi, hj := lastSeenWithBag(lefts[i]), lastSeenWithBag(lefts[j]); !hi.Equal(hj) {
			return hi.Before(hj)
		}
		return lefts[i].TrackID < lefts[j].TrackID
	})
	sort.Slice(pickups, func(i, j int) bool {
		if !pickups[i].Time.Equal(pickups[j].Time) {
			return pickups[i].Time.Before(pickups[j].Time)
		}
		return pickups[i].TrackID < pickups[j].TrackID
	})

	used := make(map[int]bool)
	zoneCache := make(map[string][]domain.ZoneVersion)
	decidedUntil := end.Add(-p.handover.Window - handoverArrivalGuard)
	for _, bl := range lefts {
		if normalizedClass(bl.ObjectType) != "human" {
			continue
		}
		handedAt := lastSeenWithBag(bl)
		if handedAt.After(decidedUntil) || p.regainedBag(bl, handedAt, lefts, pickups) {
			continue
		}
		best, bestGap := -1, time.Duration(0)
		for i, pu := range pickups {
			if gap, ok := p.receiverGap(bl, handedAt, pu); ok && !used[i] && (best < 0 || gap < bestGap) {
				best, bestGap = i, gap
			}
		}
		if best < 0 {
			continue
		}
		used[best] = true
		if err := p.writeHandover(ctx, bl, pickups[best], handedAt, start, end, zoneCache); err != nil {
			return err
		}
	}
	return nil
}

// writeHandover stores the handover in the shape the repository stores for
// U2-11-02: the giver and receiver linked as tracks, the bag's
// location at the pickup as position, and the zone version resolved from the
// pickup's ground point at pickupTime (U2-25-03, U2-25-04, U2-25-05). Part 1 has no bag track, so no
// "subject" track is linked.
func (p *Processor) writeHandover(ctx context.Context, bl repository.BagLeft, pu repository.BagPickup, handedAt, windowStart, windowEnd time.Time, zoneCache map[string][]domain.ZoneVersion) error {
	const anomalyType, ruleVersion = "bag_handover", "v1"
	// One handover per drop: a later run that pairs this bag_left with another
	// pickup (a late or closer one) gets the same ID and writes nothing new.
	eventID := StableEventID(p.cameraID, bl.ChannelID, bl.TrackID, handedAt, handoverEventTypeID)
	pickupTime := pu.Time
	// The pickup may be confirmed before handedAt; the events CHECK needs end >= start.
	startTime, endTime := handedAt, pickupTime
	if endTime.Before(startTime) {
		startTime, endTime = endTime, startTime
	}

	attributes := map[string]any{
		"position":                map[string]any{"x": pu.X, "y": pu.Y},
		"detachment_position":     map[string]any{"x": bl.X, "y": bl.Y},
		"previous_owner_track_id": bl.TrackID,
		"new_owner_track_id":      pu.TrackID,
		"bag_left_event_id":       bl.EventID,
	}
	zoneX, zoneY := zonePoint(pu.X, pu.Y, pu.BoundingBox)
	zoneVersionID, err := p.resolveEventZone(ctx, bl.ChannelID, windowStart, windowEnd, pickupTime, zoneX, zoneY, zoneCache, attributes)
	if err != nil {
		return fmt.Errorf("resolve bag_handover zone: %w", err)
	}

	event := domain.EventRecord{
		EventID:       eventID,
		EventTypeID:   handoverEventTypeID,
		CameraID:      p.cameraID,
		ChannelID:     bl.ChannelID,
		ZoneVersionID: zoneVersionID,
		ObjectType:    "bag",
		StartTime:     startTime,
		EndTime:       &endTime,
		Attributes:    attributes,
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: bl.TrackID, ObjectType: "human", Role: "giver"},
			{SourceTrackID: pu.TrackID, ObjectType: "human", Role: "receiver"},
		},
		CreatedAt: pickupTime,
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID:     StableAnomalyID(eventID, anomalyType, ruleVersion),
		EventID:       eventID,
		BaselineID:    "", // stored as NULL (migration 000005): no baseline for boolean events
		ObjectType:    "bag",
		AnomalyType:   anomalyType,
		ObservedValue: 1.0,
		Score:         1.0,
		ScoreMethod:   "rule_trigger",
		RuleVersion:   ruleVersion,
		Explanation: fmt.Sprintf("Bag handover detected from %s to %s at location (%.2f, %.2f)",
			bl.TrackID, pu.TrackID, pu.X, pu.Y),
		DetectedAt: pickupTime,
	}
	if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
		return fmt.Errorf("write bag handover anomaly: %w", err)
	}
	return nil
}

// lastSeenWithBag is when the camera last reported the bag on the giver.
// bag_left itself fires seconds later, after Team 1's timeout, so matching on
// its own time would miss the receiver's pickup. Without a parsable
// detachment_time, the bag_left time is the best estimate.
func lastSeenWithBag(bl repository.BagLeft) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(bl.DetachmentTime)); err == nil {
		return t
	}
	return bl.Time
}

// receiverGap reports whether pu can be the receiver of the bag bl's giver
// last had at handedAt: another person's pickup on the same channel, close in
// place and time. gap is how far apart in time they are.
func (p *Processor) receiverGap(bl repository.BagLeft, handedAt time.Time, pu repository.BagPickup) (gap time.Duration, ok bool) {
	if normalizedClass(bl.ObjectType) != "human" || normalizedClass(pu.ObjectType) != "human" ||
		pu.ChannelID != bl.ChannelID || pu.TrackID == bl.TrackID {
		return 0, false
	}
	gap = absDuration(pu.Time.Sub(handedAt))
	return gap, gap <= p.handover.Window && math.Hypot(pu.X-bl.X, pu.Y-bl.Y) <= p.handover.MaxDistance
}

// regainedBag reports whether bl's giver got the bag back: Part 1 sends bag_left
// when it loses sight of the bag, for example while the person turns away, and
// bag_picked_up when it sees a bag on the person again. Only the giver's first
// pickup after handedAt tells, since Part 1 sends no other before the giver's
// next bag_left. It does not count after the window, or when it can be the
// receiving end of another person's bag_left: then the giver took that bag, in
// a trade or a bag handed back. pickups must be sorted by time.
func (p *Processor) regainedBag(bl repository.BagLeft, handedAt time.Time, lefts []repository.BagLeft, pickups []repository.BagPickup) bool {
	for _, pu := range pickups {
		if pu.ChannelID != bl.ChannelID || pu.TrackID != bl.TrackID || !pu.Time.After(handedAt) {
			continue
		}
		if pu.Time.After(handedAt.Add(p.handover.Window)) {
			return false
		}
		for _, other := range lefts {
			if _, ok := p.receiverGap(other, lastSeenWithBag(other), pu); ok {
				return false
			}
		}
		return true
	}
	return false
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
