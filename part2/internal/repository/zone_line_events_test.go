package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

const lineCrossingsHeader = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string,string,double,double\n" +
	"#group,false,false,false,true,true,true,true,true,false,false,false,false\n" +
	"#default,_result,,,,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,track_id,line_id,event_id,direction,position_1_x,position_1_y\n"

// Requirement: U2-28-01, U2-28-02
// Part 1 writes line_crossed with the line as a tag and the direction and
// crossing point as fields (part1/README.md). QueryLineCrossings reads them in
// time order and skips crossings without a line, track or known direction.
func TestU2_28_01_QueryLineCrossingsReadsLineDirectionAndPosition(t *testing.T) {
	var query string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		query = body.Query
		w.Header().Set("Content-Type", "text/csv")
		_, _ = fmt.Fprint(w, lineCrossingsHeader+
			",,0,2026-10-13T10:12:00Z,1,line_crossed,Car,track-2,line-1,e2,b_to_a,0.3,0.7\n"+
			",,0,2026-10-13T10:10:00Z,1,line_crossed,Human,track-1,line-1,e1,a_to_b,0.5,0.4\n"+
			",,0,2026-10-13T10:13:00Z,1,line_crossed,Human,track-3,,e3,a_to_b,0.5,0.4\n"+
			",,0,2026-10-13T10:14:00Z,1,line_crossed,Human,track-4,line-1,e4,sideways,0.5,0.4\n")
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()

	got, err := reader.QueryLineCrossings(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `r.event_type == "line_crossed"`) || !strings.Contains(query, `r._field == "direction"`) {
		t.Errorf("query = %s; want line_crossed with its direction", query)
	}
	if len(got) != 2 {
		t.Fatalf("crossings = %+v; want the two with line, track and direction", got)
	}
	first := got[0]
	if first.TrackID != "track-1" || first.LineID != "line-1" || first.Direction != "a_to_b" ||
		!first.HasPosition || first.X != 0.5 || first.Y != 0.4 || first.ObjectType != "Human" || first.EventID != "e1" {
		t.Errorf("first = %+v; want track-1 crossing line-1 from A to B at (0.5, 0.4), event e1", first)
	}
	if got[1].Direction != "b_to_a" || got[1].TrackID != "track-2" {
		t.Errorf("second = %+v; want track-2 from B to A", got[1])
	}
}

// Requirement: U2-28-02, U2-26-01
// A line crossing is stored with its line version, and the boolean event
// history names the class of its subject track, so rates and rules can be per
// class. The line's versions are read for a window.
func TestU2_28_02_LineCrossingStoresItsLine_Integration(t *testing.T) {
	ctx, repo, camera, _, versions := thresholdRuleDB(t)
	var line, lineVersion string
	if err := repo.pool.QueryRow(ctx,
		`INSERT INTO lines (camera_id, channel_id, name) VALUES ($1::uuid, '1', 'Gate') RETURNING line_id::text`,
		camera).Scan(&line); err != nil {
		t.Fatal(err)
	}
	if err := repo.pool.QueryRow(ctx, `
		INSERT INTO line_versions (line_id, version_number, points, valid_from)
		VALUES ($1::uuid, 1, '[{"x":0,"y":0.5},{"x":1,"y":0.5}]'::jsonb, now() - interval '1 day')
		RETURNING line_version_id::text`, line).Scan(&lineVersion); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for _, sql := range []string{
			`DELETE FROM anomalies WHERE event_id IN (SELECT event_id FROM events WHERE camera_id = $1::uuid)`,
			`DELETE FROM event_tracks WHERE event_id IN (SELECT event_id FROM events WHERE camera_id = $1::uuid)`,
			`DELETE FROM events WHERE camera_id = $1::uuid`,
			`DELETE FROM tracks WHERE camera_id = $1::uuid`,
			`DELETE FROM line_versions WHERE line_id IN (SELECT line_id FROM lines WHERE camera_id = $1::uuid)`,
			`DELETE FROM lines WHERE camera_id = $1::uuid`,
		} {
			if _, err := repo.pool.Exec(ctx, sql, camera); err != nil {
				t.Errorf("clean up: %v", err)
			}
		}
	})

	now := time.Now().UTC().Truncate(time.Second)
	lines, err := repo.LineVersionsInWindow(ctx, camera, "1", now.Add(-time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].LineVersionID != lineVersion || lines[0].LineID != line || len(lines[0].Points) != 2 {
		t.Fatalf("line versions = %+v; want the Gate line's version", lines)
	}
	// Requirement: U2-09-01. No line has tailgating enabled until the user
	// enables it, and the setting is read with every version of the line.
	if lines[0].TailgatingEnabled {
		t.Errorf("a new line has tailgating enabled; want it off by default")
	}
	if _, err := repo.pool.Exec(ctx, `UPDATE lines SET tailgating_enabled = true WHERE line_id = $1::uuid`, line); err != nil {
		t.Fatal(err)
	}
	if lines, err = repo.LineVersionsInWindow(ctx, camera, "1", now.Add(-time.Hour), now); err != nil || len(lines) != 1 || !lines[0].TailgatingEnabled {
		t.Fatalf("line versions = %+v, error = %v; want tailgating enabled", lines, err)
	}

	at := now.Add(-10 * time.Minute)
	event := domain.EventRecord{
		EventID: uuid.NewString(), EventTypeID: 20, CameraID: camera, ChannelID: "1",
		ZoneVersionID: &versions[1], LineVersionID: &lineVersion, ObjectType: "car", TrackID: "c1",
		StartTime: at, EndTime: &at, Attributes: map[string]any{"direction": "a_to_b"}, CreatedAt: at,
		AssociatedTracks: []domain.TrackAssociation{{SourceTrackID: "c1", ObjectType: "car", Role: "subject"}},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: event.EventID, ObjectType: "car", AnomalyType: "line_crossed",
		ObservedValue: 1, Score: 1, ScoreMethod: "rule_trigger", RuleVersion: "v1", Explanation: "test", DetectedAt: at,
	}
	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatal(err)
	}
	var storedLine, storedZone string
	if err := repo.pool.QueryRow(ctx,
		`SELECT line_version_id::text, zone_version_id::text FROM events WHERE event_id = $1::uuid`,
		event.EventID).Scan(&storedLine, &storedZone); err != nil {
		t.Fatal(err)
	}
	if storedLine != lineVersion || storedZone != versions[1] {
		t.Errorf("stored line %s and zone %s; want %s and %s", storedLine, storedZone, lineVersion, versions[1])
	}

	history, err := repo.BooleanEventHistory(ctx, camera, at.Add(-time.Minute), at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Events) != 1 || history.Events[0].Code != "line_crossed" || history.Events[0].ObjectType != "car" {
		t.Errorf("history = %+v; want the car's line crossing", history.Events)
	}
}

const soundLevelsHeader = "#datatype,string,long,dateTime:RFC3339,string,string,string,double,double,boolean\n" +
	"#group,false,false,false,true,false,false,false,false,false\n" +
	"#default,_result,,,,,,,,\n" +
	",result,table,_time,event_type,event_id,audio_source,max_level_dba,duration_seconds,reached_max_length\n"

// Requirement: U2-24-01, U2-24-02
// Part 1 writes unusual_sound_level without a channel, track or class, with
// the level, length and source as fields (part1/README.md). QuerySoundLevels
// reads them in time order on the camera's channel 1, keeps a missing level
// missing, and skips sounds without a length.
func TestU2_24_01_QuerySoundLevelsReadsLevelAndLength(t *testing.T) {
	var query string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		query = body.Query
		w.Header().Set("Content-Type", "text/csv")
		_, _ = fmt.Fprint(w, soundLevelsHeader+
			",,0,2026-10-13T10:12:00Z,unusual_sound_level,e2,AudioDevice0Input0,,30,true\n"+
			",,0,2026-10-13T10:10:00Z,unusual_sound_level,e1,AudioDevice0Input0,68.354507,27.541,false\n"+
			",,0,2026-10-13T10:13:00Z,unusual_sound_level,e3,AudioDevice0Input0,70,,false\n")
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()

	got, err := reader.QuerySoundLevels(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `r.event_type == "unusual_sound_level"`) || !strings.Contains(query, `r._field == "max_level_dba"`) {
		t.Errorf("query = %s; want unusual_sound_level with its level", query)
	}
	if len(got) != 2 {
		t.Fatalf("sounds = %+v; want the two with a length", got)
	}
	first := got[0]
	if first.EventID != "e1" || first.ChannelID != "1" || first.AudioSource != "AudioDevice0Input0" ||
		first.MaxLevelDBA == nil || *first.MaxLevelDBA != 68.354507 || first.DurationSeconds != 27.541 || first.ReachedMaxLength {
		t.Errorf("first = %+v; want e1 on channel 1 at 68.354507 dBA for 27.541 s", first)
	}
	if got[1].MaxLevelDBA != nil || !got[1].ReachedMaxLength || got[1].DurationSeconds != 30 {
		t.Errorf("second = %+v; want no level, 30 s, maximum length reached", got[1])
	}
}

// Requirement: U2-24-01, U2-24-02
// A sound has no track or zone. It is stored with its level and length, the
// boolean event history lists it by its code for the rate baselines, and a
// Don't flag rule for the camera's sounds matches it.
func TestU2_24_02_SoundIsStoredWithoutTrack_Integration(t *testing.T) {
	ctx, repo, camera, _, _ := thresholdRuleDB(t)
	t.Cleanup(func() {
		ctx := context.Background()
		for _, sql := range []string{
			`DELETE FROM anomalies WHERE event_id IN (SELECT event_id FROM events WHERE camera_id = $1::uuid)`,
			`DELETE FROM events WHERE camera_id = $1::uuid`,
			`DELETE FROM threshold_overrides WHERE camera_id = $1::uuid`,
		} {
			if _, err := repo.pool.Exec(ctx, sql, camera); err != nil {
				t.Errorf("clean up: %v", err)
			}
		}
	})

	at := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	end := at.Add(27541 * time.Millisecond)
	event := domain.EventRecord{
		EventID: uuid.NewString(), EventTypeID: 21, CameraID: camera, ChannelID: "1", ObjectType: "sound",
		StartTime: at, EndTime: &end, CreatedAt: at,
		Attributes: map[string]any{"max_level_dba": 68.354507, "duration_seconds": 27.541, "source_event_id": "e1"},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: event.EventID, ObjectType: "sound", AnomalyType: "unusual_sound_level",
		ObservedValue: 68.354507, Score: 1, ScoreMethod: "rule_trigger", RuleVersion: "v1", Explanation: "test", DetectedAt: at,
	}
	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatal(err)
	}
	var level float64
	var tracks int
	if err := repo.pool.QueryRow(ctx, `
		SELECT (e.attributes ->> 'max_level_dba')::float8,
		       (SELECT count(*) FROM event_tracks et WHERE et.event_id = e.event_id)
		FROM events e JOIN anomalies a ON a.event_id = e.event_id
		WHERE e.event_id = $1::uuid AND e.is_anomaly`, event.EventID).Scan(&level, &tracks); err != nil {
		t.Fatal(err)
	}
	if level != 68.354507 || tracks != 0 {
		t.Errorf("stored level %v with %d tracks; want 68.354507 and none", level, tracks)
	}

	history, err := repo.BooleanEventHistory(ctx, camera, at.Add(-time.Minute), at.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Events) != 1 || history.Events[0].Code != "unusual_sound_level" || history.Events[0].ZoneID != "" {
		t.Errorf("history = %+v; want the sound outside every zone", history.Events)
	}

	if _, err := repo.pool.Exec(ctx, `
		INSERT INTO threshold_overrides (event_type_id, camera_id, object_type, mode)
		VALUES (21, $1::uuid, 'sound', 'ignore')`, camera); err != nil {
		t.Fatal(err)
	}
	o, found, err := repo.ThresholdOverride(ctx, OverrideLookup{
		CameraID: camera, ChannelID: "1", ObjectType: "sound", EventTypeID: 21,
		MetricName: "occurrence_rate", Weekday: 1, TimeSlot: 0, At: time.Now(),
	})
	if err != nil || !found || o.Mode != domain.OverrideIgnore {
		t.Errorf("rule = %+v, %v, %v; want the camera's Don't flag rule", o, found, err)
	}
}

const nearOtherTracksHeader = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string,string,double\n" +
	"#group,false,false,false,true,true,true,true,true,true,false,false\n" +
	"#default,_result,,,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,track_id,track_id_2,object_type_2,event_id,distance\n"

// Requirement: U2-09-01
// Part 1 writes near_other_track with the second track as the tag
// track_id_2, and the event ID and distance as fields
// (docs/system/influxdb-schema.md). QueryNearOtherTracks reads both tracks,
// the trimmed event ID and the distance in time order, and skips a pair
// without both track IDs, so tailgating can match the pair and stores the
// event ID without padding.
func TestU2_09_01_QueryNearOtherTracksReadsBothTracksEventAndDistance(t *testing.T) {
	var query string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		query = body.Query
		w.Header().Set("Content-Type", "text/csv")
		_, _ = fmt.Fprint(w, nearOtherTracksHeader+
			",,0,2026-10-13T10:12:00Z,1,near_other_track,Human,track-3,track-4,Human,n2,0.08\n"+
			",,0,2026-10-13T10:10:00Z,1,near_other_track,Human,track-1,track-2,Human, n1 ,0.05\n"+
			",,0,2026-10-13T10:13:00Z,1,near_other_track,Human,track-5,,Human,n3,0.04\n")
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()

	got, err := reader.QueryNearOtherTracks(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `r.event_type == "near_other_track"`) || !strings.Contains(query, `r._field == "distance"`) {
		t.Errorf("query = %s; want near_other_track with its distance", query)
	}
	if len(got) != 2 {
		t.Fatalf("near tracks = %+v; want the two with both track IDs", got)
	}
	first := got[0]
	if first.TrackID != "track-1" || first.TrackID2 != "track-2" || first.EventID != "n1" ||
		first.Distance == nil || *first.Distance != 0.05 || first.ChannelID != "1" ||
		!first.Time.Equal(time.Date(2026, 10, 13, 10, 10, 0, 0, time.UTC)) {
		t.Errorf("first = %+v; want track-1 near track-2 at 10:10, event n1, distance 0.05", first)
	}
	if got[1].TrackID != "track-3" || got[1].TrackID2 != "track-4" || got[1].EventID != "n2" {
		t.Errorf("second = %+v; want track-3 near track-4, event n2", got[1])
	}
}
