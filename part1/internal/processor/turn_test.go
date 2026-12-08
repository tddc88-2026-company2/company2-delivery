package processor

import (
	"context"
	"math"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// turnFrame is the frame interval of the turn tests, and turnStep the
// distance moved per frame, so the speed is 0.3 units/s.
const (
	turnFrame = 100 * time.Millisecond
	turnStep  = 0.03
)

var turnStart = time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)

// headings builds the direction of each frame in degrees. Image y grows
// downwards, so a positive angle turns towards larger y.
type headings []float64

// straight adds n frames in the current direction.
func (h headings) straight(n int) headings {
	last := 0.0
	if len(h) > 0 {
		last = h[len(h)-1]
	}
	for range n {
		h = append(h, last)
	}
	return h
}

// turn adds n frames that turn by deg degrees in total at an even rate.
func (h headings) turn(n int, deg float64) headings {
	last := 0.0
	if len(h) > 0 {
		last = h[len(h)-1]
	}
	for i := 1; i <= n; i++ {
		h = append(h, last+deg*float64(i)/float64(n))
	}
	return h
}

// feed sends one frame per heading, starting at (0.1, 0.1). With end set,
// the last frame also carries TrackEnded.
func (h headings) feed(t *testing.T, proc *Processor, trackID string, end bool) {
	t.Helper()
	x, y := 0.1, 0.1
	for i, deg := range h {
		x += turnStep * math.Cos(deg*math.Pi/180)
		y += turnStep * math.Sin(deg*math.Pi/180)

		timestamp := turnStart.Add(time.Duration(i) * turnFrame).
			Format(time.RFC3339Nano)
		obs := observation(timestamp,
			microEventDetection(trackID, float32(x), float32(y)))
		if end && i == len(h)-1 {
			obs.TrackEvents = []domain.TrackEvent{{
				ObjectTrackID: trackID, EventType: "TrackEnded",
			}}
		}
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}
}

// oneTurn returns the only sharp_turn event and fails the test if there is
// not exactly one, or if total_angular_change is missing.
func oneTurn(t *testing.T, repo *fakeRepo) domain.EventRecord {
	t.Helper()
	events := repo.eventsOfType("sharp_turn")
	if len(events) != 1 {
		t.Fatalf("sharp_turn events = %d; want 1", len(events))
	}
	event := events[0]
	if event.TotalDirectionChange == nil {
		t.Fatal("sharp_turn has no total_angular_change")
	}
	return event
}

func TestU1_07_02_TotalAngularChangeCoversWholeTurn(t *testing.T) {
	for _, threshold := range []float64{20, 45, 60} {
		cfg := microEventConfig()
		cfg.DirectionThresholdDeg = threshold
		proc, repo := newTestProcessorWithMotion(cfg)

		// Straight, a 90-degree turn over 300 ms, then straight again.
		headings{}.straight(15).turn(3, 90).straight(15).
			feed(t, proc, "human-turn", false)

		event := oneTurn(t, repo)
		if math.Abs(*event.TotalDirectionChange-90) > 0.5 {
			t.Errorf("threshold %v: total_angular_change = %v; want 90",
				threshold, *event.TotalDirectionChange)
		}
		// angular_change still describes the triggering frame.
		if *event.DirectionChange >= 90 {
			t.Errorf("threshold %v: angular_change = %v; want below 90",
				threshold, *event.DirectionChange)
		}
	}
}

func TestU1_07_02_TotalAngularChangeOfGradualTurn(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 20
	proc, repo := newTestProcessorWithMotion(cfg)

	// T1-07 test 02-c: a 90-degree turn over 1.5 s with a threshold of
	// 20 degrees. The event fires early in the turn, so angular_change is
	// just above the threshold, while total_angular_change is the whole turn.
	headings{}.straight(15).turn(15, 90).straight(15).
		feed(t, proc, "human-gradual", false)

	event := oneTurn(t, repo)
	if *event.DirectionChange > 30 {
		t.Errorf("angular_change = %v; want just above 20",
			*event.DirectionChange)
	}
	if math.Abs(*event.TotalDirectionChange-90) > 0.5 {
		t.Errorf("total_angular_change = %v; want 90",
			*event.TotalDirectionChange)
	}
}

func TestTotalAngularChangeOfSlowTurnAroundThreshold(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 20
	proc, repo := newTestProcessorWithMotion(cfg)

	// 50 degrees/s gives about 25 degrees between the windows, above the
	// threshold of 20. The 30 degrees/s in the middle gives about 15, below
	// the threshold but above half of it, so the turn goes on. Ending at the
	// threshold itself would give a total of 38 instead of 75.
	headings{}.straight(15).turn(6, 30).turn(5, 15).turn(6, 30).straight(15).
		feed(t, proc, "human-hover", false)

	event := oneTurn(t, repo)
	if math.Abs(*event.TotalDirectionChange-75) > 0.5 {
		t.Errorf("total_angular_change = %v; want 75",
			*event.TotalDirectionChange)
	}
}

func TestTotalAngularChangeWhenTrackEndsMidTurn(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 20
	proc, repo := newTestProcessorWithMotion(cfg)

	// The track ends 1 s into a 60-degree turn. The latest window covers
	// the frames heading 36 to 60 degrees, so its direction is 48.
	headings{}.straight(15).turn(10, 60).feed(t, proc, "human-end", true)

	event := oneTurn(t, repo)
	if math.Abs(*event.TotalDirectionChange-48) > 0.5 {
		t.Errorf("total_angular_change = %v; want 48",
			*event.TotalDirectionChange)
	}
}

func TestTotalAngularChangeWhenSpeedDropsMidTurn(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 20
	proc, repo := newTestProcessorWithMotion(cfg)

	// The person stops 1 s into a 60-degree turn. The turn ends when the
	// speed falls below MIN_DIRECTION_SPEED. Until then the latest window
	// holds only the last steps, which head 60 degrees.
	h := headings{}.straight(15).turn(10, 60)
	moving := len(h)
	h = h.straight(10)
	x, y := 0.1, 0.1
	for i, deg := range h {
		if i < moving {
			x += turnStep * math.Cos(deg*math.Pi/180)
			y += turnStep * math.Sin(deg*math.Pi/180)
		}
		timestamp := turnStart.Add(time.Duration(i) * turnFrame).
			Format(time.RFC3339Nano)
		obs := observation(timestamp,
			microEventDetection("human-stop", float32(x), float32(y)))
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}

	event := oneTurn(t, repo)
	if math.Abs(*event.TotalDirectionChange-60) > 0.5 {
		t.Errorf("total_angular_change = %v; want 60",
			*event.TotalDirectionChange)
	}
}

func TestTotalAngularChangeOnlyForMicroEventClasses(t *testing.T) {
	cfg := microEventConfig()
	cfg.MicroEventClasses = map[string]bool{"car": true}
	proc, repo := newTestProcessorWithMotion(cfg)

	headings{}.straight(15).turn(3, 90).straight(15).
		feed(t, proc, "human-not-allowed", true)

	if n := len(repo.eventsOfType("sharp_turn")); n != 0 {
		t.Errorf("sharp_turn events = %d; want 0", n)
	}
}

// Requirement: T1-07
// A turn that starts gently above 15 degrees and turns sharply afterwards must
// report the peak lateral_jerk of the turn, not the low initial frame value,
// for 90, 120, and 180 degree turns.
func TestSharpTurnRecordsPeakLateralJerkAcrossTurnAngles(t *testing.T) {
	for _, totalAngle := range []float64{90, 120, 180} {
		cfg := microEventConfig()
		cfg.DirectionThresholdDeg = 15
		proc, repo := newTestProcessorWithMotion(cfg)

		// Gentle 20 deg onset over 500 ms (crosses 15 deg with low jerk),
		// then sharp remainder of the turn over 300 ms, then straight at 0.5 units/s.
		h := headings{}.straight(15).turn(5, 20).turn(3, totalAngle-20).straight(15)
		x, y := 0.1, 0.1
		for i, deg := range h {
			x += 0.05 * math.Cos(deg*math.Pi/180)
			y += 0.05 * math.Sin(deg*math.Pi/180)
			timestamp := turnStart.Add(time.Duration(i) * turnFrame).Format(time.RFC3339Nano)
			obs := observation(timestamp, microEventDetection("human-peak-jerk", float32(x), float32(y)))
			if err := proc.Handle(context.Background(), obs); err != nil {
				t.Fatalf("Handle(frame %d): %v", i, err)
			}
		}

		event := oneTurn(t, repo)
		if event.LateralJerk == nil || *event.LateralJerk <= 1.8 {
			t.Errorf("angle %v: lateral_jerk = %v; want > 1.8 (peak of sharp phase)",
				totalAngle, event.LateralJerk)
		}
		if math.Abs(*event.TotalDirectionChange-totalAngle) > 1.0 {
			t.Errorf("angle %v: total_angular_change = %v; want %v",
				totalAngle, *event.TotalDirectionChange, totalAngle)
		}
	}
}

// Requirement: T1-07
// Turning from side profile to front view changes bounding box width by > 40%
// while height remains stable; sharp_turn must still be measured and emitted.
func TestSharpTurnAllowsWidthChangeWhenHeightIsStable(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 15
	proc, repo := newTestProcessorWithMotion(cfg)

	h := headings{}.straight(15).turn(3, 90).straight(15)
	x, y := 0.1, 0.1
	for i, deg := range h {
		x += turnStep * math.Cos(deg*math.Pi/180)
		y += turnStep * math.Sin(deg*math.Pi/180)
		det := microEventDetection("human-width-turn", float32(x), float32(y))
		// Real non-zero height (0.2) kept constant while width doubles (area doubles > 1.4).
		halfW := float32(0.025)
		if i >= 15 {
			halfW = 0.05
		}
		det.BoundingBoxTop = float32(y) - 0.1
		det.BoundingBoxBottom = float32(y) + 0.1
		det.BoundingBoxLeft = float32(x) - halfW
		det.BoundingBoxRight = float32(x) + halfW
		timestamp := turnStart.Add(time.Duration(i) * turnFrame).
			Format(time.RFC3339Nano)
		if err := proc.Handle(context.Background(), observation(timestamp, det)); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}

	event := oneTurn(t, repo)
	if math.Abs(*event.TotalDirectionChange-90) > 0.5 {
		t.Errorf("total_angular_change = %v; want 90", *event.TotalDirectionChange)
	}
}

// A sudden > 40% box height jump (e.g. partial occlusion) makes the box
// unreliable and must skip direction measurements for those windows.
func TestSharpTurnSkipsUnstableBoxHeight(t *testing.T) {
	for _, tc := range []struct {
		name      string
		halfH     float32
		wantTurns int
	}{
		{name: "within 1.4 limit (1.39x)", halfH: 0.139, wantTurns: 1},
		{name: "above 1.4 limit (1.41x)", halfH: 0.141, wantTurns: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := microEventConfig()
			cfg.DirectionThresholdDeg = 15
			proc, repo := newTestProcessorWithMotion(cfg)

			h := headings{}.straight(15).turn(3, 90).straight(15)
			x, y := 0.1, 0.1
			for i, deg := range h {
				x += turnStep * math.Cos(deg*math.Pi/180)
				y += turnStep * math.Sin(deg*math.Pi/180)
				det := microEventDetection("human-height-jump", float32(x), float32(y))
				halfH := float32(0.1)
				if i >= 15 && i <= 25 {
					halfH = tc.halfH
				}
				det.BoundingBoxTop = float32(y) - halfH
				det.BoundingBoxBottom = float32(y) + halfH
				timestamp := turnStart.Add(time.Duration(i) * turnFrame).
					Format(time.RFC3339Nano)
				if err := proc.Handle(context.Background(), observation(timestamp, det)); err != nil {
					t.Fatalf("Handle(frame %d): %v", i, err)
				}
			}

			if n := len(repo.eventsOfType("sharp_turn")); n != tc.wantTurns {
				t.Errorf("sharp_turn events = %d; want %d", n, tc.wantTurns)
			}
		})
	}
}

// Requirement: T1-07
// When a new turn starts before the previous turn has settled, the new turn's
// first frame must not leak into the previous turn's peak lateral_jerk.
func TestTwoTurnsInARowDoNotLeakPeakLateralJerk(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 15
	proc, repo := newTestProcessorWithMotion(cfg)

	// Turn 1 crosses 15 deg (~22 deg) with low jerk, then continues at ~10 deg
	// between windows (> 7.5 deg so it stays open, <= 15 deg so DirectionHigh resets)
	// for 1.2 s (past 1.0 s quiet window), then a sharp 180 deg U-turn triggers Turn 2.
	h := headings{}.straight(15).turn(5, 22).turn(12, 24).turn(4, 180).straight(15)
	x, y := 0.1, 0.1
	for i, deg := range h {
		x += 0.05 * math.Cos(deg*math.Pi/180)
		y += 0.05 * math.Sin(deg*math.Pi/180)
		timestamp := turnStart.Add(time.Duration(i) * turnFrame).Format(time.RFC3339Nano)
		obs := observation(timestamp, microEventDetection("human-two-turns", float32(x), float32(y)))
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}

	events := repo.eventsOfType("sharp_turn")
	if len(events) != 2 {
		t.Fatalf("sharp_turn events = %d; want 2", len(events))
	}
	if events[0].LateralJerk == nil || *events[0].LateralJerk > 1.0 {
		t.Errorf("first (gentle) turn lateral_jerk = %v; want <= 1.0 (must not leak from U-turn)", *events[0].LateralJerk)
	}
	if events[1].LateralJerk == nil || *events[1].LateralJerk <= 1.8 {
		t.Errorf("second (U-turn) lateral_jerk = %v; want > 1.8", *events[1].LateralJerk)
	}
}

// A box whose height changes (> 1.4x) while its area stays constant (e.g. crouching)
// must leave the active turn unchanged rather than ending it as TooSlow and splitting
// one turn into two sharp_turn events.
func TestSharpTurnHeightJumpSameAreaDoesNotSplitTurn(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 15
	proc, repo := newTestProcessorWithMotion(cfg)

	// 180 deg turn over 2 s (20 frames) at 0.3 units/s, then straight.
	h := headings{}.straight(15).turn(20, 180).straight(15)
	x, y := 0.1, 0.1
	for i, deg := range h {
		x += turnStep * math.Cos(deg*math.Pi/180)
		y += turnStep * math.Sin(deg*math.Pi/180)
		det := microEventDetection("human-crouch-turn", float32(x), float32(y))
		halfW, halfH := float32(0.04), float32(0.12) // area = 0.08 * 0.24 = 0.0192
		if i >= 22 && i < 26 {
			halfW, halfH = 0.06, 0.08 // area = 0.12 * 0.16 = 0.0192 (same area, height ratio 1.5 > 1.4)
		}
		det.BoundingBoxLeft = float32(x) - halfW
		det.BoundingBoxRight = float32(x) + halfW
		det.BoundingBoxTop = float32(y) - halfH
		det.BoundingBoxBottom = float32(y) + halfH
		timestamp := turnStart.Add(time.Duration(i) * turnFrame).Format(time.RFC3339Nano)
		if err := proc.Handle(context.Background(), observation(timestamp, det)); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}

	oneTurn(t, repo)
}

// The bounding box on sharp_turn comes from the frame that crossed the threshold.
func TestSharpTurnBoxFromTriggerFrame(t *testing.T) {
	cfg := microEventConfig()
	cfg.DirectionThresholdDeg = 15
	proc, repo := newTestProcessorWithMotion(cfg)

	h := headings{}.straight(15).turn(3, 90).straight(15)
	x, y := 0.1, 0.1
	for i, deg := range h {
		x += turnStep * math.Cos(deg*math.Pi/180)
		y += turnStep * math.Sin(deg*math.Pi/180)
		det := microEventDetection("human-box", float32(x), float32(y))
		det.BoundingBoxTop = float32(y) - 0.1
		det.BoundingBoxBottom = float32(y) + 0.1
		timestamp := turnStart.Add(time.Duration(i) * turnFrame).Format(time.RFC3339Nano)
		if err := proc.Handle(context.Background(), observation(timestamp, det)); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}

	event := oneTurn(t, repo)
	// Triggering frame is before the final straight stretch at y ≈ 0.55.
	if event.Detection == nil || event.Detection.BoundingBoxTop >= 0.3 {
		t.Errorf("expected trigger-frame bounding box (top < 0.3), got %+v", event.Detection)
	}
}
