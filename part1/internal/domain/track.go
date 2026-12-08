// Package domain defines the core business entities for Part 1.
// These structs mirror the protobuf messages but are kept separate so
// the domain layer has no dependency on the wire format.
package domain

// Detection represents a single object detected in a camera frame.
type Detection struct {
	ObjectTrackID     string
	ClassType         string
	ClassScore        float32
	BoundingBoxTop    float32
	BoundingBoxBottom float32
	BoundingBoxLeft   float32
	BoundingBoxRight  float32
	CarriesBag        bool
}

// ClassHuman is the camera's class type for a person.
const ClassHuman = "Human"

// ClassUnknown is the class type ingestion sends for a detection that the
// camera has not classified.
const ClassUnknown = "unknown"

// TrackEvent represents a specific event for a track, e.g. TrackEnded.
type TrackEvent struct {
	ObjectTrackID string
	EventType     string
}

// TrackObservation represents a batch of detections from one camera channel.
// Cameras share channel IDs, so CameraID says which camera it came from. It
// is empty when the sender did not set it.
type TrackObservation struct {
	CameraID    string
	ChannelID   string
	Timestamp   string
	Detections  []Detection
	TrackEvents []TrackEvent
}

// MotionState is what Part 1 knows about whether a track is moving.
type MotionState int

const (
	// MotionUnknown is the state of a new track until it has been seen still
	// or moving for long enough. It is the zero value.
	MotionUnknown MotionState = iota
	// MotionStationary is a track that has been seen still.
	MotionStationary
	// MotionMoving is a track that has been seen moving.
	MotionMoving
)

// TrackState holds the running calculation for an active track.
type TrackState struct {
	CameraID  string
	ChannelID string
	TrackID   string
	// ObjectType is the latest known class, or the first frame's class until
	// the camera has classified the track.
	ObjectType       string
	StartTime        string
	LastSeen         string
	StartX           float64
	StartY           float64
	CurrentX         float64
	CurrentY         float64
	ObservationCount int
	TotalDistance    float64
	MaxSpeed         float64

	// LastDetection is the most recent detection of the track, as reported
	// by the camera. Its bounding box is the final position when the track ends.
	LastDetection Detection

	// Motion is the track's motion state. A new track is unknown, so it can
	// emit motion_start only after it has been seen still and motion_stop
	// only after it has been seen moving.
	Motion MotionState
	// MotionCandidate is the state that the current run of frames points to,
	// or MotionUnknown when there is no run. MotionCandidateSince is the
	// camera time of the run's first frame. The speed and detection of that
	// frame are kept for the event payload.
	MotionCandidate          MotionState
	MotionData               MotionStateData
	MotionCandidateSince     string
	MotionCandidateSpeed     float64
	MotionCandidateDetection Detection

	// PostureSamples are the human's aspect ratios within the posture
	// window, oldest first. PostureChange is the direction of the last
	// posture_change while the change is still going on, so that one change
	// gives one event.
	PostureSamples []PostureSample
	PostureChange  PostureChange

	// InsideZones holds the IDs of the zones the track's ground point is in,
	// each of which has had its entered_zone event, and for each the class
	// the track was counted as in zone_object_count when it entered. The
	// count it leaves is that class, also if the camera has changed the
	// track's class since.
	InsideZones map[string]string
	// LineSides holds, per line ID, the side of the line the track's ground
	// point was last on.
	LineSides map[string]LineSide
}

// TrackFeature represents the finalized features of a track.
type TrackFeature struct {
	CameraID          string
	ChannelID         string
	TrackID           string
	ObjectType        string
	StartTime         string
	EndTime           string
	Duration          float64
	ObservationCount  int
	StartX            float64
	StartY            float64
	EndX              float64
	EndY              float64
	AverageImageSpeed float64
	MaximumImageSpeed float64
}

// EventRecord represents a specific event for the database.
type EventRecord struct {
	EventID    string
	CameraID   string
	ChannelID  string
	TrackID    string
	ObjectType string
	EventType  string
	Timestamp  string

	// Detection is the detection the event refers to, as reported by the
	// camera: the first detection for track_started and the last for
	// track_ended.
	Detection *Detection
	// Velocity is the object's image speed in normalised units per second
	// when the event was triggered. motion_start sets the speed between two
	// frames, acceleration_of_object the path length per second over the
	// latest window, and velocity_of_object the highest such speed in its
	// episode.
	Velocity        *float64
	VelocityX       *float64
	VelocityY       *float64
	InitialVelocity *float64
	Acceleration    *float64
	DirectionChange *float64
	// TotalDirectionChange is the angle in degrees between the direction
	// before a turn and after it. Only sharp_turn sets it, in an update
	// written when the turn ends, after the event itself.
	TotalDirectionChange *float64
	MeasurementInterval  *float64
	LateralAcceleration  *float64
	LateralJerk          *float64
	// PickupPosition is where the bag was confirmed. Only bag_picked_up sets it.
	PickupPosition *Position
	// DetachmentPosition is where the camera last reported the bag, and
	// CurrentHumanPosition is where the person is. Only bag_left sets them.
	DetachmentPosition   *Position
	CurrentHumanPosition *Position
	// DetachmentDetection is the detection where the camera last reported the
	// bag, the frame of DetachmentPosition, so that the event can be placed in
	// a zone by that frame's ground point. Only bag_left sets it.
	DetachmentDetection *Detection
	// DetachmentTime is when the camera last reported the bag, in camera time.
	// Timestamp is later, when the rule fired. Only bag_left sets it.
	DetachmentTime string
	// OtherTrackID and OtherObjectType are the second track of a pair, and
	// Position and OtherPosition are the centres of both tracks' bounding
	// boxes. Distance is the distance between those centres, in normalised
	// image units. Only near_other_track sets them, except that
	// velocity_of_object sets Position to the centre where its top speed
	// was reached, and entered_zone and exited_zone to the ground point,
	// the bottom centre of the box, where the track crossed the zone's edge.
	OtherTrackID    string
	OtherObjectType string
	Position        *Position
	OtherPosition   *Position
	Distance        *float64
	// AspectRatio and AspectRatioBefore are the bounding box's height divided
	// by its width, in normalised image units, after and before a posture
	// change, and DetectionBefore is the detection before it. Detection is
	// the one after. Only posture_change sets them, and it also sets
	// Position to the centre of the box after the change.
	AspectRatio       *float64
	AspectRatioBefore *float64
	DetectionBefore   *Detection
	// ZoneID is the zone that was entered or left, or whose count changed.
	// Only entered_zone, exited_zone and zone_object_count set it.
	ZoneID string
	// ObjectCount is the new number of objects of ObjectType in the zone.
	// Only zone_object_count sets it, which has no TrackID or Detection,
	// since it describes the zone and not one track.
	ObjectCount *int64
	// Reason says why a zone_object_count was written when it is not a
	// frame: ReasonStreamLost when the camera channel stopped sending and
	// its tracks were ended. Empty otherwise.
	Reason string
	// LineID is the line that was crossed and Direction the side it was
	// crossed from and to, DirectionAToB or DirectionBToA. Only
	// line_crossed sets them, and it also sets Position to the point where
	// the track's ground point crossed the line.
	LineID    string
	Direction string
	// AudioSource, SoundLevelDBA, SoundDuration and ReachedMaxLength describe
	// a sound above the camera's sound pressure level threshold. Only
	// unusual_sound_level sets them; it has no channel, track or detection,
	// since it describes the camera's audio input. SoundLevelDBA is nil when
	// the camera reported no level before the sound reached the maximum
	// length.
	AudioSource      string
	SoundLevelDBA    *float64
	SoundDuration    *float64
	ReachedMaxLength *bool
}

// ReasonStreamLost is the Reason of a zone_object_count written because the
// camera channel sent nothing for a while, so its tracks were ended without
// being seen to leave. Part 2 does not read such a drop as a crowd leaving.
const ReasonStreamLost = "stream_lost"

// Position is a point in normalised image coordinates, such as a
// bounding-box centre.
type Position struct {
	X float64
	Y float64
}

// SoundLevel is one sound above the upper threshold of a camera's Sound
// Pressure Level detection, as ingestion reports it (T1-20). StartedAt is
// the camera time it first went above the threshold, RFC 3339 in UTC.
// MaxLevelDBA is nil when the camera reported no level before the sound
// reached the maximum length.
type SoundLevel struct {
	CameraID         string
	AudioSource      string
	StartedAt        string
	DurationSeconds  float64
	MaxLevelDBA      *float64
	ReachedMaxLength bool
}
