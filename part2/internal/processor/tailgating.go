package processor

import (
	"context"
	"fmt"
	"sort"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// tailgatingEventTypeID is the tailgating row seeded in migration 000029.
const tailgatingEventTypeID int16 = 23

// tailgatingMatching decides when two line crossings are possible tailgating:
// two tracks cross a line with tailgating enabled in the same direction less
// than Window apart, and Part 1 reported them near each other at most
// ProximityWindow before the first crossing or after the second.
type tailgatingMatching struct {
	Window          time.Duration
	ProximityWindow time.Duration
}

var defaultTailgatingMatching = tailgatingMatching{Window: 3 * time.Second, ProximityWindow: 5 * time.Second}

// SetTailgating sets the tailgating and proximity windows
// (TAILGATING_WINDOW_SECONDS, TAILGATING_PROXIMITY_WINDOW_SECONDS).
// Non-positive windows keep the defaults.
func (p *Processor) SetTailgating(window, proximityWindow time.Duration) {
	if window > 0 {
		p.tailgating.Window = window
	}
	if proximityWindow > 0 {
		p.tailgating.ProximityWindow = proximityWindow
	}
}

// enabledCrossing is a crossing of a line with tailgating enabled, with the
// version of the line it crossed.
type enabledCrossing struct {
	repository.LineCrossing
	line domain.LineVersion
}

// runTailgating records one "possible tailgating" anomaly for every crossing
// in [start, end) of a line with tailgating enabled (lines.tailgating_enabled,
// set by the user) that follows another track's crossing of
// the same line, in the same direction, less than the tailgating window
// earlier, when Part 1 reported the two tracks near each other within the
// proximity window of the crossings. A near_other_track event can arrive
// late, so a pair is decided only once the proximity window after the second
// crossing has passed; until then a later cycle decides it. Each crossing
// follows at most one other, the latest that matches, so three people in a row
// give two anomalies. The IDs come from the following crossing, so reruns
// write nothing new.
// Requirement: U2-09-01, U2-09-02, U2-09-03
func (p *Processor) runTailgating(ctx context.Context, start, end time.Time) error {
	crossings, err := p.reader.QueryLineCrossings(ctx, start, end)
	if err != nil || len(crossings) < 2 {
		return err
	}
	lines, ok := p.writer.(lineVersionReader)
	if !ok {
		return nil
	}
	lineCache := make(map[string][]domain.LineVersion)
	var enabled []enabledCrossing
	for _, lc := range crossings {
		versions, cached := lineCache[lc.ChannelID]
		if !cached {
			versions, err = lines.LineVersionsInWindow(ctx, p.cameraID, lc.ChannelID, start, end)
			if err != nil {
				return fmt.Errorf("read line versions: %w", err)
			}
			lineCache[lc.ChannelID] = versions
		}
		if lv := lineVersionAt(versions, lc.LineID, lc.Time); lv != nil && lv.TailgatingEnabled {
			enabled = append(enabled, enabledCrossing{LineCrossing: lc, line: *lv})
		}
	}
	if len(enabled) < 2 {
		return nil
	}
	// The rows come from the cycle reader's one cached near_other_track read,
	// whose window cycleReader.collisionMeetingCameras (cameras.go) sets to
	// cover both this window and runCollisions'. If tailgating ever reads a
	// wider window, widen that one too, or near_other_track is queried
	// twice per cycle (TestNearOtherTracksAreReadOncePerCycle).
	near, err := p.reader.QueryNearOtherTracks(ctx, start, end)
	if err != nil {
		return err
	}
	sort.SliceStable(enabled, func(i, j int) bool { return enabled[i].Time.Before(enabled[j].Time) })

	zoneCache := make(map[string][]domain.ZoneVersion)
	decidedUntil := end.Add(-p.tailgating.ProximityWindow)
	for j, second := range enabled {
		if second.Time.After(decidedUntil) {
			break
		}
		var first *enabledCrossing
		var nearEvent *repository.NearOtherTrack
		for i := j - 1; i >= 0; i-- {
			a := enabled[i]
			if second.Time.Sub(a.Time) >= p.tailgating.Window {
				break
			}
			if a.ChannelID != second.ChannelID || a.LineID != second.LineID ||
				a.Direction != second.Direction || a.TrackID == second.TrackID {
				continue
			}
			if n := p.nearPair(near, a.LineCrossing, second.LineCrossing); n != nil {
				first, nearEvent = &enabled[i], n
				break
			}
		}
		if first == nil {
			continue
		}
		if err := p.writeTailgating(ctx, first.LineCrossing, second.LineCrossing, *nearEvent, second.line, start, end, zoneCache); err != nil {
			return err
		}
	}
	return nil
}

// nearPair returns the near_other_track event for the tracks of crossings a
// and b, in either order, from ProximityWindow before a to ProximityWindow
// after b, or nil.
func (p *Processor) nearPair(near []repository.NearOtherTrack, a, b repository.LineCrossing) *repository.NearOtherTrack {
	from, to := a.Time.Add(-p.tailgating.ProximityWindow), b.Time.Add(p.tailgating.ProximityWindow)
	for i, n := range near {
		if n.ChannelID != a.ChannelID || n.Time.Before(from) || n.Time.After(to) {
			continue
		}
		if (n.TrackID == a.TrackID && n.TrackID2 == b.TrackID) ||
			(n.TrackID == b.TrackID && n.TrackID2 == a.TrackID) {
			return &near[i]
		}
	}
	return nil
}

// writeTailgating stores the possible tailgating with the line, the direction,
// both crossing times, both tracks, the gap between the crossings and the
// Part 1 events it was decided from (U2-09-03). The zone is resolved from where
// the second track crossed, so the user's Flag or Don't flag for that zone
// applies.
func (p *Processor) writeTailgating(ctx context.Context, first, second repository.LineCrossing, near repository.NearOtherTrack,
	lv domain.LineVersion, windowStart, windowEnd time.Time, zoneCache map[string][]domain.ZoneVersion) error {
	gap := second.Time.Sub(first.Time)
	firstClass, secondClass := normalizedClass(first.ObjectType), normalizedClass(second.ObjectType)
	attributes := map[string]any{
		"line_id":                   lv.LineID,
		"line_version_id":           lv.LineVersionID,
		"direction":                 second.Direction,
		"first_track_id":            first.TrackID,
		"second_track_id":           second.TrackID,
		"first_crossed_at":          first.Time.UTC().Format(time.RFC3339Nano),
		"second_crossed_at":         second.Time.UTC().Format(time.RFC3339Nano),
		"gap_seconds":               gap.Seconds(),
		"line_crossed_event_ids":    []string{first.EventID, second.EventID},
		"near_other_track_event_id": near.EventID,
		"triggering_track_id":       second.TrackID,
	}
	var zoneVersionID *string
	if second.HasPosition {
		attributes["position"] = map[string]any{"x": second.X, "y": second.Y}
		var err error
		zoneVersionID, err = p.resolveEventZone(ctx, second.ChannelID, windowStart, windowEnd, second.Time, second.X, second.Y, zoneCache, attributes)
		if err != nil {
			return fmt.Errorf("resolve tailgating zone: %w", err)
		}
	}
	lvID := lv.LineVersionID
	startTime, endTime := first.Time, second.Time
	eventID := p.placeEventID(second.ChannelID, second.TrackID, second.Time, tailgatingEventTypeID, lv.LineID)
	event := domain.EventRecord{
		EventID:       eventID,
		EventTypeID:   tailgatingEventTypeID,
		CameraID:      p.cameraID,
		ChannelID:     second.ChannelID,
		ZoneVersionID: zoneVersionID,
		LineVersionID: &lvID,
		ObjectType:    secondClass,
		TrackID:       second.TrackID,
		StartTime:     startTime,
		EndTime:       &endTime,
		Attributes:    attributes,
		// The schema allows the roles subject, giver and receiver; both
		// tracks are subjects, and the attributes say which crossed first.
		// triggering_track_id names the one that followed, whose class the
		// occurrence-rate history and Part 3 take, as the anomaly does.
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: first.TrackID, ObjectType: firstClass, Role: "subject"},
			{SourceTrackID: second.TrackID, ObjectType: secondClass, Role: "subject"},
		},
		CreatedAt: second.Time,
	}
	anomaly := booleanAnomaly(eventID, secondClass, "tailgating", second.Time,
		fmt.Sprintf("Possible tailgating: %s crossed the line %.1f s after a %s, in the same direction.",
			capitalizeClassLabel(secondClass), gap.Seconds(), firstClass))
	if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
		return fmt.Errorf("write tailgating anomaly: %w", err)
	}
	return nil
}
