package repository

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Requirement: U2-18-05
// BooleanEventHistory returns the camera's boolean events in the window,
// flagged or not, each with its zone whichever version it was in, and when the
// camera's history starts.
func TestU2_18_05_BooleanEventHistory_Integration(t *testing.T) {
	ctx, repo, camera, zone, versions := thresholdRuleDB(t)
	t.Cleanup(func() {
		if _, err := repo.pool.Exec(ctx, `DELETE FROM events WHERE camera_id = $1::uuid`, camera); err != nil {
			t.Errorf("clean up events: %v", err)
		}
	})
	base := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	event := func(eventType int, zoneVersion any, at time.Time, anomaly bool) {
		t.Helper()
		if _, err := repo.pool.Exec(ctx, `
			INSERT INTO events (camera_id, channel_id, event_type_id, zone_version_id, start_time, end_time, is_anomaly)
			VALUES ($1::uuid, '1', $2, $3::uuid, $4, $4, $5)`, camera, eventType, zoneVersion, at, anomaly); err != nil {
			t.Fatal(err)
		}
	}
	event(1, nil, base.Add(-48*time.Hour), false)        // loitering: starts the history, not boolean
	event(2, nil, base, true)                            // bag left outside zones, flagged
	event(2, versions[0], base.Add(time.Minute), false)  // in the zone's first version, not flagged
	event(6, versions[1], base.Add(2*time.Minute), true) // bag picked up, current version
	event(2, nil, base.Add(3*time.Hour), true)           // after the window

	history, err := repo.BooleanEventHistory(ctx, camera, base.Add(-time.Hour), base.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !history.FirstEvent.Equal(base.Add(-48 * time.Hour)) {
		t.Errorf("history starts %v; want the loitering event's time", history.FirstEvent)
	}
	if len(history.Events) != 3 {
		t.Fatalf("events = %+v; want the 3 bag events in the window", history.Events)
	}
	want := []BooleanEvent{
		{ChannelID: "1", EventTypeID: 2, Code: "left_behind", ZoneID: "", Time: base},
		{ChannelID: "1", EventTypeID: 2, Code: "left_behind", ZoneID: zone, Time: base.Add(time.Minute)},
		{ChannelID: "1", EventTypeID: 6, Code: "bag_picked_up", ZoneID: zone, Time: base.Add(2 * time.Minute)},
	}
	for i, e := range history.Events {
		if e.ChannelID != want[i].ChannelID || e.EventTypeID != want[i].EventTypeID || e.Code != want[i].Code || e.ZoneID != want[i].ZoneID || !e.Time.Equal(want[i].Time) {
			t.Errorf("event %d = %+v; want %+v", i, e, want[i])
		}
	}
}

// Requirement: U2-18-05, U2-09-02
// A tailgating event links both tracks as subjects. Its history names the
// class of the track that followed, as its anomaly does, whichever of the two
// random tracks.track_id sorts first and although the leader started first:
// by triggering_track_id, or for an event stored before Part 2 wrote it, by
// second_track_id.
func TestU2_18_05_Integration_TailgatingHistoryNamesTheFollowersClass(t *testing.T) {
	ctx, repo, camera, _, _ := thresholdRuleDB(t)
	t.Cleanup(func() {
		for _, sql := range []string{
			`DELETE FROM event_tracks WHERE event_id IN (SELECT event_id FROM events WHERE camera_id = $1::uuid)`,
			`DELETE FROM tracks WHERE camera_id = $1::uuid`,
			`DELETE FROM events WHERE camera_id = $1::uuid`,
		} {
			if _, err := repo.pool.Exec(ctx, sql, camera); err != nil {
				t.Errorf("clean up: %v", err)
			}
		}
	})
	base := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	n := 0
	// tailgating stores a car followed by a person and returns the class its
	// history names.
	tailgating := func(leaderSortsFirst bool, attributes string) string {
		t.Helper()
		n++
		at := base.Add(time.Duration(n) * time.Hour)
		ids := []string{uuid.NewString(), uuid.NewString()}
		if (ids[0] < ids[1]) != leaderSortsFirst {
			ids[0], ids[1] = ids[1], ids[0]
		}
		leader, follower := fmt.Sprintf("leader-%d", n), fmt.Sprintf("follower-%d", n)
		attributes = strings.NewReplacer("LEADER", leader, "FOLLOWER", follower).Replace(attributes)
		var event string
		if err := repo.pool.QueryRow(ctx, `
			INSERT INTO events (camera_id, channel_id, event_type_id, start_time, end_time, is_anomaly, attributes)
			VALUES ($1::uuid, '1', 23, $2, $2, true, $3::jsonb) RETURNING event_id::text`,
			camera, at, attributes).Scan(&event); err != nil {
			t.Fatal(err)
		}
		for i, track := range []struct{ id, source, class string }{{ids[0], leader, "Car"}, {ids[1], follower, "Human"}} {
			if _, err := repo.pool.Exec(ctx, `
				INSERT INTO tracks (track_id, source_track_id, camera_id, channel_id, object_type, start_time)
				VALUES ($1::uuid, $2, $3::uuid, '1', $4, $5)`,
				track.id, track.source, camera, track.class, at.Add(time.Duration(i-10)*time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := repo.pool.Exec(ctx, `
				INSERT INTO event_tracks (event_id, track_id, role) VALUES ($1::uuid, $2::uuid, 'subject')`,
				event, track.id); err != nil {
				t.Fatal(err)
			}
		}
		history, err := repo.BooleanEventHistory(ctx, camera, at, at.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if len(history.Events) != 1 || history.Events[0].Code != "tailgating" {
			t.Fatalf("events = %+v; want the tailgating event", history.Events)
		}
		return history.Events[0].ObjectType
	}

	for _, c := range []struct{ name, attributes string }{
		{"triggering track", `{"first_track_id": "LEADER", "second_track_id": "FOLLOWER", "triggering_track_id": "FOLLOWER"}`},
		{"stored before the triggering track", `{"first_track_id": "LEADER", "second_track_id": "FOLLOWER"}`},
	} {
		for _, leaderSortsFirst := range []bool{true, false} {
			if got := tailgating(leaderSortsFirst, c.attributes); got != "Human" {
				t.Errorf("%s, leader's track_id sorts first %v: class = %q; want the follower's, Human", c.name, leaderSortsFirst, got)
			}
		}
	}
}
