package processor

import (
	"context"
	"math"
	"sort"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// trackPair identifies two tracks, with the track ID that sorts first in
// first, so that a pair has one key whichever track came first. Both tracks
// are from the same camera and channel.
type trackPair struct {
	first, second trackKey
}

// processProximity emits near_other_track for each pair of tracks seen in this
// observation that has come closer than ProximityDistance. Only tracks of
// classes in ProximityClasses are compared, so that a person is not near its
// own head.
func (p *Processor) processProximity(ctx context.Context, obs domain.TrackObservation) {
	seen := p.tracksSeenIn(obs)
	for i, a := range seen {
		for _, b := range seen[i+1:] {
			p.updatePair(ctx, obs, a, b)
		}
	}
}

// tracksSeenIn returns the tracks in the active-track record that obs updated,
// sorted by track ID. An observation comes from one camera channel, so tracks
// of other cameras or channels are never compared. A track whose detection was
// older than its last one is not updated by obs, so its position would be
// stale and it is left out.
func (p *Processor) tracksSeenIn(obs domain.TrackObservation) []*domain.TrackState {
	var seen []*domain.TrackState
	for _, det := range obs.Detections {
		state, ok := p.tracks[keyOf(obs, det.ObjectTrackID)]
		if !ok || state.LastSeen != obs.Timestamp {
			continue
		}
		if !p.motion.allowsProximity(det.ClassType) {
			continue
		}
		seen = append(seen, state)
	}
	sort.Slice(seen, func(i, j int) bool { return seen[i].TrackID < seen[j].TrackID })
	return seen
}

// updatePair emits near_other_track when tracks a and b, with a's ID sorting
// first, come closer than ProximityDistance, and forgets the pair when they
// are at least that far apart, so that they can be near again later.
func (p *Processor) updatePair(ctx context.Context, obs domain.TrackObservation, a, b *domain.TrackState) {
	if a.TrackID == b.TrackID {
		return
	}
	pair := trackPair{first: key(a), second: key(b)}
	distance := math.Hypot(a.CurrentX-b.CurrentX, a.CurrentY-b.CurrentY)
	switch {
	case distance < p.motion.ProximityDistance:
		if !p.nearPairs[pair] {
			p.nearPairs[pair] = true
			p.emitNearTrack(ctx, obs, a, b, distance)
			// Their boxes may merge if they collide, so braking is measured
			// with a looser box check for a while (metBoxAreaRatio). The
			// timestamp parsed when the tracks were updated in this frame.
			met, _ := time.Parse(time.RFC3339Nano, obs.Timestamp)
			a.MotionData.MetOtherTrackAt = met
			b.MotionData.MetOtherTrackAt = met
		}
	case distance >= p.motion.ProximityDistance:
		delete(p.nearPairs, pair)
	}
	// A NaN distance, from a position the camera did not report, is neither
	// below nor above the threshold and leaves the pair as it was
}

// forgetPairs removes every pair with the given track, so that a new
// lifecycle of the same track ID starts without any near pairs.
func (p *Processor) forgetPairs(track trackKey) {
	for pair := range p.nearPairs {
		if pair.first == track || pair.second == track {
			delete(p.nearPairs, pair)
		}
	}
}

// emitNearTrack writes near_other_track for tracks a and b at this frame.
func (p *Processor) emitNearTrack(ctx context.Context, obs domain.TrackObservation, a, b *domain.TrackState, distance float64) {
	event := newEvent(keyOf(obs, a.TrackID), "near_other_track", obs.Timestamp, a.LastDetection)
	event.OtherTrackID = b.TrackID
	event.OtherObjectType = b.LastDetection.ClassType
	event.Position = &domain.Position{X: a.CurrentX, Y: a.CurrentY}
	event.OtherPosition = &domain.Position{X: b.CurrentX, Y: b.CurrentY}
	event.Distance = &distance
	p.writeEvent(ctx, event)
}
