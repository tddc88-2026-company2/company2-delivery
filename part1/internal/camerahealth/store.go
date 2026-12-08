// Package camerahealth keeps the latest AXIS Image Health Analytics state of
// each camera, which ingestion sends, and passes every change on to the
// subscribers, Part 3.
//
// Part 1 only forwards the state; it writes nothing to InfluxDB.
package camerahealth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// The image health types, in the order the dashboard shows them.
const (
	TypeBlock         = "block"
	TypeRedirect      = "redirect"
	TypeBlur          = "blur"
	TypeUnderexposure = "underexposure"
	TypeUnsuitability = "unsuitability"
)

// Types lists every image health type.
var Types = []string{TypeBlock, TypeRedirect, TypeBlur, TypeUnderexposure, TypeUnsuitability}

// DefaultStaleAfter is how long Part 1 keeps a camera's state without hearing
// from ingestion. Ingestion sends the state every 10 seconds, so this allows
// two missed messages.
const DefaultStaleAfter = 30 * time.Second

// subscriberBuffer is how many states a subscriber can fall behind. A
// subscriber that falls further behind is ended instead of missing a state,
// since an unchanged state is not sent again; it then subscribes again and
// gets a fresh snapshot.
const subscriberBuffer = 64

// ErrInvalidState is returned for a state Part 1 cannot use.
var ErrInvalidState = errors.New("invalid camera health state")

// Condition is one image health type of a camera.
type Condition struct {
	Type   string
	Active bool
	// ChangedAt is the camera time, RFC 3339 in UTC, of the last change.
	ChangedAt string
}

// State is the image health of one camera. Conditions is empty while
// Available is false.
type State struct {
	CameraID   string
	Available  bool
	Conditions []Condition
}

type entry struct {
	state      State
	receivedAt time.Time
}

// Store holds the latest state of each camera. It is safe for concurrent use.
type Store struct {
	mu          sync.Mutex
	staleAfter  time.Duration
	now         func() time.Time
	cameras     map[string]*entry
	subscribers map[chan State]struct{}
}

// New returns an empty Store that marks a camera unavailable when no state
// has arrived for it within staleAfter.
func New(staleAfter time.Duration) *Store {
	return &Store{
		staleAfter:  staleAfter,
		now:         time.Now,
		cameras:     map[string]*entry{},
		subscribers: map[chan State]struct{}{},
	}
}

// Update stores the state of one camera and passes it to the subscribers if
// it differs from the one stored before. The same state again only shows that
// the camera is still heard from.
func (s *Store) Update(state State) error {
	state, err := normalise(state)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	old, known := s.cameras[state.CameraID]
	s.cameras[state.CameraID] = &entry{state: state, receivedAt: s.now()}
	if !known || !equal(old.state, state) {
		s.publish(state)
	}
	return nil
}

// Snapshot returns the state of every camera, sorted by camera ID.
func (s *Store) Snapshot() []State {
	s.mu.Lock()
	defer s.mu.Unlock()
	states := make([]State, 0, len(s.cameras))
	for _, e := range s.cameras {
		states = append(states, clone(e.state))
	}
	slices.SortFunc(states, func(a, b State) int {
		if a.CameraID < b.CameraID {
			return -1
		}
		if a.CameraID > b.CameraID {
			return 1
		}
		return 0
	})
	return states
}

// Subscribe returns a channel that receives every changed state, and a
// function that ends the subscription. Call Snapshot after Subscribe to get
// the states from before, so that no change falls between the two. The
// channel is closed when the subscriber falls more than subscriberBuffer
// states behind; the subscriber must then subscribe again.
func (s *Store) Subscribe() (<-chan State, func()) {
	ch := make(chan State, subscriberBuffer)
	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.subscribers, ch)
			s.mu.Unlock()
		})
	}
}

// ExpireStale marks every camera that has not been heard from within the
// stale time as unavailable, and passes that on to the subscribers.
func (s *Store) ExpireStale() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, e := range s.cameras {
		if !e.state.Available || now.Sub(e.receivedAt) < s.staleAfter {
			continue
		}
		e.state = State{CameraID: id}
		s.publish(e.state)
	}
}

// Run calls ExpireStale every interval until ctx is done.
func (s *Store) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.ExpireStale()
		}
	}
}

// publish sends state to every subscriber without waiting; s.mu must be held.
// A subscriber whose buffer is full would miss this state for good, so its
// subscription is ended and its channel closed instead.
func (s *Store) publish(state State) {
	for ch := range s.subscribers {
		select {
		case ch <- clone(state):
		default:
			delete(s.subscribers, ch)
			close(ch)
		}
	}
}

// normalise checks state and returns it with the conditions in the order of
// Types. An unavailable state keeps no conditions.
func normalise(state State) (State, error) {
	if state.CameraID == "" {
		return State{}, fmt.Errorf("%w: camera_id is empty", ErrInvalidState)
	}
	if !state.Available {
		return State{CameraID: state.CameraID}, nil
	}
	byType := map[string]Condition{}
	for _, c := range state.Conditions {
		if err := checkCondition(c, byType); err != nil {
			return State{}, err
		}
		byType[c.Type] = c
	}
	// The contract has one entry per type, so a state without one of them is
	// not known in full.
	conditions := make([]Condition, 0, len(Types))
	for _, t := range Types {
		c, ok := byType[t]
		if !ok {
			return State{}, fmt.Errorf("%w: type %q missing", ErrInvalidState, t)
		}
		conditions = append(conditions, c)
	}
	return State{CameraID: state.CameraID, Available: true, Conditions: conditions}, nil
}

// checkCondition checks one condition of an available state against the
// conditions before it.
func checkCondition(c Condition, seen map[string]Condition) error {
	if !slices.Contains(Types, c.Type) {
		return fmt.Errorf("%w: unknown type %q", ErrInvalidState, c.Type)
	}
	if _, dup := seen[c.Type]; dup {
		return fmt.Errorf("%w: type %q given twice", ErrInvalidState, c.Type)
	}
	changed, err := time.Parse(time.RFC3339Nano, c.ChangedAt)
	if err != nil {
		return fmt.Errorf("%w: changed_at %q of %s is not RFC 3339", ErrInvalidState, c.ChangedAt, c.Type)
	}
	if _, offset := changed.Zone(); offset != 0 {
		return fmt.Errorf("%w: changed_at %q of %s is not in UTC", ErrInvalidState, c.ChangedAt, c.Type)
	}
	return nil
}

// KnownType reports whether t is one of Types.
func KnownType(t string) bool {
	return slices.Contains(Types, t)
}

func equal(a, b State) bool {
	return a.CameraID == b.CameraID && a.Available == b.Available && slices.Equal(a.Conditions, b.Conditions)
}

func clone(state State) State {
	state.Conditions = slices.Clone(state.Conditions)
	return state
}
