// Package repository provides the InfluxDB write repository for Part 1.
package repository

import (
	"context"
	"time"

	influxdb2 "github.com/influxdata/influxdb-client-go/v2"
	"github.com/influxdata/influxdb-client-go/v2/api"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// TrackRepository defines the write interface for tracking data.
type TrackRepository interface {
	Write(ctx context.Context, obs domain.TrackObservation) error
	WriteEvent(ctx context.Context, event domain.EventRecord) error
	WriteFeature(ctx context.Context, feature domain.TrackFeature) error
	Close()
}

// InfluxDBRepository writes TrackObservations to InfluxDB.
type InfluxDBRepository struct {
	client   influxdb2.Client
	writeAPI api.WriteAPI
	org      string
	bucket   string
	logger   *zap.Logger
	// positions picks the detections stored as track_positions, or is nil
	// when that is turned off.
	positions *positionSampler
}

// NewInfluxDBRepository creates a new InfluxDBRepository. positionSampleHz is
// how many boxes per second per track are stored as track_positions; 0 stores
// none.
func NewInfluxDBRepository(
	url, token, org, bucket string,
	positionSampleHz float64,
	logger *zap.Logger,
) *InfluxDBRepository {
	client := influxdb2.NewClientWithOptions(url, token, influxdb2.DefaultOptions().SetBatchSize(100))
	writeAPI := client.WriteAPI(org, bucket)

	// Optional: Handle async errors in a goroutine
	go func() {
		for err := range writeAPI.Errors() {
			logger.Error("influxdb async write error", zap.Error(err))
		}
	}()

	return &InfluxDBRepository{
		client:   client,
		writeAPI: writeAPI,
		org:      org,
		bucket:   bucket,
		logger:   logger,

		positions: newPositionSampler(positionSampleHz),
	}
}

// Write persists a TrackObservation as one raw_detections point per
// Detection, and the boxes the sampler picks as track_positions points.
func (r *InfluxDBRepository) Write(ctx context.Context, obs domain.TrackObservation) error {
	ts, err := time.Parse(time.RFC3339, obs.Timestamp)
	if err != nil {
		r.logger.Warn("could not parse timestamp, using now", zap.String("raw", obs.Timestamp), zap.Error(err))
		ts = time.Now()
	}

	for _, det := range obs.Detections {
		p := influxdb2.NewPoint(
			"raw_detections",
			withCamera(map[string]string{
				"channel_id":      obs.ChannelID,
				"object_track_id": det.ObjectTrackID,
				"class_type":      det.ClassType,
			}, obs.CameraID),
			detectionFields(det),
			ts,
		)
		r.writeAPI.WritePoint(p)

		if r.positions.shouldStore(obs, det, ts) {
			r.writeAPI.WritePoint(influxdb2.NewPoint(
				"track_positions",
				withCamera(map[string]string{
					"channel_id": obs.ChannelID,
					"track_id":   det.ObjectTrackID,
				}, obs.CameraID),
				positionFields(det),
				ts,
			))
		}
	}
	return nil
}

// positionFields builds the InfluxDB fields of a track_positions point: the
// box in normalised image units.
func positionFields(det domain.Detection) map[string]interface{} {
	return map[string]interface{}{
		"top":    det.BoundingBoxTop,
		"bottom": det.BoundingBoxBottom,
		"left":   det.BoundingBoxLeft,
		"right":  det.BoundingBoxRight,
	}
}

// detectionFields builds the InfluxDB fields for a raw detection. Only humans
// get carries_bag, because the attribute does not apply to other classes.
func detectionFields(det domain.Detection) map[string]interface{} {
	fields := map[string]interface{}{
		"class_score": det.ClassScore,
	}
	if det.ClassType == domain.ClassHuman {
		fields["carries_bag"] = det.CarriesBag
	}
	return fields
}

// WriteEvent persists an EventRecord (e.g. track_started, track_ended).
func (r *InfluxDBRepository) WriteEvent(ctx context.Context, event domain.EventRecord) error {
	ts, err := time.Parse(time.RFC3339Nano, event.Timestamp)
	if err != nil {
		ts = time.Now()
	}

	p := influxdb2.NewPoint(
		"track_events",
		eventTags(event),
		eventFields(event),
		ts,
	)
	r.writeAPI.WritePoint(p)
	return nil
}

// eventTags returns the tags of a track_events point. near_other_track also
// tags the second track, so that the events of one track with several others
// in the same frame are separate points and none overwrites another. For the
// same reason entered_zone and exited_zone tag the zone, since a track can
// enter several overlapping zones in one frame, and zone_object_count tags
// the zone and class, since one frame can change several counts.
func eventTags(event domain.EventRecord) map[string]string {
	tags := map[string]string{"event_type": event.EventType}
	// unusual_sound_level has no channel or class. An empty tag value is
	// not valid line protocol, so the tag is left out instead.
	if event.ChannelID != "" {
		tags["channel_id"] = event.ChannelID
	}
	if event.ObjectType != "" {
		tags["object_type"] = event.ObjectType
	}
	// zone_object_count describes a zone, not a track, so it has no track ID.
	if event.TrackID != "" {
		tags["track_id"] = event.TrackID
	}
	if event.OtherTrackID != "" {
		tags["track_id_2"] = event.OtherTrackID
		tags["object_type_2"] = event.OtherObjectType
	}
	if event.ZoneID != "" {
		tags["zone_id"] = event.ZoneID
	}
	if event.LineID != "" {
		tags["line_id"] = event.LineID
	}
	return withCamera(tags, event.CameraID)
}

// withCamera adds the camera_id tag to tags, since cameras share channel
// IDs. A point from a sender without camera IDs gets no tag, which leaves
// the choice of camera to Part 2.
func withCamera(tags map[string]string, cameraID string) map[string]string {
	if cameraID != "" {
		tags["camera_id"] = cameraID
	}
	return tags
}

// eventFields builds the InfluxDB fields for an event. The event ID is a
// field rather than a tag so that each event does not create a new series.
// An optional value is written only when the event has it.
func eventFields(event domain.EventRecord) map[string]interface{} {
	fields := map[string]interface{}{
		"event_id": event.EventID,
	}
	if d := event.Detection; d != nil {
		fields["class_score"] = d.ClassScore
	}
	addBoxFields(fields, "bounding_box", event.Detection)
	addMotionFields(fields, event)
	addBagFields(fields, event)
	addPositionFields(fields, "position_1", event.Position)
	addPositionFields(fields, "position_2", event.OtherPosition)
	setIf(fields, "distance", event.Distance)
	setIf(fields, "aspect_ratio", event.AspectRatio)
	setIf(fields, "aspect_ratio_before", event.AspectRatioBefore)
	addBoxFields(fields, "bounding_box_before", event.DetectionBefore)
	setIfNotEmpty(fields, "direction", event.Direction)
	setIf(fields, "object_count", event.ObjectCount)
	// A field, not a tag, so a count written after a stream outage stays
	// in the same series as the zone's other counts.
	setIfNotEmpty(fields, "reason", event.Reason)
	addSoundFields(fields, event)
	return fields
}

// addMotionFields adds the velocity, acceleration and direction change
// fields of the motion events.
func addMotionFields(fields map[string]interface{}, event domain.EventRecord) {
	setIf(fields, "velocity", event.Velocity)
	setIf(fields, "velocity_x", event.VelocityX)
	setIf(fields, "velocity_y", event.VelocityY)
	setIf(fields, "acceleration", event.Acceleration)
	setIf(fields, "angular_change", event.DirectionChange)
	setIf(fields, "total_angular_change", event.TotalDirectionChange)
	setIf(fields, "initial_velocity", event.InitialVelocity)
	setIf(fields, "measurement_interval", event.MeasurementInterval)
	setIf(fields, "lateral_acceleration", event.LateralAcceleration)
	setIf(fields, "lateral_jerk", event.LateralJerk)
}

// addBagFields adds the fields of the bag_picked_up and bag_left events.
func addBagFields(fields map[string]interface{}, event domain.EventRecord) {
	addPositionFields(fields, "pickup_position", event.PickupPosition)
	addPositionFields(fields, "detachment_position", event.DetachmentPosition)
	addPositionFields(fields, "current_human_position", event.CurrentHumanPosition)
	addBoxFields(fields, "detachment_bounding_box", event.DetachmentDetection)
	setIfNotEmpty(fields, "detachment_time", event.DetachmentTime)
}

// addSoundFields adds the fields of an unusual_sound_level event.
func addSoundFields(fields map[string]interface{}, event domain.EventRecord) {
	setIfNotEmpty(fields, "audio_source", event.AudioSource)
	setIf(fields, "max_level_dba", event.SoundLevelDBA)
	setIf(fields, "duration_seconds", event.SoundDuration)
	setIf(fields, "reached_max_length", event.ReachedMaxLength)
}

// setIf adds the value v points to as the field name, if v is not nil. The
// field keeps v's type, so InfluxDB stores it as before.
func setIf[T any](fields map[string]interface{}, name string, v *T) {
	if v != nil {
		fields[name] = *v
	}
}

// setIfNotEmpty adds s as the field name, if s is not empty.
func setIfNotEmpty(fields map[string]interface{}, name, s string) {
	if s != "" {
		fields[name] = s
	}
}

// addPositionFields adds a position as two fields, if the event has it.
func addPositionFields(fields map[string]interface{}, name string, position *domain.Position) {
	if position == nil {
		return
	}
	fields[name+"_x"] = position.X
	fields[name+"_y"] = position.Y
}

// addBoxFields adds a detection's bounding box as four fields, if the event has it.
func addBoxFields(fields map[string]interface{}, name string, det *domain.Detection) {
	if det == nil {
		return
	}
	fields[name+"_top"] = det.BoundingBoxTop
	fields[name+"_bottom"] = det.BoundingBoxBottom
	fields[name+"_left"] = det.BoundingBoxLeft
	fields[name+"_right"] = det.BoundingBoxRight
}

// WriteFeature persists a finalized TrackFeature.
func (r *InfluxDBRepository) WriteFeature(ctx context.Context, feature domain.TrackFeature) error {
	ts, err := time.Parse(time.RFC3339Nano, feature.EndTime)
	if err != nil {
		ts = time.Now()
	}

	p := influxdb2.NewPoint(
		"track_features",
		withCamera(map[string]string{
			"channel_id":  feature.ChannelID,
			"track_id":    feature.TrackID,
			"object_type": feature.ObjectType,
		}, feature.CameraID),
		map[string]interface{}{
			"duration":            feature.Duration,
			"observation_count":   feature.ObservationCount,
			"start_x":             feature.StartX,
			"start_y":             feature.StartY,
			"end_x":               feature.EndX,
			"end_y":               feature.EndY,
			"average_image_speed": feature.AverageImageSpeed,
			"maximum_image_speed": feature.MaximumImageSpeed,
		},
		ts,
	)
	r.writeAPI.WritePoint(p)
	return nil
}

// Close flushes buffered points and releases resources.
func (r *InfluxDBRepository) Close() {
	r.writeAPI.Flush()
	r.client.Close()
}
