package processor

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// Zone entries, zone exits and line crossings (T2-26, T2-27, T2-28) are boolean
// events: every one Part 1 reports is an anomaly, unless the user has turned
// flagging off for its camera, zone, weekday, time and object class (T3-24).
// They are seeded in migration 000024.
const (
	enteredZoneEventTypeID int16 = 18
	exitedZoneEventTypeID  int16 = 19
	lineCrossedEventTypeID int16 = 20
)

// perClassBooleanCodes are the boolean event types whose anomalies, rate
// baselines and rules name the class of the track that caused them.
var perClassBooleanCodes = map[string]bool{
	"entered_zone": true,
	"exited_zone":  true,
	"line_crossed": true,
	// Tailgating names the class of the second track, the one that
	// followed (U2-09-02).
	"tailgating": true,
	// An unexpected class in a zone has no track; the class is the event's
	// object_type attribute (migration 000034).
	unexpectedClassAnomalyType: true,
}

// lineVersionReader reads the camera's lines. The PostgreSQL repository
// implements it; with a writer without it, crossings are stored without
// their line.
type lineVersionReader interface {
	LineVersionsInWindow(ctx context.Context, cameraID, channelID string, start, end time.Time) ([]domain.LineVersion, error)
}

// placeEventID is StableEventID extended with the zone or line, so a track that
// enters two overlapping zones, or crosses two lines, in the same frame gets
// one event for each.
func (p *Processor) placeEventID(channelID, trackID string, at time.Time, eventType int16, place string) string {
	id := StableEventID(p.cameraID, channelID, trackID, at, eventType)
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(id+":place:"+place)).String()
}

// runZoneCrossings records one "entered zone" or "exited zone" anomaly for
// every entered_zone and exited_zone event Part 1 emitted in [start, end).
// The event is stored with the version of the zone that was active then; an
// event for a zone that no longer exists in PostgreSQL is skipped. Reruns over
// the same window write nothing new.
// Requirement: U2-26-01, U2-26-02, U2-27-01, U2-27-02
func (p *Processor) runZoneCrossings(ctx context.Context, start, end time.Time) error {
	events, err := p.reader.QueryZoneEvents(ctx, start, end)
	if err != nil {
		return err
	}
	zoneCache := make(map[string][]domain.ZoneVersion)
	for _, ze := range events {
		eventType, anomalyType, verb := enteredZoneEventTypeID, "entered_zone", "entered"
		if !ze.Entered {
			eventType, anomalyType, verb = exitedZoneEventTypeID, "exited_zone", "left"
		}
		zv, err := p.zoneVersionByID(ctx, ze.ChannelID, start, end, ze.Time, ze.ZoneID, zoneCache)
		if err != nil {
			return fmt.Errorf("resolve %s zone: %w", anomalyType, err)
		}
		if zv == nil {
			p.logger.Debug("skipping zone event for an unknown zone")
			continue
		}
		class := normalizedClass(ze.ObjectType)
		at := ze.Time
		attributes := map[string]any{
			"zone_id":         zv.ZoneID,
			"zone_version_id": zv.ZoneVersionID,
			"track_id":        ze.TrackID,
		}
		if ze.HasPosition {
			attributes["position"] = map[string]any{"x": ze.X, "y": ze.Y}
		}
		zvID := zv.ZoneVersionID
		eventID := p.placeEventID(ze.ChannelID, ze.TrackID, at, eventType, zv.ZoneID)
		event := domain.EventRecord{
			EventID:       eventID,
			EventTypeID:   eventType,
			CameraID:      p.cameraID,
			ChannelID:     ze.ChannelID,
			ZoneVersionID: &zvID,
			ObjectType:    class,
			TrackID:       ze.TrackID,
			StartTime:     at,
			EndTime:       &at,
			Attributes:    attributes,
			AssociatedTracks: []domain.TrackAssociation{
				{SourceTrackID: ze.TrackID, ObjectType: class, Role: "subject"},
			},
			CreatedAt: at,
		}
		anomaly := booleanAnomaly(eventID, class, anomalyType, at,
			fmt.Sprintf("%s %s the zone.", capitalizeClassLabel(class), verb))
		if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
			return fmt.Errorf("write %s anomaly: %w", anomalyType, err)
		}
	}
	return nil
}

// runLineCrossings records one "line crossed" anomaly for every line_crossed
// event Part 1 emitted in [start, end), with the line's version, the zone the
// crossing point is in, the direction and the position. A crossing of a line
// that no longer exists in PostgreSQL is skipped. Reruns write nothing new.
// Requirement: U2-28-01, U2-28-02
func (p *Processor) runLineCrossings(ctx context.Context, start, end time.Time) error {
	crossings, err := p.reader.QueryLineCrossings(ctx, start, end)
	if err != nil {
		return err
	}
	if len(crossings) == 0 {
		return nil
	}
	lines, ok := p.writer.(lineVersionReader)
	if !ok {
		return nil
	}
	lineCache := make(map[string][]domain.LineVersion)
	zoneCache := make(map[string][]domain.ZoneVersion)
	for _, lc := range crossings {
		versions, cached := lineCache[lc.ChannelID]
		if !cached {
			versions, err = lines.LineVersionsInWindow(ctx, p.cameraID, lc.ChannelID, start, end)
			if err != nil {
				return fmt.Errorf("read line versions: %w", err)
			}
			lineCache[lc.ChannelID] = versions
		}
		lv := lineVersionAt(versions, lc.LineID, lc.Time)
		if lv == nil {
			p.logger.Debug("skipping line crossing for an unknown line")
			continue
		}
		class := normalizedClass(lc.ObjectType)
		at := lc.Time
		attributes := map[string]any{
			"line_id":         lv.LineID,
			"line_version_id": lv.LineVersionID,
			"direction":       lc.Direction,
			"track_id":        lc.TrackID,
		}
		var zoneVersionID *string
		if lc.HasPosition {
			attributes["position"] = map[string]any{"x": lc.X, "y": lc.Y}
			zoneVersionID, err = p.resolveEventZone(ctx, lc.ChannelID, start, end, at, lc.X, lc.Y, zoneCache, attributes)
			if err != nil {
				return fmt.Errorf("resolve line_crossed zone: %w", err)
			}
		}
		lvID := lv.LineVersionID
		eventID := p.placeEventID(lc.ChannelID, lc.TrackID, at, lineCrossedEventTypeID, lv.LineID)
		event := domain.EventRecord{
			EventID:       eventID,
			EventTypeID:   lineCrossedEventTypeID,
			CameraID:      p.cameraID,
			ChannelID:     lc.ChannelID,
			ZoneVersionID: zoneVersionID,
			LineVersionID: &lvID,
			ObjectType:    class,
			TrackID:       lc.TrackID,
			StartTime:     at,
			EndTime:       &at,
			Attributes:    attributes,
			AssociatedTracks: []domain.TrackAssociation{
				{SourceTrackID: lc.TrackID, ObjectType: class, Role: "subject"},
			},
			CreatedAt: at,
		}
		side := map[string]string{"a_to_b": "A to B", "b_to_a": "B to A"}[lc.Direction]
		anomaly := booleanAnomaly(eventID, class, "line_crossed", at,
			fmt.Sprintf("%s crossed the line from side %s.", capitalizeClassLabel(class), side))
		if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
			return fmt.Errorf("write line_crossed anomaly: %w", err)
		}
	}
	return nil
}

// lineVersionAt returns the version of line lineID in versions that was
// active at at (domain.LineVersion.ActiveAt), or nil. The exclusion
// constraint on line_versions allows only one at a time.
func lineVersionAt(versions []domain.LineVersion, lineID string, at time.Time) *domain.LineVersion {
	for _, lv := range versions {
		if lv.LineID == lineID && lv.ActiveAt(at) {
			return &lv
		}
	}
	return nil
}

// booleanAnomaly is the anomaly of a boolean event: no baseline, the event
// itself is the anomaly, at the highest score.
func booleanAnomaly(eventID, objectType, anomalyType string, at time.Time, explanation string) domain.AnomalyRecord {
	const ruleVersion = "v1"
	return domain.AnomalyRecord{
		AnomalyID:     StableAnomalyID(eventID, anomalyType, ruleVersion),
		EventID:       eventID,
		BaselineID:    "", // stored as NULL: no baseline for boolean events
		ObjectType:    objectType,
		AnomalyType:   anomalyType,
		ObservedValue: 1.0,
		Score:         1.0,
		ScoreMethod:   "rule_trigger",
		RuleVersion:   ruleVersion,
		Explanation:   explanation,
		DetectedAt:    at,
	}
}
