package processor

import (
	"context"
	"math"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// microEventDetection creates a Human detection at a given
// normalized image position.
func microEventDetection(
	trackID string,
	x, y float32,
) domain.Detection {
	det := human(trackID)

	// A zero-sized bounding box has its center at (x, y).
	det.BoundingBoxLeft = x
	det.BoundingBoxRight = x
	det.BoundingBoxTop = y
	det.BoundingBoxBottom = y

	return det
}

// feedMotionSamples sends camera observations 500 ms apart.
func feedMotionSamples(
	t *testing.T,
	proc *Processor,
	trackID string,
	interval time.Duration,
	positions [][2]float32,
) {
	t.Helper()

	start := time.Date(
		2026, 11, 3, 10, 0, 0, 0, time.UTC,
	)

	for i, pos := range positions {
		timestamp := start.Add(
			time.Duration(i) * interval,
		).Format(time.RFC3339Nano)

		det := microEventDetection(
			trackID, pos[0], pos[1],
		)

		if err := proc.Handle(
			context.Background(),
			observation(timestamp, det),
		); err != nil {
			t.Fatalf("Handle(sample %d): %v", i, err)
		}
	}
}

// microEventConfig measures speeding up over the same 500 ms windows as
// braking and sharp_turn, so that the tests of the event logic stay short.
// defaultAccelerationConfig has the default limits and windows.
func microEventConfig() MotionConfig {
	return MotionConfig{
		StartMinSpeed:         0.05,
		StartDuration:         300 * time.Millisecond,
		StopMaxSpeed:          0.05,
		StopDuration:          500 * time.Millisecond,
		SpeedUpThreshold:      0.3,
		BrakingThreshold:      0.3,
		AccelerationWindow:    500 * time.Millisecond,
		DirectionThresholdDeg: 60,
		MinDirectionSpeed:     0.05,
		Window:                500 * time.Millisecond,
		MicroEventClasses:     map[string]bool{"human": true, "car": true},
		LostTrackTimeout:      time.Second,
	}
}

func TestU1_16_01_AccelerationEvent(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(
		microEventConfig(),
	)

	// Speeds: 0.2 -> 0.6 units/s.
	// Acceleration: (0.6 - 0.2) / 0.5 = 0.8.
	feedMotionSamples(t, proc, "human-accel", 500*time.Millisecond,
		[][2]float32{
			{0.0, 0.0},
			{0.1, 0.0},
			{0.4, 0.0},
		},
	)

	events := repo.eventsOfType("acceleration_of_object")
	if len(events) != 1 {
		t.Fatalf("acceleration events = %d; want 1",
			len(events))
	}

	event := events[0]

	if event.TrackID != "human-accel" {
		t.Errorf("TrackID = %q; want human-accel",
			event.TrackID)
	}

	if event.Acceleration == nil {
		t.Fatal("acceleration field is nil")
	}

	if math.Abs(*event.Acceleration-0.8) > 1e-5 {
		t.Errorf("acceleration = %v; want 0.8",
			*event.Acceleration)
	}

	if event.Detection == nil {
		t.Fatal("event is missing detection")
	}
}

func TestU1_16_02_AccelerationEventCarriesVelocity(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(
		microEventConfig(),
	)

	// The latest window moves 0.3 units in 0.5 s: 0.6 units/s.
	feedMotionSamples(t, proc, "human-accel", 500*time.Millisecond,
		[][2]float32{
			{0.0, 0.0},
			{0.1, 0.0},
			{0.4, 0.0},
		},
	)

	events := repo.eventsOfType("acceleration_of_object")
	if len(events) != 1 {
		t.Fatalf("acceleration events = %d; want 1",
			len(events))
	}

	velocity := events[0].Velocity
	if velocity == nil {
		t.Fatal("velocity field is nil")
	}

	if math.Abs(*velocity-0.6) > 1e-5 {
		t.Errorf("velocity = %v; want 0.6", *velocity)
	}
}

func TestU1_07_01_SharpTurnEvent(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(
		microEventConfig(),
	)

	// First move right, then up: a 90-degree turn, then continue straight so the turn settles.
	feedMotionSamples(t, proc, "human-turn", 500*time.Millisecond,
		[][2]float32{
			{0.1, 0.1},
			{0.3, 0.1},
			{0.3, 0.3},
			{0.3, 0.5},
		},
	)

	events := repo.eventsOfType(
		"sharp_turn",
	)

	if len(events) != 1 {
		t.Fatalf("direction events = %d; want 1",
			len(events))
	}

	event := events[0]

	if event.TrackID != "human-turn" {
		t.Errorf("TrackID = %q; want human-turn",
			event.TrackID)
	}

	if event.DirectionChange == nil {
		t.Fatal("direction change field is nil")
	}

	if math.Abs(*event.DirectionChange-90) > 1e-5 {
		t.Errorf("angle = %v; want 90 degrees",
			*event.DirectionChange)
	}

	if event.Acceleration != nil {
		t.Error("direction event should not carry scalar acceleration")
	}

	if event.Detection == nil {
		t.Fatal("event is missing detection")
	}

	if event.Velocity == nil {
		t.Fatal("velocity field is nil")
	}
	if math.Abs(*event.Velocity-0.4) > 1e-5 {
		t.Errorf("velocity = %v; want 0.4", *event.Velocity)
	}

	if event.InitialVelocity == nil {
		t.Fatal("initial velocity field is nil")
	}
	if math.Abs(*event.InitialVelocity-0.4) > 1e-5 {
		t.Errorf("initial velocity = %v; want 0.4", *event.InitialVelocity)
	}

	if event.MeasurementInterval == nil {
		t.Fatal("measurement interval field is nil")
	}
	if math.Abs(*event.MeasurementInterval-0.5) > 1e-5 {
		t.Errorf("measurement interval = %v; want 0.5", *event.MeasurementInterval)
	}

	if event.LateralAcceleration == nil {
		t.Fatal("lateral acceleration field is nil")
	}
	wantLatAccel := 0.4 * math.Pi
	if math.Abs(*event.LateralAcceleration-wantLatAccel) > 1e-5 {
		t.Errorf("lateral acceleration = %v; want %v", *event.LateralAcceleration, wantLatAccel)
	}

	if event.LateralJerk == nil {
		t.Fatal("lateral jerk field is nil")
	}
	wantLatJerk := 0.8 * math.Pi
	if math.Abs(*event.LateralJerk-wantLatJerk) > 1e-5 {
		t.Errorf("lateral jerk = %v; want %v", *event.LateralJerk, wantLatJerk)
	}
}

func TestMicroEventAccelerationAndDirectionChangeInSameFrame(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(
		microEventConfig(),
	)

	// Moves right at 0.2 units/s, then up at 0.6 units/s (and continues straight
	// so the turn settles). The turn frame crosses both thresholds: acceleration 0.8 and a 90-degree turn.
	feedMotionSamples(t, proc, "human-both", 500*time.Millisecond,
		[][2]float32{
			{0.0, 0.0},
			{0.1, 0.0},
			{0.1, 0.3},
			{0.1, 0.6},
		},
	)

	accelerations := repo.eventsOfType("acceleration_of_object")
	if len(accelerations) != 1 {
		t.Fatalf("acceleration events = %d; want 1",
			len(accelerations))
	}

	turns := repo.eventsOfType("sharp_turn")
	if len(turns) != 1 {
		t.Fatalf("direction events = %d; want 1", len(turns))
	}

	acceleration, turn := accelerations[0], turns[0]

	if acceleration.Timestamp != turn.Timestamp {
		t.Errorf("timestamps = %q and %q; want the same frame",
			acceleration.Timestamp, turn.Timestamp)
	}

	// Each event carries only its own metric.
	if acceleration.Acceleration == nil ||
		acceleration.DirectionChange != nil {
		t.Errorf("acceleration event has wrong fields: %+v", acceleration)
	}

	if turn.DirectionChange == nil || turn.Acceleration != nil {
		t.Errorf("direction event has wrong fields: %+v", turn)
	}
}

func TestU1_16_03_NoRepeatedAcceleration(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(
		microEventConfig(),
	)

	// Successive speeds: 0.2, 0.6, 1.0.
	// Both acceleration estimates exceed the threshold.
	feedMotionSamples(t, proc, "human-repeat", 500*time.Millisecond,
		[][2]float32{
			{0.0, 0.0},
			{0.1, 0.0},
			{0.4, 0.0},
			{0.9, 0.0},
		},
	)

	events := repo.eventsOfType("acceleration_of_object")

	if len(events) != 1 {
		t.Errorf(
			"repeated acceleration events = %d; want 1",
			len(events),
		)
	}
}

func TestMicroEventAccelerationResets(t *testing.T) {
	cfg := microEventConfig()
	cfg.SpeedUpThreshold = 0.15

	proc, repo := newTestProcessorWithMotion(cfg)

	// Speeds: 0.1, 0.3, 0.3, 0.5.
	// Acceleration: +0.4, 0.0, +0.4.
	feedMotionSamples(t, proc, "human-reset", 500*time.Millisecond,
		[][2]float32{
			{0.00, 0.0},
			{0.05, 0.0},
			{0.20, 0.0},
			{0.35, 0.0},
			{0.60, 0.0},
		},
	)

	events := repo.eventsOfType("acceleration_of_object")

	if len(events) != 2 {
		t.Errorf(
			"acceleration events after reset = %d; want 2",
			len(events),
		)
	}
}
func TestMicroEventAccelerationAtCameraFrameRate(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())

	// 10 fps: 0.05 units/s for 3 s, then 0.35 units/s for 2 s. The feet
	// speed up by 0.2 units/s².
	positions := walkPositions(0.1, 0.5, 0.005, 31)
	positions = append(positions, walkPositions(positions[30][0]+0.035, 0.5, 0.035, 20)...)

	feedMotionSamples(t, proc, "human-fps", 100*time.Millisecond, positions)

	if n := len(repo.eventsOfType("acceleration_of_object")); n != 1 {
		t.Errorf("acceleration events = %d; want 1", n)
	}
}

func TestU1_07_01_JitterBelowMinSpeedGivesNoSharpTurn(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(microEventConfig())

	// A still object whose box centre jitters ±0.005 at 10 fps.
	var positions [][2]float32
	for i := 0; i < 30; i++ {
		d := float32(0.005)
		if i%2 == 1 {
			d = -d
		}
		positions = append(positions, [2]float32{0.5 + d, 0.5 - d})
	}

	feedMotionSamples(t, proc, "human-jitter", 100*time.Millisecond, positions)

	if n := len(repo.eventsOfType("sharp_turn")); n != 0 {
		t.Errorf("direction events = %d; want 0", n)
	}
}
func TestU1_16_01_DecelerationRightAfterAcceleration(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())

	// 10 fps: still for 3 s, 0.5 units/s for 1 s, then still again. The
	// feet speed up by about 0.22 units/s², the box centre brakes by 1.0.
	feedMotionSamples(t, proc, "human-dash", 100*time.Millisecond, dashPositions())

	events := repo.eventsOfType("acceleration_of_object")
	if len(events) != 2 {
		t.Fatalf("acceleration events = %d; want 2", len(events))
	}
	if *events[0].Acceleration <= 0 || *events[1].Acceleration >= 0 {
		t.Errorf("want one positive and one negative acceleration")
	}
}

// feedHeadSamples sends one Head track that stands still for 3 s and then
// dashes, above defaultAccelerationConfig's limit for speeding up.
func feedHeadSamples(t *testing.T, proc *Processor) {
	t.Helper()

	start := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	for i, pos := range dashPositions() {
		det := microEventDetection("head-1", pos[0], pos[1])
		det.ClassType = "Head"
		ts := start.Add(time.Duration(i) * 100 * time.Millisecond).
			Format(time.RFC3339Nano)
		if err := proc.Handle(context.Background(), observation(ts, det)); err != nil {
			t.Fatalf("Handle(sample %d): %v", i, err)
		}
	}
}

func TestMicroEventHeadIsIgnored(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())

	feedHeadSamples(t, proc)

	if n := len(repo.eventsOfType("acceleration_of_object")); n != 0 {
		t.Errorf("acceleration events for Head = %d; want 0", n)
	}
}

func TestMicroEventEmptyClassListAllowsEveryClass(t *testing.T) {
	cfg := defaultAccelerationConfig()
	cfg.MicroEventClasses = nil
	proc, repo := newTestProcessorWithMotion(cfg)

	feedHeadSamples(t, proc)

	// One for the dash and one for the stop.
	if n := len(repo.eventsOfType("acceleration_of_object")); n != 2 {
		t.Errorf("acceleration events = %d; want 2", n)
	}
}

func TestMicroEventAllowsMicroEvent(t *testing.T) {
	cfg := microEventConfig()
	cases := map[string]bool{
		"Human":   true,
		"human":   true,
		"CAR":     true,
		"Head":    false,
		"unknown": false,
		"":        false,
	}
	for class, want := range cases {
		if got := cfg.allowsMicroEvent(class); got != want {
			t.Errorf("allowsMicroEvent(%q) = %v; want %v", class, got, want)
		}
	}
}

// The same speed change must be found wherever it falls relative to the
// start of the track.
func TestMicroEventAccelerationDoesNotDependOnPhase(t *testing.T) {
	for walkFrames := 31; walkFrames < 36; walkFrames++ {
		proc, repo := newTestProcessorWithMotion(defaultAccelerationConfig())

		// 0.05 units/s, then 0.35 units/s for 2 s: 0.2 units/s².
		positions := walkPositions(0.1, 0.5, 0.005, walkFrames)
		last := positions[len(positions)-1][0]
		positions = append(positions, walkPositions(last+0.035, 0.5, 0.035, 20)...)

		feedMotionSamples(t, proc, "human-phase", 100*time.Millisecond, positions)

		if n := len(repo.eventsOfType("acceleration_of_object")); n != 1 {
			t.Errorf("walkFrames %d: acceleration events = %d; want 1", walkFrames, n)
		}
	}
}

// A box that briefly shrinks moves its centre without the object moving.
func TestMicroEventUnstableBoxGivesNoEvents(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(microEventConfig())
	start := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)

	for i := 0; i < 30; i++ {
		x := 0.1 + 0.02*float32(i)
		det := human("human-box")
		det.BoundingBoxLeft, det.BoundingBoxRight = x, x+0.2
		if i >= 12 && i < 17 {
			det.BoundingBoxLeft += 0.1
		}
		ts := start.Add(time.Duration(i) * 100 * time.Millisecond).
			Format(time.RFC3339Nano)
		if err := proc.Handle(context.Background(), observation(ts, det)); err != nil {
			t.Fatalf("Handle(sample %d): %v", i, err)
		}
	}

	if n := len(repo.eventsOfType("acceleration_of_object")); n != 0 {
		t.Errorf("acceleration events = %d; want 0", n)
	}
	if n := len(repo.eventsOfType("sharp_turn")); n != 0 {
		t.Errorf("direction events = %d; want 0", n)
	}
}

// One U-turn crosses the angle threshold more than once but is one event.
func TestU1_07_03_UTurnGivesOneSharpTurn(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(microEventConfig())

	var positions [][2]float32
	x, y := 0.1, 0.5
	for i := 0; i < 50; i++ {
		angle := math.Pi * math.Max(0, math.Min(1, (float64(i)-15)/12))
		x += 0.03 * math.Cos(angle)
		y += 0.03 * math.Sin(angle)
		positions = append(positions, [2]float32{float32(x), float32(y)})
	}

	feedMotionSamples(t, proc, "human-uturn", 100*time.Millisecond, positions)

	if n := len(repo.eventsOfType("sharp_turn")); n != 1 {
		t.Errorf("direction events = %d; want 1", n)
	}
}

func TestU1_07_01_SharpTurnThreshold15Degrees(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 15

	proc, repo := newTestProcessorWithMotion(cfg)

	// A 20-degree turn: moves right, then 20 degrees upwards, then settles.
	feedMotionSamples(t, proc, "human-20deg", 500*time.Millisecond,
		[][2]float32{
			{0.0, 0.0},
			{0.2, 0.0},
			{float32(0.2 + 0.2*math.Cos(20*math.Pi/180)), float32(0.2 * math.Sin(20*math.Pi/180))},
			{float32(0.2 + 0.4*math.Cos(20*math.Pi/180)), float32(0.4 * math.Sin(20*math.Pi/180))},
		},
	)

	events := repo.eventsOfType("sharp_turn")
	if len(events) != 1 {
		t.Fatalf("direction events = %d; want 1", len(events))
	}

	if math.Abs(*events[0].DirectionChange-20) > 1e-3 {
		t.Errorf("angle = %v; want 20 degrees", *events[0].DirectionChange)
	}
}

func TestU1_07_03_UTurnThreshold15DegreesGivesOneSharpTurn(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 15

	proc, repo := newTestProcessorWithMotion(cfg)

	var positions [][2]float32
	x, y := 0.1, 0.5
	for i := 0; i < 50; i++ {
		angle := math.Pi * math.Max(0, math.Min(1, (float64(i)-15)/12))
		x += 0.03 * math.Cos(angle)
		y += 0.03 * math.Sin(angle)
		positions = append(positions, [2]float32{float32(x), float32(y)})
	}

	feedMotionSamples(t, proc, "human-uturn-15deg", 100*time.Millisecond, positions)

	if n := len(repo.eventsOfType("sharp_turn")); n != 1 {
		t.Errorf("direction events = %d; want 1", n)
	}
}

func TestU1_07_03_TwoQuietWindowsAllowsSecondTurnAfterOneSecond(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 15

	proc, repo := newTestProcessorWithMotion(cfg)

	// Turn 1 at t=1.0s (samples 0, 1, 2) -> 90 deg turn
	// Straight run for 1.0s (2 samples) to satisfy 2*500ms = 1.0s quiet window
	// Turn 2 at t=2.5s -> another 90 deg turn, followed by straight frame to settle
	feedMotionSamples(t, proc, "human-chicane", 500*time.Millisecond,
		[][2]float32{
			{0.0, 0.0}, // t=0.0
			{0.2, 0.0}, // t=0.5
			{0.2, 0.2}, // t=1.0 (Turn 1: right to up, triggers event 1)
			{0.2, 0.4}, // t=1.5 (Straight, settles Turn 1)
			{0.2, 0.6}, // t=2.0 (Straight, quiet window expires at t=2.0)
			{0.4, 0.6}, // t=2.5 (Turn 2: up to right, triggers event 2)
			{0.6, 0.6}, // t=3.0 (Straight, settles Turn 2)
		},
	)

	events := repo.eventsOfType("sharp_turn")
	if len(events) != 2 {
		t.Fatalf("direction events = %d; want 2", len(events))
	}
}

func TestU1_07_01_LateralJerkFromConsecutiveFrames(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 15

	proc, repo := newTestProcessorWithMotion(cfg)

	// A human walking at 10 fps (100 ms interval) at normal walking speed (0.2 units/s).
	// Straight for 1.0 s, then turns 90 degrees up.
	// t=1.1: angle 14.04° < 15°, a_lat ~0.0894 stored as last lateral acceleration.
	// t=1.2: angle 33.69° >= 15°, turn starts (frame jerk ~1.1300).
	// t=1.4: lateral jerk peaks at ~1.455 over the 100 ms frame delta.
	// t=1.5: full 90 deg reached (a_lat peaks at ~0.6283), then straight to settle.
	feedMotionSamples(t, proc, "human-jerk", 100*time.Millisecond,
		[][2]float32{
			{0.00, 0.10}, // t=0.0
			{0.02, 0.10}, // t=0.1
			{0.04, 0.10}, // t=0.2
			{0.06, 0.10}, // t=0.3
			{0.08, 0.10}, // t=0.4
			{0.10, 0.10}, // t=0.5
			{0.12, 0.10}, // t=0.6
			{0.14, 0.10}, // t=0.7
			{0.16, 0.10}, // t=0.8
			{0.18, 0.10}, // t=0.9
			{0.20, 0.10}, // t=1.0 (straight: a_lat=0)
			{0.20, 0.12}, // t=1.1 (turn onset: 14.04° < 15°, a_lat stored)
			{0.20, 0.14}, // t=1.2 (crosses threshold: 33.69°)
			{0.20, 0.16}, // t=1.3 (quiet cooldown)
			{0.20, 0.18}, // t=1.4 (peak jerk ~1.455)
			{0.20, 0.20}, // t=1.5 (full 90 deg reached, peak a_lat ~0.6283)
			{0.20, 0.22}, // t=1.6
			{0.20, 0.24}, // t=1.7
			{0.20, 0.26}, // t=1.8
			{0.20, 0.28}, // t=1.9
			{0.20, 0.30}, // t=2.0 (straight: turn settles)
		},
	)

	events := repo.eventsOfType("sharp_turn")
	if len(events) != 1 {
		t.Fatalf("direction events = %d; want 1", len(events))
	}

	event := events[0]
	if event.Velocity == nil || math.Abs(*event.Velocity-0.2) > 1e-3 {
		t.Errorf("velocity = %v; want 0.2", event.Velocity)
	}

	if event.MeasurementInterval == nil || math.Abs(*event.MeasurementInterval-0.5) > 1e-5 {
		t.Errorf("measurement interval = %v; want 0.5", event.MeasurementInterval)
	}

	if event.DirectionChange == nil || math.Abs(*event.DirectionChange-33.690) > 0.01 {
		t.Errorf("direction change = %v; want ~33.69 deg", event.DirectionChange)
	}

	wantLatAccel := 0.6283
	if event.LateralAcceleration == nil || math.Abs(*event.LateralAcceleration-wantLatAccel) > 1e-2 {
		t.Errorf("lateral acceleration = %v; want ~%v", *event.LateralAcceleration, wantLatAccel)
	}

	// Peak jerk over 100 ms frame deltas during the turn (~1.455 at t=1.4).
	wantLatJerk := 1.455
	if event.LateralJerk == nil || math.Abs(*event.LateralJerk-wantLatJerk) > 0.05 {
		t.Errorf("lateral jerk = %v; want ~%v", *event.LateralJerk, wantLatJerk)
	}
}
