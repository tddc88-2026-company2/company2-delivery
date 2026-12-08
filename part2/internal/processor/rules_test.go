package processor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// fakeRule is a second micro-event registered beside DwellRule in tests. It
// reads the same track durations but writes its own metric under its own
// event type and flags every class above P50, so one input batch produces
// distinguishable baselines and anomalies for the two rules.
type fakeRule struct{}

func (fakeRule) Name() string             { return "fake" }
func (fakeRule) RuleVersion() string      { return "fake-v1" }
func (fakeRule) MetricName() string       { return "fake_metric" }
func (fakeRule) Unit() string             { return "units" }
func (fakeRule) EventTypeID(string) int16 { return 5 }
func (fakeRule) ColdStart(string) domain.BaselineStatistics {
	return domain.BaselineStatistics{Avg: 1, P50: 1, P95: 2, P99: 3, Min: 1, Max: 3}
}
func (fakeRule) Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	durations, err := reader.QueryTrackDurations(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	out := make([]Observation, 0, len(durations))
	for _, d := range durations {
		out = append(out, Observation{ChannelID: d.ChannelID, ObjectType: d.ObjectType, TrackID: d.TrackID, Value: d.Duration, Start: d.Time, Time: d.Time})
	}
	return out, nil
}
func (fakeRule) ThresholdFor(_ string, stats domain.BaselineStatistics) (float64, string, bool) {
	return stats.P50, "fake_anomaly", true
}
func (fakeRule) Score(float64, float64, *domain.BaselineStatistics) float64 { return 0.75 }
func (fakeRule) Explain(string, float64, float64, domain.BaselineStatistics, int16) string {
	return "fake explanation"
}
func (fakeRule) EventAttributes(Observation) map[string]any { return map[string]any{"fake": true} }

// Requirement: U2-14-05
// Separate baselines are established per event type: two rules evaluating the
// same context (camera, channel, class, weekday, slot) each get their own
// baseline row, and each anomaly links to its own rule's baseline.
func TestU2_14_05_BaselinePerEventType(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "long", Duration: 100, Time: now.Add(-time.Minute)},
			{ChannelID: "1", ObjectType: "human", TrackID: "medium", Duration: 25, Time: now.Add(-time.Minute)},
		},
		history: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", Duration: 10, Time: now.AddDate(0, 0, -7)},
			{ChannelID: "1", ObjectType: "human", Duration: 20, Time: now.AddDate(0, 0, -14)},
			{ChannelID: "1", ObjectType: "human", Duration: 30, Time: now.AddDate(0, 0, -21)},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{DwellRule{}, fakeRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 2 {
		t.Fatalf("slot 21 baselines = %+v; want one per rule for the same context", slotRows)
	}
	byMetric := map[string]domain.BaselineRecord{}
	for _, b := range slotRows {
		byMetric[b.MetricName] = b
		if b.ChannelID != "1" || b.ObjectType != "human" || b.Weekday != 2 || b.TimeSlot != 21 || b.SampleCount != 3 {
			t.Errorf("baseline %+v; want the shared human Tuesday slot-21 context with 3 samples", b)
		}
	}
	dwell, fake := byMetric["stationary_duration"], byMetric["fake_metric"]
	if dwell.EventTypeID != 1 || dwell.Unit != "seconds" || fake.EventTypeID != 5 || fake.Unit != "units" {
		t.Fatalf("event type/metric not carried from the rule: dwell=%+v fake=%+v", dwell, fake)
	}
	if dwell.BaselineID == fake.BaselineID {
		t.Fatal("two rules share one baseline row")
	}

	// Dwell flags only the 100 s track (> P99 = 29.8); fake flags both (> P50 = 20).
	if len(writer.anomalies) != 3 {
		t.Fatalf("anomalies = %+v; want 1 dwell + 2 fake", writer.anomalies)
	}
	eventByID := map[string]domain.EventRecord{}
	for _, e := range writer.events {
		eventByID[e.EventID] = e
	}
	counts := map[string]int{}
	for _, a := range writer.anomalies {
		counts[a.AnomalyType]++
		e, ok := eventByID[a.EventID]
		if !ok {
			t.Fatalf("event %s not found for anomaly %+v", a.EventID, a)
		}
		switch a.AnomalyType {
		case "significant_dwell_time":
			if a.BaselineID != dwell.BaselineID || a.RuleVersion != "v1" || e.EventTypeID != 1 || a.ObservedValue != 100 {
				t.Errorf("dwell anomaly %+v event %+v; want link to dwell baseline, v1, event type 1", a, e)
			}
		case "fake_anomaly":
			if a.BaselineID != fake.BaselineID || a.RuleVersion != "fake-v1" || e.EventTypeID != 5 || a.Score != 0.75 || a.Explanation != "fake explanation" || e.Attributes["fake"] != true {
				t.Errorf("fake anomaly %+v event %+v; want link to fake baseline with the fake rule's outputs", a, e)
			}
		default:
			t.Errorf("unexpected anomaly type %q", a.AnomalyType)
		}
	}
	if counts["significant_dwell_time"] != 1 || counts["fake_anomaly"] != 2 {
		t.Fatalf("anomaly counts = %v; want 1 dwell and 2 fake", counts)
	}
}

func TestRun_RuleWithoutObservationsWritesOwnStubs(t *testing.T) {
	reader := &mockReader{}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, true, zap.NewNop())
	proc.rules = []Rule{DwellRule{}, fakeRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.baselines) != 4 {
		t.Fatalf("stub baselines = %d; want human and vehicle stubs for each of two rules", len(writer.baselines))
	}
	for _, b := range writer.baselines {
		if b.CalculationVersion != "demo-stub-v1" || b.SampleCount != 0 {
			t.Errorf("stub %+v; want demo-stub-v1 with no samples", b)
		}
		if b.MetricName == "fake_metric" && (b.EventTypeID != 5 || b.Statistics.P99 != 3) {
			t.Errorf("fake stub %+v; want the fake rule's event type and cold-start statistics", b)
		}
	}
}

func TestDwellRule_ThresholdAndEventTypeByClass(t *testing.T) {
	stats := domain.BaselineStatistics{P50: 10, P95: 50, P99: 100}
	for _, tc := range []struct {
		class       string
		threshold   float64
		anomalyType string
		eventType   int16
	}{
		{"human", 100, "significant_dwell_time", 1},
		{"car", 100, "unusual_stationary_vehicle", 1},
		{"bus", 100, "unusual_stationary_vehicle", 1},
		{"truck", 100, "unusual_stationary_vehicle", 1},
		{"bike", 100, "unusual_stationary_vehicle", 1},
		{"vehicle", 100, "unusual_stationary_vehicle", 1},
		{"vehicleother", 100, "unusual_stationary_vehicle", 1},
		{"unknown", 100, "unusually_long_duration", 1},
		{"animal", 100, "unusually_long_duration", 1},
	} {
		t.Run(tc.class, func(t *testing.T) {
			rule := DwellRule{}

			threshold, anomalyType, ok := rule.ThresholdFor(tc.class, stats)
			eventType := rule.EventTypeID(tc.class)

			if !ok || threshold != tc.threshold || anomalyType != tc.anomalyType {
				t.Errorf("ThresholdFor(%q) = (%v, %q, %v); want (%v, %q, true)", tc.class, threshold, anomalyType, ok, tc.threshold, tc.anomalyType)
			}
			if eventType != tc.eventType {
				t.Errorf("EventTypeID(%q) = %d; want %d", tc.class, eventType, tc.eventType)
			}
		})
	}
}

func TestDwellRule_ObservationsSpanTrackDuration(t *testing.T) {
	end := time.Date(2026, 10, 13, 10, 34, 0, 0, time.UTC)
	reader := &mockReader{durations: []repository.TrackDuration{{ChannelID: "1", ObjectType: "car", TrackID: "c", Duration: 90, Time: end}}}

	got, err := DwellRule{}.Observations(context.Background(), reader, end.Add(-time.Hour), end.Add(time.Minute))

	if err != nil || len(got) != 1 {
		t.Fatalf("Observations = %+v, %v; want one observation", got, err)
	}
	want := Observation{ChannelID: "1", ObjectType: "car", TrackID: "c", Value: 90, Start: end.Add(-90 * time.Second), Time: end}
	if !reflect.DeepEqual(got[0], want) {
		t.Errorf("observation = %+v; want %+v", got[0], want)
	}
}

// Two rules flagging the same observation must persist two events. The dwell
// rule keeps the identity inputs it always had, so event IDs written before the
// rule seam stay valid; every other event type adds its type to the identity.
func TestStableEventID_SeparatesEventTypesAndKeepsDwellIdentity(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	legacy := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("camera:1:track-42:%d", now.UnixNano()))).String()

	dwell := StableEventID("camera", "1", "track-42", now, 1)
	fake := StableEventID("camera", "1", "track-42", now, 5)

	if dwell != legacy {
		t.Fatalf("dwell event ID %s; want the pre-seam identity %s", dwell, legacy)
	}
	if fake == dwell {
		t.Fatal("two event types share one event ID")
	}
	if again := StableEventID("camera", "1", "track-42", now, 5); again != fake {
		t.Fatalf("event ID not stable across runs: %s != %s", again, fake)
	}
}

// Integration test executed when DATABASE_URL points at a disposable database:
// two rules flag the same track in one run, and PostgreSQL ends up with one
// event per rule, each with its own event type, attributes, track link and
// anomaly. A second identical run adds nothing.
func TestRun_Integration_TwoRulesPersistSeparateEvents(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx := context.Background()
	repo, err := repository.NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	cameraID := uuid.New().String()
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "shared-track", Duration: 100, Time: now.Add(-time.Minute)},
		},
		history: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", Duration: 10, Time: now.AddDate(0, 0, -7)},
			{ChannelID: "1", ObjectType: "human", Duration: 20, Time: now.AddDate(0, 0, -14)},
			{ChannelID: "1", ObjectType: "human", Duration: 30, Time: now.AddDate(0, 0, -21)},
		},
	}
	proc := New(reader, repo, cameraID, "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{DwellRule{}, fakeRule{}}

	for run := 1; run <= 2; run++ {
		if err := proc.Run(ctx); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `
		SELECT e.event_type_id, e.attributes::text, count(et.track_id), count(DISTINCT a.anomaly_id), string_agg(DISTINCT a.anomaly_type, ',')
		FROM events e
		LEFT JOIN event_tracks et ON et.event_id = e.event_id
		LEFT JOIN anomalies a ON a.event_id = e.event_id
		WHERE e.camera_id = $1::uuid
		GROUP BY e.event_id, e.event_type_id, e.attributes
		ORDER BY e.event_type_id`, cameraID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type persisted struct {
		eventType  int16
		attributes string
		links      int
		anomalies  int
		types      string
	}
	var got []persisted
	for rows.Next() {
		var p persisted
		if err := rows.Scan(&p.eventType, &p.attributes, &p.links, &p.anomalies, &p.types); err != nil {
			t.Fatal(err)
		}
		got = append(got, p)
	}
	if len(got) != 2 {
		t.Fatalf("events for the shared track = %+v; want one per rule", got)
	}
	dwell, fake := got[0], got[1]
	if dwell.eventType != 1 || !strings.Contains(dwell.attributes, "observed_duration") || dwell.links != 1 || dwell.anomalies != 1 || dwell.types != "significant_dwell_time" {
		t.Errorf("dwell event = %+v; want type 1 with dwell attributes, one track link and one significant_dwell_time anomaly", dwell)
	}
	if fake.eventType != 5 || !strings.Contains(fake.attributes, `"fake": true`) || fake.links != 1 || fake.anomalies != 1 || fake.types != "fake_anomaly" {
		t.Errorf("fake event = %+v; want type 5 with fake attributes, one track link and one fake_anomaly", fake)
	}
}

// Requirement: U2-25-04, U2-25-05
// Integration test against live PostgreSQL exercising Processor.Run end-to-end
// for suspected collisions (8), DirectionChangeRule (11), bag_left (2), bag_picked_up (6),
// and bag_handover (4): asserts persisted zone_version_id and zone attributes inside
// an active DB zone, NULL zone_version_id outside, and retry idempotency.
func TestU2_25_04_Integration_ProcessorRemainingEventsZonePersistence(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx := context.Background()
	repo, err := repository.NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsAt := now.Add(-2 * time.Minute)
	cameraID := uuid.New().String()
	const channelID = "1"
	if err := repo.EnsureCameraChannel(ctx, cameraID, channelID); err != nil {
		t.Fatal(err)
	}
	zoneID, zvID := seedIntegrationZone(t, ctx, pool, cameraID, channelID, now.AddDate(0, -2, 0))

	inBox := &repository.BoundingBox{Top: 0.1, Bottom: 0.3, Left: 0.1, Right: 0.3}
	outBox := &repository.BoundingBox{Top: 0.7, Bottom: 0.9, Left: 0.7, Right: 0.9}
	reader := &mockReader{
		accelerations: []repository.TrackAcceleration{
			{ChannelID: channelID, ObjectType: "Car", TrackID: "col-in", Acceleration: -20, BoundingBox: inBox, Time: obsAt},
			{ChannelID: channelID, ObjectType: "Car", TrackID: "col-out", Acceleration: -20, BoundingBox: outBox, Time: obsAt},
		},
		accelHistory: []repository.TrackAcceleration{
			{ChannelID: channelID, ObjectType: "Car", TrackID: "h1", Acceleration: -1, BoundingBox: inBox, Time: now.AddDate(0, 0, -7)},
			{ChannelID: channelID, ObjectType: "Car", TrackID: "h2", Acceleration: -2, BoundingBox: outBox, Time: now.AddDate(0, 0, -7)},
		},
		nearOthers: []repository.NearOtherTrack{
			{ChannelID: channelID, ObjectType: "Car", TrackID: "col-in", ObjectType2: "Human", TrackID2: "col-in-2", Time: obsAt},
			{ChannelID: channelID, ObjectType: "Car", TrackID: "col-out", ObjectType2: "Human", TrackID2: "col-out-2", Time: obsAt},
		},
		sharpTurns: []repository.TrackSharpTurn{
			{EventID: "st-in", ChannelID: channelID, ObjectType: "Car", TrackID: "trn-in", AngularChange: 50, LateralJerk: 20, BoundingBox: inBox, Time: obsAt},
			{EventID: "st-out", ChannelID: channelID, ObjectType: "Car", TrackID: "trn-out", AngularChange: 50, LateralJerk: 20, BoundingBox: outBox, Time: obsAt},
		},
		turnHistory: []repository.TrackSharpTurn{
			{EventID: "th1", ChannelID: channelID, ObjectType: "Car", TrackID: "th1", AngularChange: 30, LateralJerk: 1, BoundingBox: inBox, Time: now.AddDate(0, 0, -7)},
			{EventID: "th2", ChannelID: channelID, ObjectType: "Car", TrackID: "th2", AngularChange: 30, LateralJerk: 2, BoundingBox: outBox, Time: now.AddDate(0, 0, -7)},
		},
		lefts: []repository.BagLeft{
			{ChannelID: channelID, ObjectType: "Human", TrackID: "bag-in-a", EventID: "bl-in", X: 0.2, Y: 0.2, DetachmentTime: obsAt.Add(-time.Second).Format(time.RFC3339Nano), Time: obsAt.Add(3 * time.Second)},
			{ChannelID: channelID, ObjectType: "Human", TrackID: "bag-out-a", EventID: "bl-out", X: 0.8, Y: 0.8, DetachmentTime: obsAt.Add(-time.Second).Format(time.RFC3339Nano), Time: obsAt.Add(3 * time.Second)},
		},
		pickups: []repository.BagPickup{
			{ChannelID: channelID, ObjectType: "Human", TrackID: "bag-in-b", X: 0.22, Y: 0.22, Time: obsAt.Add(time.Second)},
			{ChannelID: channelID, ObjectType: "Human", TrackID: "bag-out-b", X: 0.82, Y: 0.82, Time: obsAt.Add(time.Second)},
		},
	}

	proc := New(reader, repo, cameraID, "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{CollisionBrakingRule{}, DirectionChangeRule{}}
	for run := 1; run <= 2; run++ {
		if err := proc.Run(ctx); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}

	assertPersistedZoneSplit(t, ctx, pool, cameraID, zoneID, zvID)
}

func seedIntegrationZone(t *testing.T, ctx context.Context, pool *pgxpool.Pool, camID, channelID string, validFrom time.Time) (zoneID, zvID string) {
	t.Helper()
	if err := pool.QueryRow(ctx,
		`INSERT INTO zones (camera_id, channel_id, name) VALUES ($1::uuid, $2, 'Zone A') RETURNING zone_id::text`,
		camID, channelID,
	).Scan(&zoneID); err != nil {
		t.Fatal(err)
	}
	polyJSON, _ := json.Marshal([]geometry.Position{{X: 0, Y: 0}, {X: 0.5, Y: 0}, {X: 0.5, Y: 0.5}, {X: 0, Y: 0.5}})
	if err := pool.QueryRow(ctx,
		`INSERT INTO zone_versions (zone_id, version_number, polygon, origin, valid_from)
		 VALUES ($1::uuid, 1, $2::jsonb, 'manual', $3) RETURNING zone_version_id::text`,
		zoneID, string(polyJSON), validFrom,
	).Scan(&zvID); err != nil {
		t.Fatal(err)
	}
	return zoneID, zvID
}

func assertPersistedZoneSplit(t *testing.T, ctx context.Context, pool *pgxpool.Pool, camID, zoneID, zvID string) {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT event_type_id, zone_version_id::text, attributes
		FROM events
		WHERE camera_id = $1::uuid
		ORDER BY event_type_id, event_id`, camID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	inZoneCounts := make(map[int16]int)
	outZoneCounts := make(map[int16]int)
	for rows.Next() {
		var eventType int16
		var gotZv *string
		var rawAttrs []byte
		if err := rows.Scan(&eventType, &gotZv, &rawAttrs); err != nil {
			t.Fatal(err)
		}
		var attrs map[string]any
		if err := json.Unmarshal(rawAttrs, &attrs); err != nil {
			t.Fatal(err)
		}
		if gotZv != nil {
			if *gotZv != zvID || attrs["zone_id"] != zoneID || attrs["zone_version_id"] != zvID {
				t.Errorf("type %d in-zone = (%s, %v); want zone %s/%s", eventType, *gotZv, attrs, zoneID, zvID)
			}
			inZoneCounts[eventType]++
			continue
		}
		if attrs["zone_id"] != nil || attrs["zone_version_id"] != nil {
			t.Errorf("type %d out-of-zone unexpectedly has zone attrs: %v", eventType, attrs)
		}
		outZoneCounts[eventType]++
	}
	for _, et := range []int16{2, 4, 6, 8, 11} {
		if inZoneCounts[et] != 1 || outZoneCounts[et] != 1 {
			t.Errorf("type %d counts (in=%d, out=%d); want (1, 1)", et, inZoneCounts[et], outZoneCounts[et])
		}
	}
}
