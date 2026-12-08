package camerahealth

import (
	"errors"
	"testing"
	"time"
)

const (
	cam1 = "00000000-0000-0000-0000-0000000000c1"
	cam2 = "00000000-0000-0000-0000-0000000000c2"
	t0   = "2026-11-18T14:34:16.19Z"
	t1   = "2026-11-18T14:49:11.114Z"
)

// healthy returns an available state with every type inactive since t0.
func healthy(cameraID string) State {
	conditions := make([]Condition, 0, len(Types))
	for _, t := range Types {
		conditions = append(conditions, Condition{Type: t, Active: false, ChangedAt: t0})
	}
	return State{CameraID: cameraID, Available: true, Conditions: conditions}
}

// blocked returns healthy(cameraID) with block active since t1.
func blocked(cameraID string) State {
	state := healthy(cameraID)
	state.Conditions[0] = Condition{Type: TypeBlock, Active: true, ChangedAt: t1}
	return state
}

// newTestStore returns a Store whose clock is *now.
func newTestStore(now *time.Time) *Store {
	s := New(DefaultStaleAfter)
	s.now = func() time.Time { return *now }
	return s
}

// received drains ch without waiting and returns what was in it.
func received(ch <-chan State) []State {
	var states []State
	for {
		select {
		case state := <-ch:
			states = append(states, state)
		default:
			return states
		}
	}
}

func TestU1_19_01_UpdateIsInSnapshotSortedByCamera(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)

	// Act
	if err := s.Update(blocked(cam2)); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(healthy(cam1)); err != nil {
		t.Fatal(err)
	}
	snapshot := s.Snapshot()

	// Assert
	if len(snapshot) != 2 || snapshot[0].CameraID != cam1 || snapshot[1].CameraID != cam2 {
		t.Fatalf("snapshot %+v, want %s then %s", snapshot, cam1, cam2)
	}
	if !snapshot[1].Conditions[0].Active || snapshot[1].Conditions[0].ChangedAt != t1 {
		t.Errorf("block of %s is %+v, want active since %s", cam2, snapshot[1].Conditions[0], t1)
	}
}

func TestU1_19_01_ConditionsAreSortedByType(t *testing.T) {
	// Arrange: the types in reverse order
	now := time.Now()
	s := newTestStore(&now)
	state := healthy(cam1)
	for i, j := 0, len(state.Conditions)-1; i < j; i, j = i+1, j-1 {
		state.Conditions[i], state.Conditions[j] = state.Conditions[j], state.Conditions[i]
	}

	// Act
	if err := s.Update(state); err != nil {
		t.Fatal(err)
	}

	// Assert
	for i, c := range s.Snapshot()[0].Conditions {
		if c.Type != Types[i] {
			t.Errorf("condition %d is %s, want %s", i, c.Type, Types[i])
		}
	}
}

func TestU1_19_01_OnlyChangedStatesArePublished(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()

	// Act: a new camera, the same state again as a heartbeat, then a change
	_ = s.Update(healthy(cam1))
	_ = s.Update(healthy(cam1))
	_ = s.Update(blocked(cam1))

	// Assert
	got := received(changes)
	if len(got) != 2 {
		t.Fatalf("got %d states, want 2 (new camera and the change)", len(got))
	}
	if got[0].Conditions[0].Active || !got[1].Conditions[0].Active {
		t.Errorf("published %+v, want healthy then blocked", got)
	}
}

func TestU1_19_01_InvalidStatesAreRejected(t *testing.T) {
	duplicate := healthy(cam1)
	duplicate.Conditions = append(duplicate.Conditions, Condition{Type: TypeBlur, ChangedAt: t0})
	unknown := healthy(cam1)
	unknown.Conditions[0].Type = "Block"
	badTime := healthy(cam1)
	badTime.Conditions[0].ChangedAt = "1795013351114"
	notUTC := healthy(cam1)
	notUTC.Conditions[0].ChangedAt = "2026-11-18T15:49:11.114+01:00"
	missing := healthy(cam1)
	missing.Conditions = missing.Conditions[:len(Types)-1]

	tests := []struct {
		name  string
		state State
	}{
		{"no camera", State{Available: true}},
		{"type twice", duplicate},
		{"unknown type", unknown},
		{"time not RFC 3339", badTime},
		{"time not in UTC", notUTC},
		{"a type missing", missing},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			now := time.Now()
			s := newTestStore(&now)

			// Act
			err := s.Update(tt.state)

			// Assert
			if !errors.Is(err, ErrInvalidState) {
				t.Errorf("error %v, want ErrInvalidState", err)
			}
			if len(s.Snapshot()) != 0 {
				t.Errorf("an invalid state was stored")
			}
		})
	}
}

func TestU1_19_03_UnavailableStateHasNoConditions(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	state := healthy(cam1)
	state.Available = false

	// Act
	if err := s.Update(state); err != nil {
		t.Fatal(err)
	}

	// Assert
	got := s.Snapshot()[0]
	if got.Available || len(got.Conditions) != 0 {
		t.Errorf("state %+v, want unavailable without conditions", got)
	}
}

func TestU1_19_03_CameraNotHeardFromBecomesUnavailable(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	_ = s.Update(blocked(cam1))
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()

	// Act: just before and at the stale time, then once more after it
	now = now.Add(DefaultStaleAfter - time.Millisecond)
	s.ExpireStale()
	before := received(changes)
	now = now.Add(time.Millisecond)
	s.ExpireStale()
	s.ExpireStale()
	after := received(changes)

	// Assert
	if len(before) != 0 {
		t.Errorf("expired before the stale time: %+v", before)
	}
	if len(after) != 1 || after[0].Available || after[0].CameraID != cam1 {
		t.Fatalf("published %+v, want one unavailable state for %s", after, cam1)
	}
	if s.Snapshot()[0].Available {
		t.Errorf("snapshot still available after the stale time")
	}
}

func TestU1_19_03_HeartbeatKeepsCameraAvailable(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	_ = s.Update(healthy(cam1))

	// Act: the same state every 10 seconds for a minute
	for range 6 {
		now = now.Add(10 * time.Second)
		_ = s.Update(healthy(cam1))
		s.ExpireStale()
	}

	// Assert
	if !s.Snapshot()[0].Available {
		t.Errorf("camera became unavailable although it was heard from")
	}
}

func TestU1_19_01_SlowSubscriberDoesNotBlockUpdates(t *testing.T) {
	// Arrange: a subscriber that never reads
	now := time.Now()
	s := newTestStore(&now)
	_, unsubscribe := s.Subscribe()
	defer unsubscribe()

	// Act: more changes than the buffer holds
	done := make(chan struct{})
	go func() {
		for i := range subscriberBuffer * 2 {
			if i%2 == 0 {
				_ = s.Update(healthy(cam1))
			} else {
				_ = s.Update(blocked(cam1))
			}
		}
		close(done)
	}()

	// Assert
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Update blocked on a full subscriber")
	}
}

func TestU1_19_01_UnsubscribedChannelGetsNoStates(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	changes, unsubscribe := s.Subscribe()

	// Act
	unsubscribe()
	unsubscribe()
	_ = s.Update(healthy(cam1))

	// Assert
	if got := received(changes); len(got) != 0 {
		t.Errorf("got %+v after unsubscribing", got)
	}
}

func TestU1_19_01_PublishedStateIsACopy(t *testing.T) {
	// Arrange
	now := time.Now()
	s := newTestStore(&now)
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()
	_ = s.Update(healthy(cam1))

	// Act: a subscriber changes what it got
	got := received(changes)
	got[0].Conditions[0].Active = true

	// Assert
	if s.Snapshot()[0].Conditions[0].Active {
		t.Errorf("a subscriber changed the stored state")
	}
}

func TestU1_19_01_LaggingSubscriberIsEndedNotLeftStale(t *testing.T) {
	// Arrange: a subscriber that does not read while more changes arrive than
	// its buffer holds
	now := time.Now()
	s := newTestStore(&now)
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()

	// Act
	for i := range subscriberBuffer + 2 {
		if i%2 == 0 {
			_ = s.Update(blocked(cam1))
		} else {
			_ = s.Update(healthy(cam1))
		}
	}
	got, closed := drain(changes)

	// Assert: the buffered states arrive, then the channel is closed instead
	// of the subscriber silently missing the latest state
	if !closed {
		t.Fatal("the lagging subscription was not ended")
	}
	if got != subscriberBuffer {
		t.Errorf("got %d states before the end, want %d", got, subscriberBuffer)
	}
	_ = s.Update(blocked(cam1))
	if _, open := <-changes; open {
		t.Error("an ended subscription received a state")
	}
}

func TestU1_19_01_NewSubscriberAfterEndGetsLatestState(t *testing.T) {
	// Arrange: a lagging subscriber is ended, and the last state is blocked
	now := time.Now()
	s := newTestStore(&now)
	changes, unsubscribe := s.Subscribe()
	defer unsubscribe()
	for i := range subscriberBuffer + 1 {
		if i%2 == 0 {
			_ = s.Update(healthy(cam1))
		} else {
			_ = s.Update(blocked(cam1))
		}
	}
	_ = s.Update(blocked(cam1))
	if _, closed := drain(changes); !closed {
		t.Fatal("the lagging subscription was not ended")
	}

	// Act: subscribe again, as Part 3 does
	_, again := s.Subscribe()
	defer again()
	snapshot := s.Snapshot()

	// Assert
	if len(snapshot) != 1 || !snapshot[0].Conditions[0].Active {
		t.Errorf("snapshot %+v, want %s blocked", snapshot, cam1)
	}
}

// drain reads ch until it is closed or nothing arrives for a second, and
// returns how many states it read and whether ch was closed.
func drain(ch <-chan State) (int, bool) {
	n := 0
	for {
		select {
		case _, open := <-ch:
			if !open {
				return n, true
			}
			n++
		case <-time.After(time.Second):
			return n, false
		}
	}
}
