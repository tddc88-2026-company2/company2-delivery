// Package repository provides the InfluxDB read repository for Part 2.
package repository

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	influxdb2 "github.com/influxdata/influxdb-client-go/v2"
	"github.com/influxdata/influxdb-client-go/v2/api"
	"go.uber.org/zap"
)

// TrackDuration represents a parsed duration record from InfluxDB.
type TrackDuration struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID   string
	ChannelID  string
	ObjectType string
	TrackID    string
	Duration   float64
	Time       time.Time
}

// TrackAcceleration is one acceleration_of_object event. Acceleration is the
// signed value from Part 1, in normalised image units per second squared.
// EventID is Part 1's own ID for the event; empty when the event has none.
// Speed, ClassScore and BoundingBox are nil when the event lacks the field.
type TrackAcceleration struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID     string
	ChannelID    string
	ObjectType   string
	TrackID      string
	Acceleration float64
	Time         time.Time
	// EventID is Part 1's own ID for the event; empty when the event has none.
	EventID string
	// Speed, ClassScore and BoundingBox are nil when the event lacks the field.
	Speed       *float64
	ClassScore  *float64
	BoundingBox *BoundingBox
}

// Position is a point in normalised image coordinates [0, 1].
type Position struct {
	X float64
	Y float64
}

// BoundingBox is an object's bounding box in normalised image coordinates [0, 1].
type BoundingBox struct {
	Top    float64
	Bottom float64
	Left   float64
	Right  float64
}

// TrackVelocity is one velocity_of_object micro-event from Part 1.
// Velocity is the peak speed of the movement episode in normalised image units/s.
// Optional fields (VelocityX, VelocityY, Position, ClassScore, BoundingBox) are
// nil when omitted or non-finite.
type TrackVelocity struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID    string
	ChannelID   string
	ObjectType  string
	TrackID     string
	EventID     string
	Velocity    float64
	VelocityX   *float64
	VelocityY   *float64
	Position    *Position
	ClassScore  *float64
	BoundingBox *BoundingBox
	Time        time.Time
}

// TrackSharpTurn is one sharp_turn event read from track_events.
type TrackSharpTurn struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID            string
	EventID             string
	ChannelID           string
	ObjectType          string
	TrackID             string
	AngularChange       float64
	TotalAngularChange  *float64
	LateralAcceleration *float64
	LateralJerk         float64
	BoundingBox         *BoundingBox
	Time                time.Time
}

// BagPickup is one Part 1 bag_picked_up event read from InfluxDB.
type BagPickup struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID   string
	ChannelID  string
	ObjectType string
	TrackID    string
	X, Y       float64 // pickup position: bounding-box centre, normalised [0, 1]
	// BoundingBox is the box of the frame that confirmed the bag, the frame of
	// X, Y. Its ground point places the event in a zone. Nil when absent.
	BoundingBox *BoundingBox
	Time        time.Time
}

// BagLeft is one Part 1 bag_left event read from InfluxDB. Positions are
// bounding-box centres, normalised [0, 1].
type BagLeft struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID         string
	ChannelID        string
	ObjectType       string
	TrackID          string // the last known owner's human track
	EventID          string // Part 1's bag_left event ID
	X, Y             float64
	HumanX, HumanY   float64 // the person's position when bag_left fired
	HasHumanPosition bool
	DetachmentTime   string // RFC 3339 camera time the bag was last reported, as Part 1 sent it
	// DetachmentBoundingBox is the person's box where the bag was last reported,
	// the frame of X, Y. Its ground point places the event in a zone. Nil when
	// absent, as on events written before Part 1 sent it.
	DetachmentBoundingBox *BoundingBox
	Time                  time.Time
}

// TrackPostureChange is one Part 1 posture_change event read from InfluxDB.
// Requirement: U2-23-01
type TrackPostureChange struct {
	CameraID          string
	ChannelID         string
	ObjectType        string
	TrackID           string
	EventID           string
	ClassScore        *float64
	AspectRatio       float64
	AspectRatioBefore float64
	BoundingBox       *BoundingBox
	BoundingBoxBefore *BoundingBox
	Position          *Position
	Time              time.Time
}

// TrackMotionStop is one Part 1 motion_stop event read from InfluxDB.
// Requirement: U2-07-01
type TrackMotionStop struct {
	CameraID    string
	ChannelID   string
	ObjectType  string
	TrackID     string
	EventID     string
	Position    *Position
	BoundingBox *BoundingBox
	Time        time.Time
}

// TrackMotionStart is one Part 1 motion_start event read from InfluxDB.
// Requirement: U2-07-01
type TrackMotionStart struct {
	CameraID   string
	ChannelID  string
	ObjectType string
	TrackID    string
	EventID    string
	Time       time.Time
}

// ZoneEvent is one Part 1 entered_zone (Entered) or exited_zone event. ZoneID is
// zones.zone_id, which stays the same when the zone is redrawn.
type ZoneEvent struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID   string
	ChannelID  string
	ObjectType string
	TrackID    string
	ZoneID     string
	Entered    bool
	// X and Y are the track's ground point when it entered or left the zone,
	// normalised to the image; HasPosition is false when Part 1 sent none.
	X, Y        float64
	HasPosition bool
	Time        time.Time
}

// LineCrossing is one Part 1 line_crossed event. LineID is lines.line_id, which
// stays the same when the line is redrawn. Direction is "a_to_b" or "b_to_a":
// the side of the line the track came from and went to.
type LineCrossing struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID   string
	ChannelID  string
	ObjectType string
	TrackID    string
	LineID     string
	Direction  string
	// EventID is Part 1's event_id of the crossing.
	EventID string
	// X and Y are where the track's ground point crossed the line, normalised
	// to the image; HasPosition is false when Part 1 sent none.
	X, Y        float64
	HasPosition bool
	Time        time.Time
}

// NearOtherTrack is one Part 1 near_other_track event: the centres of two tracks
// came closer than Part 1's proximity threshold, reported once per approach.
// Position and Position2 are the bounding-box centres of the first and second
// track in the triggering frame; they and Distance are nil when absent.
type NearOtherTrack struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID    string
	ChannelID   string
	EventID     string
	ObjectType  string
	TrackID     string
	ObjectType2 string
	TrackID2    string
	Position    *Position
	Position2   *Position
	Distance    *float64
	Time        time.Time
}

// SoundLevel is one Part 1 unusual_sound_level event: a sound above the
// camera's sound pressure level threshold (T1-20). It has no track; ChannelID
// is the camera's channel 1. MaxLevelDBA is nil when the sound reached the
// maximum length before the camera reported a level.
type SoundLevel struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID         string
	ChannelID        string
	EventID          string
	AudioSource      string
	MaxLevelDBA      *float64
	DurationSeconds  float64
	ReachedMaxLength bool
	Time             time.Time
}

// InfluxReader defines the interface for reading track data.
type InfluxReader interface {
	QueryTrackDurations(ctx context.Context, start, stop time.Time) ([]TrackDuration, error)
	QueryAccelerations(ctx context.Context, start, stop time.Time) ([]TrackAcceleration, error)
	QueryVelocities(ctx context.Context, start, stop time.Time) ([]TrackVelocity, error)
	QuerySharpTurns(ctx context.Context, start, stop time.Time) ([]TrackSharpTurn, error)
	QueryBagPickups(ctx context.Context, start, stop time.Time) ([]BagPickup, error)
	QueryBagLefts(ctx context.Context, start, stop time.Time) ([]BagLeft, error)
	QueryPostureChanges(ctx context.Context, start, stop time.Time) ([]TrackPostureChange, error)
	QueryMotionStops(ctx context.Context, start, stop time.Time) ([]TrackMotionStop, error)
	QueryMotionStarts(ctx context.Context, start, stop time.Time) ([]TrackMotionStart, error)
	QueryZoneObjectCounts(ctx context.Context, start, stop time.Time) ([]ZoneObjectCount, error)
	QueryLatestZoneObjectCounts(ctx context.Context, from, before time.Time) ([]ZoneObjectCount, error)
	QueryZoneEvents(ctx context.Context, start, stop time.Time) ([]ZoneEvent, error)
	QueryLineCrossings(ctx context.Context, start, stop time.Time) ([]LineCrossing, error)
	QueryNearOtherTracks(ctx context.Context, start, stop time.Time) ([]NearOtherTrack, error)
	QuerySoundLevels(ctx context.Context, start, stop time.Time) ([]SoundLevel, error)
	Close()
}

// InfluxDBReader reads track data from InfluxDB.
type InfluxDBReader struct {
	client   influxdb2.Client
	queryAPI api.QueryAPI
	org      string
	bucket   string
	logger   *zap.Logger

	// The reader reads every camera's data in one query and keeps each row's
	// camera_id tag, since cameras share channel IDs. Rows without the tag,
	// from senders that predate it, get untaggedCamera (empty until
	// SetUntaggedCamera), or are skipped when skipUntagged is set.
	untaggedCamera string
	skipUntagged   bool
}

// NewInfluxDBReader creates a new InfluxDBReader.
func NewInfluxDBReader(url, token, org, bucket string, logger *zap.Logger) *InfluxDBReader {
	client := influxdb2.NewClient(url, token)
	return &InfluxDBReader{
		client:   client,
		queryAPI: client.QueryAPI(org),
		org:      org,
		bucket:   bucket,
		logger:   logger,
	}
}

// SetUntaggedCamera says what happens to data without a camera_id tag: with
// include it counts as cameraID's data, otherwise the reader skips it.
// Tagged data always keeps its own camera.
func (r *InfluxDBReader) SetUntaggedCamera(cameraID string, include bool) {
	r.untaggedCamera = strings.TrimSpace(cameraID)
	r.skipUntagged = !include
}

// cameraFilter returns the Flux filter line that drops untagged rows when
// they are skipped, or "" when every row is read.
func (r *InfluxDBReader) cameraFilter() string {
	if !r.skipUntagged {
		return ""
	}
	return "  |> filter(fn: (r) => exists r.camera_id)\n"
}

// rowCamera returns the camera a row belongs to, as a canonical UUID. ok is
// false for a row the reader skips: untagged while untagged rows are skipped,
// or with a camera_id that is not a UUID, which PostgreSQL could not store.
func (r *InfluxDBReader) rowCamera(value any) (string, bool) {
	tag, _ := value.(string)
	tag = strings.TrimSpace(tag)
	if tag == "" {
		if r.skipUntagged {
			return "", false
		}
		if r.untaggedCamera == "" {
			return "", true
		}
		tag = r.untaggedCamera
	}
	id, err := uuid.Parse(tag)
	if err != nil {
		r.logger.Warn("skipping InfluxDB row with an invalid camera ID", zap.String("camera_id", tag))
		return "", false
	}
	return id.String(), true
}

var safeBucket = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// QueryTrackDurations retrieves all track feature durations within the given window.
func (r *InfluxDBReader) QueryTrackDurations(ctx context.Context, start, stop time.Time) ([]TrackDuration, error) {
	// OSS InfluxDB 2.7 does not support Cloud query parameters. Restrict
	// bucket names to literal identifier characters before building Flux.
	if !safeBucket.MatchString(r.bucket) {
		return nil, fmt.Errorf("invalid InfluxDB bucket name")
	}
	if start.IsZero() || !stop.After(start) {
		return nil, fmt.Errorf("query requires a nonempty start/stop interval")
	}
	const template = `
from(bucket: "BUCKET")
  |> range(start: time(v: "START"), stop: time(v: "STOP"))
  |> filter(fn: (r) => r._measurement == "track_features")
  |> filter(fn: (r) => r._field == "duration")
CAMERA_FILTER  |> keep(columns: ["_time", "_value", "camera_id", "channel_id", "object_type", "track_id"])
`
	flux := strings.NewReplacer("BUCKET", r.bucket,
		"START", start.UTC().Format(time.RFC3339Nano),
		"STOP", stop.UTC().Format(time.RFC3339Nano),
		"CAMERA_FILTER", r.cameraFilter()).Replace(template)
	result, err := r.queryAPI.Query(ctx, flux)
	if err != nil {
		return nil, fmt.Errorf("influxdb query: %w", err)
	}
	defer func() {
		if err := result.Close(); err != nil {
			r.logger.Warn("close InfluxDB query result", zap.Error(err))
		}
	}()

	var durations []TrackDuration
	for result.Next() {
		record := result.Record()
		val, ok := record.Value().(float64)
		if !ok {
			continue
		}
		channel, ok := record.ValueByKey("channel_id").(string)
		channel = strings.TrimSpace(channel)
		if !ok || channel == "" {
			r.logger.Warn("skipping track duration with missing or empty channel ID",
				zap.String("track_id", fmt.Sprintf("%v", record.ValueByKey("track_id"))),
				zap.Time("time", record.Time()))
			continue
		}
		camera, ok := r.rowCamera(record.ValueByKey("camera_id"))
		if !ok {
			continue
		}
		durations = append(durations, TrackDuration{
			CameraID:   camera,
			ChannelID:  channel,
			ObjectType: fmt.Sprintf("%v", record.ValueByKey("object_type")),
			TrackID:    fmt.Sprintf("%v", record.ValueByKey("track_id")),
			Duration:   val,
			Time:       record.Time(),
		})
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("influxdb result iteration: %w", err)
	}
	return durations, nil
}

// TrackClassScore is the median of the camera's class score (Part 1's
// raw_detections class_score) of one track and class in a window.
type TrackClassScore struct {
	// CameraID is the camera the data came from (see InfluxDBReader).
	CameraID   string
	TrackID    string
	ObjectType string
	Median     float64
}

// safeTrackID is the form of the camera's track IDs (UUIDs), so an ID can be
// written into a Flux string literal.
var safeTrackID = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// QueryTrackClassScores returns the exact median class score of each of the
// given tracks per class in [start, stop). IDs that are not in the form of
// the camera's track IDs are left out.
func (r *InfluxDBReader) QueryTrackClassScores(ctx context.Context, start, stop time.Time, trackIDs []string) ([]TrackClassScore, error) {
	if !safeBucket.MatchString(r.bucket) {
		return nil, fmt.Errorf("invalid InfluxDB bucket name")
	}
	if start.IsZero() || !stop.After(start) {
		return nil, fmt.Errorf("query requires a nonempty start/stop interval")
	}
	var ids []string
	for _, id := range trackIDs {
		if safeTrackID.MatchString(id) {
			ids = append(ids, `r.object_track_id == "`+id+`"`)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	// Equality tests, not contains(), so InfluxDB reads only these tracks' series.
	const template = `
from(bucket: "BUCKET")
  |> range(start: time(v: "START"), stop: time(v: "STOP"))
  |> filter(fn: (r) => r._measurement == "raw_detections" and r._field == "class_score")
  |> filter(fn: (r) => IDS)
CAMERA_FILTER  |> group(columns: ["camera_id", "object_track_id", "class_type"])
  |> median(method: "exact_mean")
`
	flux := strings.NewReplacer("BUCKET", r.bucket,
		"START", start.UTC().Format(time.RFC3339Nano),
		"STOP", stop.UTC().Format(time.RFC3339Nano),
		"IDS", strings.Join(ids, " or "),
		"CAMERA_FILTER", r.cameraFilter()).Replace(template)
	result, err := r.queryAPI.Query(ctx, flux)
	if err != nil {
		return nil, fmt.Errorf("influxdb query: %w", err)
	}
	defer func() {
		if err := result.Close(); err != nil {
			r.logger.Warn("close InfluxDB query result", zap.Error(err))
		}
	}()

	var scores []TrackClassScore
	for result.Next() {
		record := result.Record()
		val, ok := record.Value().(float64)
		if !ok {
			continue
		}
		camera, ok := r.rowCamera(record.ValueByKey("camera_id"))
		if !ok {
			continue
		}
		scores = append(scores, TrackClassScore{
			CameraID:   camera,
			TrackID:    fmt.Sprintf("%v", record.ValueByKey("object_track_id")),
			ObjectType: fmt.Sprintf("%v", record.ValueByKey("class_type")),
			Median:     val,
		})
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("influxdb result iteration: %w", err)
	}
	return scores, nil
}

// eventFilter says which micro-events queryEvents searches for. Start, Stop and
// at least one event type, in EventType or EventTypes, are required; an empty
// optional value does not restrict the search.
type eventFilter struct {
	EventType string
	// EventTypes are further event types read in the same query as EventType.
	// Event types with the same tags and fields can then share one request.
	EventTypes []string
	// DefaultChannel is the channel of events without one, such as a sound,
	// which belongs to the camera rather than a channel. Without it, such
	// events are skipped.
	DefaultChannel string
	ChannelID      string
	ObjectType     string
	TrackID        string
	Fields         []string
	Start          time.Time
	Stop           time.Time
}

// eventRecord is one micro-event with its field values by name.
type eventRecord struct {
	CameraID   string
	ChannelID  string
	ObjectType string
	TrackID    string
	EventType  string
	Fields     map[string]any
	Time       time.Time
}

// queryEvents retrieves the micro-events in track_events that match filter. Each
// event type gets its own exported method on top of it, listed on InfluxReader.
// Requirement: U2-13-01
func (r *InfluxDBReader) queryEvents(ctx context.Context, filter eventFilter) ([]eventRecord, error) {
	if filter.Start.IsZero() || !filter.Stop.After(filter.Start) {
		return nil, fmt.Errorf("query requires a nonempty start/stop interval")
	}
	eventTypes := filter.EventTypes
	if filter.EventType != "" {
		eventTypes = append([]string{filter.EventType}, eventTypes...)
	}
	if len(eventTypes) == 0 {
		return nil, fmt.Errorf("query requires an event type")
	}
	// OSS InfluxDB 2.7 has no query parameters, so every value placed in the
	// Flux text must be a literal identifier.
	for _, value := range append(append([]string{r.bucket}, eventTypes...), filter.Fields...) {
		if !safeBucket.MatchString(value) {
			return nil, fmt.Errorf("invalid InfluxDB query value %q", value)
		}
	}
	typeMatches := make([]string, len(eventTypes))
	for i, eventType := range eventTypes {
		typeMatches[i] = fmt.Sprintf("r.event_type == %q", eventType)
	}
	var flux strings.Builder
	fmt.Fprintf(&flux, "from(bucket: %q)\n", r.bucket)
	fmt.Fprintf(&flux, "  |> range(start: time(v: %q), stop: time(v: %q))\n",
		filter.Start.UTC().Format(time.RFC3339Nano), filter.Stop.UTC().Format(time.RFC3339Nano))
	flux.WriteString("  |> filter(fn: (r) => r._measurement == \"track_events\")\n")
	fmt.Fprintf(&flux, "  |> filter(fn: (r) => %s)\n", strings.Join(typeMatches, " or "))
	flux.WriteString(r.cameraFilter())
	for _, tag := range [][2]string{{"channel_id", filter.ChannelID}, {"object_type", filter.ObjectType}, {"track_id", filter.TrackID}} {
		if tag[1] == "" {
			continue
		}
		if !safeBucket.MatchString(tag[1]) {
			return nil, fmt.Errorf("invalid InfluxDB query value %q", tag[1])
		}
		fmt.Fprintf(&flux, "  |> filter(fn: (r) => r.%s == %q)\n", tag[0], tag[1])
	}
	if len(filter.Fields) > 0 {
		matches := make([]string, len(filter.Fields))
		for i, field := range filter.Fields {
			matches[i] = fmt.Sprintf("r._field == %q", field)
		}
		fmt.Fprintf(&flux, "  |> filter(fn: (r) => %s)\n", strings.Join(matches, " or "))
	}
	flux.WriteString("  |> pivot(rowKey: [\"_time\"], columnKey: [\"_field\"], valueColumn: \"_value\")\n")

	result, err := r.queryAPI.Query(ctx, flux.String())
	if err != nil {
		return nil, fmt.Errorf("influxdb query: %w", err)
	}
	defer func() {
		if err := result.Close(); err != nil {
			r.logger.Warn("close InfluxDB query result", zap.Error(err))
		}
	}()

	var events []eventRecord
	for result.Next() {
		record := result.Record()
		channel, _ := record.ValueByKey("channel_id").(string)
		channel = strings.TrimSpace(channel)
		if channel == "" {
			channel = filter.DefaultChannel
		}
		if channel == "" {
			r.logger.Warn("skipping event with missing or empty channel ID",
				zap.String("event_type", fmt.Sprintf("%v", record.ValueByKey("event_type"))),
				zap.String("track_id", fmt.Sprintf("%v", record.ValueByKey("track_id"))),
				zap.Time("time", record.Time()))
			continue
		}
		camera, ok := r.rowCamera(record.ValueByKey("camera_id"))
		if !ok {
			continue
		}
		fields := make(map[string]any)
		for name, value := range record.Values() {
			switch name {
			case "result", "table", "_start", "_stop", "_time", "_measurement",
				"camera_id", "channel_id", "object_type", "track_id", "event_type":
				continue
			}
			// A pivoted row has a nil column for every field this event lacks.
			if value != nil {
				fields[name] = value
			}
		}
		trackID := ""
		if t := record.ValueByKey("track_id"); t != nil {
			trackID = strings.TrimSpace(fmt.Sprintf("%v", t))
			if trackID == "<nil>" {
				trackID = ""
			}
		}
		events = append(events, eventRecord{
			CameraID:   camera,
			ChannelID:  channel,
			ObjectType: fmt.Sprintf("%v", record.ValueByKey("object_type")),
			TrackID:    trackID,
			EventType:  fmt.Sprintf("%v", record.ValueByKey("event_type")),
			Fields:     fields,
			Time:       record.Time(),
		})
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("influxdb result iteration: %w", err)
	}
	return events, nil
}

// QueryAccelerations retrieves all acceleration_of_object events within the given window.
// Requirement: U2-13-01
func (r *InfluxDBReader) QueryAccelerations(ctx context.Context, start, stop time.Time) ([]TrackAcceleration, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "acceleration_of_object",
		Fields: []string{"acceleration", "velocity", "class_score", "event_id",
			"bounding_box_top", "bounding_box_bottom", "bounding_box_left", "bounding_box_right"},
		Start: start,
		Stop:  stop,
	})
	if err != nil {
		return nil, err
	}
	var accelerations []TrackAcceleration
	for _, event := range events {
		value, ok := event.Fields["acceleration"].(float64)
		if !ok {
			continue
		}
		eventID, _ := event.Fields["event_id"].(string)
		accelerations = append(accelerations, TrackAcceleration{
			CameraID:     event.CameraID,
			ChannelID:    event.ChannelID,
			ObjectType:   event.ObjectType,
			TrackID:      event.TrackID,
			Acceleration: value,
			Time:         event.Time,
			EventID:      eventID,
			Speed:        optionalFloat(event.Fields, "velocity"),
			ClassScore:   optionalFloat(event.Fields, "class_score"),
			BoundingBox:  boundingBoxFrom(event.Fields),
		})
	}
	return accelerations, nil
}

// QueryVelocities retrieves the velocity_of_object events Part 1 wrote to
// track_events within the given window (format: docs/system/influxdb-schema.md,
// T1-17). Events without a valid numeric velocity are skipped
// with a warning.
// Requirement: U2-13-01
func (r *InfluxDBReader) QueryVelocities(ctx context.Context, start, stop time.Time) ([]TrackVelocity, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "velocity_of_object",
		Fields: []string{
			"event_id", "velocity", "velocity_x", "velocity_y",
			"position_1_x", "position_1_y", "class_score",
			"bounding_box_top", "bounding_box_bottom", "bounding_box_left", "bounding_box_right",
		},
		Start: start,
		Stop:  stop,
	})
	if err != nil {
		return nil, err
	}
	var velocities []TrackVelocity
	for _, event := range events {
		if strings.TrimSpace(event.TrackID) == "" {
			r.logger.Warn("skipping velocity_of_object with missing or empty track ID",
				zap.String("channel", event.ChannelID),
				zap.Time("time", event.Time))
			continue
		}
		vel := optionalFloat(event.Fields, "velocity")
		if vel == nil {
			r.logger.Warn("skipping velocity_of_object without numeric velocity",
				zap.String("channel", event.ChannelID), zap.String("track_id", event.TrackID))
			continue
		}
		eventID, _ := event.Fields["event_id"].(string)
		velocities = append(velocities, TrackVelocity{
			CameraID:    event.CameraID,
			ChannelID:   event.ChannelID,
			ObjectType:  event.ObjectType,
			TrackID:     event.TrackID,
			EventID:     eventID,
			Velocity:    *vel,
			VelocityX:   optionalFloat(event.Fields, "velocity_x"),
			VelocityY:   optionalFloat(event.Fields, "velocity_y"),
			Position:    optionalPosition(event.Fields, "position_1_x", "position_1_y"),
			ClassScore:  optionalFloat(event.Fields, "class_score"),
			BoundingBox: boundingBoxFrom(event.Fields),
			Time:        event.Time,
		})
	}
	return velocities, nil
}

// QueryNearOtherTracks retrieves the near_other_track events Part 1 wrote to
// track_events within the given window, ordered by time. track_id_2 and
// object_type_2 are tags, which queryEvents returns among the fields. Events
// without both track IDs are skipped with a warning, since a suspected
// collision and a possible tailgating both link the two tracks.
// Requirement: U2-04-06, U2-04-08, U2-09-01
func (r *InfluxDBReader) QueryNearOtherTracks(ctx context.Context, start, stop time.Time) ([]NearOtherTrack, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "near_other_track",
		Fields:    []string{"event_id", "distance", "position_1_x", "position_1_y", "position_2_x", "position_2_y"},
		Start:     start,
		Stop:      stop,
	})
	if err != nil {
		return nil, err
	}
	var nears []NearOtherTrack
	for _, event := range events {
		trackID2, _ := event.Fields["track_id_2"].(string)
		trackID2 = strings.TrimSpace(trackID2)
		if event.TrackID == "" || trackID2 == "" {
			r.logger.Warn("skipping near_other_track without both track IDs",
				zap.String("channel", event.ChannelID), zap.String("track_id", event.TrackID),
				zap.String("track_id_2", trackID2), zap.Time("time", event.Time))
			continue
		}
		eventID, _ := event.Fields["event_id"].(string)
		objectType2, _ := event.Fields["object_type_2"].(string)
		nears = append(nears, NearOtherTrack{
			CameraID:    event.CameraID,
			ChannelID:   event.ChannelID,
			EventID:     strings.TrimSpace(eventID),
			ObjectType:  event.ObjectType,
			TrackID:     event.TrackID,
			ObjectType2: objectType2,
			TrackID2:    trackID2,
			Position:    optionalPosition(event.Fields, "position_1_x", "position_1_y"),
			Position2:   optionalPosition(event.Fields, "position_2_x", "position_2_y"),
			Distance:    optionalFloat(event.Fields, "distance"),
			Time:        event.Time,
		})
	}
	sort.SliceStable(nears, func(i, j int) bool { return nears[i].Time.Before(nears[j].Time) })
	return nears, nil
}

// optionalFloat returns the named field as a pointer, or nil if missing, not a
// float64, or non-finite (NaN/Inf).
func optionalFloat(fields map[string]any, name string) *float64 {
	value, ok := fields[name].(float64)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

// optionalPosition returns a Position when both x and y coordinate fields are
// present and finite.
func optionalPosition(fields map[string]any, xName, yName string) *Position {
	x, y := optionalFloat(fields, xName), optionalFloat(fields, yName)
	if x == nil || y == nil {
		return nil
	}
	return &Position{X: *x, Y: *y}
}

// boundingBoxFrom returns the event's bounding box, or nil unless all four edges
// are present and finite.
func boundingBoxFrom(fields map[string]any) *BoundingBox {
	return prefixedBoundingBoxFrom(fields, "bounding_box")
}

// prefixedBoundingBoxFrom returns the bounding box in the fields name_top,
// name_bottom, name_left and name_right, or nil unless all four are present and
// finite.
func prefixedBoundingBoxFrom(fields map[string]any, name string) *BoundingBox {
	top, bottom := optionalFloat(fields, name+"_top"), optionalFloat(fields, name+"_bottom")
	left, right := optionalFloat(fields, name+"_left"), optionalFloat(fields, name+"_right")
	if top == nil || bottom == nil || left == nil || right == nil {
		return nil
	}
	return &BoundingBox{Top: *top, Bottom: *bottom, Left: *left, Right: *right}
}

// QuerySharpTurns retrieves all sharp_turn events within the given window.
// Requirement: U2-17-01, U2-25-02
func (r *InfluxDBReader) QuerySharpTurns(ctx context.Context, start, stop time.Time) ([]TrackSharpTurn, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "sharp_turn",
		Fields: []string{"lateral_jerk", "angular_change", "total_angular_change", "lateral_acceleration", "event_id",
			"bounding_box_top", "bounding_box_bottom", "bounding_box_left", "bounding_box_right"},
		Start: start,
		Stop:  stop,
	})
	if err != nil {
		return nil, err
	}
	var turns []TrackSharpTurn
	for _, event := range events {
		jerk, ok := event.Fields["lateral_jerk"].(float64)
		if !ok {
			continue
		}
		angle, _ := event.Fields["angular_change"].(float64)
		eventID, _ := event.Fields["event_id"].(string)

		var totalAngle *float64
		if total, ok := event.Fields["total_angular_change"].(float64); ok {
			totalAngle = &total
		}
		var latAccel *float64
		if la, ok := event.Fields["lateral_acceleration"].(float64); ok {
			latAccel = &la
		}

		turns = append(turns, TrackSharpTurn{
			EventID:             eventID,
			CameraID:            event.CameraID,
			ChannelID:           event.ChannelID,
			ObjectType:          event.ObjectType,
			TrackID:             event.TrackID,
			AngularChange:       angle,
			TotalAngularChange:  totalAngle,
			LateralAcceleration: latAccel,
			LateralJerk:         jerk,
			BoundingBox:         boundingBoxFrom(event.Fields),
			Time:                event.Time,
		})
	}
	return turns, nil
}

// QueryBagPickups retrieves the bag_picked_up events Part 1 wrote to track_events
// within the given window (format: part1/README.md). An event without
// a pickup position is skipped with a warning.
// Requirement: U2-15-01
func (r *InfluxDBReader) QueryBagPickups(ctx context.Context, start, stop time.Time) ([]BagPickup, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "bag_picked_up",
		Fields: []string{"pickup_position_x", "pickup_position_y",
			"bounding_box_top", "bounding_box_bottom", "bounding_box_left", "bounding_box_right"},
		Start: start,
		Stop:  stop,
	})
	if err != nil {
		return nil, err
	}
	var pickups []BagPickup
	for _, event := range events {
		x, okX := event.Fields["pickup_position_x"].(float64)
		y, okY := event.Fields["pickup_position_y"].(float64)
		if !okX || !okY {
			r.logger.Warn("skipping bag_picked_up without pickup position",
				zap.String("channel", event.ChannelID), zap.String("track_id", event.TrackID))
			continue
		}
		pickups = append(pickups, BagPickup{
			CameraID:    event.CameraID,
			ChannelID:   event.ChannelID,
			ObjectType:  event.ObjectType,
			TrackID:     event.TrackID,
			X:           x,
			Y:           y,
			BoundingBox: boundingBoxFrom(event.Fields),
			Time:        event.Time,
		})
	}
	return pickups, nil
}

// QueryBagLefts retrieves the bag_left events Part 1 wrote to track_events within
// the given window (format: part1/README.md). An event without a
// detachment position, the item's location, is skipped with a warning.
// Requirement: U2-03-01
func (r *InfluxDBReader) QueryBagLefts(ctx context.Context, start, stop time.Time) ([]BagLeft, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "bag_left",
		Fields: []string{"event_id", "detachment_position_x", "detachment_position_y",
			"current_human_position_x", "current_human_position_y", "detachment_time",
			"detachment_bounding_box_top", "detachment_bounding_box_bottom",
			"detachment_bounding_box_left", "detachment_bounding_box_right"},
		Start: start,
		Stop:  stop,
	})
	if err != nil {
		return nil, err
	}
	var lefts []BagLeft
	for _, event := range events {
		x, okX := event.Fields["detachment_position_x"].(float64)
		y, okY := event.Fields["detachment_position_y"].(float64)
		if !okX || !okY {
			r.logger.Warn("skipping bag_left without detachment position",
				zap.String("channel", event.ChannelID), zap.String("track_id", event.TrackID))
			continue
		}
		left := BagLeft{
			CameraID:              event.CameraID,
			ChannelID:             event.ChannelID,
			ObjectType:            event.ObjectType,
			TrackID:               event.TrackID,
			X:                     x,
			Y:                     y,
			DetachmentBoundingBox: prefixedBoundingBoxFrom(event.Fields, "detachment_bounding_box"),
			Time:                  event.Time,
		}
		left.EventID, _ = event.Fields["event_id"].(string)
		left.DetachmentTime, _ = event.Fields["detachment_time"].(string)
		hx, okHX := event.Fields["current_human_position_x"].(float64)
		hy, okHY := event.Fields["current_human_position_y"].(float64)
		if okHX && okHY {
			left.HumanX, left.HumanY, left.HasHumanPosition = hx, hy, true
		}
		lefts = append(lefts, left)
	}
	return lefts, nil
}

// QueryPostureChanges retrieves the posture_change events Part 1 wrote to
// track_events within the given window (docs/system/influxdb-schema.md 4.12).
// Events without a valid aspect_ratio are skipped with a warning.
// Requirement: U2-23-01
func (r *InfluxDBReader) QueryPostureChanges(ctx context.Context, start, stop time.Time) ([]TrackPostureChange, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "posture_change",
		Fields: []string{"event_id", "class_score", "aspect_ratio", "aspect_ratio_before",
			"bounding_box_top", "bounding_box_bottom", "bounding_box_left", "bounding_box_right",
			"bounding_box_before_top", "bounding_box_before_bottom", "bounding_box_before_left", "bounding_box_before_right",
			"position_1_x", "position_1_y"},
		Start: start,
		Stop:  stop,
	})
	if err != nil {
		return nil, err
	}
	var changes []TrackPostureChange
	for _, event := range events {
		if strings.TrimSpace(event.TrackID) == "" {
			r.logger.Warn("skipping posture_change with missing or empty track ID",
				zap.String("channel", event.ChannelID), zap.Time("time", event.Time))
			continue
		}
		ratio, ok := event.Fields["aspect_ratio"].(float64)
		if !ok {
			r.logger.Warn("skipping posture_change without numeric aspect_ratio",
				zap.String("channel", event.ChannelID), zap.String("track_id", event.TrackID))
			continue
		}
		ratioBefore, ok := event.Fields["aspect_ratio_before"].(float64)
		if !ok {
			r.logger.Warn("skipping posture_change without numeric aspect_ratio_before",
				zap.String("channel", event.ChannelID), zap.String("track_id", event.TrackID))
			continue
		}
		eventID, _ := event.Fields["event_id"].(string)
		classScore := optionalFloat(event.Fields, "class_score")
		changes = append(changes, TrackPostureChange{
			CameraID:          event.CameraID,
			ChannelID:         event.ChannelID,
			ObjectType:        event.ObjectType,
			TrackID:           event.TrackID,
			EventID:           eventID,
			ClassScore:        classScore,
			AspectRatio:       ratio,
			AspectRatioBefore: ratioBefore,
			BoundingBox:       boundingBoxFrom(event.Fields),
			BoundingBoxBefore: boundingBoxBeforeFrom(event.Fields),
			Position:          optionalPosition(event.Fields, "position_1_x", "position_1_y"),
			Time:              event.Time,
		})
	}
	return changes, nil
}

// QueryMotionStops retrieves the motion_stop events Part 1 wrote to
// track_events within the given window, ordered by time. Events without a
// track ID are skipped with a warning.
// Requirement: U2-07-01
func (r *InfluxDBReader) QueryMotionStops(ctx context.Context, start, stop time.Time) ([]TrackMotionStop, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "motion_stop",
		Fields: []string{"event_id",
			"bounding_box_top", "bounding_box_bottom", "bounding_box_left", "bounding_box_right",
			"position_1_x", "position_1_y"},
		Start: start,
		Stop:  stop,
	})
	if err != nil {
		return nil, err
	}
	var stops []TrackMotionStop
	for _, event := range events {
		if strings.TrimSpace(event.TrackID) == "" {
			r.logger.Warn("skipping motion_stop with missing or empty track ID",
				zap.String("channel", event.ChannelID), zap.Time("time", event.Time))
			continue
		}
		eventID, _ := event.Fields["event_id"].(string)
		stops = append(stops, TrackMotionStop{
			CameraID:    event.CameraID,
			ChannelID:   event.ChannelID,
			ObjectType:  event.ObjectType,
			TrackID:     event.TrackID,
			EventID:     eventID,
			Position:    optionalPosition(event.Fields, "position_1_x", "position_1_y"),
			BoundingBox: boundingBoxFrom(event.Fields),
			Time:        event.Time,
		})
	}
	return stops, nil
}

// QueryMotionStarts retrieves the motion_start events Part 1 wrote to
// track_events within the given window, ordered by time. Events without a
// track ID are skipped with a warning.
// Requirement: U2-07-01
func (r *InfluxDBReader) QueryMotionStarts(ctx context.Context, start, stop time.Time) ([]TrackMotionStart, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "motion_start",
		Fields:    []string{"event_id"},
		Start:     start,
		Stop:      stop,
	})
	if err != nil {
		return nil, err
	}
	var starts []TrackMotionStart
	for _, event := range events {
		if strings.TrimSpace(event.TrackID) == "" {
			r.logger.Warn("skipping motion_start with missing or empty track ID",
				zap.String("channel", event.ChannelID), zap.Time("time", event.Time))
			continue
		}
		eventID, _ := event.Fields["event_id"].(string)
		starts = append(starts, TrackMotionStart{
			CameraID:   event.CameraID,
			ChannelID:  event.ChannelID,
			ObjectType: event.ObjectType,
			TrackID:    event.TrackID,
			EventID:    eventID,
			Time:       event.Time,
		})
	}
	return starts, nil
}

// boundingBoxBeforeFrom returns the event's "before" bounding box, or nil unless
// all four edges are present and finite.
func boundingBoxBeforeFrom(fields map[string]any) *BoundingBox {
	top, bottom := optionalFloat(fields, "bounding_box_before_top"), optionalFloat(fields, "bounding_box_before_bottom")
	left, right := optionalFloat(fields, "bounding_box_before_left"), optionalFloat(fields, "bounding_box_before_right")
	if top == nil || bottom == nil || left == nil || right == nil {
		return nil
	}
	return &BoundingBox{Top: *top, Bottom: *bottom, Left: *left, Right: *right}
}

// QueryZoneEvents retrieves the entered_zone and exited_zone events Part 1 wrote
// to track_events within the given window (docs/system/influxdb-schema.md 4.13),
// ordered by time. Events without a zone or track ID are skipped with a warning.
// Both event types are read in one query. Events at the same time are ordered
// entered before exited, then by camera, channel, track and zone, so the order
// does not depend on the order in which InfluxDB returns its tables.
// Requirement: U2-05-02, U2-12-01
func (r *InfluxDBReader) QueryZoneEvents(ctx context.Context, start, stop time.Time) ([]ZoneEvent, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventTypes: []string{"entered_zone", "exited_zone"},
		Fields:     []string{"event_id", "position_1_x", "position_1_y"},
		Start:      start,
		Stop:       stop,
	})
	if err != nil {
		return nil, err
	}
	var zoneEvents []ZoneEvent
	for _, event := range events {
		zoneID, _ := event.Fields["zone_id"].(string)
		zoneID = strings.TrimSpace(zoneID)
		if zoneID == "" || event.TrackID == "" {
			r.logger.Warn("skipping zone event without zone or track ID",
				zap.String("event_type", event.EventType), zap.String("channel", event.ChannelID),
				zap.String("track_id", event.TrackID), zap.Time("time", event.Time))
			continue
		}
		x, okX := event.Fields["position_1_x"].(float64)
		y, okY := event.Fields["position_1_y"].(float64)
		zoneEvents = append(zoneEvents, ZoneEvent{
			CameraID:    event.CameraID,
			ChannelID:   event.ChannelID,
			ObjectType:  event.ObjectType,
			TrackID:     event.TrackID,
			ZoneID:      zoneID,
			Entered:     event.EventType == "entered_zone",
			X:           x,
			Y:           y,
			HasPosition: okX && okY,
			Time:        event.Time,
		})
	}
	sort.SliceStable(zoneEvents, func(i, j int) bool {
		a, b := zoneEvents[i], zoneEvents[j]
		switch {
		case !a.Time.Equal(b.Time):
			return a.Time.Before(b.Time)
		case a.Entered != b.Entered:
			return a.Entered
		case a.CameraID != b.CameraID:
			return a.CameraID < b.CameraID
		case a.ChannelID != b.ChannelID:
			return a.ChannelID < b.ChannelID
		case a.TrackID != b.TrackID:
			return a.TrackID < b.TrackID
		default:
			return a.ZoneID < b.ZoneID
		}
	})
	return zoneEvents, nil
}

// QueryLineCrossings retrieves the line_crossed events Part 1 wrote to
// track_events within the given window, ordered by time. Events without a line
// or track ID, or without a known direction, are skipped with a warning.
// Requirement: U2-28-01, U2-28-02
func (r *InfluxDBReader) QueryLineCrossings(ctx context.Context, start, stop time.Time) ([]LineCrossing, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "line_crossed",
		Fields:    []string{"event_id", "direction", "position_1_x", "position_1_y"},
		Start:     start,
		Stop:      stop,
	})
	if err != nil {
		return nil, err
	}
	var crossings []LineCrossing
	for _, event := range events {
		lineID, _ := event.Fields["line_id"].(string)
		lineID = strings.TrimSpace(lineID)
		direction, _ := event.Fields["direction"].(string)
		direction = strings.TrimSpace(direction)
		if lineID == "" || event.TrackID == "" || (direction != "a_to_b" && direction != "b_to_a") {
			r.logger.Warn("skipping line crossing without line, track or direction",
				zap.String("channel", event.ChannelID), zap.String("line_id", lineID),
				zap.String("track_id", event.TrackID), zap.String("direction", direction),
				zap.Time("time", event.Time))
			continue
		}
		x, okX := event.Fields["position_1_x"].(float64)
		y, okY := event.Fields["position_1_y"].(float64)
		eventID, _ := event.Fields["event_id"].(string)
		crossings = append(crossings, LineCrossing{
			CameraID:    event.CameraID,
			ChannelID:   event.ChannelID,
			ObjectType:  event.ObjectType,
			TrackID:     event.TrackID,
			LineID:      lineID,
			Direction:   direction,
			EventID:     strings.TrimSpace(eventID),
			X:           x,
			Y:           y,
			HasPosition: okX && okY,
			Time:        event.Time,
		})
	}
	sort.SliceStable(crossings, func(i, j int) bool { return crossings[i].Time.Before(crossings[j].Time) })
	return crossings, nil
}

// soundChannel is the channel a sound is stored on. A camera's audio input
// belongs to the whole camera; the team's cameras have one channel, 1.
const soundChannel = "1"

// QuerySoundLevels retrieves the unusual_sound_level events Part 1 wrote to
// track_events within the given window, ordered by time. Events without a
// numeric duration are skipped with a warning.
// Requirement: U2-24-01, U2-24-02
func (r *InfluxDBReader) QuerySoundLevels(ctx context.Context, start, stop time.Time) ([]SoundLevel, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType:      "unusual_sound_level",
		DefaultChannel: soundChannel,
		Fields:         []string{"event_id", "audio_source", "max_level_dba", "duration_seconds", "reached_max_length"},
		Start:          start,
		Stop:           stop,
	})
	if err != nil {
		return nil, err
	}
	var sounds []SoundLevel
	for _, event := range events {
		duration := optionalFloat(event.Fields, "duration_seconds")
		if duration == nil || *duration < 0 {
			r.logger.Warn("skipping unusual_sound_level without a valid duration",
				zap.String("camera", event.CameraID), zap.Time("time", event.Time))
			continue
		}
		sound := SoundLevel{
			CameraID:        event.CameraID,
			ChannelID:       event.ChannelID,
			MaxLevelDBA:     optionalFloat(event.Fields, "max_level_dba"),
			DurationSeconds: *duration,
			Time:            event.Time,
		}
		sound.EventID, _ = event.Fields["event_id"].(string)
		sound.AudioSource, _ = event.Fields["audio_source"].(string)
		sound.ReachedMaxLength, _ = event.Fields["reached_max_length"].(bool)
		sounds = append(sounds, sound)
	}
	sort.SliceStable(sounds, func(i, j int) bool { return sounds[i].Time.Before(sounds[j].Time) })
	return sounds, nil
}

// evaluatedEventTypes are the track_events types the reader's queries read
// (TestEvaluatedEventTypesCoverEveryQuery), so QueryCameraIDs counts only
// rows Part 2 evaluates, not track_started rows, for example.
var evaluatedEventTypes = []string{"acceleration_of_object", "velocity_of_object", "near_other_track",
	"sharp_turn", "bag_picked_up", "bag_left", "posture_change", "motion_stop", "motion_start",
	"zone_object_count", "entered_zone", "exited_zone", "line_crossed", "unusual_sound_level"}

// QueryCameraIDs returns the cameras with tagged rows Part 2 evaluates in
// about [start, stop): track_features rows and the evaluatedEventTypes,
// without Head rows. It serves the warning about a camera without data
// within the event lookback. It reads only the series index, so it
// stays cheap over many hours, but InfluxDB matches the range by shard
// (seven days for a bucket without a retention, the default everywhere; one
// day for a retention of 2 days to 6 months): a camera whose data lies only
// after stop, or before start in the same shard, is listed too.
// An exact read would cost seconds per busy camera.
// Untagged rows and camera_id values that are not UUIDs are left out.
func (r *InfluxDBReader) QueryCameraIDs(ctx context.Context, start, stop time.Time) ([]string, error) {
	if !safeBucket.MatchString(r.bucket) {
		return nil, fmt.Errorf("invalid InfluxDB bucket name")
	}
	if start.IsZero() || !stop.After(start) {
		return nil, fmt.Errorf("query requires a nonempty start/stop interval")
	}
	types := make([]string, len(evaluatedEventTypes))
	for i, eventType := range evaluatedEventTypes {
		types[i] = fmt.Sprintf("r.event_type == %q", eventType)
	}
	flux := fmt.Sprintf(`import "influxdata/influxdb/schema"
schema.tagValues(bucket: %q, tag: "camera_id",
  predicate: (r) => (r._measurement == "track_features" or (r._measurement == "track_events" and (%s)))
    and r.object_type !~ /^(?i)head$/,
  start: time(v: %q), stop: time(v: %q))
`, r.bucket, strings.Join(types, " or "), start.UTC().Format(time.RFC3339Nano), stop.UTC().Format(time.RFC3339Nano))
	result, err := r.queryAPI.Query(ctx, flux)
	if err != nil {
		return nil, fmt.Errorf("influxdb query: %w", err)
	}
	defer func() {
		if err := result.Close(); err != nil {
			r.logger.Warn("close InfluxDB query result", zap.Error(err))
		}
	}()
	var cameras []string
	for result.Next() {
		tag, _ := result.Record().Value().(string)
		if id, err := uuid.Parse(strings.TrimSpace(tag)); err == nil {
			cameras = append(cameras, id.String())
		}
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("influxdb result iteration: %w", err)
	}
	return cameras, nil
}

// Close releases the InfluxDB client.
func (r *InfluxDBReader) Close() {
	r.client.Close()
}
