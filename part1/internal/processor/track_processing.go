package processor

import (
	"context"
	"math"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// processDetection routes a detection to the appropriate track handler.
func (p *Processor) processDetection(
	ctx context.Context,
	obs domain.TrackObservation,
	det domain.Detection,
) {
	// Motion calculations require a valid timestamp.
	currTime, err := time.Parse(time.RFC3339Nano, obs.Timestamp)
	if err != nil {
		p.logger.Error("invalid observation timestamp", zap.Error(err))
		return
	}

	centerX := float64(
		det.BoundingBoxLeft+det.BoundingBoxRight,
	) / 2.0

	centerY := float64(
		det.BoundingBoxTop+det.BoundingBoxBottom,
	) / 2.0

	state, exists := p.tracks[keyOf(obs, det.ObjectTrackID)]
	if exists {
		p.updateTrack(ctx, state, obs, det, currTime, centerX, centerY)
	} else {
		p.startTrack(ctx, obs, det, currTime, centerX, centerY)
	}

	p.updateBag(ctx, obs, det, domain.Position{X: centerX, Y: centerY})
}

// boxArea returns the normalised area of a detection's bounding box.
func boxArea(det domain.Detection) float64 {
	return float64(det.BoundingBoxRight-det.BoundingBoxLeft) *
		float64(det.BoundingBoxBottom-det.BoundingBoxTop)
}

// boxHeight returns the normalised height of a detection's bounding box.
func boxHeight(det domain.Detection) float64 {
	return float64(det.BoundingBoxBottom - det.BoundingBoxTop)
}

// motionEdgeMargin is the distance from an image edge within which a box is
// taken to touch that edge, for the two-edge check of acceleration_of_object.
const motionEdgeMargin = 0.03

// atTwoImageEdges reports whether det's box touches two image edges, also
// opposite ones such as a box from top to bottom, so that the object may be
// cut off and its movement is not trusted. One edge alone is allowed: real
// collisions brake with the box bottom at the edge.
func atTwoImageEdges(det domain.Detection) bool {
	edges := 0
	for _, touches := range []bool{
		det.BoundingBoxLeft <= motionEdgeMargin,
		det.BoundingBoxTop <= motionEdgeMargin,
		det.BoundingBoxRight >= 1-motionEdgeMargin,
		det.BoundingBoxBottom >= 1-motionEdgeMargin,
	} {
		if touches {
			edges++
		}
	}
	return edges >= 2
}

// startTrack initializes a new track and emits track_started.
func (p *Processor) startTrack(
	ctx context.Context,
	obs domain.TrackObservation,
	det domain.Detection,
	currTime time.Time,
	centerX, centerY float64,
) {
	state := newTrackState(obs, det, currTime, centerX, centerY)

	p.tracks[key(state)] = state

	p.writeEvent(ctx, newEvent(key(state), "track_started", obs.Timestamp, det))

	p.updatePosture(ctx, state, obs, det, currTime)
}

// newTrackState returns the state of a track whose first detection is det.
func newTrackState(
	obs domain.TrackObservation,
	det domain.Detection,
	currTime time.Time,
	centerX, centerY float64,
) *domain.TrackState {
	first := domain.MotionSample{
		Time:       currTime,
		X:          centerX,
		Y:          centerY,
		BoxArea:    boxArea(det),
		BoxHeight:  boxHeight(det),
		FootY:      float64(det.BoundingBoxBottom),
		AtTwoEdges: atTwoImageEdges(det),
	}
	return &domain.TrackState{
		CameraID:         obs.CameraID,
		ChannelID:        obs.ChannelID,
		TrackID:          det.ObjectTrackID,
		ObjectType:       det.ClassType,
		StartTime:        obs.Timestamp,
		LastSeen:         obs.Timestamp,
		StartX:           centerX,
		StartY:           centerY,
		CurrentX:         centerX,
		CurrentY:         centerY,
		ObservationCount: 1,
		LastDetection:    det,

		MotionData: domain.MotionStateData{
			Samples:     []domain.MotionSample{first},
			FootSamples: []domain.MotionSample{first},
		},
	}
}

// motionResetGap is the gap after which a returning track's motion starts
// over, as it did when such a gap ended the track (U1-03-04, 1000 ms), so
// that no speed is measured across the gap.
const motionResetGap = time.Second

// restartMotion gives a track that is back after a gap the motion and
// posture state of a new track, and keeps what makes it one track: its
// class, start, counts, distance and zones. An episode or turn in progress
// ends first, as when the track ends.
func (p *Processor) restartMotion(
	ctx context.Context,
	state *domain.TrackState,
	obs domain.TrackObservation,
	det domain.Detection,
	currTime time.Time,
	centerX, centerY float64,
) {
	p.endVelocityEpisode(ctx, state)
	p.endTurn(ctx, state)

	fresh := newTrackState(obs, det, currTime, centerX, centerY)
	fresh.ObjectType = state.ObjectType
	fresh.StartTime = state.StartTime
	fresh.StartX, fresh.StartY = state.StartX, state.StartY
	fresh.ObservationCount = state.ObservationCount
	fresh.TotalDistance = state.TotalDistance +
		math.Hypot(centerX-state.CurrentX, centerY-state.CurrentY)
	fresh.MaxSpeed = state.MaxSpeed
	fresh.InsideZones = state.InsideZones
	fresh.LineSides = state.LineSides
	*state = *fresh
}

// updateTrack updates the existing track and its motion metrics.
func (p *Processor) updateTrack(
	ctx context.Context,
	state *domain.TrackState,
	obs domain.TrackObservation,
	det domain.Detection,
	currTime time.Time,
	centerX, centerY float64,
) {
	lastTime, err := time.Parse(
		time.RFC3339Nano, state.LastSeen,
	)
	if err != nil {
		p.logger.Error("invalid previous timestamp", zap.Error(err))
		return
	}

	dt := currTime.Sub(lastTime).Seconds()

	// Older observations must not overwrite newer track state.
	if dt < 0 {
		return
	}

	restarted := currTime.Sub(lastTime) >= motionResetGap
	if restarted {
		p.restartMotion(ctx, state, obs, det, currTime, centerX, centerY)
	}

	p.updatePosture(ctx, state, obs, det, currTime)

	if dt > 0 && !restarted {
		dx := centerX - state.CurrentX
		dy := centerY - state.CurrentY
		dist := math.Hypot(dx, dy)
		speed := dist / dt

		if speed > state.MaxSpeed {
			state.MaxSpeed = speed
		}

		// Preserve the existing motion_start / motion_stop logic.
		p.updateMotion(ctx, state, speed, obs.Timestamp, det)

		// Calculate acceleration and direction-change micro-events.
		sample := domain.MotionSample{
			Time:       currTime,
			X:          centerX,
			Y:          centerY,
			BoxArea:    boxArea(det),
			BoxHeight:  boxHeight(det),
			FootY:      float64(det.BoundingBoxBottom),
			AtTwoEdges: atTwoImageEdges(det),
		}

		p.processMotionMicroEvents(
			ctx, state, det, obs.Timestamp, sample,
		)

		state.TotalDistance += dist
	}

	// Count observations with identical timestamps, without
	// attempting velocity calculations when dt == 0.
	state.CurrentX = centerX
	state.CurrentY = centerY
	state.ObservationCount++
	state.LastSeen = obs.Timestamp
	state.LastDetection = det
	if det.ClassType != "" && det.ClassType != domain.ClassUnknown {
		state.ObjectType = det.ClassType
	}
}
