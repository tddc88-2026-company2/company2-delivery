package processor

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// bagPickedUpEventTypeID is the bag_picked_up event type seeded in migration 000006.
const bagPickedUpEventTypeID int16 = 6

// runBagPickups records one "bag picked up" anomaly for every bag_picked_up event
// Part 1 emitted in [start, end). No baseline is used: the event itself is the
// anomaly. Reruns over the same window write nothing new, because the
// event and anomaly IDs are derived from the event's identity.
// Requirement: U2-15-01, U2-25-03, U2-25-04, U2-25-05
func (p *Processor) runBagPickups(ctx context.Context, start, end time.Time) error {
	pickups, err := p.reader.QueryBagPickups(ctx, start, end)
	if err != nil {
		return err
	}
	zoneCache := make(map[string][]domain.ZoneVersion)
	for _, pu := range pickups {
		// Part 1 only emits bag events on Human tracks; this guards against other classes.
		if normalizedClass(pu.ObjectType) != "human" {
			continue
		}
		const anomalyType, ruleVersion = "bag_picked_up", "v1"
		eventID := StableEventID(p.cameraID, pu.ChannelID, pu.TrackID, pu.Time, bagPickedUpEventTypeID)
		position := map[string]any{"x": pu.X, "y": pu.Y}
		pickupTime := pu.Time
		attributes := map[string]any{
			"pickup_position": position,
			"position":        position,
			"human_track_id":  pu.TrackID,
		}
		zoneX, zoneY := zonePoint(pu.X, pu.Y, pu.BoundingBox)
		zoneVersionID, err := p.resolveEventZone(ctx, pu.ChannelID, start, end, pickupTime, zoneX, zoneY, zoneCache, attributes)
		if err != nil {
			return fmt.Errorf("resolve bag_picked_up zone: %w", err)
		}

		event := domain.EventRecord{
			EventID:       eventID,
			EventTypeID:   bagPickedUpEventTypeID,
			CameraID:      p.cameraID,
			ChannelID:     pu.ChannelID,
			ZoneVersionID: zoneVersionID,
			ObjectType:    "bag",
			StartTime:     pickupTime,
			EndTime:       &pickupTime,
			Attributes:    attributes,
			AssociatedTracks: []domain.TrackAssociation{
				{SourceTrackID: pu.TrackID, ObjectType: "human", Role: "subject"},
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
			Explanation: fmt.Sprintf("Bag picked up: object retrieved at pickup position (%.2f, %.2f) by track %s",
				pu.X, pu.Y, strings.TrimSpace(pu.TrackID)),
			DetectedAt: pickupTime,
		}
		if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
			return fmt.Errorf("write bag picked up anomaly: %w", err)
		}
	}
	return nil
}
