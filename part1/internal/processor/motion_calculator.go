package processor

import (
	"math"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// calculateMotion compares the velocity over the latest window with the
// velocity over the window before it. The pair slides one frame at a time,
// so the result does not depend on where a track happened to start.
// Speeding up is measured separately from the feet point over footWindow.
func calculateMotion(
	state *domain.MotionStateData,
	sample domain.MotionSample,
	window time.Duration,
	footWindow time.Duration,
	minSpeed float64,
) domain.MotionMetrics {
	result := domain.MotionMetrics{Time: sample.Time, AtTwoEdges: sample.AtTwoEdges}
	footAcceleration(state, sample, footWindow, &result)

	state.Samples = append(state.Samples, sample)

	middle := sampleBefore(state.Samples, len(state.Samples)-1, window)
	if middle < 0 {
		return result
	}

	// Speed needs only the latest window, so it is available one window
	// earlier than acceleration and direction.
	latest := state.Samples[middle:]
	if boxStable(latest, maxBoxAreaRatio) {
		vx, vy, seconds := velocity(latest[0], sample)
		result.Speed = pathLength(latest) / seconds
		result.VelocityX = vx
		result.VelocityY = vy
		result.HasSpeed = true
	}

	oldest := sampleBefore(state.Samples, middle, window)
	if oldest < 0 {
		return result
	}

	// Later frames can only need this sample or a newer one.
	state.Samples = state.Samples[oldest:]
	steady := boxStable(state.Samples, maxBoxAreaRatio)
	met := !state.MetOtherTrackAt.IsZero() &&
		sample.Time.Sub(state.MetOtherTrackAt) <= metBoxAreaDuration
	areaStable := steady || (met && boxStable(state.Samples, metBoxAreaRatio))
	heightStable := boxHeightStable(state.Samples)
	if !areaStable && !heightStable {
		state.LastLateralAcceleration = 0
		state.LastLateralTime = time.Time{}
		return result
	}

	first := state.Samples[0]
	second := state.Samples[middle-oldest]

	oldVX, oldVY, oldSeconds := velocity(first, second)
	vx, vy, seconds := velocity(second, sample)

	speed := math.Hypot(vx, vy)
	oldSpeed := math.Hypot(oldVX, oldVY)

	if areaStable {
		// Scalar speed follows the path, so that a turn at constant speed does
		// not look like braking when a window spans the corner.
		pathSpeed := pathLength(state.Samples[middle-oldest:]) / seconds
		oldPathSpeed := pathLength(state.Samples[:middle-oldest+1]) / oldSeconds

		// The velocities describe the middle of each window, so they lie half
		// of both windows apart.
		result.ScalarAcceleration =
			(pathSpeed - oldPathSpeed) / ((oldSeconds + seconds) / 2)
		result.HasAcceleration = true
	}

	// A merged box gives braking only: its centre is no direction.
	if !steady && areaStable {
		result.MergedBox = true
		result.Speed = pathLength(state.Samples[middle-oldest:]) / seconds
		return result
	}

	if heightStable {
		if oldSpeed >= minSpeed && speed >= minSpeed {
			dot := oldVX*vx + oldVY*vy
			cosTheta := dot / (oldSpeed * speed)
			cosTheta = math.Max(-1, math.Min(1, cosTheta))

			angleRad := math.Acos(cosTheta)
			result.DirectionChangeDeg = angleRad * 180 / math.Pi
			result.HasDirection = true

			// Midpoint-to-midpoint interval between the two velocity windows.
			dt := (oldSeconds + seconds) / 2
			result.MeasurementInterval = dt
			if dt > 0 {
				meanSpeed := (oldSpeed + speed) / 2
				angularVelocity := angleRad / dt
				result.LateralAcceleration = meanSpeed * angularVelocity
				result.LateralJerk = lateralJerk(state, result.LateralAcceleration, sample.Time, dt, window)
				state.LastLateralAcceleration = result.LateralAcceleration
				state.LastLateralTime = sample.Time
			}
			result.InitialSpeed = oldSpeed
			result.InitialVelocityX = oldVX
			result.InitialVelocityY = oldVY
		} else {
			result.TooSlow = true
			state.LastLateralAcceleration = 0
			state.LastLateralTime = time.Time{}
		}
	} else {
		state.LastLateralAcceleration = 0
		state.LastLateralTime = time.Time{}
	}

	return result
}

// lateralJerk is the rate of change of lateral acceleration over time,
// (a_lat_now - a_lat_prev) / delta_t, from the value state remembers.
// Without a remembered value from at most two windows ago, it is lateral
// divided by dt, the interval between the two velocity windows.
func lateralJerk(
	state *domain.MotionStateData,
	lateral float64,
	now time.Time,
	dt float64,
	window time.Duration,
) float64 {
	dtJerk := now.Sub(state.LastLateralTime).Seconds()
	if !state.LastLateralTime.IsZero() && dtJerk > 0 && dtJerk <= 2*window.Seconds() {
		return (lateral - state.LastLateralAcceleration) / dtJerk
	}
	return lateral / dt
}

// sampleBefore returns the index of the newest sample at least window older
// than samples[from], or -1 if the history does not reach that far.
func sampleBefore(
	samples []domain.MotionSample,
	from int,
	window time.Duration,
) int {
	for i := from - 1; i >= 0; i-- {
		if samples[from].Time.Sub(samples[i].Time) >= window {
			return i
		}
	}
	return -1
}

// footAcceleration compares the straight-line speed of the feet point over
// the latest window with the speed over the window before it. The feet stay
// on the ground when a box grows, shrinks or turns, so there is no box-area
// check.
func footAcceleration(
	state *domain.MotionStateData,
	sample domain.MotionSample,
	window time.Duration,
	result *domain.MotionMetrics,
) {
	// Across a gap longer than a window, such as a person the camera lost
	// for a while, a window would hold no sample and the jump to where the
	// person reappears would look like speeding up, so the history restarts.
	if n := len(state.FootSamples); n > 0 &&
		sample.Time.Sub(state.FootSamples[n-1].Time) > window {
		state.FootSamples = nil
	}
	state.FootSamples = append(state.FootSamples, sample)
	middle := sampleBefore(state.FootSamples, len(state.FootSamples)-1, window)
	if middle < 0 {
		return
	}
	oldest := sampleBefore(state.FootSamples, middle, window)
	if oldest < 0 {
		return
	}
	state.FootSamples = state.FootSamples[oldest:]
	first, second := state.FootSamples[0], state.FootSamples[middle-oldest]

	oldSeconds := second.Time.Sub(first.Time).Seconds()
	seconds := sample.Time.Sub(second.Time).Seconds()
	oldSpeed := math.Hypot(second.X-first.X, second.FootY-first.FootY) / oldSeconds
	speed := math.Hypot(sample.X-second.X, sample.FootY-second.FootY) / seconds

	result.FootAcceleration = (speed - oldSpeed) / ((oldSeconds + seconds) / 2)
	result.FootSpeed = speed
	result.HasFootAcceleration = true
}

const (
	// maxBoxAreaRatio is how much a box may grow or shrink within the
	// compared windows. Above it the box centre no longer follows the object.
	maxBoxAreaRatio = 1.4
	// metBoxAreaRatio is the looser limit for braking during
	// metBoxAreaDuration after near_other_track. When two people collide
	// their boxes merge and grow; the caught collisions grew up to 1.45 times.
	metBoxAreaRatio    = 1.55
	metBoxAreaDuration = 2 * time.Second
)

// boxStable reports whether the box area changed at most maxRatio times
// over the samples.
func boxStable(samples []domain.MotionSample, maxRatio float64) bool {
	return ratioWithin(samples, maxRatio, func(s domain.MotionSample) float64 { return s.BoxArea })
}

// maxBoxHeightRatio is how much a box height may grow or shrink within the
// compared windows. Above it the box centre no longer follows the object.
const maxBoxHeightRatio = 1.4

// boxHeightStable reports whether the box height stayed consistent over the samples.
func boxHeightStable(samples []domain.MotionSample) bool {
	return ratioWithin(samples, maxBoxHeightRatio, func(s domain.MotionSample) float64 { return s.BoxHeight })
}

func ratioWithin(samples []domain.MotionSample, maxRatio float64, measure func(domain.MotionSample) float64) bool {
	smallest, largest := math.Inf(1), 0.0
	for _, s := range samples {
		v := measure(s)
		smallest = math.Min(smallest, v)
		largest = math.Max(largest, v)
	}
	return largest <= smallest*maxRatio
}

// pathLength returns the distance travelled through the samples.
func pathLength(samples []domain.MotionSample) float64 {
	total := 0.0
	for i := 1; i < len(samples); i++ {
		total += math.Hypot(
			samples[i].X-samples[i-1].X,
			samples[i].Y-samples[i-1].Y,
		)
	}
	return total
}

// velocity returns the mean velocity between two samples and the time
// between them. Callers guarantee the samples are apart in time.
func velocity(from, to domain.MotionSample) (vx, vy, seconds float64) {
	seconds = to.Time.Sub(from.Time).Seconds()
	return (to.X - from.X) / seconds, (to.Y - from.Y) / seconds, seconds
}
