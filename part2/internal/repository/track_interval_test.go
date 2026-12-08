package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// A track already stored by a later event keeps a valid interval when an event
// with an earlier time is linked to it: the interval widens instead of ending
// before it starts (the tracks CHECK end_time >= start_time). A bag handover
// links the giver at the pickup time, which is before the giver's bag_left.
func TestWriteAnomaly_Integration_EarlierEventWidensTrackInterval(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	cameraID := uuid.New().String()
	trackID := "person_" + uuid.New().String()[:8]
	later := time.Now().UTC().Truncate(time.Second)
	earlier := later.Add(-6 * time.Second)
	write := func(eventTypeID int16, anomalyType string, start, end time.Time) {
		t.Helper()
		event := domain.EventRecord{
			EventID: uuid.New().String(), EventTypeID: eventTypeID, CameraID: cameraID, ChannelID: "1",
			ObjectType: "bag", StartTime: start, EndTime: &end, CreatedAt: end,
			AssociatedTracks: []domain.TrackAssociation{{SourceTrackID: trackID, ObjectType: "human", Role: "giver"}},
		}
		anomaly := domain.AnomalyRecord{
			AnomalyID: uuid.New().String(), EventID: event.EventID, AnomalyType: anomalyType,
			ObservedValue: 1, Score: 1, ScoreMethod: "rule_trigger", RuleVersion: "v1",
			Explanation: "track interval regression", DetectedAt: end,
		}
		if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
			t.Fatalf("WriteAnomaly(%s): %v", anomalyType, err)
		}
	}

	write(2, "unattended_item", later, later)
	write(4, "bag_handover", earlier.Add(-time.Second), earlier)

	var start, end time.Time
	err = pool.QueryRow(ctx, `SELECT start_time, end_time FROM tracks WHERE camera_id = $1::uuid AND source_track_id = $2`,
		cameraID, trackID).Scan(&start, &end)
	if err != nil {
		t.Fatal(err)
	}
	if !start.Equal(earlier.Add(-time.Second)) || !end.Equal(later) {
		t.Errorf("track interval = %s to %s; want %s to %s", start, end, earlier.Add(-time.Second), later)
	}
}
