package repository

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
)

func p90Ptr(v float64) *float64 { return &v }

func groupBaselineFixture(validFrom time.Time, p90 float64) domain.BaselineRecord {
	rec := baselineFixture(validFrom)
	rec.EventTypeID = 10
	rec.MetricName = "group_sudden_movement_count"
	rec.Unit = "tracks_per_3s_window"
	rec.Statistics = domain.BaselineStatistics{Avg: 1.4, P50: 1, P90: p90Ptr(p90), P95: 2.5, P99: 3, Min: 1, Max: 3}
	return rec
}

// Requirement: U2-08-02
// A group baseline whose P90 threshold changed must write a new baseline row, while an
// unchanged P90 keeps the existing row.
func TestU2_08_02_BaselineUnchanged_ComparesP90(t *testing.T) {
	base := groupBaselineFixture(fixedNow, 2.0)
	open := *openFixture(base)
	cases := []struct {
		name string
		p90  *float64
		want bool
	}{
		{"same p90", p90Ptr(2.0), true},
		{"changed p90", p90Ptr(3.0), false},
		{"missing p90", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := base
			rec.Statistics.P90 = c.p90
			if got := BaselineUnchanged(open, rec, DefaultBaselineMaxAge); got != c.want {
				t.Errorf("BaselineUnchanged = %v; want %v", got, c.want)
			}
		})
	}
}

// Requirement: U2-08-02
// P90 is serialized only when set, preserving existing baselines' JSON shape.
func TestU2_08_02_P90IsStoredInStatisticsJSON(t *testing.T) {
	groupStats := groupBaselineFixture(fixedNow, 2.5).Statistics
	otherStats := baselineFixture(fixedNow).Statistics

	groupJSON, err := json.Marshal(groupStats)
	if err != nil {
		t.Fatal(err)
	}
	otherJSON, err := json.Marshal(otherStats)
	if err != nil {
		t.Fatal(err)
	}

	if want := `{"avg":1.4,"p50":1,"p90":2.5,"p95":2.5,"p99":3,"min":1,"max":3}`; string(groupJSON) != want {
		t.Errorf("group statistics = %s; want %s", groupJSON, want)
	}
	if want := `{"avg":10.5,"p50":9,"p95":20,"p99":25.25,"min":5,"max":30}`; string(otherJSON) != want {
		t.Errorf("other statistics = %s; want %s", otherJSON, want)
	}
}

// Requirement: U2-08-02
// P90 group-count baselines round-trip cleanly through PostgreSQL JSONB.
func TestU2_08_02_Integration_GroupP90BaselineStoredAndRetrieved(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	rec := groupBaselineFixture(time.Now().UTC().Add(-time.Hour), 2.5)
	rec.CameraID = uuid.New().String()
	id, err := repo.WriteBaseline(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}

	got, found, err := repo.LatestBaseline(ctx, BaselineLookup{
		CameraID: rec.CameraID, ChannelID: rec.ChannelID, ObjectType: rec.ObjectType,
		EventTypeID: rec.EventTypeID, MetricName: rec.MetricName,
		Weekday: rec.Weekday, TimeSlot: rec.TimeSlot, Timezone: rec.Timezone, BufferMinutes: rec.BufferMinutes,
	})
	if err != nil || !found || got.BaselineID != id {
		t.Fatalf("got = %+v, found = %v, err = %v; want baseline %s", got, found, err, id)
	}
	if got.Statistics.P90 == nil || *got.Statistics.P90 != 2.5 {
		t.Fatalf("statistics = %+v; want p90=2.5", got.Statistics)
	}
}

// Requirement: U2-08-04, U2-08-05
// Sudden group movement writes one atomic event+tracks+anomaly transaction linked
// to an active zone_version_id and multiple subject tracks, and retries stay idempotent.
func TestU2_08_05_Integration_SuddenGroupMovementMultiTrackPersistence(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	camID := uuid.NewString()
	channelID := "1"
	zoneID := uuid.NewString()
	zvID := uuid.NewString()
	t0 := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	t2 := t0.Add(2 * time.Second)

	if err := repo.EnsureCameraChannel(ctx, camID, channelID); err != nil {
		t.Fatal(err)
	}
	polyJSON, _ := json.Marshal([]geometry.Position{{X: 0, Y: 0}, {X: 0.5, Y: 0}, {X: 0.5, Y: 0.5}, {X: 0, Y: 0.5}})
	if _, err := repo.pool.Exec(ctx,
		`INSERT INTO zones (zone_id, camera_id, channel_id, name) VALUES ($1::uuid, $2::uuid, $3, 'group-zone')`,
		zoneID, camID, channelID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.pool.Exec(ctx,
		`INSERT INTO zone_versions (zone_version_id, zone_id, version_number, polygon, origin, valid_from)
		 VALUES ($1::uuid, $2::uuid, 1, $3::jsonb, 'user', $4)`,
		zvID, zoneID, string(polyJSON), t0.Add(-time.Hour),
	); err != nil {
		t.Fatal(err)
	}

	bRec := groupBaselineFixture(t0.Add(-time.Hour), 1.5)
	bRec.CameraID = camID
	bRec.ChannelID = channelID
	bRec.ZoneVersionID = &zvID
	bID, err := repo.WriteBaseline(ctx, bRec)
	if err != nil {
		t.Fatal(err)
	}

	eventID := uuid.NewString()
	anomalyID := uuid.NewString()
	p90Thresh := 1.5
	event := domain.EventRecord{
		EventID:       eventID,
		EventTypeID:   10,
		CameraID:      camID,
		ChannelID:     channelID,
		ZoneVersionID: &zvID,
		ObjectType:    "human",
		AssociatedTracks: []domain.TrackAssociation{
			{SourceTrackID: "track-a", ObjectType: "human", Role: "subject"},
			{SourceTrackID: "track-b", ObjectType: "human", Role: "subject"},
		},
		StartTime: t0,
		EndTime:   &t2,
		Attributes: map[string]any{
			"zone_id":                zoneID,
			"affected_object_count":  2,
			"affected_track_ids":     []string{"track-a", "track-b"},
			"acceleration_threshold": 2.5,
			"group_count_threshold":  1.5,
		},
		Metrics: []domain.EventMetric{
			{Name: "affected_object_count", Value: 2, Unit: "tracks"},
			{Name: "acceleration_threshold", Value: 2.5, Unit: "normalised_image_units_per_s2"},
			{Name: "group_count_threshold", Value: 1.5, Unit: "tracks"},
		},
		CreatedAt:   t2,
		IsAnomaly:   true,
		BaselineIDs: []string{bID},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID:      anomalyID,
		EventID:        eventID,
		BaselineID:     bID,
		ObjectType:     "human",
		AnomalyType:    "sudden_group_movement",
		ObservedValue:  2,
		ThresholdValue: &p90Thresh,
		BaselineP95:    2.5,
		Score:          0.75,
		ScoreMethod:    "percentile",
		RuleVersion:    "v1",
		Explanation:    "2 human tracks had sudden movement within 3s",
		DetectedAt:     t2,
	}

	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatal(err)
	}
	// Retry must deduplicate without duplicating events, anomalies, or tracks.
	if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
		t.Fatal(err)
	}

	var anomalyCount, trackLinkCount int
	if err := repo.pool.QueryRow(ctx, `SELECT count(*) FROM anomalies WHERE event_id = $1::uuid`, eventID).Scan(&anomalyCount); err != nil || anomalyCount != 1 {
		t.Fatalf("anomaly count = %d, err = %v; want 1", anomalyCount, err)
	}
	if err := repo.pool.QueryRow(ctx,
		`SELECT count(*) FROM event_tracks et JOIN tracks t ON et.track_id = t.track_id
		 WHERE et.event_id = $1::uuid AND et.role = 'subject' AND t.source_track_id IN ('track-a', 'track-b')`,
		eventID,
	).Scan(&trackLinkCount); err != nil || trackLinkCount != 2 {
		t.Fatalf("linked subject tracks = %d, err = %v; want 2", trackLinkCount, err)
	}
}
