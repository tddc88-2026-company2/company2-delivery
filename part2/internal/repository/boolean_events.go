package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// BooleanEvent is one stored event of a boolean event type
// (event_types.is_boolean), such as a bag left behind.
type BooleanEvent struct {
	ChannelID   string
	EventTypeID int16
	// Code is the event type's code, such as "left_behind".
	Code string
	// ZoneID is the zone the event happened in, whichever version of it; empty
	// outside every zone.
	ZoneID string
	// ObjectType is the class of the event's subject track, such as "human",
	// for tailgating the track that followed; without one the event's
	// object_type attribute, as an unexpected class in a zone has, or empty.
	ObjectType string
	Time       time.Time
}

// BooleanEventHistory is a camera's boolean events in a window, and when the
// camera's stored history starts.
type BooleanEventHistory struct {
	Events []BooleanEvent
	// FirstEvent is the camera's earliest stored event of any type; zero when
	// it has none.
	FirstEvent time.Time
}

// triggeringTrackSQL is the source track ID of the subject track that names a
// boolean event's class: the triggering_track_id attribute, which tailgating
// sets to the following track (U2-09-02), or for a tailgating event stored
// before it did so, its second_track_id. Part 3 picks an event's subject track
// by the same rule, so both name the same class.
const triggeringTrackSQL = `COALESCE(e.attributes ->> 'triggering_track_id', e.attributes ->> 'second_track_id')`

// booleanEventsSQL reads the boolean events with the class of their subject
// track: the triggering track first, otherwise the earliest one, never one
// chosen by the order of the random tracks.track_id.
const booleanEventsSQL = `
		SELECT e.channel_id, e.event_type_id, et.code, COALESCE(zv.zone_id::text, ''),
		       COALESCE((SELECT t.object_type FROM event_tracks etr
		                 JOIN tracks t ON t.track_id = etr.track_id
		                 WHERE etr.event_id = e.event_id AND etr.role = 'subject'
		                 ORDER BY (t.source_track_id = ` + triggeringTrackSQL + `) IS NOT TRUE,
		                          t.start_time, t.source_track_id
		                 LIMIT 1),
		                e.attributes ->> 'object_type', ''),
		       e.start_time
		FROM events e
		JOIN event_types et ON et.event_type_id = e.event_type_id
		LEFT JOIN zone_versions zv ON zv.zone_version_id = e.zone_version_id
		WHERE e.camera_id = $1::uuid
		  AND et.is_boolean
		  AND e.start_time >= $2
		  AND e.start_time < $3
		ORDER BY e.start_time`

const firstCameraEventSQL = `SELECT MIN(start_time) FROM events WHERE camera_id = $1::uuid`

// BooleanEventHistory returns the camera's boolean events that started in
// [start, end), flagged or not, and the start of its stored history, for the
// occurrence-rate baselines (T2-18). Part 2 wrote these events itself, so they
// already carry their zone.
// Requirement: U2-18-05
func (r *PostgresRepository) BooleanEventHistory(ctx context.Context, cameraID string, start, end time.Time) (BooleanEventHistory, error) {
	var history BooleanEventHistory
	var first sql.NullTime
	if err := r.pool.QueryRow(ctx, firstCameraEventSQL, cameraID).Scan(&first); err != nil {
		return history, fmt.Errorf("read first event: %w", err)
	}
	if first.Valid {
		history.FirstEvent = first.Time.UTC()
	}
	rows, err := r.pool.Query(ctx, booleanEventsSQL, cameraID, start, end)
	if err != nil {
		return history, fmt.Errorf("read boolean events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var e BooleanEvent
		if err := rows.Scan(&e.ChannelID, &e.EventTypeID, &e.Code, &e.ZoneID, &e.ObjectType, &e.Time); err != nil {
			return history, fmt.Errorf("scan boolean event: %w", err)
		}
		history.Events = append(history.Events, e)
	}
	if err := rows.Err(); err != nil {
		return history, fmt.Errorf("read boolean events: %w", err)
	}
	return history, nil
}
