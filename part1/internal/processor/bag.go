package processor

import (
	"context"
	"math"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// bagMaxFrameGap is the longest time between two human frames of a track that
// counts as time without a bag. A longer gap means that the track was out of
// view or unclassified, which says nothing about the bag.
const bagMaxFrameGap = 1000 * time.Millisecond

// The thresholds for the bag events. The camera reports carries_bag only in short
// periods while a person carries a bag, so a false value on its own does not
// mean that the person has no bag.
const (
	// bagConfirmCount is how many true values within bagConfirmWindow confirm a
	// bag.
	bagConfirmCount = 3
	// bagConfirmWindow is the time window for bagConfirmCount.
	bagConfirmWindow = 2 * time.Second
	// bagPickupMinAbsence is how long a new track must be seen without a bag
	// before a confirmed bag counts as picked up.
	bagPickupMinAbsence = 3 * time.Second
	// bagLeftTimeout is how long a track with a bag must be seen without a true
	// value before it can emit bag_left.
	bagLeftTimeout = 5 * time.Second
	// bagLeftMinDistance is how far from the position of the last true value the
	// person must be for bag_left after bagLeftTimeout, in normalised image units.
	bagLeftMinDistance = 0.2
	// bagLeftExitMinAbsence is how long a track with a bag must have been seen
	// without a true value for bag_left when it leaves the view.
	bagLeftExitMinAbsence = 3 * time.Second
	// bagLeftExitTimeout is how long a track with a bag must be out of view
	// before it counts as having left with the bag set down, and emits
	// bag_left. A track that the camera ends emits at once instead. A person
	// who returns while the bag state is kept gets bag_picked_up when the bag
	// is confirmed again. The value is not backed by a recording yet and may
	// be tuned after a lab run.
	bagLeftExitTimeout = 10 * time.Second
	// bagStateRetention is how long a track's bag state is kept after the track
	// was last seen. It outlives the active-track record, because the camera can
	// give a person who returns their old track ID.
	bagStateRetention = 60 * time.Second
	// bagStreamGap is the longest time between two observations on a channel
	// that counts as the camera reporting. An empty view gives an observation
	// every 2 seconds, so a longer gap is a stream outage, which says nothing
	// about whether a track has left.
	bagStreamGap = 3 * time.Second
)

// bagLeftExitTimeout must be shorter than bagStateRetention, or the bag state
// is removed before the exit bag_left is due. A negative difference does not
// compile as a uint.
const _ = uint(bagStateRetention - bagLeftExitTimeout)

// channelKey identifies one channel of one camera.
type channelKey struct {
	camera, channel string
}

// bagStatus is what Part 1 knows about whether a human track has a bag.
type bagStatus int

const (
	// bagUnknown is the state of a new track until it has a confirmed bag or
	// has been seen without one for long enough. It is the zero value.
	bagUnknown bagStatus = iota
	// bagAbsent is a track that has been seen without a bag.
	bagAbsent
	// bagPresent is a track with a confirmed bag.
	bagPresent
)

// bagState is the running bag calculation for one track.
type bagState struct {
	key    trackKey
	status bagStatus
	// lastSeen is the camera time the track was last seen, moved forward by
	// the stream outages on its channel since, so that only time while the
	// camera was reporting counts as out of view.
	lastSeen time.Time
	// lastFrame is the camera time of the track's newest frame of any class.
	// Unlike lastSeen it is not moved by stream outages, so it tells whether a
	// frame is late.
	lastFrame time.Time
	// lastHumanFrame is the camera time of the last frame classified as human.
	lastHumanFrame time.Time
	// absence is the time without a true value, summed over human frames.
	absence time.Duration
	// recentTrue holds the camera times of the true values in the window.
	recentTrue []time.Time
	// lastBagDetection, lastBagPosition and lastBagTimestamp are the detection,
	// position and camera time of the last true value.
	lastBagDetection domain.Detection
	lastBagPosition  domain.Position
	lastBagTimestamp string
	// lastHumanDetection, lastHumanTimestamp and lastHumanPosition describe the
	// last frame classified as human, for bag_left when the track leaves the view.
	lastHumanDetection domain.Detection
	lastHumanTimestamp string
	lastHumanPosition  domain.Position
}

// expireBagStates handles the tracks on the observation's camera channel that
// are out of view, measured in that camera's time. A track with a bag that has
// not been seen for bagLeftExitTimeout emits bag_left, and a bag state that has
// not been seen for bagStateRetention is removed. A stream outage does not
// count towards either.
func (p *Processor) expireBagStates(ctx context.Context, obs domain.TrackObservation) {
	now, err := time.Parse(time.RFC3339Nano, obs.Timestamp)
	if err != nil {
		return
	}
	p.skipStreamOutage(obs, now)
	for k, state := range p.bags {
		if !k.sameSource(obs) {
			continue
		}
		gone := now.Sub(state.lastSeen)
		if gone >= bagLeftExitTimeout {
			p.emitBagLeftOnExit(ctx, state)
		}
		if gone >= bagStateRetention {
			delete(p.bags, k)
		}
	}
}

// skipStreamOutage moves lastSeen of the bag states on obs's channel forward
// by the time since the channel's previous observation, when that is longer
// than bagStreamGap. The tracks were not seen because the camera sent nothing,
// not because they left. It then records now as the channel's last
// observation.
func (p *Processor) skipStreamOutage(obs domain.TrackObservation, now time.Time) {
	channel := channelKey{camera: obs.CameraID, channel: obs.ChannelID}
	last, known := p.lastObservation[channel]
	if known && !now.After(last) {
		return
	}
	if gap := now.Sub(last); known && gap > bagStreamGap {
		for k, state := range p.bags {
			if k.sameSource(obs) {
				state.lastSeen = state.lastSeen.Add(gap)
			}
		}
	}
	p.lastObservation[channel] = now
}

// updateBag moves a track between the bag states for one detection. Only frames
// classified as human are evaluated. An unclassified frame is neither a bag nor a
// frame without one, but it does not break the time without a bag: a gap of at
// most bagMaxFrameGap between two human frames counts, even with unclassified
// frames in it. A frame older than the track's newest one is ignored, as in
// updateTrack.
func (p *Processor) updateBag(ctx context.Context, obs domain.TrackObservation, det domain.Detection, position domain.Position) {
	now, err := time.Parse(time.RFC3339Nano, obs.Timestamp)
	if err != nil {
		return
	}

	k := keyOf(obs, det.ObjectTrackID)
	state, exists := p.bags[k]
	if exists && now.Before(state.lastFrame) {
		return
	}
	if det.ClassType != domain.ClassHuman {
		if exists {
			state.lastSeen = now
			state.lastFrame = now
		}
		return
	}
	if !exists {
		state = &bagState{key: k, lastHumanFrame: now}
		p.bags[k] = state
	}
	state.lastSeen = now
	state.lastFrame = now

	if gap := now.Sub(state.lastHumanFrame); gap > 0 && gap <= bagMaxFrameGap {
		state.absence += gap
	}
	state.lastHumanFrame = now
	state.lastHumanDetection = det
	state.lastHumanTimestamp = obs.Timestamp
	state.lastHumanPosition = position

	if det.CarriesBag {
		p.observeBag(ctx, obs, det, state, now, position)
		return
	}
	p.observeNoBag(ctx, obs, det, state, position)
}

// observeBag handles a frame where the camera reports a bag.
func (p *Processor) observeBag(ctx context.Context, obs domain.TrackObservation, det domain.Detection, state *bagState, now time.Time, position domain.Position) {
	state.absence = 0
	state.lastBagDetection = det
	state.lastBagPosition = position
	state.lastBagTimestamp = obs.Timestamp

	state.recentTrue = append(state.recentTrue, now)
	first := 0
	for first < len(state.recentTrue) && now.Sub(state.recentTrue[first]) > bagConfirmWindow {
		first++
	}
	state.recentTrue = state.recentTrue[first:]

	if state.status == bagPresent || len(state.recentTrue) < bagConfirmCount {
		return
	}
	if state.status == bagAbsent {
		p.writeBagEvent(ctx, state.key, obs.Timestamp, det, "bag_picked_up", func(event *domain.EventRecord) {
			event.PickupPosition = &position
		})
	}
	state.status = bagPresent
	state.recentTrue = nil
}

// observeNoBag handles a human frame without a bag.
func (p *Processor) observeNoBag(ctx context.Context, obs domain.TrackObservation, det domain.Detection, state *bagState, position domain.Position) {
	switch state.status {
	case bagUnknown:
		if state.absence >= bagPickupMinAbsence {
			state.status = bagAbsent
		}
	case bagPresent:
		if state.absence < bagLeftTimeout || distance(position, state.lastBagPosition) < bagLeftMinDistance {
			return
		}
		p.emitBagLeft(ctx, obs.Timestamp, det, state, position)
	}
}

// endBagTrack emits bag_left at once for the track with key k, which the camera
// has ended, if it has a bag. The camera gives an object that comes back after
// its stopped event a new track ID (confirmed in T1-09), so the track cannot
// return and there is no reason to wait for bagLeftExitTimeout.
func (p *Processor) endBagTrack(ctx context.Context, k trackKey) {
	if state, ok := p.bags[k]; ok {
		p.emitBagLeftOnExit(ctx, state)
	}
}

// emitBagLeftOnExit emits bag_left for a track with a bag that has left the
// view after bagLeftExitMinAbsence without a true value. It does not wait for
// bagLeftTimeout or the distance, since the person can no longer be observed.
// The event is timestamped at the track's last human frame. It moves the track
// to absent, so it emits once however long the track stays out of view.
func (p *Processor) emitBagLeftOnExit(ctx context.Context, state *bagState) {
	if state.status != bagPresent || state.absence < bagLeftExitMinAbsence {
		return
	}
	p.emitBagLeft(ctx, state.lastHumanTimestamp, state.lastHumanDetection, state, state.lastHumanPosition)
}

// emitBagLeft writes bag_left for the detection and moves the track to absent.
func (p *Processor) emitBagLeft(ctx context.Context, timestamp string, det domain.Detection, state *bagState, position domain.Position) {
	detachment := state.lastBagPosition
	detachmentDetection := state.lastBagDetection
	p.writeBagEvent(ctx, state.key, timestamp, det, "bag_left", func(event *domain.EventRecord) {
		event.DetachmentPosition = &detachment
		event.DetachmentDetection = &detachmentDetection
		event.CurrentHumanPosition = &position
		event.DetachmentTime = state.lastBagTimestamp
	})
	state.status = bagAbsent
	state.recentTrue = nil
}

// writeBagEvent emits a bag event for the detection of the track with key k.
func (p *Processor) writeBagEvent(ctx context.Context, k trackKey, timestamp string, det domain.Detection, eventType string, setPositions func(*domain.EventRecord)) {
	event := newEvent(k, eventType, timestamp, det)
	setPositions(&event)
	p.writeEvent(ctx, event)
}

func distance(a, b domain.Position) float64 {
	return math.Hypot(a.X-b.X, a.Y-b.Y)
}
