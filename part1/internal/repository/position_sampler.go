package repository

import (
	"math"
	"sync"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

const (
	// positionMinMove is how far an edge of the box must move, in normalised
	// image units, before the box counts as moved. Below it the change is
	// the camera's jitter around a still object.
	positionMinMove = 0.002
	// positionHeartbeat is how often a still track is stored anyway, so that
	// a reader can tell a still object from one that is gone. It is part of
	// the track_positions contract in docs/system/influxdb-schema.md: Part 3
	// assumes it (POSITION_HEARTBEAT_MS) when it marks objects in a video.
	positionHeartbeat = time.Second
	// positionIdleTimeout is how long a track may be unseen before the
	// sampler forgets it.
	positionIdleTimeout = 30 * time.Second
)

// positionKey identifies a track across cameras, like the processor's
// trackKey: cameras share channel IDs and number their own tracks.
type positionKey struct {
	camera, channel, track string
}

// positionSample is the last stored box of a track.
type positionSample struct {
	at  time.Time
	box [4]float32
}

// positionSampler decides which detections are stored as track_positions
// (U3-34-01): at most one per interval per track, and within that only a box
// that has moved, or any box once positionHeartbeat has passed.
type positionSampler struct {
	interval time.Duration

	mu        sync.Mutex
	last      map[positionKey]positionSample
	lastSweep time.Time
}

// newPositionSampler returns a sampler that stores at most hz boxes per
// second per track, or nil when hz is 0, which turns the storing off.
func newPositionSampler(hz float64) *positionSampler {
	if hz <= 0 {
		return nil
	}
	return &positionSampler{
		interval: time.Duration(float64(time.Second) / hz),
		last:     make(map[positionKey]positionSample),
	}
}

// shouldStore reports whether det, seen at ts, is to be stored, and
// remembers it when it is.
func (s *positionSampler) shouldStore(obs domain.TrackObservation, det domain.Detection, ts time.Time) bool {
	if s == nil || det.ObjectTrackID == "" {
		return false
	}
	key := positionKey{camera: obs.CameraID, channel: obs.ChannelID, track: det.ObjectTrackID}
	box := [4]float32{
		det.BoundingBoxTop, det.BoundingBoxBottom,
		det.BoundingBoxLeft, det.BoundingBoxRight,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep(ts)

	prev, seen := s.last[key]
	if seen {
		since := ts.Sub(prev.at)
		// A timestamp before the stored one is a camera clock step or a
		// replay: start over rather than wait for the old time to pass.
		if since >= 0 {
			if since < s.interval {
				return false
			}
			if since < positionHeartbeat && !boxMoved(prev.box, box) {
				return false
			}
		}
	}
	s.last[key] = positionSample{at: ts, box: box}
	return true
}

// sweep forgets the tracks that have not been stored for positionIdleTimeout.
// It runs at most once per timeout, so its cost per frame is one comparison.
func (s *positionSampler) sweep(now time.Time) {
	since := now.Sub(s.lastSweep)
	if since >= 0 && since < positionIdleTimeout {
		return
	}
	s.lastSweep = now
	for key, sample := range s.last {
		idle := now.Sub(sample.at)
		if idle >= positionIdleTimeout || idle < 0 {
			delete(s.last, key)
		}
	}
}

// boxMoved reports whether any edge of the box moved at least positionMinMove.
func boxMoved(a, b [4]float32) bool {
	for i := range a {
		if math.Abs(float64(a[i]-b[i])) >= positionMinMove {
			return true
		}
	}
	return false
}
