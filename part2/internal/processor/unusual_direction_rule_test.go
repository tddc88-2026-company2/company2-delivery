package processor

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// directionTolerance absorbs the rounding of sin, cos and atan2.
const directionTolerance = 1e-9

// travelling returns one velocity_of_object event one minute before collisionNow
// for a track that reached its top speed in the given direction (degrees).
func travelling(class, trackID string, direction float64) repository.TrackVelocity {
	radians := direction * math.Pi / 180
	return repository.TrackVelocity{
		ChannelID: "1", ObjectType: class, TrackID: trackID, Velocity: 1,
		VelocityX: f64Ptr(math.Cos(radians)), VelocityY: f64Ptr(math.Sin(radians)),
		Time: collisionTime,
	}
}

// directionHistory returns one historical event per direction, all a week
// before collisionNow, so they train the Tuesday slot-21 baseline.
func directionHistory(class string, directions ...float64) []repository.TrackVelocity {
	out := make([]repository.TrackVelocity, 0, len(directions))
	for i, d := range directions {
		v := travelling(class, fmt.Sprintf("hist-%d", i), d)
		v.Time = collisionNow.AddDate(0, 0, -7)
		out = append(out, v)
	}
	return out
}

// around90 is the directions 80, 81, ..., 100. Their circular mean is 90 and
// their angular deviations are 0, 1, 1, ..., 10, 10: P50 = 5, P95 = P99 = 10.
func around90() []float64 {
	out := make([]float64, 0, 21)
	for d := 80.0; d <= 100; d++ {
		out = append(out, d)
	}
	return out
}

// storedDirectionBaseline puts one open direction baseline for the Human
// Tuesday slot-21 context in the writer, as a scheduled recalculation would.
func storedDirectionBaseline(t *testing.T, writer *mockWriter, meanDirection, p99 float64) {
	t.Helper()
	rule := UnusualDirectionRule{}
	resultantLength := 0.99
	err := writer.WriteRecalculatedBaselines(context.Background(), "camera", collisionNow.AddDate(0, 0, -1), []domain.BaselineRecord{{
		CameraID: "camera", ChannelID: "1", ObjectType: "human", EventTypeID: rule.EventTypeID("human"),
		MetricName: rule.MetricName(), Unit: rule.Unit(), Weekday: 2, TimeSlot: 21, Timezone: "UTC", BufferMinutes: 60,
		SampleCount: 21,
		Statistics:  domain.BaselineStatistics{P50: p99 / 2, P95: p99, P99: p99, Max: p99, MeanDirection: &meanDirection, ResultantLength: &resultantLength},
	}})
	if err != nil {
		t.Fatal(err)
	}
}

// evaluateDirections evaluates the latest batch against the baselines already
// stored in the writer, without recalculating them.
func evaluateDirections(t *testing.T, writer *mockWriter, velocities ...repository.TrackVelocity) {
	t.Helper()
	proc := New(&mockReader{velocities: velocities}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{UnusualDirectionRule{}}
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func eventsByTrack(writer *mockWriter) map[string]domain.EventRecord {
	events := map[string]domain.EventRecord{}
	for _, event := range writer.events {
		events[event.TrackID] = event
	}
	return events
}

// Requirement: U2-10-01
// WHEN evaluating a velocity_of_object micro-event, THE system SHALL use the direction
// at peak velocity provided by Team 1.
// The test proves that the observed value is the direction of Part 1's velocity_x and
// velocity_y, in image coordinates where y points down.
func TestU2_10_01_UsesDirectionAtPeakVelocity(t *testing.T) {
	vectors := []struct {
		track string
		x, y  float64
		want  float64
	}{
		{"right", 0.8, 0, 0},
		{"down", 0, 0.8, 90},
		{"left", -0.8, 0, 180},
		{"up", 0, -0.8, 270},
		{"down-right", 0.5, 0.5, 45},
	}
	reader := &mockReader{}
	for _, v := range vectors {
		reader.velocities = append(reader.velocities, repository.TrackVelocity{
			ChannelID: "1", ObjectType: "Human", TrackID: v.track, Velocity: 0.8,
			VelocityX: f64Ptr(v.x), VelocityY: f64Ptr(v.y), Time: collisionTime,
		})
	}

	got, err := UnusualDirectionRule{}.Observations(context.Background(), reader, collisionNow.Add(-time.Hour), collisionNow)

	if err != nil || len(got) != len(vectors) {
		t.Fatalf("got = %+v, err = %v; want %d observations", got, err, len(vectors))
	}
	for i, v := range vectors {
		if got[i].TrackID != v.track || math.Abs(got[i].Value-v.want) > directionTolerance {
			t.Errorf("vector (%v, %v): got track %s direction %v; want %s direction %v", v.x, v.y, got[i].TrackID, got[i].Value, v.track, v.want)
		}
	}
}

// Requirement: U2-10-01
// An event without a usable direction neither trains the baseline nor is evaluated.
func TestU2_10_01_EventsWithoutADirectionAreDropped(t *testing.T) {
	noVector := repository.TrackVelocity{ChannelID: "1", ObjectType: "Human", TrackID: "no-vector", Velocity: 0.8, Time: collisionTime}
	onlyX := noVector
	onlyX.TrackID, onlyX.VelocityX = "only-x", f64Ptr(0.8)
	zero := travelling("Human", "zero", 0)
	zero.VelocityX, zero.VelocityY = f64Ptr(0), f64Ptr(0)
	notFinite := travelling("Human", "not-finite", 0)
	notFinite.VelocityY = f64Ptr(math.NaN())
	noTrack := travelling("Human", " ", 0)
	reader := &mockReader{velocities: []repository.TrackVelocity{noVector, onlyX, zero, notFinite, noTrack}}

	got, err := UnusualDirectionRule{}.Observations(context.Background(), reader, collisionNow.Add(-time.Hour), collisionNow)

	if err != nil || len(got) != 0 {
		t.Fatalf("got = %+v, err = %v; want no observations", got, err)
	}
}

// Requirement: U2-10-02
// WHEN establishing a direction baseline, THE system SHALL calculate the circular mean
// direction from historical T1-17 observations for the relevant baseline parameters.
// The test proves that the mean is circular: directions on both sides of the 0/360
// boundary average to 0, where an arithmetic mean would give 180.
func TestU2_10_02_BaselineHoldsTheCircularMeanDirection(t *testing.T) {
	writer := runRules(t, &mockReader{
		velHistory: directionHistory("Human", 350, 355, 0, 5, 10),
	}, UnusualDirectionRule{})

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 1 {
		t.Fatalf("slot 21 baselines = %+v; want one", slotRows)
	}
	baseline := slotRows[0]
	if baseline.EventTypeID != 16 || baseline.MetricName != "direction_of_travel" || baseline.Unit != "degrees" || baseline.SampleCount != 5 {
		t.Fatalf("got = %+v; want event type 16, direction_of_travel in degrees, 5 samples", baseline)
	}
	mean := baseline.Statistics.MeanDirection
	if mean == nil || angularDeviation(*mean, 0) > directionTolerance {
		t.Fatalf("mean direction = %v; want 0", mean)
	}
}

// Requirement: U2-10-02
// Each class gets its own mean direction from its own history.
func TestU2_10_02_EveryClassHasItsOwnMeanDirection(t *testing.T) {
	writer := runRules(t, &mockReader{
		velHistory: append(directionHistory("Human", 80, 90, 100), directionHistory("Car", 260, 270, 280)...),
	}, UnusualDirectionRule{})

	want := map[string]float64{"human": 90, "car": 270}
	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != len(want) {
		t.Fatalf("slot 21 baselines = %+v; want one per class", slotRows)
	}
	for _, baseline := range slotRows {
		mean := baseline.Statistics.MeanDirection
		if mean == nil || math.Abs(*mean-want[baseline.ObjectType]) > directionTolerance {
			t.Errorf("class %s: mean direction = %v; want %v", baseline.ObjectType, mean, want[baseline.ObjectType])
		}
	}
}

// Requirement: U2-10-03
// WHEN establishing a direction baseline, THE system SHALL calculate the 99th percentile
// of historical angular deviations from the circular mean direction and store both
// values in PostgreSQL.
// The test proves that the stored quantiles describe the deviations from the mean, not
// the directions themselves, and that the mean is stored in the same baseline row.
func TestU2_10_03_BaselineHoldsP99OfAngularDeviations(t *testing.T) {
	writer := runRules(t, &mockReader{
		velHistory: directionHistory("Human", around90()...),
	}, UnusualDirectionRule{})

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 1 {
		t.Fatalf("slot 21 baselines = %+v; want one", slotRows)
	}
	stats := slotRows[0].Statistics
	if stats.MeanDirection == nil || math.Abs(*stats.MeanDirection-90) > directionTolerance {
		t.Fatalf("mean direction = %v; want 90", stats.MeanDirection)
	}
	want := domain.BaselineStatistics{Avg: 110.0 / 21, P50: 5, P95: 10, P99: 10, Min: 0, Max: 10}
	got := stats
	for name, pair := range map[string][2]float64{
		"avg": {got.Avg, want.Avg}, "p50": {got.P50, want.P50}, "p95": {got.P95, want.P95},
		"p99": {got.P99, want.P99}, "min": {got.Min, want.Min}, "max": {got.Max, want.Max},
	} {
		if math.Abs(pair[0]-pair[1]) > directionTolerance {
			t.Errorf("%s = %v; want %v", name, pair[0], pair[1])
		}
	}
}

// Requirement: U2-10-04
// WHEN evaluating a velocity_of_object micro-event, THE system SHALL retrieve the latest
// matching baseline from PostgreSQL and calculate the angular deviation from the
// historical mean direction.
// The test proves that the deviation is measured from the stored mean direction, as the
// smallest angle between the two directions, also across the 0/360 boundary.
func TestU2_10_04_DeviationIsMeasuredFromTheStoredMeanDirection(t *testing.T) {
	writer := &mockWriter{}
	storedDirectionBaseline(t, writer, 350, 45)

	evaluateDirections(t, writer,
		travelling("Human", "same", 350),
		travelling("Human", "before", 320),
		travelling("Human", "across-zero", 20),
		travelling("Human", "opposite", 170),
	)

	want := map[string]float64{"same": 0, "before": 30, "across-zero": 30, "opposite": 180}
	events := eventsByTrack(writer)
	if len(events) != len(want) {
		t.Fatalf("events = %+v; want one per track", writer.events)
	}
	for track, deviation := range want {
		got, ok := events[track].Attributes["angular_deviation"].(float64)
		if !ok || math.Abs(got-deviation) > directionTolerance {
			t.Errorf("track %s: angular deviation = %v; want %v", track, events[track].Attributes["angular_deviation"], deviation)
		}
		if mean, ok := events[track].Attributes["mean_direction"].(float64); !ok || mean != 350 {
			t.Errorf("track %s: mean direction = %v; want the stored 350", track, events[track].Attributes["mean_direction"])
		}
		if len(events[track].BaselineIDs) != 1 || events[track].BaselineIDs[0] != writer.baselines[0].BaselineID {
			t.Errorf("track %s: baselines = %v; want the stored baseline", track, events[track].BaselineIDs)
		}
	}
}

// Requirement: U2-10-04
// Without a stored baseline for the context, the event is recorded with its direction
// and nothing is identified.
func TestU2_10_04_NoBaselineRecordsTheEventWithoutAnAnomaly(t *testing.T) {
	writer := &mockWriter{}

	evaluateDirections(t, writer, travelling("Human", "first", 270))

	if len(writer.events) != 1 || len(writer.anomalies) != 0 || writer.events[0].IsAnomaly {
		t.Fatalf("events = %+v, anomalies = %+v; want one normal event", writer.events, writer.anomalies)
	}
	if got, ok := writer.events[0].Attributes["direction"].(float64); !ok || math.Abs(got-270) > directionTolerance {
		t.Fatalf("direction = %v; want 270", writer.events[0].Attributes["direction"])
	}
}

// Requirement: U2-10-05
// WHEN the angular deviation exceeds the historical 99th percentile threshold, THE system
// SHALL identify the occurrence as an unusual direction event.
// The test proves that a deviation above P99 is identified and a deviation at P99 is not,
// on both sides of the mean direction.
func TestU2_10_05_AboveP99IsIdentifiedAtP99IsNot(t *testing.T) {
	writer := &mockWriter{}
	storedDirectionBaseline(t, writer, 90, 10)

	evaluateDirections(t, writer,
		travelling("Human", "usual", 90),
		travelling("Human", "edge-high", 100),
		travelling("Human", "edge-low", 80),
		travelling("Human", "above", 100.5),
		travelling("Human", "below", 79.5),
	)

	want := map[string]bool{"usual": false, "edge-high": false, "edge-low": false, "above": true, "below": true}
	events := eventsByTrack(writer)
	if len(events) != len(want) {
		t.Fatalf("events = %+v; want one per track", writer.events)
	}
	for track, anomalous := range want {
		if events[track].IsAnomaly != anomalous {
			t.Errorf("track %s (deviation %v): is_anomaly = %v; want %v", track, events[track].Attributes["angular_deviation"], events[track].IsAnomaly, anomalous)
		}
	}
	if len(writer.anomalies) != 2 {
		t.Fatalf("anomalies = %+v; want two", writer.anomalies)
	}
}

// Requirement: U2-10-05
// The threshold comes from the history: with the directions 80..100 the P99 of the
// deviations is 10, so a track 30 degrees off is identified and one 5 degrees off is not.
func TestU2_10_05_ThresholdIsLearnedFromHistory(t *testing.T) {
	writer := runRules(t, &mockReader{
		velocities: []repository.TrackVelocity{travelling("Human", "off", 120), travelling("Human", "usual", 95)},
		velHistory: directionHistory("Human", around90()...),
	}, UnusualDirectionRule{})

	events := eventsByTrack(writer)
	if !events["off"].IsAnomaly || events["usual"].IsAnomaly || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want only track off identified", writer.events, writer.anomalies)
	}
	threshold := writer.anomalies[0].ThresholdValue
	if threshold == nil || math.Abs(*threshold-10) > directionTolerance {
		t.Fatalf("threshold = %v; want 10", threshold)
	}
}

// Requirement: U2-10-06
// WHEN an unusual direction event is identified, THE system SHALL record an "unusual
// direction" anomaly.
// The test proves that the event has type 16, the anomaly the type unusual_direction,
// and that the anomaly explains the decision.
func TestU2_10_06_RecordsUnusualDirectionAnomaly(t *testing.T) {
	writer := &mockWriter{}
	storedDirectionBaseline(t, writer, 90, 10)

	evaluateDirections(t, writer, travelling("Human", "off", 270))

	if len(writer.events) != 1 || writer.events[0].EventTypeID != 16 || !writer.events[0].IsAnomaly {
		t.Fatalf("events = %+v; want one anomalous event of type 16", writer.events)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one", writer.anomalies)
	}
	anomaly := writer.anomalies[0]
	if anomaly.AnomalyType != "unusual_direction" || anomaly.EventID != writer.events[0].EventID || anomaly.RuleVersion != "v1" || anomaly.Score != 1 {
		t.Fatalf("got = %+v; want unusual_direction, rule v1, score 1, linked to the event", anomaly)
	}
	want := "Human track travelled 180.0° from the usual direction 90.0°; threshold was 10.0° (p99) for slot 21."
	if anomaly.Explanation != want {
		t.Fatalf("explanation = %q; want %q", anomaly.Explanation, want)
	}
}

// Requirement: U2-10-06
// The production rule set contains the unusual direction rule.
func TestU2_10_06_UnusualDirectionRuleIsRegistered(t *testing.T) {
	for _, r := range DefaultRules() {
		if _, ok := r.(UnusualDirectionRule); ok {
			return
		}
	}
	t.Fatalf("DefaultRules() = %v; want it to contain UnusualDirectionRule", DefaultRules())
}

// Requirement: U2-10-07
// WHEN an unusual direction anomaly is recorded, THE system SHALL store the camera ID,
// timestamp, zone, track ID, object class, detected direction, historical mean direction,
// angular deviation, and 99th percentile threshold.
// The test proves every listed field on the stored event and anomaly. The zone is the
// active zone that contains the position where the top speed was reached.
func TestU2_10_07_StoresTheAnomalyFields(t *testing.T) {
	const zoneID, zoneVersionID = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	writer := &mockWriter{zoneVersions: []domain.ZoneVersion{{
		ZoneVersionID: zoneVersionID, ZoneID: zoneID, VersionNumber: 1, ValidFrom: collisionNow.AddDate(0, -1, 0),
		Polygon: []geometry.Position{{X: 0, Y: 0}, {X: 0.5, Y: 0}, {X: 0.5, Y: 0.5}, {X: 0, Y: 0.5}},
	}}}
	history := directionHistory("Human", around90()...)
	for i := range history {
		history[i].Position = &repository.Position{X: 0.25, Y: 0.25}
	}
	off := travelling("Human", "off", 120)
	off.EventID = "part1-id"
	off.Position = &repository.Position{X: 0.25, Y: 0.25}
	off.ClassScore = f64Ptr(0.9)
	reader := &mockReader{velocities: []repository.TrackVelocity{off}, velHistory: history}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{UnusualDirectionRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one of each", writer.events, writer.anomalies)
	}
	event, anomaly := writer.events[0], writer.anomalies[0]
	if event.CameraID != "camera" || event.ChannelID != "1" || event.TrackID != "off" || event.ObjectType != "human" {
		t.Errorf("got = %+v; want camera, channel 1, track off, class human", event)
	}
	if event.ZoneVersionID == nil || *event.ZoneVersionID != zoneVersionID {
		t.Errorf("zone version = %v; want %s", event.ZoneVersionID, zoneVersionID)
	}
	if !event.StartTime.Equal(collisionTime) || !anomaly.DetectedAt.Equal(collisionTime) {
		t.Errorf("event start = %v, detected at = %v; want %v", event.StartTime, anomaly.DetectedAt, collisionTime)
	}
	if math.Abs(anomaly.ObservedValue-30) > directionTolerance || anomaly.ThresholdValue == nil || math.Abs(*anomaly.ThresholdValue-10) > directionTolerance {
		t.Errorf("observed = %v, threshold = %v; want deviation 30 and threshold 10", anomaly.ObservedValue, anomaly.ThresholdValue)
	}

	wantMetrics := map[string]float64{
		"direction_of_travel": 120, "mean_direction": 90, "angular_deviation": 30, "angular_deviation_threshold": 10,
	}
	if len(event.Metrics) != len(wantMetrics) {
		t.Fatalf("metrics = %+v; want %v", event.Metrics, wantMetrics)
	}
	for _, metric := range event.Metrics {
		want, ok := wantMetrics[metric.Name]
		if !ok || math.Abs(metric.Value-want) > directionTolerance || metric.Unit != "degrees" {
			t.Errorf("metric %+v; want %v degrees", metric, want)
		}
	}
	for name, want := range map[string]float64{
		"direction": 120, "mean_direction": 90, "angular_deviation": 30, "angular_deviation_threshold": 10, "class_score": 0.9,
	} {
		if got, ok := event.Attributes[name].(float64); !ok || math.Abs(got-want) > directionTolerance {
			t.Errorf("attribute %s = %v; want %v", name, event.Attributes[name], want)
		}
	}
	wantText := map[string]any{
		"object_type": "human", "velocity_event_id": "part1-id", "zone_id": zoneID, "zone_version_id": zoneVersionID,
	}
	for name, want := range wantText {
		if event.Attributes[name] != want {
			t.Errorf("attribute %s = %v; want %v", name, event.Attributes[name], want)
		}
	}
	if want := map[string]any{"x": 0.25, "y": 0.25}; !reflect.DeepEqual(event.Attributes["position"], want) {
		t.Errorf("position = %v; want %v", event.Attributes["position"], want)
	}
}

// The demo stub must not identify anything: without history no direction is unusual.
func TestUnusualDirectionRule_ColdStart_IdentifiesNothing(t *testing.T) {
	rule := UnusualDirectionRule{}
	stats := rule.ColdStart("human")

	_, _, ok := rule.ThresholdFor("human", stats)

	if ok || stats.P99 != 180 || stats.MeanDirection == nil || stats.ResultantLength == nil {
		t.Fatalf("ok = %v, stats = %+v; want a complete stub that is not evaluated, with the largest possible deviation as P99", ok, stats)
	}
}

// Requirement: U2-10-08
// A baseline is evaluated only when it has a usual direction: a mean direction and
// historical directions that are concentrated enough around it to meet the guard.
func TestU2_10_08_ThresholdFor_NeedsAUsualDirection(t *testing.T) {
	mean := 90.0
	cases := []struct {
		name            string
		meanDirection   *float64
		resultantLength *float64
		want            bool
	}{
		{"concentrated directions", &mean, f64Ptr(0.9), true},
		{"at the minimum resultant length", &mean, f64Ptr(DefaultMinDirectionResultantLength), true},
		{"just below the minimum resultant length", &mean, f64Ptr(DefaultMinDirectionResultantLength - 0.001), false},
		{"directions cancel out", &mean, f64Ptr(0), false},
		{"no resultant length", &mean, nil, false},
		{"no mean direction", nil, f64Ptr(0.9), false},
		{"no spread in the history", &mean, f64Ptr(1), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p99 := 10.0
			if c.name == "no spread in the history" {
				p99 = 0
			}
			stats := domain.BaselineStatistics{P99: p99, MeanDirection: c.meanDirection, ResultantLength: c.resultantLength}

			threshold, anomalyType, ok := UnusualDirectionRule{}.ThresholdFor("human", stats)

			if ok != c.want {
				t.Fatalf("ok = %v; want %v", ok, c.want)
			}
			if ok && (threshold != 10 || anomalyType != "unusual_direction") {
				t.Errorf("threshold = %v, type = %q; want 10 and unusual_direction", threshold, anomalyType)
			}
		})
	}
}

// Requirement: U2-10-05, U2-10-08
// A context without a usual direction identifies nothing. In a corridor used equally in
// both directions the circular mean is decided by rounding (it lands near 90 for 0 and
// 180), so a deviation from it says nothing. The events are still recorded and linked
// to the baseline.
func TestU2_10_08_OpposingFlowsIdentifyNothing(t *testing.T) {
	cases := []struct {
		name    string
		history []float64
	}{
		{"balanced two-way corridor", repeatDirections(50, 0, 180)},
		{"one more track in one direction", append(repeatDirections(50, 0, 180), 0)},
		{"four directions", repeatDirections(10, 0, 90, 180, 270)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			writer := runRules(t, &mockReader{
				velocities: []repository.TrackVelocity{
					travelling("Human", "east", 0), travelling("Human", "south", 90),
					travelling("Human", "west", 180), travelling("Human", "north", 270),
				},
				velHistory: directionHistory("Human", c.history...),
			}, UnusualDirectionRule{})

			slotRows := baselinesForSlot(writer, 2, 21)
			if len(slotRows) != 1 || slotRows[0].Statistics.ResultantLength == nil || *slotRows[0].Statistics.ResultantLength >= DefaultMinDirectionResultantLength {
				t.Fatalf("slot 21 baselines = %+v; want one with a resultant length below %v", slotRows, DefaultMinDirectionResultantLength)
			}
			if len(writer.anomalies) != 0 {
				t.Fatalf("anomalies = %+v; want none", writer.anomalies)
			}
			if len(writer.events) != 4 {
				t.Fatalf("events = %+v; want one normal event per track", writer.events)
			}
			for _, event := range writer.events {
				if event.IsAnomaly || len(event.BaselineIDs) != 1 || event.BaselineIDs[0] != slotRows[0].BaselineID {
					t.Errorf("event %+v; want a normal event linked to the baseline", event)
				}
			}
		})
	}
}

// Requirement: U2-10-05, U2-10-08
// A corridor where one direction dominates has a usual direction: tracks against the
// flow are identified even though a few historical tracks went that way.
func TestU2_10_05_DominantFlowStillIdentifiesTheOppositeDirection(t *testing.T) {
	history := append(repeatDirections(199, 0), 180)

	writer := runRules(t, &mockReader{
		velocities: []repository.TrackVelocity{travelling("Human", "with", 0), travelling("Human", "against", 180)},
		velHistory: directionHistory("Human", history...),
	}, UnusualDirectionRule{})

	events := eventsByTrack(writer)
	if events["with"].IsAnomaly || !events["against"].IsAnomaly || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want only track against identified", writer.events, writer.anomalies)
	}
}

// repeatDirections returns each of the directions n times.
func repeatDirections(n int, directions ...float64) []float64 {
	out := make([]float64, 0, n*len(directions))
	for range n {
		out = append(out, directions...)
	}
	return out
}

func TestCircularMean(t *testing.T) {
	cases := []struct {
		name       string
		directions []float64
		want       float64
		wantLength float64
	}{
		{"single direction", []float64{123}, 123, 1},
		{"plain average away from the boundary", []float64{80, 100}, 90, math.Cos(10 * math.Pi / 180)},
		{"across the 0/360 boundary", []float64{350, 10}, 0, math.Cos(10 * math.Pi / 180)},
		{"just below 360", []float64{358, 359, 357}, 358, (1 + 2*math.Cos(math.Pi/180)) / 3},
		{"weighted towards the majority", []float64{0, 0, 90}, math.Atan2(1, 2) * 180 / math.Pi, math.Sqrt(5) / 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, gotLength := circularMean(c.directions)

			if got < 0 || got >= 360 || angularDeviation(got, c.want) > directionTolerance {
				t.Errorf("circularMean(%v) = %v; want %v in [0, 360)", c.directions, got, c.want)
			}
			if math.Abs(gotLength-c.wantLength) > directionTolerance {
				t.Errorf("circularMean(%v) resultant length = %v; want %v", c.directions, gotLength, c.wantLength)
			}
		})
	}
}

// Directions that cancel each other out have no mean direction: the resultant length is
// 0 and the mean is still a valid direction.
func TestCircularMean_DirectionsThatCancelOut_HaveResultantLengthZero(t *testing.T) {
	cases := []struct {
		name       string
		directions []float64
	}{
		{"opposite", []float64{0, 180, 0, 180}},
		{"four directions", []float64{0, 90, 180, 270}},
		{"no directions", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, gotLength := circularMean(c.directions)

			if got < 0 || got >= 360 || gotLength > directionTolerance {
				t.Errorf("circularMean(%v) = %v with resultant length %v; want a direction in [0, 360) and length 0", c.directions, got, gotLength)
			}
		})
	}
}

func TestAngularDeviation(t *testing.T) {
	cases := []struct {
		name string
		a, b float64
		want float64
	}{
		{"same direction", 90, 90, 0},
		{"plain difference", 120, 90, 30},
		{"order does not matter", 90, 120, 30},
		{"across the 0/360 boundary", 350, 10, 20},
		{"opposite", 0, 180, 180},
		{"more than half a turn takes the short way", 10, 200, 170},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := angularDeviation(c.a, c.b)

			if math.Abs(got-c.want) > directionTolerance {
				t.Errorf("angularDeviation(%v, %v) = %v; want %v", c.a, c.b, got, c.want)
			}
		})
	}
}

func TestNormalizeDegrees(t *testing.T) {
	cases := []struct {
		name     string
		in, want float64
	}{
		{"already in range", 45, 45},
		{"negative", -90, 270},
		{"full turn", 360, 0},
		{"more than a full turn", 725, 5},
		{"tiny negative does not become 360", -1e-300, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := normalizeDegrees(c.in)

			if got != c.want {
				t.Errorf("normalizeDegrees(%v) = %v; want %v", c.in, got, c.want)
			}
		})
	}
}

// Requirement: U2-10-08
// The guard is the configured one. A history of 80 tracks heading 0 and 20 heading 90 has
// the resultant length sqrt(80² + 20²) / 100 ≈ 0.82 and a P99 of about 76 degrees, so a
// track heading 180 is identified under the default guard 0.2 but not under a configured
// guard of 0.9, where the same track is recorded as a normal event.
func TestU2_10_08_ConfiguredGuardDecidesWhetherABaselineIsEvaluated(t *testing.T) {
	history := append(repeatDirections(80, 0), repeatDirections(20, 90)...)
	wantLength := math.Hypot(80, 20) / 100
	cases := []struct {
		name          string
		guard         float64
		wantAnomalies int
	}{
		{"default guard", 0, 1},
		{"guard below the resultant length", 0.5, 1},
		{"guard above the resultant length", 0.9, 0},
		{"out-of-range guard keeps the default", 1.5, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			writer := &mockWriter{}
			proc := New(&mockReader{
				velocities: []repository.TrackVelocity{travelling("Human", "against", 180)},
				velHistory: directionHistory("Human", history...),
			}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
			proc.now = func() time.Time { return collisionNow }
			proc.rules = []Rule{UnusualDirectionRule{}}
			if c.guard != 0 {
				proc.SetDirectionDominance(c.guard)
			}

			if err := proc.Run(context.Background()); err != nil {
				t.Fatal(err)
			}

			slotRows := baselinesForSlot(writer, 2, 21)
			if len(slotRows) != 1 || slotRows[0].Statistics.ResultantLength == nil || math.Abs(*slotRows[0].Statistics.ResultantLength-wantLength) > directionTolerance {
				t.Fatalf("slot 21 baselines = %+v; want one with resultant length %v", slotRows, wantLength)
			}
			if len(writer.anomalies) != c.wantAnomalies || len(writer.events) != 1 {
				t.Fatalf("events = %+v, anomalies = %+v; want one event and %d anomalies", writer.events, writer.anomalies, c.wantAnomalies)
			}
		})
	}
}

// Requirement: U2-10-08
// The production processor configures the guard on its registered unusual direction rule.
func TestU2_10_08_SetDirectionDominanceConfiguresTheDefaultRule(t *testing.T) {
	proc := New(&mockReader{}, &mockWriter{}, "camera", "UTC", 60, 4, false, zap.NewNop())

	proc.SetDirectionDominance(0.4)

	for _, rule := range proc.rules {
		if r, ok := rule.(UnusualDirectionRule); ok {
			if r.minResultantLength() != 0.4 {
				t.Fatalf("guard = %v; want 0.4", r.minResultantLength())
			}
			return
		}
	}
	t.Fatal("no UnusualDirectionRule registered")
}

// Requirement: U2-10-08
// A baseline trained on a single track has resultant length 1 and P99 0, so without a
// check every later direction would be identified with score 1. It is unsuitable for
// anomaly assessment: the tracks are recorded as normal events linked to the baseline.
func TestU2_10_08_SingleTrackHistoryIdentifiesNothing(t *testing.T) {
	writer := runRules(t, &mockReader{
		velocities: []repository.TrackVelocity{
			travelling("Human", "slightly-off", 91), travelling("Human", "opposite", 270),
		},
		velHistory: directionHistory("Human", 90),
	}, UnusualDirectionRule{})

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 1 || slotRows[0].SampleCount != 1 || slotRows[0].Statistics.P99 != 0 {
		t.Fatalf("slot 21 baselines = %+v; want one trained on one track, with P99 0", slotRows)
	}
	if len(writer.anomalies) != 0 {
		t.Fatalf("anomalies = %+v; want none", writer.anomalies)
	}
	if len(writer.events) != 2 {
		t.Fatalf("events = %+v; want one normal event per track", writer.events)
	}
	for _, event := range writer.events {
		if event.IsAnomaly || len(event.BaselineIDs) != 1 || event.BaselineIDs[0] != slotRows[0].BaselineID {
			t.Errorf("event %+v; want a normal event linked to the baseline", event)
		}
	}
}

// Requirement: U2-10-07, U2-14-09
// The rule places a track in a zone by the bounding box's ground point ((left+right)/2,
// bottom), like every movement rule, even when Part 1 also sends position_1_* as the
// box centre. The stored position attribute stays the centre for display.
func TestU2_14_09_UnusualDirectionUsesGroundPointNotCenterForZones(t *testing.T) {
	const (
		floorZoneID, floorZoneVerID = "11111111-1111-1111-1111-111111111f01", "22222222-2222-2222-2222-222222222f02"
		upperZoneID, upperZoneVerID = "11111111-1111-1111-1111-111111111u01", "22222222-2222-2222-2222-222222222u02"
	)
	// Feet at (0.5, 0.7) stand inside the floor zone; the centre (0.5, 0.5) is inside the upper zone.
	standingBox := &repository.BoundingBox{Top: 0.3, Bottom: 0.7, Left: 0.45, Right: 0.55}
	centre := &repository.Position{X: 0.5, Y: 0.5}
	writer := &mockWriter{zoneVersions: []domain.ZoneVersion{
		{
			ZoneVersionID: floorZoneVerID, ZoneID: floorZoneID, VersionNumber: 1, ValidFrom: collisionNow.AddDate(-1, 0, 0),
			Polygon: []geometry.Position{{X: 0, Y: 0.6}, {X: 1, Y: 0.6}, {X: 1, Y: 1}, {X: 0, Y: 1}},
		},
		{
			ZoneVersionID: upperZoneVerID, ZoneID: upperZoneID, VersionNumber: 1, ValidFrom: collisionNow.AddDate(-1, 0, 0),
			Polygon: []geometry.Position{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 0.55}, {X: 0, Y: 0.55}},
		},
	}}
	history := directionHistory("Human", around90()...)
	for i := range history {
		history[i].BoundingBox, history[i].Position = standingBox, centre
	}
	off := travelling("Human", "off", 120)
	off.BoundingBox, off.Position = standingBox, centre
	proc := New(&mockReader{velocities: []repository.TrackVelocity{off}, velHistory: history}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{UnusualDirectionRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one anomaly against the floor zone baseline", writer.events, writer.anomalies)
	}
	event := writer.events[0]
	if event.ZoneVersionID == nil || *event.ZoneVersionID != floorZoneVerID || event.Attributes["zone_id"] != floorZoneID {
		t.Fatalf("zone = %v, zone_id = %v; want the floor zone %s (ground point)", event.ZoneVersionID, event.Attributes["zone_id"], floorZoneVerID)
	}
	if want := map[string]any{"x": 0.5, "y": 0.5}; !reflect.DeepEqual(event.Attributes["position"], want) {
		t.Errorf("position = %v; want the centre %v", event.Attributes["position"], want)
	}
	for _, b := range writer.baselines {
		if b.ZoneVersionID != nil && *b.ZoneVersionID != floorZoneVerID {
			t.Errorf("baseline trained for zone %s; want only the floor zone", *b.ZoneVersionID)
		}
	}
}

// A user's rule changes the threshold, so the event stores that threshold
// as angular_deviation_threshold, equal to the anomaly's threshold_value, not the P99.
func TestU3_24_03_UnusualDirectionUsesRuleThresholdInEvent(t *testing.T) {
	writer := newRuleWriter(valueRule(20))
	reader := &mockReader{
		velocities: []repository.TrackVelocity{travelling("Human", "off", 120)}, // deviation 30
		velHistory: directionHistory("Human", around90()...),                    // P99 = 10
	}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{UnusualDirectionRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %d, anomalies = %d; want 1 each", len(writer.events), len(writer.anomalies))
	}
	event, anomaly := writer.events[0], writer.anomalies[0]
	if anomaly.ThresholdValue == nil || *anomaly.ThresholdValue != 20 {
		t.Fatalf("anomaly threshold_value = %v, want 20", anomaly.ThresholdValue)
	}
	if got := event.Attributes["angular_deviation_threshold"]; got != 20.0 {
		t.Errorf("event attribute angular_deviation_threshold = %v, want 20", got)
	}
	var metric float64
	for _, m := range event.Metrics {
		if m.Name == "angular_deviation_threshold" {
			metric = m.Value
		}
	}
	if metric != 20 {
		t.Errorf("event metric angular_deviation_threshold = %v, want 20", metric)
	}
}
