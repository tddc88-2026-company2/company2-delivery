package processor

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

func zoneBox(x, y float64) *repository.BoundingBox {
	return &repository.BoundingBox{Left: x - 0.05, Right: x + 0.05, Top: y - 0.05, Bottom: y + 0.05}
}

func groupTestZones() (string, string, string, string, []domain.ZoneVersion) {
	const (
		zoneAID    = "11111111-1111-1111-1111-1111111111a1"
		zoneAVerID = "22222222-2222-2222-2222-2222222222a2"
		zoneBID    = "11111111-1111-1111-1111-1111111111b1"
		zoneBVerID = "22222222-2222-2222-2222-2222222222b2"
	)
	zones := []domain.ZoneVersion{
		{
			ZoneVersionID: zoneAVerID,
			ZoneID:        zoneAID,
			VersionNumber: 1,
			ValidFrom:     collisionNow.AddDate(0, -1, 0),
			Polygon:       []geometry.Position{{X: 0, Y: 0}, {X: 0.45, Y: 0}, {X: 0.45, Y: 0.45}, {X: 0, Y: 0.45}},
		},
		{
			ZoneVersionID: zoneBVerID,
			ZoneID:        zoneBID,
			VersionNumber: 1,
			ValidFrom:     collisionNow.AddDate(0, -1, 0),
			Polygon:       []geometry.Position{{X: 0.55, Y: 0.55}, {X: 1, Y: 0.55}, {X: 1, Y: 1}, {X: 0.55, Y: 1}},
		},
	}
	return zoneAID, zoneAVerID, zoneBID, zoneBVerID, zones
}

func seedGroupBaselines(t *testing.T, writer *mockWriter, zoneVerID, class string, accelP95, groupP90, groupP99 float64) domain.BaselineRecord {
	t.Helper()
	weekday := ISOWeekday(collisionTime.In(time.UTC))
	slot := TimeSlot(collisionTime.In(time.UTC))
	zv := zoneVerID
	p90 := groupP90
	accelRec := domain.BaselineRecord{
		CameraID: "camera", ChannelID: "1", ZoneVersionID: &zv, ObjectType: class,
		EventTypeID: suddenMovementEventTypeID, MetricName: SuddenMovementRule{}.MetricName(),
		Unit: SuddenMovementRule{}.Unit(), Weekday: weekday, TimeSlot: slot,
		Timezone: "UTC", BufferMinutes: 60, SampleCount: 20,
		Statistics: domain.BaselineStatistics{Avg: accelP95 / 2, P50: accelP95 / 2, P95: accelP95, P99: accelP95 * 1.2, Min: 0.5, Max: accelP95 * 1.5},
	}
	if _, err := writer.WriteBaseline(context.Background(), accelRec); err != nil {
		t.Fatal(err)
	}
	groupRec := domain.BaselineRecord{
		CameraID: "camera", ChannelID: "1", ZoneVersionID: &zv, ObjectType: class,
		EventTypeID: suddenGroupEventTypeID, MetricName: suddenGroupMetricName,
		Unit: suddenGroupUnit, Weekday: weekday, TimeSlot: slot,
		Timezone: "UTC", BufferMinutes: 60, SampleCount: 10,
		Statistics: domain.BaselineStatistics{Avg: 1.2, P50: 1, P90: &p90, P95: groupP99, P99: groupP99, Min: 1, Max: groupP99},
	}
	id, err := writer.WriteBaseline(context.Background(), groupRec)
	if err != nil {
		t.Fatal(err)
	}
	groupRec.BaselineID = id
	return groupRec
}

func groupEventsAndAnomalies(writer *mockWriter) ([]domain.EventRecord, []domain.AnomalyRecord) {
	var events []domain.EventRecord
	for _, e := range writer.events {
		if e.EventTypeID == suddenGroupEventTypeID {
			events = append(events, e)
		}
	}
	var anomalies []domain.AnomalyRecord
	for _, a := range writer.anomalies {
		if a.AnomalyType == suddenGroupAnomalyType {
			anomalies = append(anomalies, a)
		}
	}
	return events, anomalies
}

// Requirement: U2-08-01
// WHEN evaluating sudden movement events from T2-16 within a camera zone, THE system
// SHALL count the number of distinct tracked objects of the same class with sudden
// movement events within a rolling 3-second time window.
func TestU2_08_01_RollingThreeSecondWindowCountsDistinctTracksPerZoneAndClass(t *testing.T) {
	_, zoneAVerID, _, zoneBVerID, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}
	seedGroupBaselines(t, writer, zoneAVerID, "human", 2.0, 1.0, 2.0)
	seedGroupBaselines(t, writer, zoneAVerID, "car", 2.0, 1.0, 2.0)
	seedGroupBaselines(t, writer, zoneBVerID, "human", 2.0, 1.0, 2.0)

	// Zone A humans: h1 accelerates twice (0.0s, 1.0s), h2 at 2.0s -> count 2 distinct.
	// Zone A car at 1.5s -> different class, must not merge with humans.
	// Zone B human at 1.5s -> different zone, must not merge with Zone A.
	// Outside-zone human at (0.5, 0.5) at 1.5s -> outside all configured zones, ignored.
	// Zone A human h3 at 5.5s (3.5s after h2) -> outside rolling 3s window from h2.
	reader := &mockReader{
		accelerations: []repository.TrackAcceleration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "h1", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime},
			{ChannelID: "1", ObjectType: "Human", TrackID: "h1", Acceleration: 4.5, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1 * time.Second)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "h2", Acceleration: 4.2, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(2 * time.Second)},
			{ChannelID: "1", ObjectType: "Car", TrackID: "c1", Acceleration: 4.2, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1500 * time.Millisecond)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "hb1", Acceleration: 4.2, BoundingBox: zoneBox(0.8, 0.8), Time: collisionTime.Add(1500 * time.Millisecond)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "hout", Acceleration: 4.2, BoundingBox: zoneBox(0.5, 0.5), Time: collisionTime.Add(1500 * time.Millisecond)},
			{ChannelID: "1", ObjectType: "Human", TrackID: "h3", Acceleration: 4.2, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(5500 * time.Millisecond)},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	events, anomalies := groupEventsAndAnomalies(writer)
	if len(events) != 1 || len(anomalies) != 1 {
		t.Fatalf("group events = %d, anomalies = %d; want exactly 1 Zone A human group anomaly (events=%+v)", len(events), len(anomalies), events)
	}
	if anomalies[0].ObservedValue != 2 {
		t.Errorf("observed distinct tracks = %v; want 2", anomalies[0].ObservedValue)
	}
	if got := events[0].Attributes["affected_track_ids"]; !reflect.DeepEqual(got, []string{"h1", "h2"}) {
		t.Errorf("affected_track_ids = %v; want [h1 h2]", got)
	}
}

// Requirement: U2-08-02
// WHEN evaluating the number of sudden movement events within a rolling 3-second time
// window, THE system SHALL compare the count against the 90th percentile of historical
// counts of distinct objects of the same class exceeding the 95th percentile positive
// acceleration threshold within comparable 3-second windows for the relevant baseline
// parameters.
// Coalesced group bursts (>= 2 distinct tracks) exclude solo events and count each
// multi-track burst once by its peak size, matching live evaluation.
func TestU2_08_02_HistoricalP90GroupCountBaselineCalculatedPerContext(t *testing.T) {
	_, zoneAVerID, _, _, zones := groupTestZones()
	histDay := collisionTime.AddDate(0, 0, -7)

	// 260 normal positive accelerations at 1.0 + 12 spikes at 5.0 (12/272 < 5%, so P95 = 1.0)
	// inside Zone A:
	// - 1 isolated solo sudden event (must not drag group P90 down to 1)
	// - 4 separate 2-track bursts (counts: 2, 2, 2, 2)
	// - 1 3-track burst across 2s (coalesces to single peak count 3, not [1, 2, 3])
	// Sorted coalesced group counts: [2, 2, 2, 2, 3] -> P90 (idx 0.9*4 = 3.6) = 2*0.4 + 3*0.6 = 2.6.
	var history []repository.TrackAcceleration
	for i := 0; i < 260; i++ {
		history = append(history, repository.TrackAcceleration{
			ChannelID: "1", ObjectType: "Human", TrackID: fmt.Sprintf("norm-%d", i),
			Acceleration: 1.0, BoundingBox: zoneBox(0.2, 0.2),
			Time: histDay.Add(time.Duration(i) * time.Second),
		})
	}
	spikes := []struct {
		tid    string
		offset time.Duration
	}{
		{"solo", 10 * time.Minute},
		{"p1a", 11 * time.Minute},
		{"p1b", 11*time.Minute + 1*time.Second},
		{"p2a", 12 * time.Minute},
		{"p2b", 12*time.Minute + 1*time.Second},
		{"p3a", 13 * time.Minute},
		{"p3b", 13*time.Minute + 1*time.Second},
		{"p4a", 14 * time.Minute},
		{"p4b", 14*time.Minute + 1*time.Second},
		{"g1", 15 * time.Minute},
		{"g2", 15*time.Minute + 1*time.Second},
		{"g3", 15*time.Minute + 2*time.Second},
	}
	for _, sp := range spikes {
		history = append(history, repository.TrackAcceleration{
			ChannelID: "1", ObjectType: "Human", TrackID: sp.tid,
			Acceleration: 5.0, BoundingBox: zoneBox(0.2, 0.2), Time: histDay.Add(sp.offset),
		})
	}

	writer := &mockWriter{zoneVersions: zones}
	proc := New(&mockReader{accelHistory: history}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatal(err)
	}

	var found []domain.BaselineRecord
	weekday := ISOWeekday(histDay.In(time.UTC))
	slot := TimeSlot(histDay.In(time.UTC))
	for _, b := range writer.baselines {
		if b.EventTypeID == suddenGroupEventTypeID && b.MetricName == suddenGroupMetricName &&
			b.ZoneVersionID != nil && *b.ZoneVersionID == zoneAVerID &&
			b.Weekday == weekday && b.TimeSlot == slot && b.ObjectType == "human" {
			found = append(found, b)
		}
	}
	if len(found) != 1 {
		t.Fatalf("found %d group baselines for slot %d; want 1", len(found), slot)
	}
	if found[0].SampleCount != 5 || found[0].Statistics.P90 == nil || math.Abs(*found[0].Statistics.P90-2.6) > 1e-9 {
		t.Fatalf("group baseline = %+v; want sample_count=5, p90=2.6", found[0])
	}
	if found[0].Unit != suddenGroupUnit {
		t.Errorf("unit = %q; want %q", found[0].Unit, suddenGroupUnit)
	}
}

// Requirement: U2-08-03
// WHEN at least two distinct tracked objects of the same class have sudden movement
// events within the same rolling 3-second time window and their count exceeds the
// historical 90th percentile group-count threshold, THE system SHALL identify the
// occurrence as a sudden group movement event.
func TestU2_08_03_GroupMovementRequiresAtLeastTwoTracksAndExceedsP90(t *testing.T) {
	t.Run("single track ignored even when P90 is below 1", func(t *testing.T) {
		_, zoneAVerID, _, _, zones := groupTestZones()
		writer := &mockWriter{zoneVersions: zones}
		seedGroupBaselines(t, writer, zoneAVerID, "human", 2.0, 0.5, 1.0)

		reader := &mockReader{
			accelerations: []repository.TrackAcceleration{
				{ChannelID: "1", ObjectType: "Human", TrackID: "h1", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime},
			},
		}
		proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
		proc.now = func() time.Time { return collisionNow }
		proc.rules = []Rule{SuddenMovementRule{}}
		if err := proc.EvaluateEvents(context.Background()); err != nil {
			t.Fatal(err)
		}
		events, anomalies := groupEventsAndAnomalies(writer)
		if len(events) != 0 || len(anomalies) != 0 {
			t.Fatalf("got events=%+v anomalies=%+v; single track must not produce group event or anomaly", events, anomalies)
		}
	})

	t.Run("at P90 writes normal event strictly above P90 triggers anomaly", func(t *testing.T) {
		_, zoneAVerID, _, _, zones := groupTestZones()
		writer := &mockWriter{zoneVersions: zones}
		seedGroupBaselines(t, writer, zoneAVerID, "human", 2.0, 2.0, 3.0)

		// Burst 1 at +0s: 2 tracks (equals P90=2 -> normal event, no anomaly).
		// Burst 2 at +20s: 3 tracks (exceeds P90=2 -> anomaly).
		reader := &mockReader{
			accelerations: []repository.TrackAcceleration{
				{ChannelID: "1", ObjectType: "Human", TrackID: "a1", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime},
				{ChannelID: "1", ObjectType: "Human", TrackID: "a2", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1 * time.Second)},
				{ChannelID: "1", ObjectType: "Human", TrackID: "b1", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(20 * time.Second)},
				{ChannelID: "1", ObjectType: "Human", TrackID: "b2", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(21 * time.Second)},
				{ChannelID: "1", ObjectType: "Human", TrackID: "b3", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(22 * time.Second)},
			},
		}
		proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
		proc.now = func() time.Time { return collisionNow }
		proc.rules = []Rule{SuddenMovementRule{}}
		if err := proc.EvaluateEvents(context.Background()); err != nil {
			t.Fatal(err)
		}

		events, anomalies := groupEventsAndAnomalies(writer)
		if len(events) != 2 {
			t.Fatalf("group events = %d; want 2 (1 normal at P90, 1 anomaly above P90)", len(events))
		}
		if len(anomalies) != 1 || anomalies[0].ObservedValue != 3 {
			t.Fatalf("anomalies = %+v; want 1 anomaly with observed count 3", anomalies)
		}
		normalCount := 0
		for _, e := range events {
			if !e.IsAnomaly {
				normalCount++
			}
		}
		if normalCount != 1 {
			t.Errorf("normal group events = %d; want 1", normalCount)
		}
	})
}

// Requirement: U2-08-04, U2-08-05
// WHEN a sudden group movement event is identified, THE system SHALL record a
// "sudden group movement" anomaly storing camera ID, timestamp, zone, object class,
// affected object count, affected track IDs, acceleration threshold, and group-count
// threshold, and reruns must be idempotent.
func TestU2_08_05_StoresAllRequiredSuddenGroupMovementFieldsAndTracks(t *testing.T) {
	zoneAID, zoneAVerID, _, _, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}
	groupBaseline := seedGroupBaselines(t, writer, zoneAVerID, "human", 2.5, 1.5, 3.0)

	t0 := collisionTime
	t2 := collisionTime.Add(2 * time.Second)
	reader := &mockReader{
		accelerations: []repository.TrackAcceleration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "t-b", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: t0},
			{ChannelID: "1", ObjectType: "Human", TrackID: "t-a", Acceleration: 4.5, BoundingBox: zoneBox(0.25, 0.25), Time: t2},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	events, anomalies := groupEventsAndAnomalies(writer)
	if len(events) != 1 || len(anomalies) != 1 {
		t.Fatalf("after rerun: events=%d anomalies=%d; want 1 of each (idempotent)", len(events), len(anomalies))
	}

	ev, an := events[0], anomalies[0]
	if ev.EventTypeID != 10 || ev.CameraID != "camera" || ev.ChannelID != "1" || ev.ObjectType != "human" {
		t.Errorf("event identity mismatch: %+v", ev)
	}
	if ev.ZoneVersionID == nil || *ev.ZoneVersionID != zoneAVerID {
		t.Errorf("zone_version_id = %v; want %s", ev.ZoneVersionID, zoneAVerID)
	}
	if !ev.StartTime.Equal(t0) || ev.EndTime == nil || !ev.EndTime.Equal(t2) || !an.DetectedAt.Equal(t2) {
		t.Errorf("timestamps mismatch: start=%v end=%v detected=%v; want [%v, %v]", ev.StartTime, ev.EndTime, an.DetectedAt, t0, t2)
	}
	if an.AnomalyType != "sudden_group_movement" || an.BaselineID != groupBaseline.BaselineID || an.ObservedValue != 2 {
		t.Errorf("anomaly = %+v; want sudden_group_movement, baseline %s, observed 2", an, groupBaseline.BaselineID)
	}
	if an.ThresholdValue == nil || *an.ThresholdValue != 1.5 {
		t.Errorf("threshold_value = %v; want 1.5", an.ThresholdValue)
	}
	if got := ev.Attributes["zone_id"]; got != zoneAID {
		t.Errorf("attributes.zone_id = %v; want %s", got, zoneAID)
	}
	if got := ev.Attributes["affected_object_count"]; got != 2 {
		t.Errorf("attributes.affected_object_count = %v; want 2", got)
	}
	if got := ev.Attributes["affected_track_ids"]; !reflect.DeepEqual(got, []string{"t-a", "t-b"}) {
		t.Errorf("attributes.affected_track_ids = %v; want [t-a t-b]", got)
	}
	if got := ev.Attributes["acceleration_threshold"]; got != 2.5 {
		t.Errorf("attributes.acceleration_threshold = %v; want 2.5", got)
	}
	if got := ev.Attributes["group_count_threshold"]; got != 1.5 {
		t.Errorf("attributes.group_count_threshold = %v; want 1.5", got)
	}
	wantTracks := []domain.TrackAssociation{
		{SourceTrackID: "t-a", ObjectType: "human", Role: "subject"},
		{SourceTrackID: "t-b", ObjectType: "human", Role: "subject"},
	}
	if !reflect.DeepEqual(ev.AssociatedTracks, wantTracks) {
		t.Errorf("associated tracks = %+v; want %+v", ev.AssociatedTracks, wantTracks)
	}
	if !strings.Contains(an.Explanation, "2 human tracks had sudden movement within 3s") {
		t.Errorf("explanation = %q; want clear summary", an.Explanation)
	}
}

// Requirement: U2-08-04, U2-19-01
// Sliding the 1-hour query window past the first track of a 3+ track burst must not
// treat the remaining tracks as a separate burst and emit a second anomaly.
func TestU2_08_04_SlidingWindowDoesNotDuplicateSplitBurst(t *testing.T) {
	_, zoneAVerID, _, _, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}
	// Seed slots 21 (collisionTime = 10:34) and 22 (T+1h = 11:34) so both runs resolve baselines.
	seedGroupBaselines(t, writer, zoneAVerID, "human", 2.0, 1.5, 3.0)
	nextSlot := collisionTime.Add(time.Hour)
	zv := zoneAVerID
	p90 := 1.5
	for _, rec := range []domain.BaselineRecord{
		{
			CameraID: "camera", ChannelID: "1", ZoneVersionID: &zv, ObjectType: "human",
			EventTypeID: suddenMovementEventTypeID, MetricName: SuddenMovementRule{}.MetricName(),
			Unit: SuddenMovementRule{}.Unit(), Weekday: ISOWeekday(nextSlot), TimeSlot: TimeSlot(nextSlot),
			Timezone: "UTC", BufferMinutes: 60, SampleCount: 20,
			Statistics: domain.BaselineStatistics{Avg: 1, P50: 1, P95: 2.0, P99: 2.5, Min: 0.5, Max: 3},
		},
		{
			CameraID: "camera", ChannelID: "1", ZoneVersionID: &zv, ObjectType: "human",
			EventTypeID: suddenGroupEventTypeID, MetricName: suddenGroupMetricName,
			Unit: suddenGroupUnit, Weekday: ISOWeekday(nextSlot), TimeSlot: TimeSlot(nextSlot),
			Timezone: "UTC", BufferMinutes: 60, SampleCount: 10,
			Statistics: domain.BaselineStatistics{Avg: 1, P50: 1, P90: &p90, P95: 3, P99: 3, Min: 1, Max: 3},
		},
	} {
		if _, err := writer.WriteBaseline(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
	}

	burst := []repository.TrackAcceleration{
		{ChannelID: "1", ObjectType: "Human", TrackID: "g1", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime},
		{ChannelID: "1", ObjectType: "Human", TrackID: "g2", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1 * time.Second)},
		{ChannelID: "1", ObjectType: "Human", TrackID: "g3", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(2 * time.Second)},
	}
	reader := &mockReader{accelerations: burst}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{SuddenMovementRule{}}

	// Run 1 at T+30s sees the full burst [T, T+1s, T+2s] -> 1 anomaly (count 3).
	proc.now = func() time.Time { return collisionTime.Add(30 * time.Second) }
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Run 2 at T+1h+0.5s drops T from [observationStart, end), leaving [T+1s, T+2s].
	proc.now = func() time.Time { return collisionTime.Add(time.Hour + 500*time.Millisecond) }
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	events, anomalies := groupEventsAndAnomalies(writer)
	if len(events) != 1 || len(anomalies) != 1 || anomalies[0].ObservedValue != 3 {
		t.Fatalf("after sliding past first track: events=%+v anomalies=%+v; want exactly 1 anomaly with count 3", events, anomalies)
	}
}

// Requirement: U2-08-03, U2-08-05
// A burst near the end of the evaluation window must wait until its 3-second neighborhood
// has settled so late tracks in the same burst are never dropped by first-write deduplication.
func TestU2_08_04_BurstGrowingNearWindowEndWaitsUntilSettled(t *testing.T) {
	_, zoneAVerID, _, _, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}
	seedGroupBaselines(t, writer, zoneAVerID, "human", 2.0, 2.0, 3.0)

	reader := &mockReader{
		accelerations: []repository.TrackAcceleration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "a1", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime},
			{ChannelID: "1", ObjectType: "Human", TrackID: "a2", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1 * time.Second)},
		},
	}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{SuddenMovementRule{}}

	// Run 1 at T+1.5s: only a1 and a2 exist and burst end is within 3s of end -> wait.
	proc.now = func() time.Time { return collisionTime.Add(1500 * time.Millisecond) }
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	if events, anomalies := groupEventsAndAnomalies(writer); len(events) != 0 || len(anomalies) != 0 {
		t.Fatalf("unsettled burst near window end wrote prematurely: events=%+v anomalies=%+v", events, anomalies)
	}

	// Track a3 arrives at T+2s; Run 2 at T+1m+1.5s evaluates the complete 3-track burst cleanly.
	reader.accelerations = append(reader.accelerations, repository.TrackAcceleration{
		ChannelID: "1", ObjectType: "Human", TrackID: "a3", Acceleration: 4.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(2 * time.Second),
	})
	proc.now = func() time.Time { return collisionTime.Add(time.Minute + 1500*time.Millisecond) }
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	events, anomalies := groupEventsAndAnomalies(writer)
	if len(events) != 1 || len(anomalies) != 1 {
		t.Fatalf("after burst settled: events=%d anomalies=%d; want 1 of each", len(events), len(anomalies))
	}
	if anomalies[0].ObservedValue != 3 || events[0].Attributes["affected_object_count"] != 3 {
		t.Errorf("observed=%v attr_count=%v; want 3", anomalies[0].ObservedValue, events[0].Attributes["affected_object_count"])
	}
	if got := events[0].Attributes["affected_track_ids"]; !reflect.DeepEqual(got, []string{"a1", "a2", "a3"}) || len(events[0].AssociatedTracks) != 3 {
		t.Errorf("tracks=%v assoc=%+v; want all 3 tracks linked", got, events[0].AssociatedTracks)
	}
}

// Requirement: U2-08-02, U2-08-03, U2-08-04
// When a zone/slot context has historical sudden movements (so an acceleration P95
// exists) but never had 2+ simultaneous tracks, Part 2 stores a group baseline with
// P90 = 1 and SampleCount = 0 so a subsequent group burst of >= 2 tracks is flagged.
func TestU2_08_02_SoloHistoryWithNoBurstsFlagsGroupOfFour(t *testing.T) {
	_, zoneAVerID, _, _, zones := groupTestZones()
	histDay := collisionTime.AddDate(0, 0, -7)

	// 250 normal positive accelerations at 1.0 + 12 solo sudden spikes at 5.0
	// spaced 10s apart (zero multi-track bursts in history).
	var history []repository.TrackAcceleration
	for i := 0; i < 250; i++ {
		history = append(history, repository.TrackAcceleration{
			ChannelID: "1", ObjectType: "Human", TrackID: fmt.Sprintf("norm-%d", i),
			Acceleration: 1.0, BoundingBox: zoneBox(0.2, 0.2),
			Time: histDay.Add(time.Duration(i) * time.Second),
		})
	}
	for i := 0; i < 12; i++ {
		history = append(history, repository.TrackAcceleration{
			ChannelID: "1", ObjectType: "Human", TrackID: fmt.Sprintf("solo-%d", i),
			Acceleration: 5.0, BoundingBox: zoneBox(0.2, 0.2),
			Time: histDay.Add(10*time.Minute + time.Duration(i)*10*time.Second),
		})
	}

	// Live batch: 4 tracks spike within 2s inside Zone A.
	live := []repository.TrackAcceleration{
		{ChannelID: "1", ObjectType: "Human", TrackID: "g1", Acceleration: 5.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime},
		{ChannelID: "1", ObjectType: "Human", TrackID: "g2", Acceleration: 5.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(500 * time.Millisecond)},
		{ChannelID: "1", ObjectType: "Human", TrackID: "g3", Acceleration: 5.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1000 * time.Millisecond)},
		{ChannelID: "1", ObjectType: "Human", TrackID: "g4", Acceleration: 5.0, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1500 * time.Millisecond)},
	}

	writer := &mockWriter{zoneVersions: zones}
	proc := New(&mockReader{accelHistory: history, accelerations: live}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	slot := TimeSlot(histDay.In(time.UTC))
	weekday := ISOWeekday(histDay.In(time.UTC))
	var groupBaseline *domain.BaselineRecord
	for i := range writer.baselines {
		b := &writer.baselines[i]
		if b.EventTypeID == suddenGroupEventTypeID && b.ZoneVersionID != nil && *b.ZoneVersionID == zoneAVerID &&
			b.Weekday == weekday && b.TimeSlot == slot && b.ObjectType == "human" {
			groupBaseline = b
			break
		}
	}
	if groupBaseline == nil || groupBaseline.SampleCount != 0 || groupBaseline.Statistics.P90 == nil || *groupBaseline.Statistics.P90 != 1 {
		t.Fatalf("group baseline = %+v; want SampleCount=0, P90=1", groupBaseline)
	}

	events, anomalies := groupEventsAndAnomalies(writer)
	if len(events) != 1 || len(anomalies) != 1 || anomalies[0].ObservedValue != 4 {
		t.Fatalf("events=%+v anomalies=%+v; want 1 group anomaly with count 4", events, anomalies)
	}
}

// Requirement: U2-08-03, U2-08-04, U2-08-05
// In demo mode (DEMO_BASELINE_STUBS=true), a settled multi-track burst inside an
// active zone must create a demo-stub-v1 group baseline (P90=1) and flag the burst
// without waiting for a 14-day recalculation. The two accelerations are real
// dashes on Part 1's feet-point scale, just above the sudden-movement stub's P95
// 0.13.
func TestU2_08_03_DemoStubsFlagsGroupBurstInZoneWithoutRecalculation(t *testing.T) {
	_, zoneAVerID, _, _, zones := groupTestZones()
	writer := &mockWriter{zoneVersions: zones}
	reader := &mockReader{
		accelerations: []repository.TrackAcceleration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "g1", Acceleration: 0.14, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime},
			{ChannelID: "1", ObjectType: "Human", TrackID: "g2", Acceleration: 0.15, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1 * time.Second)},
		},
	}

	proc := New(reader, writer, "camera", "UTC", 60, 4, true, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	events, anomalies := groupEventsAndAnomalies(writer)
	if len(events) != 1 || len(anomalies) != 1 {
		t.Fatalf("events=%d anomalies=%d; want 1 demo-stub group anomaly (events=%+v)", len(events), len(anomalies), events)
	}
	if anomalies[0].ObservedValue != 2 || anomalies[0].ThresholdValue == nil || *anomalies[0].ThresholdValue != 1 {
		t.Errorf("anomaly = %+v; want observed=2 threshold=1", anomalies[0])
	}
	var stubFound bool
	for _, b := range writer.baselines {
		if b.EventTypeID == suddenGroupEventTypeID && b.CalculationVersion == "demo-stub-v1" &&
			b.ZoneVersionID != nil && *b.ZoneVersionID == zoneAVerID &&
			b.Statistics.P90 != nil && *b.Statistics.P90 == 1 {
			stubFound = true
		}
	}
	if !stubFound {
		t.Fatalf("expected demo-stub-v1 group baseline for zone %s; got %+v", zoneAVerID, writer.baselines)
	}
}

type perEventRuleWriter struct {
	*mockWriter
	byEventType map[int16]domain.ThresholdOverride
}

func (w *perEventRuleWriter) ThresholdOverride(_ context.Context, q repository.OverrideLookup) (domain.ThresholdOverride, bool, error) {
	o, ok := w.byEventType[q.EventTypeID]
	return o, ok, nil
}

// Requirement: U2-08-01, U2-08-03, U3-24-02, U3-31-03
// User threshold overrides on SuddenMovementRule (including a value limit without a
// learned baseline) must govern which zone accelerations feed SuddenGroupMovement,
// and an ignore rule on sudden_group_movement must suppress the group anomaly.
func TestU2_08_03_ThresholdOverridesApplyToSuddenGroupMovement(t *testing.T) {
	_, _, _, _, zones := groupTestZones()
	accelLimit := 0.25
	groupLimit := 1.0

	// 1. No learned baselines (normal mode), but user set value limits on both rules:
	// real-scale accelerations (0.38, 0.42 > 0.25) within 1s must trigger a group anomaly.
	writer := &perEventRuleWriter{
		mockWriter: &mockWriter{zoneVersions: zones},
		byEventType: map[int16]domain.ThresholdOverride{
			suddenMovementEventTypeID: {OverrideID: "accel-limit", Mode: domain.OverrideValue, Value: &accelLimit},
			suddenGroupEventTypeID:    {OverrideID: "group-limit", Mode: domain.OverrideValue, Value: &groupLimit},
		},
	}
	reader := &mockReader{
		accelerations: []repository.TrackAcceleration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "g1", Acceleration: 0.38, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime},
			{ChannelID: "1", ObjectType: "Human", TrackID: "g2", Acceleration: 0.42, BoundingBox: zoneBox(0.2, 0.2), Time: collisionTime.Add(1 * time.Second)},
		},
	}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, anomalies := groupEventsAndAnomalies(writer.mockWriter)
	if len(events) != 1 || len(anomalies) != 1 {
		t.Fatalf("user-limit events=%d anomalies=%d; want 1 group anomaly", len(events), len(anomalies))
	}
	if anomalies[0].ScoreMethod != userLimitScoreMethod || anomalies[0].BaselineID != "" {
		t.Errorf("anomaly = %+v; want score_method=%s and empty baseline_id", anomalies[0], userLimitScoreMethod)
	}

	// 2. Ignore rule on sudden_group_movement with demo stubs must record a normal event only.
	ignoreWriter := &perEventRuleWriter{
		mockWriter: &mockWriter{zoneVersions: zones},
		byEventType: map[int16]domain.ThresholdOverride{
			suddenMovementEventTypeID: {OverrideID: "accel-limit", Mode: domain.OverrideValue, Value: &accelLimit},
			suddenGroupEventTypeID:    {OverrideID: "group-ignore", Mode: domain.OverrideIgnore},
		},
	}
	procIgnore := New(reader, ignoreWriter, "camera", "UTC", 60, 4, true, zap.NewNop())
	procIgnore.now = func() time.Time { return collisionNow }
	procIgnore.rules = []Rule{SuddenMovementRule{}}

	if err := procIgnore.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	ignoreEvents, ignoreAnomalies := groupEventsAndAnomalies(ignoreWriter.mockWriter)
	if len(ignoreEvents) != 1 || ignoreEvents[0].IsAnomaly || len(ignoreAnomalies) != 0 {
		t.Fatalf("ignore mode events=%+v anomalies=%+v; want 1 normal event and 0 anomalies", ignoreEvents, ignoreAnomalies)
	}
}
