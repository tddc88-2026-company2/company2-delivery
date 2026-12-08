package repository

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// Requirement: U2-09-02
// Possible tailgating needs its own event type. This test proves the migration keeps
// the house style: a transaction, a RAISE EXCEPTION guard instead of overwriting a
// conflicting ID or code, event type 23 as a boolean composite event, and a down file
// that deletes no event type.
func TestU2_09_02_TailgatingEventTypeMigrationFiles(t *testing.T) {
	up, err := migrations.FS.ReadFile("000029_add_tailgating.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BEGIN;", "RAISE EXCEPTION", "(23, 'tailgating'", "'composite_event', true)", "tailgating_enabled BOOLEAN NOT NULL DEFAULT false", "COMMIT;"} {
		if !strings.Contains(string(up), want) {
			t.Errorf("up migration missing %q", want)
		}
	}
	down, err := migrations.FS.ReadFile("000029_add_tailgating.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(string(down)), "DELETE FROM") {
		t.Error("down migration deletes data; historical events may reference the event type")
	}
}

// Requirement: U2-09-02, U2-09-03
// This test proves against PostgreSQL that the migrations install event type 23
// tailgating as a boolean composite event, and that WriteAnomaly stores a possible
// tailgating event on its line version with every value read back: camera, channel,
// start and end time, line ID and version, direction, both tracks in order with their
// crossing times, the gap, the source event IDs and which two tracks are linked. A second
// write keeps the first. The event is built by hand like writeTailgating builds it, so
// this covers the storage and the schema; TestU2_09_01_TwoNearTracksCrossingCloseInTimeArePossibleTailgating
// covers the values writeTailgating puts in it.
func TestU2_09_03_TailgatingIsStored_Integration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("Skipping live database test: DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatalf("connect and migrate: %v", err)
	}
	defer repo.Close()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // runs after the clean-up below, which needs the pool

	var code, category string
	var isBoolean bool
	if err := pool.QueryRow(ctx, `SELECT code, category, is_boolean FROM event_types WHERE event_type_id = 23`).Scan(&code, &category, &isBoolean); err != nil {
		t.Fatal(err)
	}
	if code != "tailgating" || category != "composite_event" || !isBoolean {
		t.Fatalf("event type 23 = %s/%s/is_boolean=%v; want tailgating/composite_event/true", code, category, isBoolean)
	}

	camera, now := uuid.NewString(), time.Now().UTC().Truncate(time.Microsecond)
	if err := repo.EnsureCameraChannel(ctx, camera, "1"); err != nil {
		t.Fatal(err)
	}
	lineID, lineVersionID := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO lines (line_id, camera_id, channel_id, name, tailgating_enabled)
		VALUES ($1::uuid, $2::uuid, '1', 'Entrance', true)`, lineID, camera); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO line_versions (line_version_id, line_id, version_number, points, valid_from)
		VALUES ($1::uuid, $2::uuid, 1, '[{"x":0.2,"y":0.5},{"x":0.8,"y":0.5}]'::jsonb, $3)`, lineVersionID, lineID, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, sql := range []string{
			`DELETE FROM anomalies WHERE event_id IN (SELECT event_id FROM events WHERE camera_id = $1::uuid)`,
			`DELETE FROM event_tracks WHERE event_id IN (SELECT event_id FROM events WHERE camera_id = $1::uuid)`,
			`DELETE FROM events WHERE camera_id = $1::uuid`,
			`DELETE FROM tracks WHERE camera_id = $1::uuid`,
			`DELETE FROM line_versions WHERE line_id IN (SELECT line_id FROM lines WHERE camera_id = $1::uuid)`,
			`DELETE FROM lines WHERE camera_id = $1::uuid`,
		} {
			if _, err := pool.Exec(context.Background(), sql, camera); err != nil {
				t.Errorf("clean up: %v", err)
			}
		}
	})

	first, second := now.Add(-2*time.Second), now
	eventID := uuid.NewString()
	event := domain.EventRecord{
		EventID: eventID, EventTypeID: 23, CameraID: camera, ChannelID: "1", LineVersionID: &lineVersionID,
		ObjectType: "human", TrackID: "track-b", StartTime: first, EndTime: &second, CreatedAt: second, IsAnomaly: true,
		Attributes: map[string]any{
			"line_id": lineID, "line_version_id": lineVersionID, "direction": "a_to_b",
			"first_track_id": "track-a", "second_track_id": "track-b",
			"first_crossed_at": first.Format(time.RFC3339Nano), "second_crossed_at": second.Format(time.RFC3339Nano),
			"gap_seconds": 2.0, "line_crossed_event_ids": []string{"lc-a", "lc-b"}, "near_other_track_event_id": "near-a-b",
		},
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: "track-a", ObjectType: "human", Role: "subject"},
			{SourceTrackID: "track-b", ObjectType: "human", Role: "subject"},
		},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: eventID, ObjectType: "human", AnomalyType: "tailgating",
		ObservedValue: 1, Score: 1, ScoreMethod: "rule_trigger", RuleVersion: "v1",
		Explanation: "Possible tailgating", DetectedAt: second,
	}
	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatalf("WriteAnomaly: %v", err)
	}
	retry := event
	retry.Attributes = map[string]any{"gap_seconds": 99.0}
	if _, err := repo.WriteAnomaly(ctx, retry, anomaly); err != nil {
		t.Fatalf("WriteAnomaly retry: %v", err)
	}

	var gotType int
	var gotCamera, gotChannel, gotLineVersion, gotLineID, gotAttrLineVersion, gotDirection, gotFirst, gotSecond string
	var gotFirstAt, gotSecondAt, gotGap, gotNear, gotCrossings string
	var gotStart, gotEnd time.Time
	var isAnomaly bool
	if err := pool.QueryRow(ctx, `SELECT event_type_id, camera_id::text, channel_id, line_version_id::text, is_anomaly,
		start_time, end_time,
		attributes->>'line_id', attributes->>'line_version_id', attributes->>'direction',
		attributes->>'first_track_id', attributes->>'second_track_id',
		attributes->>'first_crossed_at', attributes->>'second_crossed_at',
		attributes->>'gap_seconds', attributes->>'near_other_track_event_id', attributes->>'line_crossed_event_ids'
		FROM events WHERE event_id = $1::uuid`, eventID).
		Scan(&gotType, &gotCamera, &gotChannel, &gotLineVersion, &isAnomaly, &gotStart, &gotEnd,
			&gotLineID, &gotAttrLineVersion, &gotDirection, &gotFirst, &gotSecond,
			&gotFirstAt, &gotSecondAt, &gotGap, &gotNear, &gotCrossings); err != nil {
		t.Fatal(err)
	}
	if gotType != 23 || gotCamera != camera || gotChannel != "1" || gotLineVersion != lineVersionID || !isAnomaly {
		t.Errorf("stored event = type %d, camera %s, channel %s, line version %s, anomaly %v; want 23, %s, 1, %s, true",
			gotType, gotCamera, gotChannel, gotLineVersion, isAnomaly, camera, lineVersionID)
	}
	if !gotStart.Equal(first) || !gotEnd.Equal(second) {
		t.Errorf("stored times = %v to %v; want the first crossing %v to the second %v", gotStart, gotEnd, first, second)
	}
	if gotLineID != lineID || gotAttrLineVersion != lineVersionID || gotDirection != "a_to_b" ||
		gotFirst != "track-a" || gotSecond != "track-b" ||
		gotFirstAt != first.Format(time.RFC3339Nano) || gotSecondAt != second.Format(time.RFC3339Nano) ||
		gotGap != "2" || gotNear != "near-a-b" || gotCrossings != `["lc-a", "lc-b"]` {
		t.Errorf("stored attributes = line %s (version %s), %s, %s then %s, crossed at %s and %s, gap %s, near %s, crossings %s",
			gotLineID, gotAttrLineVersion, gotDirection, gotFirst, gotSecond, gotFirstAt, gotSecondAt, gotGap, gotNear, gotCrossings)
	}

	rows, err := pool.Query(ctx, `SELECT t.source_track_id, et.role FROM event_tracks et
		JOIN tracks t ON t.track_id = et.track_id
		WHERE et.event_id = $1::uuid ORDER BY t.source_track_id`, eventID)
	if err != nil {
		t.Fatal(err)
	}
	var tracks []string
	for rows.Next() {
		var source, role string
		if err := rows.Scan(&source, &role); err != nil {
			t.Fatal(err)
		}
		tracks = append(tracks, source+"/"+role)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(tracks, ",") != "track-a/subject,track-b/subject" {
		t.Errorf("stored tracks = %v; want track-a and track-b, both subjects, after the retry", tracks)
	}
	var anomalies int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM anomalies WHERE event_id = $1::uuid`, eventID).Scan(&anomalies); err != nil {
		t.Fatal(err)
	}
	if anomalies != 1 {
		t.Errorf("anomalies = %d; want one after the retry", anomalies)
	}
}
