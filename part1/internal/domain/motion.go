package domain

import "time"

// MotionSample represents an object's position at a given time.
type MotionSample struct {
	Time time.Time
	X    float64
	Y    float64
	// BoxArea is the bounding box area, used for speed and acceleration stability.
	BoxArea float64
	// BoxHeight is the bounding box height, used for direction stability
	// without rejecting normal width changes when a person turns.
	BoxHeight float64
	// FootY is the bottom of the box, so (X, FootY) is the feet point that
	// speeding up is measured from.
	FootY float64
	// AtTwoEdges is true when the box is within the edge margin of two image
	// edges, also opposite ones such as a box from top to bottom, so that the
	// object may be cut off.
	AtTwoEdges bool
}

// MotionStateData stores the history needed to calculate
// acceleration and direction changes for one object.
// AccelerationSign is +1 or -1 while the threshold is exceeded, else 0.
type MotionStateData struct {
	Samples []MotionSample
	// FootSamples is the longer history, two ACCELERATION_WINDOW_MS, that
	// speeding up is measured over.
	FootSamples      []MotionSample
	AccelerationHigh bool
	AccelerationSign int
	DirectionHigh    bool
	DirectionQuietTo time.Time
	// LastAccelerationSign and AccelerationQuietTo stop one movement from
	// emitting the same acceleration event twice.
	LastAccelerationSign int
	AccelerationQuietTo  time.Time
	// SpeedUpQuietTo holds back speeding up after a speeding-up event, also
	// when braking came in between.
	SpeedUpQuietTo time.Time
	// MetOtherTrackAt is when this track last got a near_other_track event,
	// or zero. A collision merges the two boxes, so for a while after it
	// braking is measured with a looser box-area check.
	MetOtherTrackAt time.Time
	// Velocity is the episode at or above VELOCITY_THRESHOLD in progress.
	Velocity VelocityEpisode
	// Turn follows the direction before a turn and the turn in progress.
	Turn TurnEpisode

	// LastLateralAcceleration and LastLateralTime store the previous frame's
	// lateral acceleration and timestamp to compute lateral jerk: (a_lat - last_a_lat) / dt.
	LastLateralAcceleration float64
	LastLateralTime         time.Time
}

// VelocityEpisode follows one period in which a track moves faster than
// VELOCITY_THRESHOLD, so that velocity_of_object can report its top speed.
type VelocityEpisode struct {
	Active bool
	// PeakSpeed is the highest windowed speed in the episode, reached in the
	// frame described by PeakTimestamp, PeakDetection and PeakPosition.
	// PeakVelocityX and PeakVelocityY are the direction in that window.
	PeakSpeed     float64
	PeakVelocityX float64
	PeakVelocityY float64
	PeakTimestamp string
	PeakDetection Detection
	PeakPosition  Position
	// BelowSince is when the speed last fell below the threshold, or zero
	// while it is at or above it.
	BelowSince time.Time
}

// TurnEpisode follows one turn from the frame that crosses
// DIRECTION_THRESHOLD_DEG until the direction has settled (or the track ends),
// so that sharp_turn is emitted once with total_angular_change and the peak
// lateral_jerk and lateral_acceleration of the whole turn.
type TurnEpisode struct {
	// SettledVelocityX and SettledVelocityY are the direction of the
	// earlier window in the latest frame where both windows agreed, which
	// is the direction before the next turn. HasSettled is false until
	// such a frame, and again after the speed falls below
	// MIN_DIRECTION_SPEED.
	HasSettled       bool
	SettledVelocityX float64
	SettledVelocityY float64

	// Active is true from the triggering frame until the turn ends. Event
	// holds the sharp_turn event to emit when the turn finishes.
	Active bool
	Event  EventRecord
	// StartVelocityX and StartVelocityY are the direction before the turn,
	// and EndVelocityX and EndVelocityY the latest direction during it.
	StartVelocityX float64
	StartVelocityY float64
	EndVelocityX   float64
	EndVelocityY   float64
	// PeakLateralJerk and PeakLateralAcceleration track the highest values
	// observed during the turn.
	PeakLateralJerk         float64
	PeakLateralAcceleration float64
}

// MotionMetrics contains calculated motion values.
// Speeds use normalised image units per second.
// Speed is the path length per second over the latest window and is set
// whenever HasSpeed is, which needs only one window of history.
type MotionMetrics struct {
	Speed    float64
	HasSpeed bool
	// VelocityX and VelocityY are the displacement per second over the same
	// window, set together with Speed. They give the direction; image y
	// grows downwards.
	VelocityX           float64
	VelocityY           float64
	ScalarAcceleration  float64
	DirectionChangeDeg  float64
	LateralAcceleration float64
	LateralJerk         float64
	InitialSpeed        float64
	// InitialVelocityX and InitialVelocityY are the displacement per second
	// over the earlier window, set together with DirectionChangeDeg.
	InitialVelocityX    float64
	InitialVelocityY    float64
	MeasurementInterval float64
	HasAcceleration     bool
	MergedBox           bool
	// FootAcceleration is the change in the feet point's straight-line
	// speed between two ACCELERATION_WINDOW_MS, used for speeding up, and
	// FootSpeed that speed over the latest window. HasFootAcceleration is
	// set when both windows have history.
	FootAcceleration    float64
	FootSpeed           float64
	HasFootAcceleration bool
	// AtTwoEdges is the sample's AtTwoEdges: no acceleration event is emitted.
	AtTwoEdges   bool
	HasDirection bool
	TooSlow      bool
	Time         time.Time
}
