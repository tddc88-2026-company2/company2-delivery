package processor

import (
	"context"
	"slices"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

const (
	// accelerationQuietWindows is how many windows a track must wait before
	// repeating an acceleration event: 2 x ACCELERATION_WINDOW_MS after
	// speeding up, also when braking came in between, and 2 x MOTION_WINDOW_MS
	// after braking. Braking right after a speed-up, such as stopping after a
	// dash, is a new event and is not held back.
	accelerationQuietWindows = 2
	// directionQuietWindows is how many windows a track must wait between
	// sharp_turn events, so that one U-turn gives one event.
	directionQuietWindows = 2
)

// detectMotionEvents returns the event types to emit. acceleration_of_object
// is emitted when speeding up first exceeds SPEED_UP_THRESHOLD or braking
// BRAKING_THRESHOLD, or when it switches between the two.
// sharp_turn is emitted when the direction change first exceeds
// its threshold.
func detectMotionEvents(
	state *domain.MotionStateData,
	metrics domain.MotionMetrics,
	cfg MotionConfig,
) []string {
	var events []string

	if (metrics.HasAcceleration || metrics.HasFootAcceleration) &&
		accelerationTriggered(state, metrics, cfg) {
		events = append(events, "acceleration_of_object")
	}

	if metrics.HasDirection {
		if directionTriggered(state, metrics, cfg) {
			events = append(events, "sharp_turn")
		}
	} else if metrics.TooSlow {
		state.DirectionHigh = false
	}

	return events
}

// accelerationTriggered updates the acceleration state and reports whether
// this frame starts a new acceleration event.
func accelerationTriggered(
	state *domain.MotionStateData,
	metrics domain.MotionMetrics,
	cfg MotionConfig,
) bool {
	sign := accelerationSign(state, metrics, cfg)
	exceeded := sign != 0

	crossed := exceeded && sign != state.AccelerationSign
	quiet := sign == state.LastAccelerationSign &&
		metrics.Time.Before(state.AccelerationQuietTo) ||
		sign > 0 && metrics.Time.Before(state.SpeedUpQuietTo)

	state.AccelerationHigh = exceeded
	state.AccelerationSign = sign

	if !crossed || quiet {
		return false
	}

	state.LastAccelerationSign = sign
	state.AccelerationQuietTo =
		metrics.Time.Add(accelerationQuietWindows * cfg.Window)
	if sign > 0 {
		// The feet window still holds the speed-up after a stop, so it is
		// held back even when braking came in between.
		state.SpeedUpQuietTo =
			metrics.Time.Add(accelerationQuietWindows * cfg.AccelerationWindow)
	}
	return true
}

// accelerationSign is -1 when the box centre brakes harder than
// BRAKING_THRESHOLD, +1 when the feet speed up faster than
// SPEED_UP_THRESHOLD, and 0 otherwise or while the box is within the edge
// margin of two image edges. Braking goes first: the feet window is three times as long, so
// right after a dash it still shows the speed-up while the person stops.
func accelerationSign(
	state *domain.MotionStateData,
	metrics domain.MotionMetrics,
	cfg MotionConfig,
) int {
	switch {
	case metrics.AtTwoEdges:
		return 0
	case metrics.HasAcceleration &&
		metrics.ScalarAcceleration < -cfg.BrakingThreshold:
		return -1
	case metrics.HasFootAcceleration &&
		metrics.FootAcceleration > cfg.SpeedUpThreshold:
		return 1
	case metrics.HasAcceleration:
		return 0
	}
	// No braking value, as when the box is unstable: braking stays as it
	// was, as before speeding up was measured separately.
	return min(state.AccelerationSign, 0)
}

// directionTriggered updates the direction state and reports whether this
// frame starts a new sharp_turn event.
func directionTriggered(
	state *domain.MotionStateData,
	metrics domain.MotionMetrics,
	cfg MotionConfig,
) bool {
	exceeded := metrics.DirectionChangeDeg > cfg.DirectionThresholdDeg
	crossed := exceeded && !state.DirectionHigh
	quiet := metrics.Time.Before(state.DirectionQuietTo)

	state.DirectionHigh = exceeded

	if !crossed || quiet {
		return false
	}

	state.DirectionQuietTo =
		metrics.Time.Add(directionQuietWindows * cfg.Window)
	return true
}

// processMotionMicroEvents updates the track's motion metrics and writes
// acceleration_of_object and sharp_turn when a threshold is crossed.
func (p *Processor) processMotionMicroEvents(
	ctx context.Context,
	state *domain.TrackState,
	det domain.Detection,
	timestamp string,
	sample domain.MotionSample,
) {
	// 1. Calculate motion metrics over two sliding windows.
	metrics := calculateMotion(
		&state.MotionData,
		sample,
		p.motion.Window,
		p.motion.AccelerationWindow,
		p.motion.MinDirectionSpeed,
	)

	// 2. Check if thresholds have been crossed.
	eventTypes := detectMotionEvents(
		&state.MotionData,
		metrics,
		p.motion,
	)
	// 3. Follow the velocity episode. It writes velocity_of_object itself
	// when the episode ends, since the class is then taken from the peak.
	p.updateVelocityEpisode(ctx, state, det, timestamp, sample, metrics)

	// 4. Follow the direction, and write sharp_turn with total_angular_change
	// and peak metrics once the turn has ended.
	p.updateTurn(ctx, state, metrics, slices.Contains(eventTypes, "sharp_turn"))

	// 5. Metrics stay up to date for every track, but only configured
	// classes such as Human and Car emit events.
	if !p.motion.allowsMicroEvent(det.ClassType) {
		return
	}
	// 6. Generate and store micro events. A sharp_turn starts a turn that
	// is followed until it ends, and written then with peak metrics.
	for _, eventType := range eventTypes {
		if eventType == "sharp_turn" {
			p.startTurn(ctx, state, det, timestamp, metrics)
			continue
		}
		p.writeMotionEvent(ctx, state, det, timestamp, eventType, metrics)
	}
}

// buildMotionEvent constructs one acceleration or direction-change event
// with the metrics from the triggering frame.
func buildMotionEvent(
	state *domain.TrackState,
	det domain.Detection,
	timestamp string,
	eventType string,
	metrics domain.MotionMetrics,
) domain.EventRecord {
	event := newEvent(key(state), eventType, timestamp, det)

	switch eventType {
	case "acceleration_of_object":
		acceleration := metrics.ScalarAcceleration
		speed := metrics.Speed
		// The sign of the event this frame triggered.
		if state.MotionData.LastAccelerationSign > 0 {
			acceleration = metrics.FootAcceleration
			speed = metrics.FootSpeed
		}
		event.Acceleration = &acceleration
		event.Velocity = &speed

	case "sharp_turn":
		angle := metrics.DirectionChangeDeg
		event.DirectionChange = &angle
		speed := metrics.Speed
		event.Velocity = &speed
		initialSpeed := metrics.InitialSpeed
		event.InitialVelocity = &initialSpeed
		interval := metrics.MeasurementInterval
		event.MeasurementInterval = &interval
		latAccel := metrics.LateralAcceleration
		event.LateralAcceleration = &latAccel
		latJerk := metrics.LateralJerk
		event.LateralJerk = &latJerk
	}

	return event
}

// writeMotionEvent persists one motion micro-event with the metrics that triggered it.
func (p *Processor) writeMotionEvent(
	ctx context.Context,
	state *domain.TrackState,
	det domain.Detection,
	timestamp string,
	eventType string,
	metrics domain.MotionMetrics,
) {
	p.writeEvent(ctx, buildMotionEvent(state, det, timestamp, eventType, metrics))
}
