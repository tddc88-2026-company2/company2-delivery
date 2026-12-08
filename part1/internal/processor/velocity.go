package processor

import (
	"context"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// updateVelocityEpisode follows the track's episode at or above
// VelocityThreshold and writes velocity_of_object when the speed has stayed
// below the threshold for VelocityEndDuration. Frames without a speed measurement,
// such as when the box is unstable, leave the episode unchanged.
func (p *Processor) updateVelocityEpisode(
	ctx context.Context,
	state *domain.TrackState,
	det domain.Detection,
	timestamp string,
	sample domain.MotionSample,
	metrics domain.MotionMetrics,
) {
	if !metrics.HasSpeed {
		return
	}

	episode := &state.MotionData.Velocity

	if metrics.Speed >= p.motion.VelocityThreshold {
		if !episode.Active || metrics.Speed > episode.PeakSpeed {
			episode.Active = true
			episode.PeakSpeed = metrics.Speed
			episode.PeakVelocityX = metrics.VelocityX
			episode.PeakVelocityY = metrics.VelocityY
			episode.PeakTimestamp = timestamp
			episode.PeakDetection = det
			episode.PeakPosition = domain.Position{X: sample.X, Y: sample.Y}
		}
		episode.BelowSince = time.Time{}
		return
	}

	if !episode.Active {
		return
	}
	if episode.BelowSince.IsZero() {
		episode.BelowSince = sample.Time
	}
	if sample.Time.Sub(episode.BelowSince) >= p.motion.VelocityEndDuration {
		p.endVelocityEpisode(ctx, state)
	}
}

// endVelocityEpisode writes velocity_of_object for the episode in progress,
// if any, and resets it. It is also called when the track ends.
func (p *Processor) endVelocityEpisode(
	ctx context.Context,
	state *domain.TrackState,
) {
	episode := state.MotionData.Velocity
	state.MotionData.Velocity = domain.VelocityEpisode{}

	if !episode.Active ||
		!p.motion.allowsMicroEvent(episode.PeakDetection.ClassType) {
		return
	}

	speed := episode.PeakSpeed
	vx, vy := episode.PeakVelocityX, episode.PeakVelocityY
	position := episode.PeakPosition

	event := newEvent(key(state), "velocity_of_object", episode.PeakTimestamp, episode.PeakDetection)
	event.Velocity = &speed
	event.VelocityX = &vx
	event.VelocityY = &vy
	event.Position = &position
	p.writeEvent(ctx, event)
}
