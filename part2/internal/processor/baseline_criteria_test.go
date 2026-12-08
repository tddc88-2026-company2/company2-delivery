package processor

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Baseline-criteria tests run at rowsNow, Tuesday 2026-10-13 10:35 UTC: tracks one minute
// earlier fall in weekday 2, slot 21, and history seven days apart at the same
// clock time is in context.

// closeTo absorbs floating-point noise in interpolated percentiles.
func closeTo(got, want float64) bool { return math.Abs(got-want) <= 1e-9 }

// findBaseline returns the single open baseline for one channel and class at rowsNow's slot (Tuesday slot 21).
func findBaseline(t *testing.T, writer *mockWriter, channel, objectType string) domain.BaselineRecord {
	t.Helper()
	return findBaselineAtSlot(t, writer, channel, objectType, 2, 21)
}

func findBaselineAtSlot(t *testing.T, writer *mockWriter, channel, objectType string, weekday, slot int16) domain.BaselineRecord {
	t.Helper()
	var found []domain.BaselineRecord
	for _, b := range writer.baselines {
		if b.ChannelID == channel && b.ObjectType == objectType && b.Weekday == weekday && b.TimeSlot == slot && b.ValidTo == nil {
			found = append(found, b)
		}
	}
	if len(found) != 1 {
		t.Fatalf("baselines for channel %q class %q weekday %d slot %d = %+v; want exactly one", channel, objectType, weekday, slot, found)
	}
	return found[0]
}

// Requirement: U2-14-03
// THE anomaly detection system SHALL establish a separate statistical baseline
// from historical camera observations for each detected class (e.g., Human,
// Car), and SHALL use the corresponding class baseline when evaluating new
// observations. Human history (P99 = 29.8 s) and car history (P99 = 2980 s)
// share one context; a 100 s human is judged against the human P99 only, and a
// 100 s car in the same batch is not flagged against its own class baseline.
func TestU2_14_03_ClassBaselineUsedForMatchingClass(t *testing.T) {
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "human-100", Duration: 100, Time: rowsNow.Add(-time.Minute)},
			{ChannelID: "1", ObjectType: "car", TrackID: "car-100", Duration: 100, Time: rowsNow.Add(-time.Minute)},
		},
		history: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", Duration: 10, Time: rowsNow.AddDate(0, 0, -7)},
			{ChannelID: "1", ObjectType: "human", Duration: 20, Time: rowsNow.AddDate(0, 0, -14)},
			{ChannelID: "1", ObjectType: "human", Duration: 30, Time: rowsNow.AddDate(0, 0, -21)},
			{ChannelID: "1", ObjectType: "car", Duration: 1000, Time: rowsNow.AddDate(0, 0, -7)},
			{ChannelID: "1", ObjectType: "car", Duration: 2000, Time: rowsNow.AddDate(0, 0, -14)},
			{ChannelID: "1", ObjectType: "car", Duration: 3000, Time: rowsNow.AddDate(0, 0, -21)},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return rowsNow }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	human := findBaseline(t, writer, "1", "human")
	car := findBaseline(t, writer, "1", "car")
	if human.SampleCount != 3 || human.Statistics.Avg != 20 || !closeTo(human.Statistics.P99, 29.8) {
		t.Errorf("human baseline = %d samples %+v; want 3 samples, avg 20, p99 29.8 (car history leaked)", human.SampleCount, human.Statistics)
	}
	if car.SampleCount != 3 || car.Statistics.Avg != 2000 || !closeTo(car.Statistics.P99, 2980) {
		t.Errorf("car baseline = %d samples %+v; want 3 samples, avg 2000, p99 2980 (human history leaked)", car.SampleCount, car.Statistics)
	}
	if len(writer.anomalies) != 1 || writer.anomalies[0].ObjectType != "human" {
		t.Fatalf("anomalies = %+v; want only the human track (100 s car is below its own class P99)", writer.anomalies)
	}
	anomaly := writer.anomalies[0]
	if anomaly.BaselineID != human.BaselineID || anomaly.ThresholdValue == nil || *anomaly.ThresholdValue != human.Statistics.P99 {
		t.Errorf("human anomaly baseline/threshold = %q/%v; want human baseline %q with threshold %v (car p99 %v)",
			anomaly.BaselineID, anomaly.ThresholdValue, human.BaselineID, human.Statistics.P99, car.Statistics.P99)
	}
}

// Requirement: U2-14-04 (partial coverage)
// THE anomaly detection system SHALL establish a separate statistical baseline
// from historical camera observations for each camera, and SHALL use the
// corresponding camera baseline when evaluating new observations. This test
// covers the separation the processor implements: one configured
// CAMERA_ID with several channel_ids, where two channels with different
// histories get two baselines and a 50 s human on each channel is judged only
// against its own channel (flagged at the entrance, P99 = 29.8 s; not flagged
// at the gate, P99 = 298 s). Separation between two cameras is not verified
// here; the processor serves one camera per instance.
func TestU2_14_04_PartialCoverage_ChannelBaselinesUnderOneCameraID(t *testing.T) {
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "entrance", ObjectType: "human", TrackID: "entrance-50", Duration: 50, Time: rowsNow.Add(-time.Minute)},
			{ChannelID: "gate", ObjectType: "human", TrackID: "gate-50", Duration: 50, Time: rowsNow.Add(-time.Minute)},
		},
		history: []repository.TrackDuration{
			{ChannelID: "entrance", ObjectType: "human", Duration: 10, Time: rowsNow.AddDate(0, 0, -7)},
			{ChannelID: "entrance", ObjectType: "human", Duration: 20, Time: rowsNow.AddDate(0, 0, -14)},
			{ChannelID: "entrance", ObjectType: "human", Duration: 30, Time: rowsNow.AddDate(0, 0, -21)},
			{ChannelID: "gate", ObjectType: "human", Duration: 100, Time: rowsNow.AddDate(0, 0, -7)},
			{ChannelID: "gate", ObjectType: "human", Duration: 200, Time: rowsNow.AddDate(0, 0, -14)},
			{ChannelID: "gate", ObjectType: "human", Duration: 300, Time: rowsNow.AddDate(0, 0, -21)},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return rowsNow }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	entrance := findBaseline(t, writer, "entrance", "human")
	gate := findBaseline(t, writer, "gate", "human")
	if entrance.CameraID != "camera" || gate.CameraID != "camera" {
		t.Errorf("camera IDs = %q/%q; want both baselines under the one configured CAMERA_ID", entrance.CameraID, gate.CameraID)
	}
	if entrance.SampleCount != 3 || !closeTo(entrance.Statistics.P99, 29.8) || gate.SampleCount != 3 || !closeTo(gate.Statistics.P99, 298) {
		t.Errorf("entrance = %d samples %+v, gate = %d samples %+v; want 3 samples each with p99 29.8 and 298 (channel history leaked)",
			entrance.SampleCount, entrance.Statistics, gate.SampleCount, gate.Statistics)
	}
	if len(writer.anomalies) != 1 || writer.events[0].ChannelID != "entrance" || writer.events[0].TrackID != "entrance-50" {
		t.Fatalf("anomalies = %+v events = %+v; want only the entrance track (50 s is below the gate's own p99)", writer.anomalies, writer.events)
	}
	anomaly := writer.anomalies[0]
	if anomaly.BaselineID != entrance.BaselineID || anomaly.ThresholdValue == nil || *anomaly.ThresholdValue != entrance.Statistics.P99 {
		t.Errorf("entrance anomaly baseline/threshold = %q/%v; want entrance baseline %q with threshold %v",
			anomaly.BaselineID, anomaly.ThresholdValue, entrance.BaselineID, entrance.Statistics.P99)
	}
}

// memoryRule is fakeRule with observations supplied in memory instead of read
// through the InfluxDB reader. Like mockReader, it treats a window longer than
// a day as the training query.
type memoryRule struct {
	fakeRule
	batch, history []Observation
}

func (r memoryRule) Observations(_ context.Context, _ repository.InfluxReader, start, stop time.Time) ([]Observation, error) {
	if stop.Sub(start) > 24*time.Hour {
		return r.history, nil
	}
	return r.batch, nil
}

// Requirement: U2-14-13
// THE anomaly detection system SHALL compute statistical baselines from
// micro-event observations to enable anomaly detection. At the Rule seam, the
// processor obtains observations only through Rule.Observations: a rule serving
// in-memory observations (10, 20, 30, 40, 50) yields a baseline whose
// sample_count and percentiles are those of the fed values and whose threshold
// flags the 100 s observation, while the InfluxDB reader fails if anything
// queries it directly.
func TestU2_14_13_BaselineComputedFromRuleObservationsOnly(t *testing.T) {
	var history []Observation
	for i, value := range []float64{10, 20, 30, 40, 50} {
		at := rowsNow.AddDate(0, 0, -7*(i+1))
		history = append(history, Observation{ChannelID: "1", ObjectType: "human", TrackID: "past", Value: value, Start: at, Time: at})
	}
	batch := []Observation{{ChannelID: "1", ObjectType: "human", TrackID: "long", Value: 100, Start: rowsNow.Add(-time.Minute), Time: rowsNow.Add(-time.Minute)}}
	reader := &mockReader{
		durations:     []repository.TrackDuration{},
		history:       []repository.TrackDuration{},
		accelerations: []repository.TrackAcceleration{},
		err:           errors.New("direct reader query not allowed; must use Rule.Observations"),
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return rowsNow }
	proc.rules = []Rule{memoryRule{batch: batch, history: history}}

	// Run's camera search reads InfluxDB itself, so the rule path is
	// exercised through the recalculation and evaluation steps directly.
	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	baseline := findBaseline(t, writer, "1", "human")
	if baseline.MetricName != "fake_metric" || baseline.EventTypeID != 5 || baseline.CalculationVersion != "v1" {
		t.Errorf("baseline labels = %q/%d/%q; want the rule's fake_metric, event type 5, learned version v1", baseline.MetricName, baseline.EventTypeID, baseline.CalculationVersion)
	}
	stats := baseline.Statistics
	if baseline.SampleCount != 5 || stats.Avg != 30 || stats.Min != 10 || stats.Max != 50 {
		t.Errorf("sample_count/avg/min/max = %d/%v/%v/%v; want 5/30/10/50", baseline.SampleCount, stats.Avg, stats.Min, stats.Max)
	}
	if stats.P50 != 30 || !closeTo(stats.P95, 48) || !closeTo(stats.P99, 49.6) {
		t.Errorf("percentiles p50/p95/p99 = %v/%v/%v; want 30/48/49.6 from values 10..50", stats.P50, stats.P95, stats.P99)
	}
	if len(writer.anomalies) != 1 || writer.anomalies[0].BaselineID != baseline.BaselineID || writer.anomalies[0].ObservedValue != 100 {
		t.Errorf("anomalies = %+v; want the 100 s observation flagged against baseline %q", writer.anomalies, baseline.BaselineID)
	}
}
