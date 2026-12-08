package processor

import (
	"context"
	"math"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// turnSettleRatio is the share of DIRECTION_THRESHOLD_DEG at or below which
// the two windows agree, so that the direction counts as settled. A turn
// ends there rather than at the threshold itself, so that a slow turn whose
// angle hovers around the threshold is followed as one turn.
const turnSettleRatio = 0.5

// updateTurn follows the direction before a turn and ends the turn in
// progress when the direction has settled or the speed has fallen below
// MIN_DIRECTION_SPEED. Frames without a direction or acceleration
// measurement, such as when the box is unstable, leave the turn unchanged.
func (p *Processor) updateTurn(
	ctx context.Context,
	state *domain.TrackState,
	metrics domain.MotionMetrics,
	startingNewTurn bool,
) {
	turn := &state.MotionData.Turn

	if !metrics.HasDirection {
		if metrics.TooSlow {
			// Too slow for a reliable direction.
			turn.HasSettled = false
			p.endTurn(ctx, state)
		}
		return
	}

	if turn.Active && !startingNewTurn {
		turn.EndVelocityX = metrics.VelocityX
		turn.EndVelocityY = metrics.VelocityY
		if metrics.LateralJerk > turn.PeakLateralJerk {
			turn.PeakLateralJerk = metrics.LateralJerk
		}
		if metrics.LateralAcceleration > turn.PeakLateralAcceleration {
			turn.PeakLateralAcceleration = metrics.LateralAcceleration
		}
	}

	if metrics.DirectionChangeDeg <=
		p.motion.DirectionThresholdDeg*turnSettleRatio {
		turn.HasSettled = true
		turn.SettledVelocityX = metrics.InitialVelocityX
		turn.SettledVelocityY = metrics.InitialVelocityY
		p.endTurn(ctx, state)
	}
}

// startTurn starts following a turn that just crossed DIRECTION_THRESHOLD_DEG.
// A turn still in progress ends first. The turn starts from the settled
// direction before it, since the earlier window in the triggering frame may
// already lie partly in the turn.
func (p *Processor) startTurn(
	ctx context.Context,
	state *domain.TrackState,
	det domain.Detection,
	timestamp string,
	metrics domain.MotionMetrics,
) {
	p.endTurn(ctx, state)

	turn := &state.MotionData.Turn
	turn.StartVelocityX = metrics.InitialVelocityX
	turn.StartVelocityY = metrics.InitialVelocityY
	if turn.HasSettled {
		turn.StartVelocityX = turn.SettledVelocityX
		turn.StartVelocityY = turn.SettledVelocityY
	}
	turn.EndVelocityX = metrics.VelocityX
	turn.EndVelocityY = metrics.VelocityY
	turn.PeakLateralJerk = metrics.LateralJerk
	turn.PeakLateralAcceleration = metrics.LateralAcceleration
	turn.Active = true
	turn.Event = buildMotionEvent(state, det, timestamp, "sharp_turn", metrics)
}

// endTurn writes the sharp_turn event for the turn in progress, if any, with
// total_angular_change and the turn's peak lateral_jerk and lateral_acceleration,
// and stops following it. It is also called when the track ends.
func (p *Processor) endTurn(
	ctx context.Context,
	state *domain.TrackState,
) {
	turn := &state.MotionData.Turn
	if !turn.Active {
		return
	}
	turn.Active = false

	total := angleBetweenDeg(
		turn.StartVelocityX, turn.StartVelocityY,
		turn.EndVelocityX, turn.EndVelocityY,
	)
	peakJerk := turn.PeakLateralJerk
	peakLatAccel := turn.PeakLateralAcceleration

	event := turn.Event
	event.TotalDirectionChange = &total
	event.LateralJerk = &peakJerk
	event.LateralAcceleration = &peakLatAccel

	p.writeEvent(ctx, event)
}

// angleBetweenDeg returns the angle between two vectors in degrees, from 0
// to 180. It is 0 if either vector is zero.
func angleBetweenDeg(ax, ay, bx, by float64) float64 {
	norms := math.Hypot(ax, ay) * math.Hypot(bx, by)
	if norms == 0 {
		return 0
	}
	cosTheta := (ax*bx + ay*by) / norms
	cosTheta = math.Max(-1, math.Min(1, cosTheta))
	return math.Acos(cosTheta) * 180 / math.Pi
}
