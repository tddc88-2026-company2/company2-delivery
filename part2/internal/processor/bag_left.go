package processor

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// leftBehindEventTypeID is the left_behind event type seeded in migration 000004.
const leftBehindEventTypeID int16 = 2

// runBagLefts records one "unattended item" anomaly for every bag_left event
// Part 1 emitted in [start, end). Team 1 has already decided that the bag is
// left (time and distance), so no baseline is used and every event raises the
// anomaly. Reruns over the same window write nothing new, because the
// event and anomaly IDs are derived from the event's identity.
// Requirement: U2-03-01, U2-25-03, U2-25-04, U2-25-05
func (p *Processor) runBagLefts(ctx context.Context, start, end time.Time) error {
	lefts, err := p.reader.QueryBagLefts(ctx, start, end)
	if err != nil {
		return err
	}
	zoneStart, zoneEnd := start, end
	for _, bl := range lefts {
		matchTime := lastSeenWithBag(bl)
		zoneStart = minTime(zoneStart, matchTime)
		zoneEnd = maxTime(zoneEnd, matchTime)
	}
	zoneCache := make(map[string][]domain.ZoneVersion)
	for _, bl := range lefts {
		// Part 1 only emits bag events on Human tracks; this guards against other classes.
		if normalizedClass(bl.ObjectType) != "human" {
			continue
		}
		const anomalyType, ruleVersion = "unattended_item", "v1"
		eventID := StableEventID(p.cameraID, bl.ChannelID, bl.TrackID, bl.Time, leftBehindEventTypeID)
		position := map[string]any{"x": bl.X, "y": bl.Y}
		leftTime := bl.Time

		attributes := map[string]any{
			"detachment_position": position,
			"position":            position,
			"bag_left_event_id":   bl.EventID,
			"human_track_id":      bl.TrackID,
			"detachment_time":     bl.DetachmentTime,
		}
		if bl.HasHumanPosition {
			attributes["current_human_position"] = map[string]any{"x": bl.HumanX, "y": bl.HumanY}
		}
		zoneX, zoneY := zonePoint(bl.X, bl.Y, bl.DetachmentBoundingBox)
		zoneVersionID, err := p.resolveEventZone(ctx, bl.ChannelID, zoneStart, zoneEnd, lastSeenWithBag(bl), zoneX, zoneY, zoneCache, attributes)
		if err != nil {
			return fmt.Errorf("resolve bag_left zone: %w", err)
		}

		event := domain.EventRecord{
			EventID:       eventID,
			EventTypeID:   leftBehindEventTypeID,
			CameraID:      p.cameraID,
			ChannelID:     bl.ChannelID,
			ZoneVersionID: zoneVersionID,
			ObjectType:    "bag",
			StartTime:     leftTime,
			EndTime:       &leftTime,
			Attributes:    attributes,
			AssociatedTracks: []domain.TrackAssociation{
				{SourceTrackID: bl.TrackID, ObjectType: "human", Role: "subject"},
			},
			CreatedAt: leftTime,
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
			Explanation: fmt.Sprintf("Unattended item detected: bag left at detachment position (%.2f, %.2f) by track %s",
				bl.X, bl.Y, strings.TrimSpace(bl.TrackID)),
			DetectedAt: leftTime,
		}
		if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
			return fmt.Errorf("write unattended item anomaly: %w", err)
		}
	}
	return nil
}
