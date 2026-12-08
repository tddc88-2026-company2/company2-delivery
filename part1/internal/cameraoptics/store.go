// Package cameraoptics keeps the zoom and focus Part 3 wants for each camera
// and the zoom and focus each camera actually has, and passes changes on
// (T1-21, AD-18).
//
// Part 3 cannot connect to cameras and Part 1 cannot connect to the edge, so
// Part 1 is the meeting point: Part 3 replaces the desired optics of every
// camera, ingestion follows them for its cameras and applies them, and
// ingestion's reports of the actual optics go to Part 3. Part 1 keeps both in
// memory only and writes nothing to InfluxDB.
package cameraoptics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
)

// DefaultStaleAfter is how long Part 1 keeps a camera's actual optics without
// hearing from ingestion. Ingestion reports them every 10 seconds, so this
// allows two missed reports.
const DefaultStaleAfter = 30 * time.Second

// subscriberBuffer is how many changes a subscriber can fall behind. A
// subscriber that falls further behind is ended instead of missing one, since
// an unchanged value is not sent again; it then subscribes again and gets a
// fresh snapshot.
const subscriberBuffer = 64

// ErrInvalid is returned for desired or actual optics Part 1 cannot use.
var ErrInvalid = errors.New("invalid camera optics")

// Focus actions, with the numbers of the FocusRequest enum in both contracts.
const (
	FocusRequestNone      int32 = 0
	FocusRequestAutofocus int32 = 1
	FocusRequestReset     int32 = 2
)

// Desired is the zoom and focus Part 3 wants for one camera.
type Desired struct {
	CameraID string
	// Magnification is nil when the zoom has not been set from the dashboard.
	Magnification *float64
	// FocusPosition, 0 (near) to 1 (far), is nil when the focus is left to
	// the camera's autofocus.
	FocusPosition *float64
	// FocusRequestID grows with every focus action; FocusRequest is the
	// latest one.
	FocusRequestID int64
	FocusRequest   int32
	// CameraVersion is this camera's own version from Part 3, the Unix
	// milliseconds of its latest change; 0 when Part 3 does not send it. It
	// grows also when the same value is set again, so a value retried after a
	// failed change is passed on (U1-21-11).
	CameraVersion int64
	// Version is the version of the configuration this came with.
	Version int64
}

// Actual is the zoom and focus one camera reports through ingestion.
// sameActual compares the fields with ==, except ObservedAt and the value
// pointers, which withoutValues clears. A new pointer or time.Time field
// must also be cleared there and compared by value, or every reading would
// look like a change.
type Actual struct {
	CameraID         string
	Available        bool
	ZoomSupported    bool
	Magnification    *float64
	MaxMagnification *float64
	FocusPosition    *float64
	ZoomMoving       bool
	FocusMoving      bool
	AppliedVersion   int64
	DoneFocusRequest int64
	Error            string
	// ObservedAt is when ingestion read the values, RFC 3339 in UTC. It is
	// not compared: the same values read again are not a change.
	ObservedAt string
}

type actualEntry struct {
	actual     Actual
	receivedAt time.Time
}

// Store holds the desired and actual optics of each camera. It is safe for
// concurrent use.
type Store struct {
	mu         sync.Mutex
	staleAfter time.Duration
	now        func() time.Time

	hasDesired bool
	version    int64
	desired    map[string]Desired
	actual     map[string]*actualEntry

	desiredSubs map[chan Desired]struct{}
	actualSubs  map[chan Actual]struct{}
}

// New returns an empty Store that marks a camera's actual optics unavailable
// when no report has arrived for it within staleAfter.
func New(staleAfter time.Duration) *Store {
	return &Store{
		staleAfter:  staleAfter,
		now:         time.Now,
		desired:     map[string]Desired{},
		actual:      map[string]*actualEntry{},
		desiredSubs: map[chan Desired]struct{}{},
		actualSubs:  map[chan Actual]struct{}{},
	}
}

// ReplaceDesired replaces the desired optics of every camera and returns the
// version Part 1 now holds. The first configuration is taken whatever its
// version; after that one with a lower version is ignored, as for zones
// (AD-13). Each camera whose desired optics or own version changed is passed
// to the subscribers. A configuration with an invalid camera is rejected as a
// whole.
func (s *Store) ReplaceDesired(cameras []Desired, version int64) (int64, error) {
	next := make(map[string]Desired, len(cameras))
	for _, d := range cameras {
		if err := checkDesired(d); err != nil {
			return 0, err
		}
		if _, dup := next[d.CameraID]; dup {
			return 0, fmt.Errorf("%w: camera %q given twice", ErrInvalid, d.CameraID)
		}
		d.Version = version
		next[d.CameraID] = d
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasDesired && version < s.version {
		return s.version, nil
	}
	old := s.desired
	s.hasDesired = true
	s.version = version
	s.desired = next
	for id, d := range next {
		if prev, ok := old[id]; !ok || !sameDesired(prev, d) {
			publish(s.desiredSubs, d)
		}
	}
	return version, nil
}

// DesiredFor returns the desired optics of the given cameras that Part 1
// holds, in the order given.
func (s *Store) DesiredFor(cameraIDs []string) []Desired {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Desired, 0, len(cameraIDs))
	for _, id := range cameraIDs {
		if d, ok := s.desired[id]; ok {
			out = append(out, cloneDesired(d))
		}
	}
	return out
}

// SubscribeDesired returns a channel that receives each camera's changed
// desired optics, and a function that ends the subscription. Call DesiredFor
// after it, so that no change falls between the two. The channel is closed
// when the subscriber falls behind; it must then subscribe again.
func (s *Store) SubscribeDesired() (<-chan Desired, func()) {
	return subscribe(&s.mu, s.desiredSubs)
}

// UpdateActual stores the actual optics of one camera and passes them to the
// subscribers if they differ from the ones stored before.
func (s *Store) UpdateActual(a Actual) error {
	a, err := normaliseActual(a)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, known := s.actual[a.CameraID]
	s.actual[a.CameraID] = &actualEntry{actual: a, receivedAt: s.now()}
	if !known || !sameActual(old.actual, a) {
		publish(s.actualSubs, a)
	}
	return nil
}

// ActualSnapshot returns the actual optics of every camera, sorted by camera
// ID.
func (s *Store) ActualSnapshot() []Actual {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Actual, 0, len(s.actual))
	for _, e := range s.actual {
		out = append(out, cloneActual(e.actual))
	}
	slices.SortFunc(out, func(a, b Actual) int { return strings.Compare(a.CameraID, b.CameraID) })
	return out
}

// SubscribeActual returns a channel that receives each camera's changed
// actual optics, and a function that ends the subscription. Call
// ActualSnapshot after it, so that no change falls between the two.
func (s *Store) SubscribeActual() (<-chan Actual, func()) {
	return subscribe(&s.mu, s.actualSubs)
}

// ExpireStale marks every camera not heard from within the stale time as
// unavailable, and passes that on to the subscribers.
func (s *Store) ExpireStale() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, e := range s.actual {
		if !e.actual.Available || now.Sub(e.receivedAt) < s.staleAfter {
			continue
		}
		e.actual = Actual{CameraID: id}
		publish(s.actualSubs, e.actual)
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

func subscribe[T any](mu *sync.Mutex, subs map[chan T]struct{}) (<-chan T, func()) {
	ch := make(chan T, subscriberBuffer)
	mu.Lock()
	subs[ch] = struct{}{}
	mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			mu.Lock()
			delete(subs, ch)
			mu.Unlock()
		})
	}
}

// publish sends v to every subscriber without waiting; the store's mutex
// must be held. A subscriber whose buffer is full would miss v for good, so
// its subscription is ended and its channel closed instead.
func publish[T any](subs map[chan T]struct{}, v T) {
	for ch := range subs {
		select {
		case ch <- v:
		default:
			delete(subs, ch)
			close(ch)
		}
	}
}

func checkDesired(d Desired) error {
	if d.CameraID == "" {
		return fmt.Errorf("%w: camera_id is empty", ErrInvalid)
	}
	if outside(d.Magnification, 1, math.Inf(1)) {
		return fmt.Errorf("%w: magnification %v of %s is below 1", ErrInvalid, *d.Magnification, d.CameraID)
	}
	if outside(d.FocusPosition, 0, 1) {
		return fmt.Errorf("%w: focus_position %v of %s is not 0 to 1", ErrInvalid, *d.FocusPosition, d.CameraID)
	}
	if d.FocusRequestID < 0 {
		return fmt.Errorf("%w: focus_request_id of %s is negative", ErrInvalid, d.CameraID)
	}
	if d.CameraVersion < 0 {
		return fmt.Errorf("%w: version of %s is negative", ErrInvalid, d.CameraID)
	}
	if d.FocusRequest < FocusRequestNone || d.FocusRequest > FocusRequestReset {
		return fmt.Errorf("%w: unknown focus_request %d of %s", ErrInvalid, d.FocusRequest, d.CameraID)
	}
	return nil
}

// normaliseActual checks a and drops the values of an unavailable camera.
func normaliseActual(a Actual) (Actual, error) {
	if a.CameraID == "" {
		return Actual{}, fmt.Errorf("%w: camera_id is empty", ErrInvalid)
	}
	if !a.Available {
		return Actual{CameraID: a.CameraID, ObservedAt: a.ObservedAt, Error: a.Error}, nil
	}
	for name, v := range map[string]*float64{
		"magnification":     a.Magnification,
		"max_magnification": a.MaxMagnification,
		"focus_position":    a.FocusPosition,
	} {
		if v != nil && !finite(*v) {
			return Actual{}, fmt.Errorf("%w: %s of %s is not a number", ErrInvalid, name, a.CameraID)
		}
	}
	return a, nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// outside reports whether v is set and is not a finite number from lo to
// hi. A nil v is not outside: the value is left to the camera.
func outside(v *float64, lo, hi float64) bool {
	return v != nil && (!finite(*v) || *v < lo || *v > hi)
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sameDesired reports whether b needs nothing passed on after a. The
// configuration's Version is not compared, since it grows with a change to any
// camera; the camera's own CameraVersion is.
func sameDesired(a, b Desired) bool {
	return a.CameraID == b.CameraID && sameFloat(a.Magnification, b.Magnification) &&
		sameFloat(a.FocusPosition, b.FocusPosition) && a.FocusRequestID == b.FocusRequestID &&
		a.FocusRequest == b.FocusRequest && a.CameraVersion == b.CameraVersion
}

// sameActual reports whether a and b report the same optics. ObservedAt is
// not compared, and the zoom and focus values are compared by value.
func sameActual(a, b Actual) bool {
	return withoutValues(a) == withoutValues(b) &&
		sameFloat(a.Magnification, b.Magnification) &&
		sameFloat(a.MaxMagnification, b.MaxMagnification) &&
		sameFloat(a.FocusPosition, b.FocusPosition)
}

// withoutValues returns a without ObservedAt and the zoom and focus
// pointers, so that the other fields can be compared with ==.
func withoutValues(a Actual) Actual {
	a.Magnification, a.MaxMagnification, a.FocusPosition = nil, nil, nil
	a.ObservedAt = ""
	return a
}

func cloneFloat(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func cloneDesired(d Desired) Desired {
	d.Magnification = cloneFloat(d.Magnification)
	d.FocusPosition = cloneFloat(d.FocusPosition)
	return d
}

func cloneActual(a Actual) Actual {
	a.Magnification = cloneFloat(a.Magnification)
	a.MaxMagnification = cloneFloat(a.MaxMagnification)
	a.FocusPosition = cloneFloat(a.FocusPosition)
	return a
}
