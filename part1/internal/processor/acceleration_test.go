package processor

import (
	"context"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// defaultAccelerationConfig is microEventConfig with the default limits and
// windows of acceleration_of_object.
func defaultAccelerationConfig() MotionConfig {
	cfg := microEventConfig()
	cfg.SpeedUpThreshold = 0.131
	cfg.BrakingThreshold = 0.21
	cfg.AccelerationWindow = 1500 * time.Millisecond
	cfg.ProximityDistance = 0.05
	return cfg
}

// walkPositions returns frames points from (x, y), step to the right per frame.
func walkPositions(x, y, step float32, frames int) [][2]float32 {
	positions := make([][2]float32, frames)
	for i := range positions {
		positions[i] = [2]float32{x + step*float32(i), y}
	}
	return positions
}

// dashPositions is 10 fps: still at (0.2, 0.5) for 3 s, 0.5 units/s to the
// right for 1 s, then still for 1 s.
func dashPositions() [][2]float32 {
	positions := walkPositions(0.2, 0.5, 0, 30)
	positions = append(positions, walkPositions(0.25, 0.5, 0.05, 10)...)
	return append(positions, walkPositions(0.7, 0.5, 0, 10)...)
}

// feedFrames sends one observation per frame, 100 ms apart, each with the
// detections of that frame.
func feedFrames(t *testing.T, proc *Processor, frames [][]domain.Detection) {
	t.Helper()
	start := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	for i, dets := range frames {
		ts := start.Add(time.Duration(i) * 100 * time.Millisecond).Format(time.RFC3339Nano)
		if err := proc.Handle(context.Background(), observation(ts, dets...)); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}
}

// boxDet returns a Human detection with the given box.
func boxDet(trackID string, left, top, right, bottom float32) domain.Detection {
	det := human(trackID)
	det.BoundingBoxLeft, det.BoundingBoxTop = left, top
	det.BoundingBoxRight, det.BoundingBoxBottom = right, bottom
	return det
}

// accelerations returns the acceleration values of the written events.
func accelerations(repo *fakeRepo) []float64 {
	var values []float64
	for _, e := range repo.eventsOfType("acceleration_of_object") {
		values = append(values, *e.Acceleration)
	}
	return values
}

// A person stands for 3 s and then runs to the right at 0.4 units/s. Their
// box grows 1.8 times as they start, which the box-area check of braking
// rejects.
func TestU1_16_01_DashWithGrowingBoxGivesOneSpeedUp(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())
	var frames [][]domain.Detection
	for i := 0; i < 30; i++ {
		frames = append(frames, []domain.Detection{boxDet("h", 0.2, 0.4, 0.3, 0.7)})
	}
	for i := 1; i <= 15; i++ {
		x := 0.25 + 0.04*float32(i)
		half := float32(0.05)
		if i >= 3 {
			half = 0.09
		}
		frames = append(frames, []domain.Detection{boxDet("h", x-half, 0.4, x+half, 0.7)})
	}

	feedFrames(t, proc, frames)

	got := accelerations(repo)
	if len(got) != 1 || got[0] <= 0.131 {
		t.Fatalf("accelerations = %v; want one above 0.131", got)
	}
	velocity := repo.eventsOfType("acceleration_of_object")[0].Velocity
	if velocity == nil || *velocity <= 0 || *velocity > 0.4 {
		t.Errorf("velocity = %v; want the feet speed over the latest 1.5 s, at most 0.4", velocity)
	}
}

// The box grows and shrinks around a person who stands still: its centre
// and top move, the feet do not.
func TestU1_16_01_BoxChangingAroundStillPersonGivesNone(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())
	var frames [][]domain.Detection
	for i := 0; i < 80; i++ {
		top, half := float32(0.4), float32(0.05)
		if i/5%2 == 1 {
			top, half = 0.1, 0.1
		}
		frames = append(frames, []domain.Detection{boxDet("h", 0.5-half, top, 0.5+half, 0.8)})
	}

	feedFrames(t, proc, frames)

	if got := accelerations(repo); len(got) != 0 {
		t.Errorf("accelerations = %v; want none", got)
	}
}

// A dash whose box is within 3 % of two image edges gives no event, also
// when the edges are opposite ones; the same dash along one edge does.
func TestU1_16_01_NoAccelerationAtTwoImageEdges(t *testing.T) {
	cases := []struct {
		name string
		box  func(pos [2]float32) domain.Detection
		want int
	}{
		// The person moves down the image along the left edge.
		{"left and top edge", func(pos [2]float32) domain.Detection {
			return boxDet("h", 0.01, 0, 0.1, pos[0]+0.1)
		}, 0},
		{"left edge only", func(pos [2]float32) domain.Detection {
			return boxDet("h", 0.01, pos[0]-0.1, 0.1, pos[0]+0.1)
		}, 2},
		// A box from the top to the bottom of the image moves right.
		{"top and bottom edge", func(pos [2]float32) domain.Detection {
			return boxDet("h", pos[0]-0.05, 0.01, pos[0]+0.05, 0.99)
		}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())
			var frames [][]domain.Detection
			for _, pos := range dashPositions() {
				frames = append(frames, []domain.Detection{tc.box(pos)})
			}

			feedFrames(t, proc, frames)

			if got := accelerations(repo); len(got) != tc.want {
				t.Errorf("accelerations = %v; want %d", got, tc.want)
			}
		})
	}
}

// Braking is measured from the box centre over MOTION_WINDOW_MS and compared
// with BRAKING_THRESHOLD, not with SPEED_UP_THRESHOLD.
func TestU1_16_01_BrakingHasItsOwnLimit(t *testing.T) {
	// 0.5 units/s for 2 s, then still: the centre brakes by 1.0 units/s².
	positions := walkPositions(0.1, 0.5, 0.04, 20)
	positions = append(positions, walkPositions(0.86, 0.5, 0, 10)...)
	cases := []struct {
		name    string
		braking float64
		want    int
	}{
		{"default braking limit", 0.21, 1},
		{"braking limit above the braking", 1.5, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := defaultAccelerationConfig()
			cfg.BrakingThreshold = tc.braking
			proc, repo := newTestProcessorWithMotion(cfg)

			feedMotionSamples(t, proc, "h", 100*time.Millisecond, positions)

			got := accelerations(repo)
			if len(got) != tc.want {
				t.Fatalf("accelerations = %v; want %d", got, tc.want)
			}
			// The first frame whose two 500 ms windows compare 0.4 with
			// 0.24 units/s: (0.24 - 0.4) / 0.5.
			if tc.want == 1 && (got[0] > -0.31 || got[0] < -0.33) {
				t.Errorf("acceleration = %v; want -0.32", got[0])
			}
		})
	}
}

// After speeding up a track waits two ACCELERATION_WINDOW_MS, after braking
// two MOTION_WINDOW_MS.
func TestU1_16_03_QuietPeriodFollowsTheWindowOfTheSign(t *testing.T) {
	cfg := defaultAccelerationConfig()
	now := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		metrics domain.MotionMetrics
		want    time.Duration
	}{
		{"speeding up", domain.MotionMetrics{Time: now, HasFootAcceleration: true, FootAcceleration: 0.2}, 3 * time.Second},
		{"braking", domain.MotionMetrics{Time: now, HasAcceleration: true, ScalarAcceleration: -0.3}, time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var state domain.MotionStateData

			if !accelerationTriggered(&state, tc.metrics, cfg) {
				t.Fatal("no event")
			}
			quietTo := state.AccelerationQuietTo
			if tc.metrics.HasFootAcceleration {
				quietTo = state.SpeedUpQuietTo
			}
			if got := quietTo.Sub(now); got != tc.want {
				t.Errorf("quiet for %v; want %v", got, tc.want)
			}
		})
	}
}

// A short fast dash and a stop: the feet window still holds the dash after
// the braking event, but the speed-up is not written again.
func TestU1_16_03_StopAfterDashDoesNotRepeatSpeedUp(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())
	positions := walkPositions(0.1, 0.5, 0, 30)
	positions = append(positions, walkPositions(0.2, 0.5, 0.1, 3)...)
	positions = append(positions, walkPositions(0.4, 0.5, 0, 20)...)

	feedMotionSamples(t, proc, "h", 100*time.Millisecond, positions)

	got := accelerations(repo)
	if len(got) != 2 || got[0] <= 0 || got[1] >= 0 {
		t.Errorf("accelerations = %v; want one speed-up and one braking", got)
	}
}

// meetingFrames: tracks a and b walk right side by side, 0.04 apart, so that
// they are near each other from the first frame. After stopAfter frames both
// stop and their boxes widen from a half width of 0.04 to grownHalf, as when
// two people collide.
func meetingFrames(stopAfter int, withB bool, grownHalf float32) [][]domain.Detection {
	var frames [][]domain.Detection
	for i := 0; i < stopAfter+15; i++ {
		x, half := 0.1+0.03*float32(min(i, stopAfter)), float32(0.04)
		if i > stopAfter {
			half = grownHalf
		}
		frame := []domain.Detection{boxDet("a", x-half, 0.3, x+half, 0.5)}
		if withB {
			frame = append(frame, boxDet("b", x-half, 0.34, x+half, 0.54))
		}
		frames = append(frames, frame)
	}
	return frames
}

// When two tracks come within PROXIMITY_DISTANCE, their braking is measured
// for 2 s with boxes that change up to 1.55 times; other tracks and later
// braking keep the limit of 1.4.
func TestU1_16_01_BrakingAfterMeetingAllowsMergedBoxes(t *testing.T) {
	cases := []struct {
		name      string
		stopAfter int
		withB     bool
		grownHalf float32
		want      int
	}{
		{"both tracks within 2 s of meeting", 12, true, 0.06, 2},
		{"box change above 1.55 within 2 s of meeting", 12, true, 0.064, 0},
		{"more than 2 s after meeting", 22, true, 0.06, 0},
		{"no meeting", 12, false, 0.06, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())

			feedFrames(t, proc, meetingFrames(tc.stopAfter, tc.withB, tc.grownHalf))

			got := accelerations(repo)
			if len(got) != tc.want {
				t.Fatalf("accelerations = %v; want %d", got, tc.want)
			}
			for _, a := range got {
				if a >= 0 {
					t.Errorf("acceleration = %v; want braking only", a)
				}
			}
		})
	}
}

// Two short dashes, each ended by a stop: the second speed-up is held back
// while it comes within two ACCELERATION_WINDOW_MS of the first speed-up
// event, although braking came in between, and written after.
func TestU1_16_03_SecondDashWithinQuietPeriodGivesNoEvent(t *testing.T) {
	cases := []struct {
		name  string
		pause int
		want  int
	}{
		{"second dash within the quiet period", 10, 1},
		{"second dash after the quiet period", 40, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())
			positions := walkPositions(0.1, 0.5, 0, 30)
			positions = append(positions, walkPositions(0.2, 0.5, 0.1, 3)...)
			positions = append(positions, walkPositions(0.4, 0.5, 0, tc.pause)...)
			positions = append(positions, walkPositions(0.5, 0.5, 0.1, 3)...)
			positions = append(positions, walkPositions(0.7, 0.5, 0, 20)...)

			feedMotionSamples(t, proc, "h", 100*time.Millisecond, positions)

			speedUps := 0
			for _, a := range accelerations(repo) {
				if a > 0 {
					speedUps++
				}
			}
			if speedUps != tc.want {
				t.Errorf("accelerations = %v; want %d speed-ups", accelerations(repo), tc.want)
			}
		})
	}
}

// ACCELERATION_WINDOW_MS sets the windows: a short dash fires over 500 ms
// windows and is too short to fire over 1500 ms windows.
func TestU1_16_04_AccelerationWindowSetsTheWindow(t *testing.T) {
	cases := []struct {
		window time.Duration
		want   int
	}{
		{500 * time.Millisecond, 1},
		{1500 * time.Millisecond, 0},
	}
	for _, tc := range cases {
		t.Run(tc.window.String(), func(t *testing.T) {
			cfg := defaultAccelerationConfig()
			cfg.AccelerationWindow = tc.window
			proc, repo := newTestProcessorWithMotion(cfg)
			// Still for 3 s, 0.3 units/s for 0.5 s, then still.
			positions := walkPositions(0.1, 0.5, 0, 30)
			positions = append(positions, walkPositions(0.13, 0.5, 0.03, 5)...)
			positions = append(positions, walkPositions(0.25, 0.5, 0, 20)...)

			feedMotionSamples(t, proc, "h", 100*time.Millisecond, positions)

			speedUps := 0
			for _, a := range accelerations(repo) {
				if a > 0 {
					speedUps++
				}
			}
			if speedUps != tc.want {
				t.Errorf("speed-up events = %d; want %d", speedUps, tc.want)
			}
		})
	}
}

// A still person the camera loses for longer than ACCELERATION_WINDOW_MS and
// sees again slightly moved: the jump across the gap is not speeding up.
func TestU1_16_01_GapInDetectionsGivesNoSpeedUp(t *testing.T) {
	var state domain.MotionStateData
	start := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	sample := func(frame int, x float64) domain.MotionSample {
		return domain.MotionSample{Time: start.Add(time.Duration(frame) * 100 * time.Millisecond), X: x, Y: 0.5, FootY: 0.6, BoxArea: 0.02}
	}
	for frame := 0; frame < 30; frame++ {
		calculateMotion(&state, sample(frame, 0.3), 500*time.Millisecond, 1500*time.Millisecond, 0.05)
	}
	// Lost for 1.6 s, then seen 0.33 units away and still again.
	for frame := 46; frame < 80; frame++ {
		m := calculateMotion(&state, sample(frame, 0.63), 500*time.Millisecond, 1500*time.Millisecond, 0.05)
		if m.HasFootAcceleration && m.FootAcceleration > 0.131 {
			t.Fatalf("frame %d: feet acceleration %v; want none above 0.131 across the gap", frame, m.FootAcceleration)
		}
	}
}
