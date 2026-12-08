package processor

import (
	"context"
	"math"
	"reflect"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// suddenMovementP95 is the P95 of the samples 1..10 from collisionHistory.
const suddenMovementP95 = 9.55

func runRules(t *testing.T, reader *mockReader, rules ...Rule) *mockWriter {
	t.Helper()
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = rules
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// Requirement: U2-16-01
// WHEN evaluating a tracked object for sudden movement, THE system SHALL use
// acceleration observations provided by Team 1 and historical acceleration
// observations associated with the relevant baseline parameters.
// The test proves that only positive accelerations are used: braking and zero
// values neither change the baseline nor raise an anomaly.
func TestU2_16_01_OnlyPositiveAccelerationsAreUsed(t *testing.T) {
	history := collisionHistory("Human")
	for _, sample := range collisionHistory("Human") {
		sample.Acceleration = -100 * sample.Acceleration
		history = append(history, sample)
	}
	zero := collisionHistory("Human")[0]
	zero.Acceleration = 0
	history = append(history, zero)

	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{
			acceleration("Human", "braking", -200),
			acceleration("Human", "still", 0),
			acceleration("Human", "normal", 5),
		},
		accelHistory: history,
	}, SuddenMovementRule{})

	if len(writer.anomalies) != 0 {
		t.Fatalf("anomalies = %+v; want none", writer.anomalies)
	}
	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 1 {
		t.Fatalf("slot 21 baselines = %+v; want one", slotRows)
	}
	stats := slotRows[0].Statistics
	if stats.Min != 1 || math.Abs(stats.P95-suddenMovementP95) > 1e-9 {
		t.Fatalf("got = %+v; want Min 1 and P95 %v", stats, suddenMovementP95)
	}
}

// Requirement: U2-16-02
// WHEN evaluating a tracked object's acceleration, THE system SHALL use the 95th
// percentile of historical positive accelerations for the relevant baseline
// parameters as the acceleration threshold.
// The test proves that the rule writes its own baseline and uses its P95 as the threshold.
func TestU2_16_02_ThresholdIsP95OfHistory(t *testing.T) {
	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{acceleration("Human", "fast", 12)},
		accelHistory:  collisionHistory("Human"),
	}, SuddenMovementRule{})

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 1 {
		t.Fatalf("slot 21 baselines = %+v; want one", slotRows)
	}
	baseline := slotRows[0]
	if baseline.EventTypeID != 9 || baseline.MetricName != "positive_acceleration" || math.Abs(baseline.Statistics.P95-suddenMovementP95) > 1e-9 {
		t.Fatalf("got = %+v; want event type 9, positive_acceleration, P95 %v", baseline, suddenMovementP95)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one", writer.anomalies)
	}
	threshold := writer.anomalies[0].ThresholdValue
	if threshold == nil || math.Abs(*threshold-suddenMovementP95) > 1e-9 {
		t.Fatalf("threshold = %v; want %v", threshold, suddenMovementP95)
	}
}

// Requirement: U2-16-02
// Each class is evaluated against its own baseline: the car at 200 is above its own P95
// (95.5) and identified, while the car at 50 is above the Human P95 (9.55) but not its own.
func TestU2_16_02_EveryClassIsEvaluatedAgainstItsOwnBaseline(t *testing.T) {
	carHistory := collisionHistory("Car")
	for i := range carHistory {
		carHistory[i].Acceleration *= 10
	}
	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{
			acceleration("Human", "h", 12),
			acceleration("Car", "c", 200),
			acceleration("Car", "normal", 50),
		},
		accelHistory: append(collisionHistory("Human"), carHistory...),
	}, SuddenMovementRule{})

	if slotRows := baselinesForSlot(writer, 2, 21); len(slotRows) != 2 {
		t.Fatalf("slot 21 baselines = %+v; want one per class", slotRows)
	}
	anomalousTracks := map[string]bool{}
	for _, event := range writer.events {
		if event.IsAnomaly {
			anomalousTracks[event.TrackID] = true
		}
	}
	if len(writer.anomalies) != 2 || !anomalousTracks["h"] || !anomalousTracks["c"] {
		t.Fatalf("anomalous tracks = %+v; want tracks h and c", anomalousTracks)
	}
}

// Requirement: U2-16-02, U2-16-03
// With demo stubs on and no history, the threshold is the stub's P95 0.13, on the
// scale where real dashes give 0.13-0.16: a dash of 0.14 is a sudden
// movement and a value at the P95 is not.
func TestU2_16_03_DemoStubFlagsARealDash(t *testing.T) {
	writer := &mockWriter{}
	proc := New(&mockReader{
		accelerations: []repository.TrackAcceleration{
			acceleration("Human", "dash", 0.14),
			acceleration("Human", "edge", 0.13),
		},
	}, writer, "camera", "UTC", 60, 4, true, zap.NewNop())
	proc.now = func() time.Time { return collisionNow }
	proc.rules = []Rule{SuddenMovementRule{}}
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.anomalies) != 1 || writer.anomalies[0].ThresholdValue == nil || *writer.anomalies[0].ThresholdValue != 0.13 {
		t.Fatalf("anomalies = %+v; want one with threshold 0.13", writer.anomalies)
	}
	stats := SuddenMovementRule{}.ColdStart("human")
	if !(stats.Min <= stats.P50 && stats.P50 <= stats.Avg && stats.Avg < stats.P95 && stats.P95 < stats.P99 && stats.P99 <= stats.Max) {
		t.Fatalf("cold start = %+v; want Min <= P50 <= Avg < P95 < P99 <= Max", stats)
	}
}

// Requirement: U2-16-03
// WHEN a tracked object's positive acceleration exceeds the historical 95th percentile
// acceleration threshold for the relevant baseline parameters, THE system SHALL identify
// the occurrence as a sudden movement event.
// The test proves that a value above P95 is identified and a value at P95 is not.
// A constant history makes P95 exactly 5, so the boundary has no rounding error.
func TestU2_16_03_AboveP95IsIdentifiedAtP95IsNot(t *testing.T) {
	history := collisionHistory("Human")
	for i := range history {
		history[i].Acceleration = 5
	}
	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{
			acceleration("Human", "fast", 5.01),
			acceleration("Human", "edge", 5),
		},
		accelHistory: history,
	}, SuddenMovementRule{})

	if len(writer.anomalies) != 1 || writer.anomalies[0].ObjectType != "human" {
		t.Fatalf("anomalies = %+v; want exactly 1 anomaly for track fast", writer.anomalies)
	}
	var fastEvent *domain.EventRecord
	for i := range writer.events {
		if writer.events[i].TrackID == "fast" {
			fastEvent = &writer.events[i]
			break
		}
	}
	if fastEvent == nil || !fastEvent.IsAnomaly {
		t.Fatalf("fast event = %+v; want track fast with is_anomaly true", fastEvent)
	}
}

// Requirement: U2-16-03
// A positive acceleration above P95 is a sudden movement even when the track meets
// another; it is not a suspected collision, which needs braking (T2-04 v2).
func TestU2_16_03_SpeedingUpAtAMeetingIsASuddenMovementOnly(t *testing.T) {
	writer := runRules(t, &mockReader{
		nearOthers:    []repository.NearOtherTrack{meeting("Human", "fast", "Human", "other")},
		accelerations: []repository.TrackAcceleration{acceleration("Human", "fast", 12)},
		accelHistory:  append(collisionHistory("Human"), brakingHistory("Human")...),
	}, CollisionBrakingRule{}, SuddenMovementRule{})

	if len(writer.events) != 1 || writer.events[0].EventTypeID != suddenMovementEventTypeID {
		t.Fatalf("events = %+v; want one sudden movement and no collision", writer.events)
	}
}

// Requirement: U2-16-04
// WHEN a sudden movement event is identified, THE system SHALL record a "sudden movement" anomaly.
// The test proves that the event has type 9 and the anomaly the type sudden_movement.
func TestU2_16_04_RecordsSuddenMovementAnomaly(t *testing.T) {
	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{acceleration("Human", "fast", 12)},
		accelHistory:  collisionHistory("Human"),
	}, SuddenMovementRule{})

	if len(writer.events) != 1 || writer.events[0].EventTypeID != 9 {
		t.Fatalf("events = %+v; want one of type 9", writer.events)
	}
	if len(writer.anomalies) != 1 || writer.anomalies[0].AnomalyType != "sudden_movement" {
		t.Fatalf("anomalies = %+v; want one sudden_movement", writer.anomalies)
	}
}

// Requirement: U2-16-04
// The anomaly carries a score and an explanation: the scale from P50 (5.5) to P95 (9.55)
// is 4.05, so 9.73 is 0.18 above and scores 0.5222.
func TestU2_16_04_AnomalyHasScoreAndExplanation(t *testing.T) {
	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{acceleration("Human", "fast", 9.73)},
		accelHistory:  collisionHistory("Human"),
	}, SuddenMovementRule{})

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one", writer.anomalies)
	}
	anomaly := writer.anomalies[0]
	if want := 0.5 + 0.5*0.18/4.05; math.Abs(anomaly.Score-want) > 1e-6 {
		t.Fatalf("score = %v; want %v", anomaly.Score, want)
	}
	want := "Human track accelerated at 9.73 image units/s²; threshold was 9.55 (p95) for slot 21."
	if anomaly.Explanation != want {
		t.Fatalf("explanation = %q; want %q", anomaly.Explanation, want)
	}
}

// Requirement: U2-16-04
// The production rule set contains the sudden movement rule.
func TestU2_16_04_SuddenMovementRuleIsRegistered(t *testing.T) {
	for _, r := range DefaultRules() {
		if _, ok := r.(SuddenMovementRule); ok {
			return
		}
	}
	t.Fatalf("DefaultRules() = %v; want it to contain SuddenMovementRule", DefaultRules())
}

// Requirement: U2-16-05
// The event carries Part 1's speed in its metrics and the position, bounding box, detection
// confidence and source event ID in its attributes. An event without them still stores
// the acceleration metric.
func TestU2_16_05_StoresMetricsAndAttributes(t *testing.T) {
	speed, score := 0.8, 0.9
	full := acceleration("Human", "full", 12)
	full.EventID = "part1-id"
	full.Speed = &speed
	full.ClassScore = &score
	full.BoundingBox = &repository.BoundingBox{Top: 0.25, Bottom: 0.75, Left: 0.125, Right: 0.375}

	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{full, acceleration("Human", "bare", 13)},
		accelHistory:  collisionHistory("Human"),
	}, SuddenMovementRule{})

	events := map[string]domain.EventRecord{}
	for _, event := range writer.events {
		events[event.TrackID] = event
	}
	const accelerationUnit = "normalised_image_units_per_s2"
	wantMetrics := []domain.EventMetric{
		{Name: "positive_acceleration", Value: 12, Unit: accelerationUnit},
		{Name: "speed", Value: 0.8, Unit: "normalised_image_units_per_s"},
	}
	if !reflect.DeepEqual(events["full"].Metrics, wantMetrics) {
		t.Fatalf("got = %+v; want %+v", events["full"].Metrics, wantMetrics)
	}
	wantAttributes := map[string]any{
		"positive_acceleration": 12.0,
		"object_type":           "human",
		"acceleration_event_id": "part1-id",
		"class_score":           0.9,
		"position":              map[string]any{"x": 0.25, "y": 0.5},
		"bounding_box":          map[string]any{"top": 0.25, "bottom": 0.75, "left": 0.125, "right": 0.375},
	}
	if !reflect.DeepEqual(events["full"].Attributes, wantAttributes) {
		t.Fatalf("got = %+v; want %+v", events["full"].Attributes, wantAttributes)
	}

	wantBare := []domain.EventMetric{{Name: "positive_acceleration", Value: 13, Unit: accelerationUnit}}
	if !reflect.DeepEqual(events["bare"].Metrics, wantBare) {
		t.Fatalf("got = %+v; want %+v", events["bare"].Metrics, wantBare)
	}
	if _, ok := events["bare"].Attributes["position"]; ok {
		t.Fatalf("got = %+v; want no position without a bounding box", events["bare"].Attributes)
	}
}

// Requirement: U2-16-05
// WHEN a sudden movement anomaly is recorded, THE system SHALL store the camera ID,
// timestamp, zone, object's track ID and class, observed positive acceleration, and 95th
// percentile acceleration threshold used to identify the anomaly.
// The test proves every stored field except the zone, which Part 1 does not send yet.
func TestU2_16_05_StoresTheAnomalyFields(t *testing.T) {
	writer := runRules(t, &mockReader{
		accelerations: []repository.TrackAcceleration{acceleration("Human", "fast", 12)},
		accelHistory:  collisionHistory("Human"),
	}, SuddenMovementRule{})

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("events = %+v, anomalies = %+v; want one of each", writer.events, writer.anomalies)
	}
	event, anomaly := writer.events[0], writer.anomalies[0]
	if event.CameraID != "camera" || event.TrackID != "fast" || event.ObjectType != "human" {
		t.Fatalf("got = %+v; want camera, track fast, class human", event)
	}
	want := collisionNow.Add(-time.Minute)
	if !anomaly.DetectedAt.Equal(want) || anomaly.ObservedValue != 12 || anomaly.ThresholdValue == nil {
		t.Fatalf("got = %+v; want time %v, observed 12 and a threshold", anomaly, want)
	}
}
