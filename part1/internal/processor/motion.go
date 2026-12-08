package processor

import (
	"context"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// updateMotion transitions between stationary and moving states
// after the configured stabilization duration.
func (p *Processor) updateMotion(
	ctx context.Context,
	state *domain.TrackState,
	speed float64,
	timestamp string,
	det domain.Detection,
) {
	target, ok := p.motionTarget(state.Motion, speed)
	if !ok {
		state.MotionCandidate = domain.MotionUnknown
		return
	}

	if state.MotionCandidate != target {
		state.MotionCandidate = target
		state.MotionCandidateSince = timestamp
		state.MotionCandidateSpeed = speed
		state.MotionCandidateDetection = det
	}

	since, err := time.Parse(
		time.RFC3339Nano, state.MotionCandidateSince,
	)
	if err != nil {
		return
	}

	now, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return
	}

	if now.Sub(since) < p.motionDuration(target) {
		return
	}

	if state.Motion != domain.MotionUnknown {
		p.emitMotionEvent(ctx, state, target)
	}

	state.Motion = target
	state.MotionCandidate = domain.MotionUnknown
}

// motionTarget determines which motion state the current speed indicates.
func (p *Processor) motionTarget(
	current domain.MotionState,
	speed float64,
) (domain.MotionState, bool) {
	moving := speed > p.motion.StartMinSpeed
	still := speed < p.motion.StopMaxSpeed

	switch current {
	case domain.MotionUnknown:
		if moving {
			return domain.MotionMoving, true
		}
		return domain.MotionStationary, still

	case domain.MotionStationary:
		return domain.MotionMoving, moving

	case domain.MotionMoving:
		return domain.MotionStationary, still
	}

	return current, false
}

// motionDuration returns the stabilization duration for a motion state.
func (p *Processor) motionDuration(
	target domain.MotionState,
) time.Duration {
	if target == domain.MotionStationary {
		return p.motion.StopDuration
	}
	return p.motion.StartDuration
}

// emitMotionEvent persists motion_start or motion_stop.
func (p *Processor) emitMotionEvent(
	ctx context.Context,
	state *domain.TrackState,
	target domain.MotionState,
) {
	event := newEvent(key(state), "motion_stop", state.MotionCandidateSince, state.MotionCandidateDetection)
	if target == domain.MotionMoving {
		velocity := state.MotionCandidateSpeed
		event.EventType = "motion_start"
		event.Velocity = &velocity
	}
	p.writeEvent(ctx, event)
}
