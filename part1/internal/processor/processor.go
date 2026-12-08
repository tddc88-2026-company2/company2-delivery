// Package processor contains the processing logic between gRPC reception
// and repository persistence.
package processor

import (
	"context"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/repository"
)

// MotionConfig holds the thresholds for motion and proximity events.
type MotionConfig struct {
	// Existing motion_start / motion_stop configuration.
	StartMinSpeed float64
	StartDuration time.Duration
	StopMaxSpeed  float64
	StopDuration  time.Duration

	// Acceleration and direction-change configuration.
	// SpeedUpThreshold is the limit for speeding up, measured from the
	// feet over two AccelerationWindow, and BrakingThreshold the limit for
	// braking, measured from the box centre over two Window.
	SpeedUpThreshold      float64
	BrakingThreshold      float64
	AccelerationWindow    time.Duration
	DirectionThresholdDeg float64
	MinDirectionSpeed     float64
	Window                time.Duration
	// VelocityThreshold is the windowed speed at or above which a velocity
	// episode starts, and VelocityEndDuration how long the speed must stay
	// below it before the episode ends and velocity_of_object is
	// written.
	VelocityThreshold   float64
	VelocityEndDuration time.Duration
	// MicroEventClasses lists the lower-case object classes that may emit
	// micro events. Empty means every class.
	MicroEventClasses map[string]bool
	// ProximityDistance is D_prox: the distance between two tracks' centres,
	// in normalised image units, below which near_other_track is emitted.
	ProximityDistance float64
	// ProximityClasses lists the lower-case object classes that are compared
	// for near_other_track. Empty means every class.
	ProximityClasses map[string]bool
	// PostureRatioThreshold is the change in a human's bounding-box aspect
	// ratio, height divided by width in normalised image units, above which
	// posture_change is emitted, and PostureWindow the time within which the
	// change must happen.
	PostureRatioThreshold float64
	PostureWindow         time.Duration
	// LostTrackTimeout is how long a track can go without a detection, in
	// camera time, before it is lost and ends.
	LostTrackTimeout time.Duration
}

// allowsMicroEvent reports whether objects of this class may emit micro events.
func (c MotionConfig) allowsMicroEvent(objectType string) bool {
	if len(c.MicroEventClasses) == 0 {
		return true
	}
	return c.MicroEventClasses[strings.ToLower(objectType)]
}

// allowsProximity reports whether tracks of this class are compared for
// near_other_track.
func (c MotionConfig) allowsProximity(objectType string) bool {
	if len(c.ProximityClasses) == 0 {
		return true
	}
	return c.ProximityClasses[strings.ToLower(objectType)]
}

// trackKey identifies a track across cameras. Each camera numbers its own
// tracks and cameras share channel IDs, so a track ID alone is not unique.
type trackKey struct {
	camera, channel, track string
}

// keyOf returns the key of the track with trackID in obs.
func keyOf(obs domain.TrackObservation, trackID string) trackKey {
	return trackKey{camera: obs.CameraID, channel: obs.ChannelID, track: trackID}
}

// key returns the key of the track that state holds.
func key(state *domain.TrackState) trackKey {
	return trackKey{camera: state.CameraID, channel: state.ChannelID, track: state.TrackID}
}

// sameSource reports whether obs comes from the camera and channel of k.
func (k trackKey) sameSource(obs domain.TrackObservation) bool {
	return k.camera == obs.CameraID && k.channel == obs.ChannelID
}

// Processor handles incoming TrackObservations.
type Processor struct {
	repo   repository.TrackRepository
	logger *zap.Logger
	motion MotionConfig

	mu     sync.Mutex
	tracks map[trackKey]*domain.TrackState
	bags   map[trackKey]*bagState
	// nearPairs holds the pairs of tracks that are within ProximityDistance
	// and have had their near_other_track event.
	nearPairs map[trackPair]bool
	// zones gives the configured zones for entered_zone and exited_zone,
	// or is nil when no zones are configured.
	zones ZoneSource
	// lines gives the configured lines for line_crossed, or is nil when no
	// lines are configured.
	lines LineSource
	// zoneCounts holds the number of objects of each class in each zone for
	// zone_object_count, and changedZoneCounts the counts changed in the
	// frame being handled.
	zoneCounts        map[zoneCountKey]*zoneCount
	changedZoneCounts map[zoneCountKey]bool
	// lastObservation is the camera time of the last observation on each
	// camera channel, to tell a stream outage from a track that has left.
	lastObservation map[channelKey]time.Time
	// lastArrival is the wall-clock time Part 1 last received an observation
	// on each camera channel, for EndSilentChannels, and now the clock.
	lastArrival map[channelKey]time.Time
	// awaitingReturn holds the zone counts written as 0 marked
	// domain.ReasonStreamLost, until their channel sends again.
	awaitingReturn map[zoneCountKey]bool
	now            func() time.Time
}

// New creates a Processor with the given repository and motion thresholds.
func New(
	repo repository.TrackRepository,
	logger *zap.Logger,
	motion MotionConfig,
) *Processor {
	return &Processor{
		repo:      repo,
		logger:    logger,
		motion:    motion,
		tracks:    make(map[trackKey]*domain.TrackState),
		bags:      make(map[trackKey]*bagState),
		nearPairs: make(map[trackPair]bool),

		zoneCounts:        make(map[zoneCountKey]*zoneCount),
		changedZoneCounts: make(map[zoneCountKey]bool),
		lastObservation:   make(map[channelKey]time.Time),
		lastArrival:       make(map[channelKey]time.Time),
		awaitingReturn:    make(map[zoneCountKey]bool),
		now:               time.Now,
	}
}

// Handle persists an observation and coordinates track processing.
func (p *Processor) Handle(
	ctx context.Context,
	obs domain.TrackObservation,
) error {
	if err := p.repo.Write(ctx, obs); err != nil {
		p.logger.Error("failed to write raw detections", zap.Error(err))
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	// A channel back after streamLostTimeout before EndSilentChannels found
	// it silent is ended the same way first, so its tracks are not ended as
	// lost in this frame with an unmarked drop in the counts.
	channel := channelKey{camera: obs.CameraID, channel: obs.ChannelID}
	now := p.now()
	if arrived, ok := p.lastArrival[channel]; ok && now.Sub(arrived) >= streamLostTimeout {
		p.endChannelTracks(ctx, channel)
	}
	p.lastArrival[channel] = now
	p.confirmReturnedZoneCounts(channel)

	// End timed-out tracks before updating their state.
	p.endLostTracks(ctx, obs)
	p.expireBagStates(ctx, obs)

	for _, det := range obs.Detections {
		p.processDetection(ctx, obs, det)
	}

	p.processProximity(ctx, obs)
	p.processZones(ctx, obs)
	p.processLines(ctx, obs)
	p.processTrackEvents(ctx, obs)
	// Last, so that the counts include the tracks that ended in this frame,
	// both lost ones and those the camera ended.
	p.emitZoneCounts(ctx, obs.Timestamp, "")

	return nil
}
