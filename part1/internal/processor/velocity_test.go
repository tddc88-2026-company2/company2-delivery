package processor

import (
	"context"
	"math"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// velocityFrame is the frame interval of the velocity tests.
const velocityFrame = 100 * time.Millisecond

var velocityStart = time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)

// velocityConfig measures speed over 500 ms windows, starts an episode
// at 0.3 units/s or more and ends it after 500 ms below that.
func velocityConfig() MotionConfig {
	cfg := microEventConfig()
	cfg.VelocityThreshold = 0.3
	cfg.VelocityEndDuration = 500 * time.Millisecond
	return cfg
}

// velocityTrack builds a track along y = 0.5 frame by frame. Each step adds
// frames that move a given distance per frame, so the speed is that
// distance per 100 ms.
type velocityTrack struct {
	xs []float32
}

func newVelocityTrack() *velocityTrack {
	return &velocityTrack{xs: []float32{0.05}}
}

// move adds n frames that each move dx along x.
func (v *velocityTrack) move(n int, dx float32) *velocityTrack {
	for range n {
		v.xs = append(v.xs, v.xs[len(v.xs)-1]+dx)
	}
	return v
}

// timestamp returns the camera time of frame i.
func (v *velocityTrack) timestamp(i int) string {
	return velocityStart.Add(time.Duration(i) * velocityFrame).
		Format(time.RFC3339Nano)
}

// feed sends every frame of the track as a detection of the given class.
// With end set, the last frame also carries TrackEnded.
func (v *velocityTrack) feed(
	t *testing.T, proc *Processor, class string, end bool,
) {
	t.Helper()
	for i, x := range v.xs {
		det := microEventDetection("track-v", x, 0.5)
		det.ClassType = class
		obs := observation(v.timestamp(i), det)
		if end && i == len(v.xs)-1 {
			obs.TrackEvents = []domain.TrackEvent{{
				ObjectTrackID: "track-v", EventType: "TrackEnded",
			}}
		}
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}
}

func TestU1_17_02_PayloadHasTopSpeedTimeBoxAndPosition(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(velocityConfig())

	// Still, then 0.4 units/s, then 0.8 units/s, then still again.
	track := newVelocityTrack().move(6, 0).move(8, 0.04)
	track.move(6, 0.08)
	// The latest window is first entirely at 0.8 units/s five frames into
	// that run, which is where the top speed is reached.
	peak := len(track.xs) - 2
	track.move(15, 0)
	track.feed(t, proc, "Human", false)

	events := repo.eventsOfType("velocity_of_object")
	if len(events) != 1 {
		t.Fatalf("velocity_of_object events = %d; want 1", len(events))
	}
	event := events[0]

	if event.Velocity == nil || math.Abs(*event.Velocity-0.8) > 1e-4 {
		t.Errorf("velocity = %v; want 0.8", event.Velocity)
	}
	if event.Timestamp != track.timestamp(peak) {
		t.Errorf("Timestamp = %s; want %s (frame %d)",
			event.Timestamp, track.timestamp(peak), peak)
	}
	if event.VelocityX == nil || event.VelocityY == nil ||
		math.Abs(*event.VelocityX-0.8) > 1e-4 ||
		math.Abs(*event.VelocityY) > 1e-6 {
		t.Errorf("direction = (%v, %v); want (0.8, 0)",
			event.VelocityX, event.VelocityY)
	}
	if event.Position == nil ||
		math.Abs(event.Position.X-float64(track.xs[peak])) > 1e-6 ||
		math.Abs(event.Position.Y-0.5) > 1e-6 {
		t.Errorf("Position = %+v; want (%v, 0.5)",
			event.Position, track.xs[peak])
	}
	if event.Detection == nil ||
		event.Detection.BoundingBoxLeft != track.xs[peak] {
		t.Errorf("Detection = %+v; want the detection of frame %d",
			event.Detection, peak)
	}
	if event.ObjectType != "Human" || event.TrackID != "track-v" {
		t.Errorf("ObjectType, TrackID = %q, %q; want Human, track-v",
			event.ObjectType, event.TrackID)
	}
}

func TestU1_17_01_NoEpisodeBelowThreshold(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(velocityConfig())

	// 0.25 units/s stays below the threshold of 0.3.
	newVelocityTrack().move(20, 0.025).move(10, 0).
		feed(t, proc, "Human", true)

	if n := len(repo.eventsOfType("velocity_of_object")); n != 0 {
		t.Errorf("velocity_of_object events = %d; want 0", n)
	}
}

func TestU1_17_01_ShortDipKeepsOneEpisode(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(velocityConfig())

	// The six still frames bring the windowed speed to or below the
	// threshold for only 300 ms, shorter than VelocityEndDuration.
	newVelocityTrack().move(10, 0.08).move(6, 0).move(10, 0.08).
		move(15, 0).feed(t, proc, "Human", false)

	if n := len(repo.eventsOfType("velocity_of_object")); n != 1 {
		t.Errorf("velocity_of_object events = %d; want 1", n)
	}
}

func TestU1_17_01_NewEpisodeAfterEnd(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(velocityConfig())

	newVelocityTrack().move(10, 0.05).move(15, 0).move(10, 0.08).
		move(15, 0).feed(t, proc, "Human", false)

	events := repo.eventsOfType("velocity_of_object")
	if len(events) != 2 {
		t.Fatalf("velocity_of_object events = %d; want 2", len(events))
	}
	// Each episode reports its own top speed.
	for i, want := range []float64{0.5, 0.8} {
		if got := *events[i].Velocity; math.Abs(got-want) > 1e-4 {
			t.Errorf("episode %d velocity = %v; want %v", i, got, want)
		}
	}
}

func TestU1_17_01_EpisodeEndsWithTrack(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(velocityConfig())

	newVelocityTrack().move(10, 0.08).feed(t, proc, "Human", true)

	if n := len(repo.eventsOfType("velocity_of_object")); n != 1 {
		t.Fatalf("velocity_of_object events = %d; want 1", n)
	}
	// The episode is written before the track's last event.
	last := repo.events[len(repo.events)-1]
	if last.EventType != "track_ended" {
		t.Errorf("last event = %s; want track_ended", last.EventType)
	}
}

func TestU1_17_01_EpisodeEndsWithLostTrack(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(velocityConfig())

	track := newVelocityTrack().move(10, 0.08)
	track.feed(t, proc, "Human", false)

	// Another track's frame after the lost-track timeout ends track-v.
	later := velocityStart.Add(10 * time.Second).Format(time.RFC3339Nano)
	if err := proc.Handle(context.Background(),
		observation(later, microEventDetection("other", 0.9, 0.9)),
	); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	if n := len(repo.eventsOfType("velocity_of_object")); n != 1 {
		t.Errorf("velocity_of_object events = %d; want 1", n)
	}
}

func TestU1_17_01_OnlyConfiguredClasses(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(velocityConfig())

	newVelocityTrack().move(10, 0.08).move(15, 0).
		feed(t, proc, "Head", true)

	if n := len(repo.eventsOfType("velocity_of_object")); n != 0 {
		t.Errorf("velocity_of_object events for Head = %d; want 0", n)
	}
}

func TestVelocityOfObjectDirectionUpAndLeft(t *testing.T) {
	proc, repo := newTestProcessorWithMotion(velocityConfig())

	// 0.3 units/s left and 0.4 units/s up (image y grows downwards), so
	// 0.5 units/s, for one second, then still.
	x, y := float32(0.8), float32(0.8)
	for i := 0; i < 26; i++ {
		if i > 0 && i <= 10 {
			x -= 0.03
			y -= 0.04
		}
		ts := velocityStart.Add(time.Duration(i) * velocityFrame).
			Format(time.RFC3339Nano)
		det := microEventDetection("track-dir", x, y)
		if err := proc.Handle(context.Background(), observation(ts, det)); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}

	events := repo.eventsOfType("velocity_of_object")
	if len(events) != 1 {
		t.Fatalf("velocity_of_object events = %d; want 1", len(events))
	}
	event := events[0]
	if math.Abs(*event.Velocity-0.5) > 1e-4 {
		t.Errorf("velocity = %v; want 0.5", *event.Velocity)
	}
	if math.Abs(*event.VelocityX+0.3) > 1e-4 ||
		math.Abs(*event.VelocityY+0.4) > 1e-4 {
		t.Errorf("direction = (%v, %v); want (-0.3, -0.4)",
			*event.VelocityX, *event.VelocityY)
	}
}

func TestU1_17_01_SpeedAtThresholdStartsEpisode(t *testing.T) {
	cfg := velocityConfig()
	// Steps of 1/16 per 100 ms are exact in floating point, so the speed
	// over each 500 ms window is exactly 0.625 units/s.
	cfg.VelocityThreshold = 0.625
	proc, repo := newTestProcessorWithMotion(cfg)

	for i := range 11 {
		ts := velocityStart.Add(time.Duration(i) * velocityFrame).
			Format(time.RFC3339Nano)
		obs := observation(ts,
			microEventDetection("track-at", float32(i)/16, 0.5))
		if i == 10 {
			obs.TrackEvents = []domain.TrackEvent{{
				ObjectTrackID: "track-at", EventType: "TrackEnded",
			}}
		}
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle(frame %d): %v", i, err)
		}
	}

	events := repo.eventsOfType("velocity_of_object")
	if len(events) != 1 {
		t.Fatalf("velocity_of_object events = %d; want 1", len(events))
	}
	if *events[0].Velocity != 0.625 {
		t.Errorf("velocity = %v; want exactly 0.625", *events[0].Velocity)
	}
}
