package cameraoptics

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	cam1 = "00000000-0000-0000-0000-0000000000c1"
	cam2 = "00000000-0000-0000-0000-0000000000c2"
)

func f(v float64) *float64 { return &v }

func newTestStore(now *time.Time) *Store {
	s := New(DefaultStaleAfter)
	s.now = func() time.Time { return *now }
	return s
}

func drain[T any](ch <-chan T) []T {
	var out []T
	for {
		select {
		case v, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, v)
		default:
			return out
		}
	}
}

func TestU1_21_01_DesiredOpticsReachTheSubscribers(t *testing.T) {
	// Arrange
	s := New(DefaultStaleAfter)
	changes, stop := s.SubscribeDesired()
	defer stop()

	// Act
	applied, err := s.ReplaceDesired([]Desired{{CameraID: cam1, Magnification: f(1.5)}}, 10)

	// Assert
	if err != nil || applied != 10 {
		t.Fatalf("ReplaceDesired = %d, %v; want 10, nil", applied, err)
	}
	got := drain(changes)
	if len(got) != 1 || got[0].CameraID != cam1 || *got[0].Magnification != 1.5 || got[0].Version != 10 {
		t.Errorf("subscribers got %+v, want cam1 at 1.5x with version 10", got)
	}
}

func TestU1_21_06_SameDesiredOpticsAgainAreNotPassedOn(t *testing.T) {
	// Arrange: Part 3 sends the state again each time it subscribes
	s := New(DefaultStaleAfter)
	desired := []Desired{{CameraID: cam1, Magnification: f(1.5), FocusRequestID: 2, FocusRequest: FocusRequestAutofocus}}
	if _, err := s.ReplaceDesired(desired, 10); err != nil {
		t.Fatal(err)
	}
	changes, stop := s.SubscribeDesired()
	defer stop()

	// Act
	if _, err := s.ReplaceDesired(desired, 10); err != nil {
		t.Fatal(err)
	}

	// Assert: nothing to apply again, so no autofocus runs twice
	if got := drain(changes); len(got) != 0 {
		t.Errorf("subscribers got %+v, want nothing", got)
	}
}

func TestU1_21_11_SameValueSetAgainIsPassedOn(t *testing.T) {
	cases := []struct {
		name    string
		desired func(version int64) Desired
	}{
		{"zoom", func(v int64) Desired {
			return Desired{CameraID: cam1, Magnification: f(1.5), CameraVersion: v}
		}},
		{"manual focus", func(v int64) Desired {
			return Desired{CameraID: cam1, FocusPosition: f(0.3), CameraVersion: v}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange: the zoom to 1.5x or the focus to 0.3 failed at the camera
			s := New(DefaultStaleAfter)
			if _, err := s.ReplaceDesired([]Desired{tc.desired(100)}, 100); err != nil {
				t.Fatal(err)
			}
			changes, stop := s.SubscribeDesired()
			defer stop()

			// Act: the operator sets the same value again, so the camera's
			// version changes
			if _, err := s.ReplaceDesired([]Desired{tc.desired(200)}, 200); err != nil {
				t.Fatal(err)
			}

			// Assert
			got := drain(changes)
			want := tc.desired(200)
			want.Version = 200
			if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
				t.Errorf("subscribers got %+v, want %+v", got, want)
			}
		})
	}
}

func TestU1_21_11_AChangeToAnotherCameraDoesNotPassThisOneOn(t *testing.T) {
	// Arrange
	s := New(DefaultStaleAfter)
	first := []Desired{
		{CameraID: cam1, Magnification: f(1.5), CameraVersion: 100},
		{CameraID: cam2, Magnification: f(1.0), CameraVersion: 90},
	}
	if _, err := s.ReplaceDesired(first, 100); err != nil {
		t.Fatal(err)
	}
	changes, stop := s.SubscribeDesired()
	defer stop()

	// Act: only cam2 is changed, which raises the configuration's version
	next := []Desired{
		{CameraID: cam1, Magnification: f(1.5), CameraVersion: 100},
		{CameraID: cam2, Magnification: f(1.2), CameraVersion: 200},
	}
	if _, err := s.ReplaceDesired(next, 200); err != nil {
		t.Fatal(err)
	}

	// Assert: cam1 is not retried by a change to cam2
	got := drain(changes)
	if len(got) != 1 || got[0].CameraID != cam2 {
		t.Errorf("subscribers got %+v, want only cam2", got)
	}
}

func TestU1_21_11_WithoutCameraVersionsSameValuesAreNotPassedOn(t *testing.T) {
	// Arrange: a Part 3 that does not send each camera's version
	s := New(DefaultStaleAfter)
	desired := []Desired{{CameraID: cam1, Magnification: f(1.5)}}
	if _, err := s.ReplaceDesired(desired, 10); err != nil {
		t.Fatal(err)
	}
	changes, stop := s.SubscribeDesired()
	defer stop()

	// Act: another camera's change raised the configuration's version
	if _, err := s.ReplaceDesired(desired, 20); err != nil {
		t.Fatal(err)
	}

	// Assert: as before the camera version was added
	if got := drain(changes); len(got) != 0 {
		t.Errorf("subscribers got %+v, want nothing", got)
	}
}

func TestU1_21_06_OlderDesiredOpticsAreIgnored(t *testing.T) {
	// Arrange
	s := New(DefaultStaleAfter)
	if _, err := s.ReplaceDesired([]Desired{{CameraID: cam1, Magnification: f(2)}}, 20); err != nil {
		t.Fatal(err)
	}

	// Act: a configuration from before arrives late
	applied, err := s.ReplaceDesired([]Desired{{CameraID: cam1, Magnification: f(1)}}, 10)

	// Assert
	if err != nil || applied != 20 {
		t.Fatalf("ReplaceDesired = %d, %v; want 20, nil", applied, err)
	}
	if got := s.DesiredFor([]string{cam1}); *got[0].Magnification != 2 {
		t.Errorf("magnification %v, want 2", *got[0].Magnification)
	}
}

func TestU1_21_06_FirstDesiredOpticsAreTakenWhateverTheVersion(t *testing.T) {
	s := New(DefaultStaleAfter)
	if applied, err := s.ReplaceDesired(nil, 0); err != nil || applied != 0 {
		t.Errorf("ReplaceDesired = %d, %v; want 0, nil", applied, err)
	}
}

func TestU1_21_01_InvalidDesiredOpticsAreRejectedAsAWhole(t *testing.T) {
	cases := map[string]struct {
		bad     Desired
		wantErr string
	}{
		"no camera":          {Desired{Magnification: f(1.5)}, "camera_id is empty"},
		"zoom below 1":       {Desired{CameraID: cam1, Magnification: f(0.5)}, "magnification 0.5 of " + cam1 + " is below 1"},
		"zoom infinite":      {Desired{CameraID: cam1, Magnification: f(math.Inf(1))}, "magnification +Inf of " + cam1},
		"zoom not a number":  {Desired{CameraID: cam1, Magnification: f(nan())}, "magnification NaN of " + cam1},
		"focus above 1":      {Desired{CameraID: cam1, FocusPosition: f(1.2)}, "focus_position 1.2 of " + cam1 + " is not 0 to 1"},
		"focus below 0":      {Desired{CameraID: cam1, FocusPosition: f(-0.1)}, "focus_position -0.1 of " + cam1},
		"focus not a number": {Desired{CameraID: cam1, FocusPosition: f(nan())}, "focus_position NaN of " + cam1},
		"unknown action":     {Desired{CameraID: cam1, FocusRequest: 7}, "unknown focus_request 7 of " + cam1},
		"negative request":   {Desired{CameraID: cam1, FocusRequestID: -1}, "focus_request_id of " + cam1 + " is negative"},
		"negative version":   {Desired{CameraID: cam1, CameraVersion: -1}, "version of " + cam1 + " is negative"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := New(DefaultStaleAfter)
			_, err := s.ReplaceDesired([]Desired{{CameraID: cam2, Magnification: f(2)}, tc.bad}, 1)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err %v, want ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err %q, want it to contain %q", err, tc.wantErr)
			}
			if got := s.DesiredFor([]string{cam2}); len(got) != 0 {
				t.Errorf("kept %+v, want nothing", got)
			}
		})
	}
}

func TestU1_21_06_DesiredOpticsOnlyForTheRequestedCameras(t *testing.T) {
	s := New(DefaultStaleAfter)
	if _, err := s.ReplaceDesired([]Desired{{CameraID: cam1, Magnification: f(1.5)}, {CameraID: cam2}}, 1); err != nil {
		t.Fatal(err)
	}
	got := s.DesiredFor([]string{cam2, "unknown"})
	if len(got) != 1 || got[0].CameraID != cam2 {
		t.Errorf("DesiredFor = %+v, want only cam2", got)
	}
}

func TestU1_21_05_ChangedActualOpticsReachTheSubscribers(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	changes, stop := s.SubscribeActual()
	defer stop()
	zooming := Actual{CameraID: cam1, Available: true, ZoomSupported: true, Magnification: f(1.2), ZoomMoving: true, ObservedAt: "a"}

	// Act: the same values read again, then the zoom has stopped
	_ = s.UpdateActual(zooming)
	again := zooming
	again.ObservedAt = "b"
	_ = s.UpdateActual(again)
	done := zooming
	done.Magnification, done.ZoomMoving = f(1.5), false
	_ = s.UpdateActual(done)

	// Assert: a reading without change is not passed on
	got := drain(changes)
	if len(got) != 2 || !got[0].ZoomMoving || got[1].ZoomMoving || *got[1].Magnification != 1.5 {
		t.Errorf("subscribers got %+v, want zooming then 1.5x", got)
	}
	if snap := s.ActualSnapshot(); len(snap) != 1 || *snap[0].Magnification != 1.5 {
		t.Errorf("snapshot %+v, want 1.5x", snap)
	}
}

func TestU1_21_05_SameActualValuesReadAgainAreNotPassedOn(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	changes, stop := s.SubscribeActual()
	defer stop()
	first := Actual{CameraID: cam1, Available: true, ZoomSupported: true,
		Magnification: f(1.2), MaxMagnification: f(4), FocusPosition: f(0.3), ObservedAt: "a"}

	// Act: the same values, read again into new pointers
	_ = s.UpdateActual(first)
	again := first
	again.Magnification, again.MaxMagnification, again.FocusPosition = f(1.2), f(4), f(0.3)
	again.ObservedAt = "b"
	_ = s.UpdateActual(again)

	// Assert: values are compared, not where they are stored
	if got := drain(changes); len(got) != 1 {
		t.Errorf("subscribers got %d changes, want 1", len(got))
	}
}

func TestU1_21_10_UnavailableActualOpticsHaveNoValues(t *testing.T) {
	s := New(DefaultStaleAfter)
	_ = s.UpdateActual(Actual{CameraID: cam1, Magnification: f(1.2), Error: "camera unreachable"})
	got := s.ActualSnapshot()[0]
	if got.Available || got.Magnification != nil || got.Error != "camera unreachable" {
		t.Errorf("got %+v, want unavailable without values but with the error", got)
	}
}

func TestU1_21_05_ActualOpticsWithoutCameraAreRejected(t *testing.T) {
	if err := New(DefaultStaleAfter).UpdateActual(Actual{Available: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("err %v, want ErrInvalid", err)
	}
}

func TestU1_21_10_CameraNotHeardFromBecomesUnavailable(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	_ = s.UpdateActual(Actual{CameraID: cam1, Available: true, ZoomSupported: true, Magnification: f(1.5)})
	changes, stop := s.SubscribeActual()
	defer stop()

	// Act
	now = now.Add(DefaultStaleAfter - time.Second)
	s.ExpireStale()
	before := drain(changes)
	now = now.Add(2 * time.Second)
	s.ExpireStale()

	// Assert
	if len(before) != 0 {
		t.Errorf("expired early: %+v", before)
	}
	got := drain(changes)
	if len(got) != 1 || got[0].Available || got[0].Magnification != nil {
		t.Errorf("got %+v, want cam1 unavailable", got)
	}
}

func TestU1_21_05_SlowSubscriberIsEnded(t *testing.T) {
	// Arrange
	s := New(DefaultStaleAfter)
	changes, stop := s.SubscribeActual()
	defer stop()

	// Act: more changes than the subscriber can hold
	for i := 0; i <= subscriberBuffer; i++ {
		_ = s.UpdateActual(Actual{CameraID: cam1, Available: true, Magnification: f(1 + float64(i)/100)})
	}

	// Assert: its channel is closed, so it subscribes again
	n := 0
	for range changes {
		n++
	}
	if n != subscriberBuffer {
		t.Errorf("received %d before the close, want %d", n, subscriberBuffer)
	}
}

func nan() float64 {
	zero := 0.0
	return zero / zero
}
