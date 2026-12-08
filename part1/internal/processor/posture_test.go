package processor

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// Boxes of one person, in normalised image units. Standing is 0.6 high and
// 0.1 wide (ratio 6), lying is 0.2 high and 0.3 wide (ratio 2/3): a fall
// lowers the ratio by more than 5 and moves the top edge down by 0.4. Sitting
// is 0.35 high and 0.15 wide (ratio 7/3).
var (
	standing = box{top: 0.2, bottom: 0.8, left: 0.45, right: 0.55}
	lying    = box{top: 0.6, bottom: 0.8, left: 0.35, right: 0.65}
	sitting  = box{top: 0.45, bottom: 0.8, left: 0.425, right: 0.575}
)

type box struct{ top, bottom, left, right float32 }

// lerp returns the box a fraction f of the way from a to b.
func lerp(a, b box, f float32) box {
	return box{
		top:    a.top + (b.top-a.top)*f,
		bottom: a.bottom + (b.bottom-a.bottom)*f,
		left:   a.left + (b.left-a.left)*f,
		right:  a.right + (b.right-a.right)*f,
	}
}

func objectIn(trackID, class string, b box) domain.Detection {
	return domain.Detection{
		ObjectTrackID:     trackID,
		ClassType:         class,
		ClassScore:        0.8,
		BoundingBoxTop:    b.top,
		BoundingBoxBottom: b.bottom,
		BoundingBoxLeft:   b.left,
		BoundingBoxRight:  b.right,
	}
}

func personIn(trackID string, b box) domain.Detection {
	return objectIn(trackID, domain.ClassHuman, b)
}

// testPostureMotion is the posture configuration of the tests: a ratio shift
// above 1 within 1 s, the defaults.
func testPostureMotion() MotionConfig {
	motion := testMotion
	motion.PostureRatioThreshold = 1.0
	motion.PostureWindow = time.Second
	return motion
}

func newPostureProcessor() (*Processor, *fakeRepo) {
	return newTestProcessorWithMotion(testPostureMotion())
}

// still returns n frames of the person in box b.
func still(trackID string, b box, n int) []frame {
	frames := make([]frame, n)
	for i := range frames {
		frames[i] = frame{personIn(trackID, b)}
	}
	return frames
}

// change returns n frames of the person moving from box a to box b at an
// even pace, the last one at b.
func change(trackID string, a, b box, n int) []frame {
	frames := make([]frame, n)
	for i := range frames {
		frames[i] = frame{personIn(trackID, lerp(a, b, float32(i+1)/float32(n)))}
	}
	return frames
}

// sequence joins runs of frames into one.
func sequence(runs ...[]frame) []frame {
	var all []frame
	for _, run := range runs {
		all = append(all, run...)
	}
	return all
}

// ============== U1-12-01: a fast shift gives posture_change ===============

func TestU1_12_01_FallGivesOneEvent(t *testing.T) {
	// Arrange: standing still, then lying from one frame to the next
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		still("p", lying, 10),
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 1 {
		t.Fatalf("got %d posture_change events, want 1", got)
	}
}

func TestU1_12_01_FallOverSeveralFramesGivesOneEvent(t *testing.T) {
	// Arrange: a fall that takes 0.5 s, within the 1 s window
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		change("p", standing, lying, 5),
		still("p", lying, 20),
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 1 {
		t.Fatalf("got %d posture_change events, want 1", got)
	}
}

func TestU1_12_01_GettingUpQuicklyGivesOneEvent(t *testing.T) {
	// Arrange: lying, then standing within 0.3 s
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", lying, 10),
		change("p", lying, standing, 3),
		still("p", standing, 10),
	)...)

	// Assert
	events := repo.eventsOfType("posture_change")
	if len(events) != 1 {
		t.Fatalf("got %d posture_change events, want 1", len(events))
	}
	if *events[0].AspectRatio <= *events[0].AspectRatioBefore {
		t.Errorf("aspect_ratio %v is not above aspect_ratio_before %v",
			*events[0].AspectRatio, *events[0].AspectRatioBefore)
	}
}

func TestU1_12_01_SittingDownSlowlyGivesNoEvent(t *testing.T) {
	// Arrange: from standing to sitting over 3 s
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		change("p", standing, sitting, 30),
		still("p", sitting, 10),
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 0 {
		t.Errorf("got %d posture_change events, want 0", got)
	}
}

func TestU1_12_01_SlowFallGivesNoEvent(t *testing.T) {
	// Arrange: the same change as a fall, but over 4 s
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		change("p", standing, lying, 40),
		still("p", lying, 10),
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 0 {
		t.Errorf("got %d posture_change events, want 0", got)
	}
}

func TestU1_12_01_OnlyHumansEmit(t *testing.T) {
	classes := []string{"Car", "Bike", "Head", "unknown"}
	for _, class := range classes {
		t.Run(class, func(t *testing.T) {
			// Arrange: a box that falls like a person
			proc, repo := newPostureProcessor()

			// Act
			handleFrames(t, proc, 0,
				frame{objectIn("o", class, standing)},
				frame{objectIn("o", class, standing)},
				frame{objectIn("o", class, lying)},
				frame{objectIn("o", class, lying)},
			)

			// Assert
			if got := len(repo.eventsOfType("posture_change")); got != 0 {
				t.Errorf("got %d posture_change events, want 0", got)
			}
		})
	}
}

func TestU1_12_01_EndedTrackStartsWithoutHistory(t *testing.T) {
	// Arrange: the track stands, ends, and its ID comes back lying, which
	// is a new lifecycle and not a fall
	proc, repo := newPostureProcessor()
	handleFrames(t, proc, 0, still("p", standing, 5)...)
	endTrackAt(t, proc, 5, "p")

	// Act
	handleFrames(t, proc, 6, still("p", lying, 5)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 0 {
		t.Errorf("got %d posture_change events, want 0", got)
	}
}

func TestU1_12_01_EachTrackHasItsOwnPosture(t *testing.T) {
	// Arrange: one person standing next to another who falls
	other := box{top: 0.2, bottom: 0.8, left: 0.75, right: 0.85}
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0,
		frame{personIn("a", other), personIn("b", standing)},
		frame{personIn("a", other), personIn("b", standing)},
		frame{personIn("a", other), personIn("b", lying)},
		frame{personIn("a", other), personIn("b", lying)},
	)

	// Assert
	events := repo.eventsOfType("posture_change")
	if len(events) != 1 || events[0].TrackID != "b" {
		t.Fatalf("got %+v, want one posture_change for track b", events)
	}
}

// ============== U1-12-02: the event payload ===============

func TestU1_12_02_EventHasPositionRatiosAndBoxes(t *testing.T) {
	// Arrange
	proc, repo := newPostureProcessor()

	// Act: the fall happens in frame 3
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 3),
		still("p", lying, 3),
	)...)

	// Assert
	events := repo.eventsOfType("posture_change")
	if len(events) != 1 {
		t.Fatalf("got %d posture_change events, want 1", len(events))
	}
	e := events[0]
	if _, err := uuid.Parse(e.EventID); err != nil {
		t.Errorf("event_id %q is not a UUID: %v", e.EventID, err)
	}
	if e.TrackID != "p" || e.ChannelID != "1" || e.ObjectType != domain.ClassHuman {
		t.Errorf("track %q, channel %q, class %q; want p, 1, Human", e.TrackID, e.ChannelID, e.ObjectType)
	}
	if e.Timestamp != frameTime(3) {
		t.Errorf("timestamp %s, want the camera time of frame 3, %s", e.Timestamp, frameTime(3))
	}
	if e.Position == nil || !near(e.Position.X, 0.5) || !near(e.Position.Y, 0.7) {
		t.Errorf("position %+v, want the centre of the lying box (0.5, 0.7)", e.Position)
	}
	if e.AspectRatio == nil || !near(*e.AspectRatio, 2.0/3) {
		t.Errorf("aspect_ratio %v, want 2/3", e.AspectRatio)
	}
	if e.AspectRatioBefore == nil || !near(*e.AspectRatioBefore, 6) {
		t.Errorf("aspect_ratio_before %v, want 6", e.AspectRatioBefore)
	}
	if e.Detection == nil || boxOf(*e.Detection) != lying {
		t.Errorf("box after %+v, want %+v", e.Detection, lying)
	}
	if e.DetectionBefore == nil || boxOf(*e.DetectionBefore) != standing {
		t.Errorf("box before %+v, want %+v", e.DetectionBefore, standing)
	}
}

func TestU1_12_02_RatioBeforeIsFromOldestSampleInWindow(t *testing.T) {
	// Arrange: bending (ratio 2.25) is too small a step from standing to
	// count, but lying has shifted from both standing and bending. The event
	// is measured from the oldest of them, standing.
	bending := box{top: 0.35, bottom: 0.8, left: 0.4, right: 0.6}
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 5),
		still("p", bending, 1),
		still("p", lying, 5),
	)...)

	// Assert
	events := repo.eventsOfType("posture_change")
	if len(events) != 1 {
		t.Fatalf("got %d posture_change events, want 1", len(events))
	}
	if !near(*events[0].AspectRatioBefore, 6) {
		t.Errorf("aspect_ratio_before %v, want 6 from standing", *events[0].AspectRatioBefore)
	}
	if boxOf(*events[0].DetectionBefore) != standing {
		t.Errorf("box before %+v, want %+v", *events[0].DetectionBefore, standing)
	}
}

func boxOf(det domain.Detection) box {
	return box{
		top:    det.BoundingBoxTop,
		bottom: det.BoundingBoxBottom,
		left:   det.BoundingBoxLeft,
		right:  det.BoundingBoxRight,
	}
}

// near reports whether two values in normalised units are equal up to the
// precision of the camera's float32 boxes.
func near(got, want float64) bool {
	diff := got - want
	return diff < 1e-5 && diff > -1e-5
}

// ============== U1-12-03: one event per posture change ===============

func TestU1_12_03_NoNewEventWhileLying(t *testing.T) {
	// Arrange: a fall, then lying for 10 s with a box that jitters
	proc, repo := newPostureProcessor()
	jitter := lying
	jitter.left -= 0.02

	lyingFrames := make([]frame, 100)
	for i := range lyingFrames {
		b := lying
		if i%2 == 0 {
			b = jitter
		}
		lyingFrames[i] = frame{personIn("p", b)}
	}

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		lyingFrames,
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 1 {
		t.Errorf("got %d posture_change events, want 1", got)
	}
}

func TestU1_12_03_FallThatGoesOnGivesOneEvent(t *testing.T) {
	// Arrange: the shift passes the threshold early in a fall that keeps
	// going for 0.8 s, so later frames shift again from the frame of the
	// event
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		change("p", standing, lying, 8),
		still("p", lying, 20),
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 1 {
		t.Errorf("got %d posture_change events, want 1", got)
	}
}

func TestU1_12_03_FallingAgainIsANewChange(t *testing.T) {
	// Arrange: a fall, getting up, and a second fall, each a second or
	// more apart
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		still("p", lying, 15),
		still("p", standing, 15),
		still("p", lying, 15),
	)...)

	// Assert
	events := repo.eventsOfType("posture_change")
	if len(events) != 3 {
		t.Fatalf("got %d posture_change events, want 3", len(events))
	}
	if *events[1].AspectRatio <= *events[1].AspectRatioBefore {
		t.Errorf("second event is not getting up: %v -> %v",
			*events[1].AspectRatioBefore, *events[1].AspectRatio)
	}
}

func TestU1_12_03_NewChangeInSameDirectionAfterWindowIsANewEvent(t *testing.T) {
	// Arrange: sitting down quickly, staying seated for longer than the
	// window, then lying down quickly; both changes lower the ratio
	proc, repo := newPostureProcessor()

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		still("p", sitting, 15),
		still("p", lying, 10),
	)...)

	// Assert
	events := repo.eventsOfType("posture_change")
	if len(events) != 2 {
		t.Fatalf("got %d posture_change events, want 2", len(events))
	}
	if !near(*events[1].AspectRatioBefore, 7.0/3) {
		t.Errorf("second event's aspect_ratio_before %v, want 7/3 from sitting",
			*events[1].AspectRatioBefore)
	}
}

// ============== U1-12-04: configured threshold and window ===============

func TestU1_12_04_ShiftAtOrBelowThresholdGivesNoEvent(t *testing.T) {
	// The ratio must shift by more than the threshold. at and below are
	// boxes whose ratios are exact in float32: 2 to 1 is a shift of exactly
	// 1, and the top edge moves down by 0.25, more than the 0.2 needed.
	tall := box{top: 0.25, bottom: 0.75, left: 0.375, right: 0.625}
	half := box{top: 0.5, bottom: 0.75, left: 0.375, right: 0.625}
	tests := []struct {
		name          string
		before, after box
		threshold     float64
	}{
		// standing to sitting lowers the ratio by 11/3
		{"below", standing, sitting, 4},
		{"at", tall, half, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			motion := testPostureMotion()
			motion.PostureRatioThreshold = tt.threshold
			proc, repo := newTestProcessorWithMotion(motion)

			// Act
			handleFrames(t, proc, 0, sequence(
				still("p", tt.before, 5),
				still("p", tt.after, 5),
			)...)

			// Assert
			if got := len(repo.eventsOfType("posture_change")); got != 0 {
				t.Errorf("got %d posture_change events, want 0", got)
			}
		})
	}
}

func TestU1_12_04_ShiftAboveThresholdGivesEvent(t *testing.T) {
	// Arrange: the same change with a threshold of 3
	motion := testPostureMotion()
	motion.PostureRatioThreshold = 3
	proc, repo := newTestProcessorWithMotion(motion)

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 5),
		still("p", sitting, 5),
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 1 {
		t.Errorf("got %d posture_change events, want 1", got)
	}
}

func TestU1_12_04_LongerWindowCatchesSlowerChange(t *testing.T) {
	// Arrange: the fall over 4 s that gives no event with a 1 s window
	motion := testPostureMotion()
	motion.PostureWindow = 5 * time.Second
	proc, repo := newTestProcessorWithMotion(motion)

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 10),
		change("p", standing, lying, 40),
		still("p", lying, 10),
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 1 {
		t.Errorf("got %d posture_change events, want 1", got)
	}
}

// ============== U1-12-05: partial occlusion ===============

func TestU1_12_05_OcclusionGivesNoEvent(t *testing.T) {
	// legs is the standing person with the lower body hidden: the top edge
	// stays and the ratio drops from 6 to 2.5
	legs := box{top: 0.2, bottom: 0.45, left: 0.45, right: 0.55}
	tests := []struct {
		name   string
		frames []frame
	}{
		{"lower body hidden", sequence(
			still("p", standing, 10),
			still("p", legs, 10),
		)},
		{"lower body seen again", sequence(
			still("p", legs, 10),
			still("p", standing, 10),
		)},
		{"hidden behind furniture while walking", sequence(
			still("p", standing, 5),
			change("p", standing, box{top: 0.22, bottom: 0.47, left: 0.5, right: 0.6}, 2),
			still("p", box{top: 0.22, bottom: 0.47, left: 0.5, right: 0.6}, 5),
		)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newPostureProcessor()

			// Act
			handleFrames(t, proc, 0, tt.frames...)

			// Assert
			if got := len(repo.eventsOfType("posture_change")); got != 0 {
				t.Errorf("got %d posture_change events, want 0", got)
			}
		})
	}
}

func TestU1_12_05_BoxCutOffByImageEdgeGivesNoEvent(t *testing.T) {
	// A person walking in at the bottom or side of the image is only partly
	// seen, so the box's shape is not the person's posture
	tests := []struct {
		name          string
		before, after box
	}{
		{"bottom edge", standing, box{top: 0.6, bottom: 1.0, left: 0.35, right: 0.65}},
		{"left edge", standing, box{top: 0.6, bottom: 0.8, left: 0.0, right: 0.3}},
		{"right edge", standing, box{top: 0.6, bottom: 0.8, left: 0.7, right: 1.0}},
		// From lying to a tall box at the top edge would be getting up
		{"top edge", lying, box{top: 0.0, bottom: 0.8, left: 0.45, right: 0.55}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newPostureProcessor()

			// Act
			handleFrames(t, proc, 0, sequence(
				still("p", tt.before, 5),
				still("p", tt.after, 5),
			)...)

			// Assert
			if got := len(repo.eventsOfType("posture_change")); got != 0 {
				t.Errorf("got %d posture_change events, want 0", got)
			}
		})
	}
}

func TestU1_12_05_EmptyBoxGivesNoEvent(t *testing.T) {
	// Arrange: a box with no width has no aspect ratio
	proc, repo := newPostureProcessor()
	flat := box{top: 0.6, bottom: 0.8, left: 0.5, right: 0.5}

	// Act
	handleFrames(t, proc, 0, sequence(
		still("p", standing, 5),
		still("p", flat, 5),
	)...)

	// Assert
	if got := len(repo.eventsOfType("posture_change")); got != 0 {
		t.Errorf("got %d posture_change events, want 0", got)
	}
}

func TestU1_12_02_EventCarriesTheCameraID(t *testing.T) {
	// Arrange
	proc, repo := newPostureProcessor()

	// Act: a fall seen by camera B
	for i, dets := range sequence(still("p", standing, 10), still("p", lying, 10)) {
		obs := fromCamera(observation(frameTime(i), dets...), cameraB)
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle frame %d: %v", i, err)
		}
	}

	// Assert
	events := repo.eventsOfType("posture_change")
	if len(events) != 1 {
		t.Fatalf("got %d posture_change events, want 1", len(events))
	}
	if events[0].CameraID != cameraB {
		t.Errorf("camera = %q, want %q", events[0].CameraID, cameraB)
	}
}
