package processor

import (
	"context"
	"strings"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// With a frame every 100 ms, a bag needs three true frames, a new track is absent
// after 30 frames without one, bag_left needs 50 frames, and bag_left at the end
// of a track needs 30.
const bagFrame = 100 * time.Millisecond

// bagScene plays frames for one track against a processor, on a camera clock.
type bagScene struct {
	t     *testing.T
	proc  *Processor
	repo  *fakeRepo
	clock time.Time
	track string
	class string
}

func newBagScene(t *testing.T) *bagScene {
	t.Helper()
	proc, repo := newTestProcessor()
	return &bagScene{
		t:     t,
		proc:  proc,
		repo:  repo,
		clock: time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC),
		track: "track-a",
		class: domain.ClassHuman,
	}
}

// play sends one frame per character, centred on x: 1 is a human with a bag,
// 0 a human without one, and . an unclassified detection.
func (s *bagScene) play(seq string, x float64) {
	s.t.Helper()
	for _, frame := range seq {
		s.frameAt(s.clock, frame, x)
		s.clock = s.clock.Add(bagFrame)
	}
}

// frameAt sends one frame, as in play, at camera time at. It does not move the
// clock, so it can send a frame that arrives late.
func (s *bagScene) frameAt(at time.Time, frame rune, x float64) {
	s.t.Helper()
	det := domain.Detection{
		ObjectTrackID:     s.track,
		ClassType:         s.class,
		CarriesBag:        frame == '1',
		BoundingBoxLeft:   float32(x - 0.05),
		BoundingBoxRight:  float32(x + 0.05),
		BoundingBoxTop:    0.4,
		BoundingBoxBottom: 0.6,
	}
	if frame == '.' {
		det.ClassType = "unknown"
	}
	obs := observation(at.Format(time.RFC3339Nano), det)
	if err := s.proc.Handle(context.Background(), obs); err != nil {
		s.t.Fatalf("Handle: %v", err)
	}
}

// outOfView advances the camera clock by d with only empty observations, the
// way the camera reports an empty scene every 2 seconds. No observation is
// later than d, so the next frame does not go back in time.
func (s *bagScene) outOfView(d time.Duration) {
	s.t.Helper()
	end := s.clock.Add(d)
	for next := s.clock.Add(2 * time.Second); !next.After(end); next = next.Add(2 * time.Second) {
		s.clock = next
		obs := observation(s.clock.Format(time.RFC3339Nano))
		if err := s.proc.Handle(context.Background(), obs); err != nil {
			s.t.Fatalf("Handle: %v", err)
		}
	}
	s.clock = end
}

// emptyAt sends one empty observation at camera time at.
func (s *bagScene) emptyAt(at time.Time) {
	s.t.Helper()
	s.clock = at
	if err := s.proc.Handle(context.Background(), observation(at.Format(time.RFC3339Nano))); err != nil {
		s.t.Fatalf("Handle: %v", err)
	}
}

func (s *bagScene) count(eventType string) int {
	return len(s.repo.eventsOfType(eventType))
}

func (s *bagScene) assertBagEvents(wantPickedUp, wantLeft int) {
	s.t.Helper()
	if got := s.count("bag_picked_up"); got != wantPickedUp {
		s.t.Errorf("bag_picked_up events = %d, want %d", got, wantPickedUp)
	}
	if got := s.count("bag_left"); got != wantLeft {
		s.t.Errorf("bag_left events = %d, want %d", got, wantLeft)
	}
}

// eventTypes joins the event types of events with commas.
func eventTypes(events []domain.EventRecord) string {
	types := make([]string, len(events))
	for i, e := range events {
		types[i] = e.EventType
	}
	return strings.Join(types, ",")
}

func repeat(frame string, n int) string {
	return strings.Repeat(frame, n)
}

func TestU1_15_01_ConfirmedBagAfterAbsenceEmitsPickedUp(t *testing.T) {
	s := newBagScene(t)

	s.play(repeat("0", 51), 0.5)
	s.assertBagEvents(0, 0)

	s.play("11", 0.5)
	s.assertBagEvents(0, 0)

	s.play("1", 0.5)
	s.assertBagEvents(1, 0)
}

func TestU1_15_02_PickedUpPayload(t *testing.T) {
	s := newBagScene(t)
	s.play(repeat("0", 51), 0.3)
	s.play("11", 0.3)
	wantTime := s.clock.Format(time.RFC3339Nano)

	s.play("1", 0.4)

	events := s.repo.eventsOfType("bag_picked_up")
	if len(events) != 1 {
		t.Fatalf("bag_picked_up events = %d, want 1", len(events))
	}
	e := events[0]
	if e.EventID == "" || e.TrackID != "track-a" || e.Timestamp != wantTime || e.ObjectType != domain.ClassHuman {
		t.Errorf("unexpected event: %+v", e)
	}
	assertPosition(t, "pickup position, the confirming frame's centre", e.PickupPosition, 0.4, 0.5)
	assertBox(t, "bounding box, the confirming frame's box", e.Detection, 0.4)
	if e.DetachmentPosition != nil || e.CurrentHumanPosition != nil || e.DetachmentDetection != nil {
		t.Errorf("bag_picked_up has bag_left positions: %+v", e)
	}
}

func TestU1_15_03_PickedUpOncePerInstance(t *testing.T) {
	s := newBagScene(t)
	s.play(repeat("0", 51), 0.5)

	// The value keeps flickering while the bag stays with the person
	s.play("111"+repeat("0", 40)+"111"+repeat("0", 40)+repeat("1", 20), 0.5)

	s.assertBagEvents(1, 0)
}

func TestBagFromStartEmitsNoPickedUp(t *testing.T) {
	s := newBagScene(t)

	s.play(repeat("1", 20), 0.5)

	s.assertBagEvents(0, 0)
}

func TestBagConfirmedBeforeAbsenceEmitsNoPickedUp(t *testing.T) {
	s := newBagScene(t)

	s.play(repeat("0", 20)+"111", 0.5)

	s.assertBagEvents(0, 0)
}

func TestSpreadOutTrueValuesDoNotConfirmBag(t *testing.T) {
	s := newBagScene(t)
	s.play(repeat("0", 51), 0.5)

	// Three true values, but never three within the 2 second window
	s.play("1"+repeat("0", 15)+"1"+repeat("0", 15)+"1", 0.5)

	s.assertBagEvents(0, 0)
}

func TestU1_09_01_TimeoutEmitsBagLeft(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.2)

	s.play(repeat("0", 49), 0.6)
	s.assertBagEvents(0, 0)

	s.play("0", 0.6)
	s.assertBagEvents(0, 1)
}

func TestU1_09_01_NoBagLeftWithinDistance(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.5)

	s.play(repeat("0", 300), 0.6)

	s.assertBagEvents(0, 0)
}

func TestU1_09_01_BagLeftWhenPersonMovesAwayAfterTimeout(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.5)
	s.play(repeat("0", 200), 0.6)
	s.assertBagEvents(0, 0)

	s.play("0", 0.9)

	s.assertBagEvents(0, 1)
}

func TestU1_09_03_BagLeftPayload(t *testing.T) {
	s := newBagScene(t)
	s.play("11", 0.2)
	wantDetachmentTime := s.clock.Format(time.RFC3339Nano)
	s.play("1", 0.2)
	s.play(repeat("0", 49), 0.7)
	wantTime := s.clock.Format(time.RFC3339Nano)

	s.play("0", 0.7)

	events := s.repo.eventsOfType("bag_left")
	if len(events) != 1 {
		t.Fatalf("bag_left events = %d, want 1", len(events))
	}
	e := events[0]
	if e.EventID == "" || e.TrackID != "track-a" || e.Timestamp != wantTime {
		t.Errorf("unexpected event: %+v", e)
	}
	assertPosition(t, "detachment position, the last true frame's centre", e.DetachmentPosition, 0.2, 0.5)
	assertPosition(t, "current position, the frame's centre", e.CurrentHumanPosition, 0.7, 0.5)
	assertBox(t, "detachment bounding box, the last true frame's box", e.DetachmentDetection, 0.2)
	assertBox(t, "bounding box, the triggering frame's box", e.Detection, 0.7)
	if e.DetachmentTime != wantDetachmentTime {
		t.Errorf("detachment time = %s, want the last true frame's time %s", e.DetachmentTime, wantDetachmentTime)
	}
	if e.PickupPosition != nil {
		t.Errorf("bag_left has a pickup position: %+v", e)
	}
}

func TestU1_09_04_BagLeftOncePerInstance(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.2)

	s.play(repeat("0", 400), 0.7)

	s.assertBagEvents(0, 1)
}

func TestSingleTrueRestartsBagLeftTimeout(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.2)
	s.play(repeat("0", 40), 0.7)

	// A single true moves the bag's position and restarts the timeout
	s.play("1", 0.7)
	s.play(repeat("0", 49), 0.2)
	s.assertBagEvents(0, 0)

	s.play("0", 0.2)
	s.assertBagEvents(0, 1)
}

func TestPickedUpAfterBagLeft(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.2)
	s.play(repeat("0", 50), 0.7)
	s.assertBagEvents(0, 1)

	s.play("111", 0.2)

	s.assertBagEvents(1, 1)
}

func TestUnclassifiedFramesDoNotCountAsAbsence(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.2)

	s.play(repeat(".", 300), 0.7)

	s.assertBagEvents(0, 0)
}

func TestU1_09_02_LeavingViewWithoutBagEmitsBagLeft(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.2)
	s.play(repeat("0", 30), 0.7)
	wantTime := s.clock.Add(-bagFrame).Format(time.RFC3339Nano)

	s.outOfView(bagLeftExitTimeout - time.Second)
	s.assertBagEvents(0, 0)

	s.outOfView(2 * time.Second)

	s.assertBagEvents(0, 1)
	events := s.repo.eventsOfType("bag_left")
	if len(events) != 1 {
		t.FailNow()
	}
	e := events[0]
	if e.Timestamp != wantTime {
		t.Errorf("timestamp = %s, want the last human frame %s", e.Timestamp, wantTime)
	}
	assertPosition(t, "detachment position, the last true frame's centre", e.DetachmentPosition, 0.2, 0.5)
	assertPosition(t, "current position, the last human frame's centre", e.CurrentHumanPosition, 0.7, 0.5)
	assertBox(t, "detachment bounding box, the last true frame's box", e.DetachmentDetection, 0.2)
}

// assertBox checks that d is the box that play gives a frame centred on x, so
// that Part 2 can place the event by that frame's ground point.
func assertBox(t *testing.T, name string, d *domain.Detection, x float64) {
	t.Helper()
	if d == nil {
		t.Errorf("%s is missing", name)
		return
	}
	if d.BoundingBoxLeft != float32(x-0.05) || d.BoundingBoxRight != float32(x+0.05) ||
		d.BoundingBoxTop != 0.4 || d.BoundingBoxBottom != 0.6 {
		t.Errorf("%s = %+v, want the box centred on %.2f", name, *d, x)
	}
}

func TestLeavingViewSoonAfterBagReportEmitsNoBagLeft(t *testing.T) {
	s := newBagScene(t)
	s.play("111"+repeat("0", 29), 0.5)

	s.outOfView(bagStateRetention + 2*time.Second)

	s.assertBagEvents(0, 0)
}

func TestLeavingViewWithoutConfirmedBagEmitsNoBagLeft(t *testing.T) {
	s := newBagScene(t)
	s.play("11"+repeat("0", 5), 0.5)

	s.outOfView(bagStateRetention + 2*time.Second)

	s.assertBagEvents(0, 0)
}

// trackEnded sends the camera's TrackEnded for the scene's track, in an
// observation without detections.
func (s *bagScene) trackEnded() {
	s.t.Helper()
	obs := observation(s.clock.Format(time.RFC3339Nano))
	obs.TrackEvents = []domain.TrackEvent{{ObjectTrackID: s.track, EventType: "TrackEnded"}}
	if err := s.proc.Handle(context.Background(), obs); err != nil {
		s.t.Fatalf("Handle: %v", err)
	}
}

func TestU1_09_02_CameraTrackEndWithoutBagEmitsBagLeftAtOnce(t *testing.T) {
	// Arrange: a confirmed bag, then 3 s without a bag value
	s := newBagScene(t)
	s.play("111"+repeat("0", 30), 0.5)
	wantTime := s.clock.Add(-bagFrame).Format(time.RFC3339Nano)

	// Act
	s.trackEnded()

	// Assert: bag_left in the same frame, at the track's last human frame,
	// written right after track_ended
	s.assertBagEvents(0, 1)
	if events := s.repo.eventsOfType("bag_left"); len(events) == 1 && events[0].Timestamp != wantTime {
		t.Errorf("timestamp = %s, want the last human frame %s", events[0].Timestamp, wantTime)
	}
	if order := eventTypes(s.repo.events[len(s.repo.events)-2:]); order != "track_ended,bag_left" {
		t.Errorf("last two events = %s, want track_ended,bag_left", order)
	}

	// Act: bagLeftExitTimeout passes
	s.outOfView(bagLeftExitTimeout + 2*time.Second)

	// Assert: still one bag_left for the detachment (U1-09-04)
	s.assertBagEvents(0, 1)
}

func TestU1_09_02_CameraTrackEndSoonAfterBagValueEmitsNoBagLeft(t *testing.T) {
	// Arrange: a confirmed bag, then 2 s without a bag value
	s := newBagScene(t)
	s.play("111"+repeat("0", 20), 0.5)

	// Act
	s.trackEnded()
	s.outOfView(bagStateRetention + 2*time.Second)

	// Assert: under bagLeftExitMinAbsence, neither at once nor later
	s.assertBagEvents(0, 0)
}

func TestU1_09_02_CameraTrackEndAfterLostTrackEmitsBagLeftAtOnce(t *testing.T) {
	// Arrange: a confirmed bag, 3 s without one, then the track is lost
	s := newBagScene(t)
	s.play("111"+repeat("0", 30), 0.5)
	s.outOfView(4 * time.Second)
	if s.count("track_ended") != 1 {
		t.Fatalf("track_ended events = %d, want 1: the track should be lost", s.count("track_ended"))
	}
	s.assertBagEvents(0, 0)

	// Act: the camera ends the lost track, before bagLeftExitTimeout
	s.trackEnded()

	// Assert
	s.assertBagEvents(0, 1)
}

func TestU1_09_02_NoBagLeftBeforeExitTimeout(t *testing.T) {
	// Arrange: a confirmed bag, then more than bagLeftExitMinAbsence without one
	s := newBagScene(t)
	s.play("111"+repeat("0", 40), 0.5)

	// Act: out of view until just before the timeout, then until it
	s.outOfView(bagLeftExitTimeout - 2*time.Second)
	before := s.count("bag_left")
	s.outOfView(2 * time.Second)

	// Assert: no bag_left before the timeout, one at it
	if before != 0 {
		t.Errorf("bag_left events before bagLeftExitTimeout = %d, want 0", before)
	}
	s.assertBagEvents(0, 1)
}

func TestU1_09_02_ExitTimeoutBoundary(t *testing.T) {
	for _, tt := range []struct {
		name     string
		after    time.Duration
		wantLeft int
	}{
		{"9.9 s after the last frame", 9900 * time.Millisecond, 0},
		{"10.0 s after the last frame", bagLeftExitTimeout, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			s := newBagScene(t)
			s.play("111"+repeat("0", 40), 0.5)
			last := s.clock.Add(-bagFrame)

			// Act: heartbeats every 2 s from the empty view, then one empty
			// frame exactly tt.after after the track's last frame
			for at := last.Add(2 * time.Second); at.Before(last.Add(tt.after)); at = at.Add(2 * time.Second) {
				s.emptyAt(at)
			}
			s.emptyAt(last.Add(tt.after))

			// Assert
			s.assertBagEvents(0, tt.wantLeft)
		})
	}
}

func TestU1_09_02_StreamOutageIsNotLeavingTheView(t *testing.T) {
	// Arrange: a person with a confirmed bag and more than
	// bagLeftExitMinAbsence without a bag value
	s := newBagScene(t)
	s.play("111"+repeat("0", 40), 0.5)

	// Act: the channel sends nothing for 12 s, then the same person at the
	// same place
	s.clock = s.clock.Add(12 * time.Second)
	s.play("000", 0.5)

	// Assert: the outage does not count as having left the view
	s.assertBagEvents(0, 0)

	// Act: the person really leaves after the outage
	s.outOfView(bagLeftExitTimeout + 2*time.Second)

	// Assert: only time while the camera reports counts, so bag_left comes
	s.assertBagEvents(0, 1)
}

func TestStreamOutageAfterLeavingPausesTheExitTimeout(t *testing.T) {
	// Arrange: the person leaves, and the view is empty for 4 s
	s := newBagScene(t)
	s.play("111"+repeat("0", 40), 0.5)
	s.outOfView(4 * time.Second)

	// Act: 20 s without observations, then heartbeats for another 4 s
	s.clock = s.clock.Add(20 * time.Second)
	s.outOfView(4 * time.Second)

	// Assert: about 6 s of reporting time, not 28 s, so no bag_left yet
	s.assertBagEvents(0, 0)

	// Act: 4 s more of heartbeats
	s.outOfView(4 * time.Second)

	// Assert: now past bagLeftExitTimeout of reporting time
	s.assertBagEvents(0, 1)
}

func TestU1_09_04_StayingOutOfViewEmitsOneBagLeft(t *testing.T) {
	s := newBagScene(t)
	s.play("111"+repeat("0", 40), 0.5)

	s.outOfView(bagStateRetention + 10*time.Second)

	s.assertBagEvents(0, 1)
}

// The trade-off of bagLeftExitTimeout: a person with a bag who is out of view
// longer than it and comes back with the same track ID counts as having set
// the bag down, and picks it up again when it is confirmed.
func TestReturningWithBagAfterExitTimeoutEmitsBagLeftThenPickedUp(t *testing.T) {
	s := newBagScene(t)
	s.play("111"+repeat("0", 30), 0.5)
	s.outOfView(bagLeftExitTimeout + 2*time.Second)

	s.play("111", 0.5)

	s.assertBagEvents(1, 1)
}

func TestReturningWithBagWithinExitTimeoutEmitsNoBagEvents(t *testing.T) {
	for _, gap := range []time.Duration{2 * time.Second, bagLeftExitTimeout - time.Second} {
		t.Run(gap.String(), func(t *testing.T) {
			s := newBagScene(t)
			s.play("111"+repeat("0", 30), 0.5)
			s.outOfView(gap)

			s.play("111", 0.5)

			if s.count("track_ended") != 1 {
				t.Errorf("track_ended events = %d, want 1", s.count("track_ended"))
			}
			s.assertBagEvents(0, 0)
		})
	}
}

func TestAbsencePausesWhileOutOfView(t *testing.T) {
	// 1.9 seconds before leaving. The first frame back adds no time, because the
	// gap before it is too long, so 11 frames make 2.9 and 12 frames make 3.0.
	for _, tt := range []struct {
		name         string
		framesBack   int
		wantPickedUp int
	}{
		{"just under the absence", 11, 0},
		{"at the absence", 12, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newBagScene(t)
			s.play(repeat("0", 20), 0.5)
			s.outOfView(30 * time.Second)

			s.play(repeat("0", tt.framesBack)+"111", 0.5)

			s.assertBagEvents(tt.wantPickedUp, 0)
		})
	}
}

func TestBagStateSurvivesLostTrack(t *testing.T) {
	s := newBagScene(t)
	s.play(repeat("0", 60), 0.5)
	s.outOfView(9 * time.Second)

	s.play("111", 0.5)

	if s.count("track_ended") != 1 {
		t.Errorf("track_ended events = %d, want 1", s.count("track_ended"))
	}
	s.assertBagEvents(1, 0)
}

func TestBagStateExpiresAfterRetention(t *testing.T) {
	s := newBagScene(t)
	s.play(repeat("0", 60), 0.5)
	s.outOfView(bagStateRetention + 2*time.Second)

	s.play("111", 0.5)

	s.assertBagEvents(0, 0)
}

func TestLateFramesDoNotAddAbsence(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.2)

	// 49 frames without a bag are 4.9 s, just short of bagLeftTimeout.
	for range 7 {
		s.play(repeat("0", 7), 0.7)
		s.frameAt(s.clock.Add(-500*time.Millisecond), '0', 0.7)
	}
	s.assertBagEvents(0, 0)

	s.play("0", 0.7)
	s.assertBagEvents(0, 1)
}

func TestLateFrameDoesNotChangeExitBagLeft(t *testing.T) {
	tests := []struct {
		name   string
		newest string // frames after the last human frame
		late   rune
		lateBy time.Duration // before the newest frame
	}{
		{"late human frame", "", '0', time.Second},
		{"late unclassified frame", "", '.', time.Second},
		{"human frame older than an unclassified one", ".", '0', bagFrame / 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newBagScene(t)
			s.play("111", 0.2)
			s.play(repeat("0", 35), 0.7)
			wantTime := s.clock.Add(-bagFrame).Format(time.RFC3339Nano)
			s.play(tt.newest, 0.7)
			newest := s.clock.Add(-bagFrame)

			s.frameAt(newest.Add(-tt.lateBy), tt.late, 0.9)

			for gone := 2 * time.Second; gone < bagLeftExitTimeout; gone += 2 * time.Second {
				s.emptyAt(newest.Add(gone))
			}
			s.emptyAt(newest.Add(bagLeftExitTimeout - time.Millisecond))
			s.assertBagEvents(0, 0)
			s.emptyAt(newest.Add(bagLeftExitTimeout))
			s.assertBagEvents(0, 1)

			events := s.repo.eventsOfType("bag_left")
			if len(events) != 1 {
				t.FailNow()
			}
			if events[0].Timestamp != wantTime {
				t.Errorf("timestamp = %s, want the newest human frame %s", events[0].Timestamp, wantTime)
			}
			assertPosition(t, "current position, the newest human frame's centre", events[0].CurrentHumanPosition, 0.7, 0.5)
		})
	}
}

func TestLateBagFrameDoesNotChangeDetachment(t *testing.T) {
	s := newBagScene(t)
	s.play("111", 0.2)
	s.play("111", 0.3)
	wantTime := s.clock.Add(-bagFrame).Format(time.RFC3339Nano)

	s.frameAt(s.clock.Add(-450*time.Millisecond), '1', 0.2)
	s.play(repeat("0", 50), 0.7)

	s.assertBagEvents(0, 1)
	events := s.repo.eventsOfType("bag_left")
	if len(events) != 1 {
		t.FailNow()
	}
	if events[0].DetachmentTime != wantTime {
		t.Errorf("detachment time = %s, want the newest true frame %s", events[0].DetachmentTime, wantTime)
	}
	assertPosition(t, "detachment position, the newest true frame's centre", events[0].DetachmentPosition, 0.3, 0.5)
	assertBox(t, "detachment bounding box, the newest true frame's box", events[0].DetachmentDetection, 0.3)
}

func TestLateBagFrameDoesNotConfirmBag(t *testing.T) {
	s := newBagScene(t)
	s.play(repeat("0", 51), 0.5)
	s.play("11", 0.5)

	s.frameAt(s.clock.Add(-bagConfirmWindow-time.Second), '1', 0.5)
	s.assertBagEvents(0, 0)

	s.play("1", 0.5)
	s.assertBagEvents(1, 0)
}

func TestBagFrameWithSameTimeIsProcessed(t *testing.T) {
	s := newBagScene(t)
	s.play(repeat("0", 51), 0.5)
	s.play("11", 0.5)

	s.frameAt(s.clock.Add(-bagFrame), '1', 0.5)

	s.assertBagEvents(1, 0)
}

func TestNonHumanDetectionsHaveNoBagState(t *testing.T) {
	s := newBagScene(t)
	s.class = "Head"

	s.play(repeat("0", 60)+"111"+repeat("0", 200), 0.5)

	s.assertBagEvents(0, 0)
}

// These sequences are recorded from a live camera on 2026-11-03, one character
// per 100 ms frame. The person carried the bag the whole time.
const (
	recordedBagInHand = "011111000000000011100000000000000110000000000000000000000000000000000000000000000000000000000000011100000011001000000000111111111111111100111100"
	recordedBackpack  = "11111111111111111111111111111111111111111111111111111111000000000000000...................................................................0111111111111111101111000000100010000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000111111111111111111111"
)

// The person keeps the bag in both recordings, so these events are false. The
// test documents what the thresholds give on the camera's flickering value.
func TestRecordedWalksWithBagEmitFalseBagEvents(t *testing.T) {
	for name, seq := range map[string]string{"in hand": recordedBagInHand, "backpack": recordedBackpack} {
		t.Run(name, func(t *testing.T) {
			s := newBagScene(t)

			// The recordings have the person walking, so the distance is met
			x := 0.1
			for _, frame := range seq {
				s.play(string(frame), x)
				x += 0.8 / float64(len(seq))
			}

			s.assertBagEvents(1, 1)
		})
	}
}

// The recorded test where the person set a bag down, left, returned and picked
// it up. The bag was only seen in one frame before it was set down, so the
// recording has a pickup but no bag_left. The person returned under the same
// track ID after 9 seconds.
func TestRecordedPickupAfterReturning(t *testing.T) {
	s := newBagScene(t)
	s.play("1"+repeat("0", 69), 0.5)
	s.outOfView(9 * time.Second)

	s.play("00", 0.55)
	s.assertBagEvents(0, 0)

	s.play("111", 0.56)
	s.assertBagEvents(1, 0)
}

func assertPosition(t *testing.T, name string, got *domain.Position, wantX, wantY float64) {
	t.Helper()
	if got == nil || !nearly(got.X, wantX) || !nearly(got.Y, wantY) {
		t.Errorf("%s = %+v, want (%v, %v)", name, got, wantX, wantY)
	}
}

func nearly(a, b float64) bool {
	const tolerance = 1e-6
	return a-b < tolerance && b-a < tolerance
}
