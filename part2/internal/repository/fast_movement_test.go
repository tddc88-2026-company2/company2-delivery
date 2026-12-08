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
)

// Requirement: U2-13-03, U2-13-04
// Proves fast_movement events, event_metrics, tracks link, and attributes
// (including peak position) persist cleanly in one transaction and retry without
// duplicating rows.
func TestU2_13_04_Integration_FastMovementMetricsAndAttributesAreStoredOnce(t *testing.T) {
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

	at := time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC)
	camID := uuid.NewString()
	threshold := 0.80
	event := domain.EventRecord{
		EventID: uuid.NewString(), EventTypeID: 7, CameraID: camID, ChannelID: "gate-1",
		ObjectType: "human", TrackID: "fast-track-1", StartTime: at, EndTime: &at, CreatedAt: at,
		Attributes: map[string]any{
			"top_speed":   1.25,
			"object_type": "human",
			"position":    map[string]any{"x": 0.62, "y": 0.41},
		},
		Metrics: []domain.EventMetric{
			{Name: "top_speed", Value: 1.25, Unit: "normalised_image_units_per_s"},
		},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.NewString(), EventID: event.EventID, ObjectType: "human",
		AnomalyType: "fast_movement", ObservedValue: 1.25, ThresholdValue: &threshold,
		BaselineP95: threshold, Score: 0.75, ScoreMethod: "percentile", RuleVersion: "v1",
		Explanation: "Human track reached top speed 1.25 image units/s.", DetectedAt: at,
	}
	for range 2 {
		if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
			t.Fatal(err)
		}
	}

	assertFastMovementPersistedOnce(t, ctx, repo, event.EventID, camID)
}

func assertFastMovementPersistedOnce(t *testing.T, ctx context.Context, repo *PostgresRepository, eventID, camID string) {
	t.Helper()
	var anomalyCount, metricCount int
	if err := repo.pool.QueryRow(ctx, "SELECT count(*) FROM anomalies WHERE event_id = $1::uuid", eventID).Scan(&anomalyCount); err != nil || anomalyCount != 1 {
		t.Fatalf("anomalies count = %d, err = %v; want 1", anomalyCount, err)
	}
	if err := repo.pool.QueryRow(ctx, "SELECT count(*) FROM event_metrics WHERE event_id = $1::uuid", eventID).Scan(&metricCount); err != nil || metricCount != 1 {
		t.Fatalf("event_metrics count = %d, err = %v; want 1", metricCount, err)
	}
	assertTopSpeedMetricAndTrack(t, ctx, repo, eventID, camID)
}

func assertTopSpeedMetricAndTrack(t *testing.T, ctx context.Context, repo *PostgresRepository, eventID, camID string) {
	t.Helper()
	got := domain.EventMetric{Name: "top_speed"}
	if err := repo.pool.QueryRow(ctx, "SELECT value, unit FROM event_metrics WHERE event_id = $1::uuid AND metric_name = 'top_speed'", eventID).Scan(&got.Value, &got.Unit); err != nil {
		t.Fatal(err)
	}
	if got != (domain.EventMetric{Name: "top_speed", Value: 1.25, Unit: "normalised_image_units_per_s"}) {
		t.Fatalf("stored metric = %+v; want top_speed 1.25 normalised_image_units_per_s", got)
	}
	var linkedTrack, storedCam string
	var attrRaw []byte
	err := repo.pool.QueryRow(ctx, `
		SELECT e.camera_id::text, e.attributes, t.source_track_id
		FROM events e
		JOIN event_tracks et ON et.event_id = e.event_id
		JOIN tracks t ON t.track_id = et.track_id
		WHERE e.event_id = $1::uuid AND et.role = 'subject'`, eventID).Scan(&storedCam, &attrRaw, &linkedTrack)
	if err != nil || storedCam != camID || linkedTrack != "fast-track-1" {
		t.Fatalf("joined row = (cam=%s track=%s err=%v); want (%s, fast-track-1)", storedCam, linkedTrack, err, camID)
	}
	assertPositionAttr(t, attrRaw, 0.62, 0.41)
}

func assertPositionAttr(t *testing.T, attrRaw []byte, wantX, wantY float64) {
	t.Helper()
	var attrs map[string]any
	if err := json.Unmarshal(attrRaw, &attrs); err != nil {
		t.Fatal(err)
	}
	pos, ok := attrs["position"].(map[string]any)
	if !ok || pos["x"] != wantX || pos["y"] != wantY {
		t.Fatalf("stored attributes position = %+v; want {x:%v y:%v}", attrs["position"], wantX, wantY)
	}
}

// Requirement: U2-13-04 (multi-rule track bounds safety)
// Proves dwell + fast_movement events on the same track widen the track span
// safely in any write order without violating tracks_time_check.
func TestU2_13_04_Integration_TrackTimesCoverMultiRuleOrder(t *testing.T) {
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

	base := time.Date(2026, 10, 13, 10, 25, 0, 0, time.UTC)
	dwellEnd := base.Add(10 * time.Minute)
	peak := base.Add(5 * time.Minute)

	for _, order := range []string{"dwell-first", "fast-first"} {
		t.Run(order, func(t *testing.T) {
			camID := uuid.NewString()
			trackID := "shared-" + order
			dwellEvent := domain.EventRecord{
				EventID: uuid.NewString(), EventTypeID: 1, CameraID: camID, ChannelID: "1",
				ObjectType: "human", TrackID: trackID, StartTime: base, EndTime: &dwellEnd, CreatedAt: dwellEnd,
			}
			dwellAnomaly := domain.AnomalyRecord{
				AnomalyID: uuid.NewString(), EventID: dwellEvent.EventID, ObjectType: "human",
				AnomalyType: "significant_dwell_time", ObservedValue: 600, DetectedAt: dwellEnd,
			}
			fastEvent := domain.EventRecord{
				EventID: uuid.NewString(), EventTypeID: 7, CameraID: camID, ChannelID: "1",
				ObjectType: "human", TrackID: trackID, StartTime: peak, EndTime: &peak, CreatedAt: peak,
			}
			fastAnomaly := domain.AnomalyRecord{
				AnomalyID: uuid.NewString(), EventID: fastEvent.EventID, ObjectType: "human",
				AnomalyType: "fast_movement", ObservedValue: 1.4, DetectedAt: peak,
			}
			if order == "fast-first" {
				if _, err := repo.WriteAnomaly(ctx, fastEvent, fastAnomaly); err != nil {
					t.Fatal(err)
				}
				if _, err := repo.WriteAnomaly(ctx, dwellEvent, dwellAnomaly); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := repo.WriteAnomaly(ctx, dwellEvent, dwellAnomaly); err != nil {
					t.Fatal(err)
				}
				if _, err := repo.WriteAnomaly(ctx, fastEvent, fastAnomaly); err != nil {
					t.Fatal(err)
				}
			}
			var gotStart, gotEnd time.Time
			err := repo.pool.QueryRow(ctx,
				"SELECT start_time, end_time FROM tracks WHERE camera_id = $1::uuid AND channel_id = '1' AND source_track_id = $2",
				camID, trackID).Scan(&gotStart, &gotEnd)
			if err != nil || !gotStart.Equal(base) || !gotEnd.Equal(dwellEnd) {
				t.Fatalf("track bounds = [%v, %v], err=%v; want [%v, %v]", gotStart, gotEnd, err, base, dwellEnd)
			}
		})
	}
}
