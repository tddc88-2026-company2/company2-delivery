package processor

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	possibleFallAnomalyType       = "possible_fall"
	possibleFallRuleVersion       = "v1"
	fallAssociationWindow         = 2 * time.Second // U2-07-03
	fallStationaryDuration        = 5 * time.Second // U2-07-05
	fallStationaryGuard           = 2 * time.Second // U2-07-05: guard for late motion_start arrival
	stationaryDurationAtDetection = "stationary_duration_at_detection_s"
	eventKindPostureChange        = "posture_change"
	eventKindMotionStop           = "motion_stop"
	eventKindMotionStart          = "motion_start"
)

// fallCandidate holds state for a track that may become a possible fall.
type fallCandidate struct {
	postureChange repository.TrackPostureChange
	motionStop    repository.TrackMotionStop
}

// runPossibleFalls implements the composite rule for possible fall detection.
// U2-07-01: Uses posture_change, motion_stop, motion_start micro-events from Team 1.
// U2-07-02: posture_change → possible fall candidate.
// U2-07-03: posture_change + motion_stop (same track, same camera, within 2s) → associate.
// U2-07-04: Measure stationary duration from motion_stop timestamp, use motion_start to end.
// U2-07-05: >5s without motion_start after motion_stop → possible fall event.
// U2-07-06: Record "possible fall" anomaly.
// U2-07-07: Store camera ID, timestamp, zone, track ID, class, posture_change info, stationary duration.
func (p *Processor) runPossibleFalls(ctx context.Context, start, end time.Time) error {
	// Read all three event types for the window
	postureChanges, err := p.reader.QueryPostureChanges(ctx, start, end)
	if err != nil {
		return fmt.Errorf("query posture changes: %w", err)
	}
	motionStops, err := p.reader.QueryMotionStops(ctx, start, end)
	if err != nil {
		return fmt.Errorf("query motion stops: %w", err)
	}
	motionStarts, err := p.reader.QueryMotionStarts(ctx, start, end)
	if err != nil {
		return fmt.Errorf("query motion starts: %w", err)
	}

	// Filter posture changes to Human only (Part 1 should only emit on Human, but guard anyway)
	humanPostureChanges := make([]repository.TrackPostureChange, 0, len(postureChanges))
	for _, pc := range postureChanges {
		if normalizedClass(pc.ObjectType) == "human" {
			humanPostureChanges = append(humanPostureChanges, pc)
		}
	}

	// Zone cache for resolving zone from posture_change ground point
	zoneCache := make(map[string][]domain.ZoneVersion)

	// Group events by track_id for per-track state machine
	type trackEvents struct {
		postureChanges []repository.TrackPostureChange
		motionStops    []repository.TrackMotionStop
		motionStarts   []repository.TrackMotionStart
	}
	type trackKey struct {
		channelID string
		trackID   string
	}
	tracks := make(map[trackKey]*trackEvents)

	for _, pc := range humanPostureChanges {
		key := trackKey{channelID: strings.TrimSpace(pc.ChannelID), trackID: pc.TrackID}
		t := tracks[key]
		if t == nil {
			t = &trackEvents{}
			tracks[key] = t
		}
		t.postureChanges = append(t.postureChanges, pc)
	}
	for _, ms := range motionStops {
		key := trackKey{channelID: strings.TrimSpace(ms.ChannelID), trackID: ms.TrackID}
		t := tracks[key]
		if t == nil {
			t = &trackEvents{}
			tracks[key] = t
		}
		t.motionStops = append(t.motionStops, ms)
	}
	for _, ms := range motionStarts {
		key := trackKey{channelID: strings.TrimSpace(ms.ChannelID), trackID: ms.TrackID}
		t := tracks[key]
		if t == nil {
			t = &trackEvents{}
			tracks[key] = t
		}
		t.motionStarts = append(t.motionStarts, ms)
	}

	// Per-track state machine
	for tk, te := range tracks {
		trackID := tk.trackID
		// Pointer to current candidate for this track
		var candidate *fallCandidate

		// Merge all events for this track into a single timeline
		type event struct {
			time   time.Time
			kind   string
			pc     *repository.TrackPostureChange
			ms     *repository.TrackMotionStop
			mstart *repository.TrackMotionStart
		}
		var allEvents []event
		for i := range te.postureChanges {
			allEvents = append(allEvents, event{time: te.postureChanges[i].Time, kind: eventKindPostureChange, pc: &te.postureChanges[i]})
		}
		for i := range te.motionStops {
			allEvents = append(allEvents, event{time: te.motionStops[i].Time, kind: eventKindMotionStop, ms: &te.motionStops[i]})
		}
		for i := range te.motionStarts {
			allEvents = append(allEvents, event{time: te.motionStarts[i].Time, kind: eventKindMotionStart, mstart: &te.motionStarts[i]})
		}
		sort.SliceStable(allEvents, func(i, j int) bool { return allEvents[i].time.Before(allEvents[j].time) })

		for _, ev := range allEvents {
			switch ev.kind {
			case eventKindPostureChange:
				// U2-07-02: posture_change (tall→wide, i.e. AspectRatio < AspectRatioBefore) → possible fall candidate
				// Part 1 emits posture_change for both directions (tall→wide fall, wide→tall getting up).
				// Only a transition from tall to wide (aspect ratio decreases) indicates a fall.
				// A wide-to-tall transition (getting up) clears any open candidate.
				// A second tall-to-wide posture_change replaces the candidate but keeps
				// its associated motion_stop, however long ago it was: a motion_start
				// would have cleared it, so the person has been still since the stop,
				// and Part 1 sends no new motion_stop while they stay still. Dropping
				// it lost the fall of a person still lying there (T2-07, 05-d).
				if ev.pc.AspectRatio < ev.pc.AspectRatioBefore {
					var ms repository.TrackMotionStop
					if candidate != nil {
						ms = candidate.motionStop
					}
					candidate = &fallCandidate{
						postureChange: *ev.pc,
						motionStop:    ms,
					}
				} else {
					// Wide-to-tall (getting up): treat like motion_start.
					// If candidate has motion_stop and stationary duration > 5s, emit anomaly first.
					if candidate != nil && candidate.motionStop.TrackID != "" {
						stationaryDuration := ev.pc.Time.Sub(candidate.motionStop.Time)
						if stationaryDuration > fallStationaryDuration {
							// U2-07-05: >5s stationary before getting up → record possible_fall anomaly
							if err := p.emitPossibleFallAnomaly(ctx, candidate, trackID, stationaryDuration, zoneCache, start, end); err != nil {
								return fmt.Errorf("emit possible_fall anomaly on get-up: %w", err)
							}
						}
					}
					candidate = nil
				}
			case eventKindMotionStop:
				// U2-07-03: motion_stop within 2s of posture_change → associate
				if candidate != nil {
					// Check if same channel and track (already grouped by channel_id and track_id)
					// Check if within 2s association window
					if ev.ms.Time.Sub(candidate.postureChange.Time) <= fallAssociationWindow {
						// Associate motion_stop with candidate
						candidate.motionStop = *ev.ms
					} else {
						// motion_stop too far from posture_change, clear candidate
						candidate = nil
					}
				}
			case eventKindMotionStart:
				// motion_start after motion_stop: check if stationary duration exceeds threshold
				if candidate != nil && candidate.motionStop.TrackID != "" {
					if ev.mstart.Time.After(candidate.motionStop.Time) {
						stationaryDuration := ev.mstart.Time.Sub(candidate.motionStop.Time)
						if stationaryDuration > fallStationaryDuration {
							// U2-07-04, U2-07-05: stationary duration > 5s → record possible_fall anomaly
							if err := p.emitPossibleFallAnomaly(ctx, candidate, trackID, stationaryDuration, zoneCache, start, end); err != nil {
								return fmt.Errorf("emit possible_fall anomaly: %w", err)
							}
						}
						// Clear only the association (motionStop), not the candidate.
						// This allows a later motion_stop within the 2s window from posture_change
						// to re-associate (e.g., bounce/roll after landing).
						// U2-07-03 allows reading that candidate persists until 2s window expires.
						candidate.motionStop = repository.TrackMotionStop{}
					}
				}
			}
		}

		// After processing all events, check if candidate has motion_stop but no motion_start within 5s (+guard).
		// The guard handles late-arriving motion_start: Part 1 writes motion_start after a 500 ms duration
		// with async flushes up to ~1 s, so it can be invisible to a cycle that runs just past 5 s.
		// We only decide when end is at least fallStationaryDuration + fallStationaryGuard after motion_stop.
		if candidate != nil && candidate.motionStop.TrackID != "" {
			stationaryDuration := end.Sub(candidate.motionStop.Time)
			if stationaryDuration > fallStationaryDuration+fallStationaryGuard {
				// U2-07-05, U2-07-06: >5s (+guard) without motion_start → record possible_fall anomaly
				if err := p.emitPossibleFallAnomaly(ctx, candidate, trackID, stationaryDuration, zoneCache, start, end); err != nil {
					return fmt.Errorf("emit possible_fall anomaly: %w", err)
				}
			}
		}
	}

	return nil
}

// emitPossibleFallAnomaly writes the possible_fall anomaly to PostgreSQL.
// U2-07-07: Store camera ID, timestamp, zone, track ID, class, posture_change info, stationary duration at detection.
func (p *Processor) emitPossibleFallAnomaly(ctx context.Context, candidate *fallCandidate, trackID string, stationaryDuration time.Duration, zoneCache map[string][]domain.ZoneVersion, start, end time.Time) error {
	pc := candidate.postureChange
	ms := candidate.motionStop

	// Build stable event ID for the anomaly
	eventID := StableEventID(p.cameraID, pc.ChannelID, trackID, ms.Time, possibleFallEventTypeID)

	// Build attributes from posture_change event and stationary duration
	attributes := map[string]any{
		"source_event_id":             pc.EventID,
		"aspect_ratio":                pc.AspectRatio,
		"aspect_ratio_before":         pc.AspectRatioBefore,
		"bounding_box_before":         boundingBoxToMap(pc.BoundingBoxBefore),
		"bounding_box_after":          boundingBoxToMap(pc.BoundingBox),
		"human_track_id":              trackID,
		"object_type":                 "human",
		stationaryDurationAtDetection: stationaryDuration.Seconds(),
		"motion_stop_event_id":        ms.EventID,
		"motion_stop_time":            ms.Time.UTC().Format(time.RFC3339Nano),
	}
	if pc.ClassScore != nil {
		attributes["class_score"] = *pc.ClassScore
	}
	// Store position in attributes if available
	if pc.Position != nil {
		attributes["position"] = map[string]any{"x": pc.Position.X, "y": pc.Position.Y}
	}

	// Resolve zone using the posture_change's ground point (bottom centre of bounding box)
	var zoneVersionID *string
	var zonePos *geometry.Position
	if pc.BoundingBox != nil {
		zonePos = boundingBoxGroundPoint(pc.BoundingBox)
	}
	if zonePos == nil && pc.Position != nil {
		zonePos = &geometry.Position{X: pc.Position.X, Y: pc.Position.Y}
	}
	if zonePos != nil {
		var err error
		zoneVersionID, err = p.resolveEventZone(ctx, pc.ChannelID, start, end, pc.Time,
			zonePos.X, zonePos.Y, zoneCache, attributes)
		if err != nil {
			return fmt.Errorf("resolve possible_fall zone: %w", err)
		}
	}

	// Create EventRecord (U2-07-07 fields)
	eventEndTime := ms.Time.Add(stationaryDuration)
	event := domain.EventRecord{
		EventID:       eventID,
		EventTypeID:   possibleFallEventTypeID,
		CameraID:      p.cameraID,
		ChannelID:     pc.ChannelID,
		ZoneVersionID: zoneVersionID,
		ObjectType:    "human",
		TrackID:       trackID,
		StartTime:     ms.Time,
		EndTime:       &eventEndTime,
		Attributes:    attributes,
		Metrics: []domain.EventMetric{
			{Name: stationaryDurationAtDetection, Value: stationaryDuration.Seconds(), Unit: "seconds"},
		},
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: trackID, ObjectType: "human", Role: "subject"},
		},
		CreatedAt: ms.Time,
	}

	// Create AnomalyRecord
	anomaly := domain.AnomalyRecord{
		AnomalyID:     StableAnomalyID(eventID, possibleFallAnomalyType, possibleFallRuleVersion),
		EventID:       eventID,
		BaselineID:    "", // stored as NULL: no baseline for boolean events
		ObjectType:    "human",
		AnomalyType:   possibleFallAnomalyType,
		ObservedValue: stationaryDuration.Seconds(),
		Score:         1.0,
		ScoreMethod:   "rule_trigger",
		RuleVersion:   possibleFallRuleVersion,
		Explanation:   fmt.Sprintf("Possible fall: posture change followed by %s stationary (no motion_start within %s)", stationaryDuration.Truncate(time.Second).String(), fallStationaryDuration.String()),
		DetectedAt:    ms.Time,
	}

	// Write using writeBooleanEvent so user's Flag/Don't flag applies
	if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
		return fmt.Errorf("write possible_fall: %w", err)
	}

	return nil
}
