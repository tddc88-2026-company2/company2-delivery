package repository

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// Requirement: U2-16-01
// WHEN evaluating a tracked object for sudden movement, THE system SHALL use
// acceleration observations provided by Team 1 and historical acceleration
// observations associated with the relevant baseline parameters.
// The test proves that the reader asks for Part 1's supporting fields and returns them.
func TestU2_16_01_QueryAccelerationsReturnsSupportingFields(t *testing.T) {
	reader, query, _ := eventServer(t, "#datatype,string,long,dateTime:RFC3339,string,string,string,string,double,double,double,string,double,double,double,double\n"+
		"#group,false,false,false,true,true,true,true,false,false,false,false,false,false,false,false\n"+
		"#default,_result,,,,,,,,,,,,,,\n"+
		",result,table,_time,channel_id,event_type,object_type,track_id,acceleration,velocity,class_score,event_id,bounding_box_top,bounding_box_bottom,bounding_box_left,bounding_box_right\n"+
		",,0,2026-10-13T10:30:00Z,1,acceleration_of_object,Human,track-1,2.5,0.8,0.9,e1,0.1,0.5,0.2,0.4\n")

	got, err := reader.QueryAccelerations(context.Background(), eventStop.Add(-time.Hour), eventStop)

	if err != nil || len(got) != 1 {
		t.Fatalf("got = %+v, err = %v; want one event", got, err)
	}
	a := got[0]
	if a.EventID != "e1" || a.Speed == nil || *a.Speed != 0.8 || a.ClassScore == nil || *a.ClassScore != 0.9 {
		t.Fatalf("got = %+v; want event ID e1, speed 0.8, class score 0.9", a)
	}
	if want := (BoundingBox{Top: 0.1, Bottom: 0.5, Left: 0.2, Right: 0.4}); a.BoundingBox == nil || *a.BoundingBox != want {
		t.Fatalf("got = %+v; want %+v", a.BoundingBox, want)
	}
	for _, field := range []string{"velocity", "class_score", "event_id", "bounding_box_top", "bounding_box_bottom", "bounding_box_left", "bounding_box_right"} {
		if !strings.Contains(*query, `r._field == "`+field+`"`) {
			t.Errorf("Flux query lacks %s: %s", field, *query)
		}
	}
}

// Requirement: U2-16-05
// WHEN a sudden movement anomaly is recorded, THE system SHALL store the camera ID,
// timestamp, zone, object's track ID and class, observed positive acceleration, and 95th
// percentile acceleration threshold used to identify the anomaly.
// The test proves that an event's metrics reach event_metrics in the anomaly's
// transaction and that writing the same event again changes nothing.
func TestU2_16_05_Integration_EventMetricsAreStoredOnce(t *testing.T) {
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

	at := time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)
	event := domain.EventRecord{
		EventID: uuid.New().String(), EventTypeID: 9, CameraID: uuid.New().String(), ChannelID: "1",
		ObjectType: "human", TrackID: "track-1", StartTime: at, EndTime: &at, CreatedAt: at,
		Metrics: []domain.EventMetric{
			{Name: "positive_acceleration", Value: 12, Unit: "normalised_image_units_per_s2"},
			{Name: "speed", Value: 0.8, Unit: "normalised_image_units_per_s"},
		},
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: uuid.New().String(), EventID: event.EventID, AnomalyType: "sudden_movement",
		ObservedValue: 12, DetectedAt: at,
	}
	for range 2 {
		if _, err := repo.WriteAnomaly(ctx, event, anomaly); err != nil {
			t.Fatal(err)
		}
	}

	var count int
	if err := repo.pool.QueryRow(ctx, "SELECT count(*) FROM event_metrics WHERE event_id = $1::uuid", event.EventID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != len(event.Metrics) {
		t.Fatalf("rows = %d; want %d", count, len(event.Metrics))
	}
	for _, want := range event.Metrics {
		got := domain.EventMetric{Name: want.Name}
		err := repo.pool.QueryRow(ctx,
			"SELECT value, unit FROM event_metrics WHERE event_id = $1::uuid AND metric_name = $2",
			event.EventID, want.Name).Scan(&got.Value, &got.Unit)
		if err != nil || got != want {
			t.Fatalf("got = %+v, err = %v; want %+v", got, err, want)
		}
	}
}
