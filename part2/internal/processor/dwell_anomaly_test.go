package processor

import (
	"context"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// trainTuesday0300 runs one cycle at Tuesday 2026-10-13 03:10 Europe/Stockholm
// with a 100 s human track at 03:00 (weekday 2, slot 6) and the given history,
// and returns the baseline and anomaly written for that track.
func trainTuesday0300(t *testing.T, loc *time.Location, history []repository.TrackDuration) (domain.BaselineRecord, domain.AnomalyRecord) {
	t.Helper()
	now := time.Date(2026, 10, 13, 3, 10, 0, 0, loc)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "night-100", Duration: 100, Time: time.Date(2026, 10, 13, 3, 0, 0, 0, loc)},
		},
		history: history,
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one anomaly for the 03:00 track", writer.anomalies)
	}
	return findBaselineAtSlot(t, writer, "1", "human", 2, 6), writer.anomalies[0]
}

// Requirement: U2-05-01
// WHEN evaluating the dwell time anomaly of a tracked object, THE system SHALL
// use historical dwell-time observations associated with the baseline
// parameters. The baseline for a human seen Tuesday 03:00 (weekday 2, slot 6,
// buffer 60 min, Europe/Stockholm) is trained only on earlier Tuesdays between
// 02:00 inclusive and 04:30 exclusive. Adding 999 s samples one minute outside
// that window, on Monday and Wednesday at the same clock time, and on Tuesday
// afternoon leaves sample_count, percentiles and the threshold unchanged.
func TestU2_05_01_BaselineUsesOnlySameWeekdaySlotHistory(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	human := func(duration float64, at time.Time) repository.TrackDuration {
		return repository.TrackDuration{ChannelID: "1", ObjectType: "human", TrackID: "past", Duration: duration, Time: at}
	}
	inContext := []repository.TrackDuration{
		human(10, time.Date(2026, 10, 6, 3, 5, 0, 0, loc)),  // same slot, one week earlier
		human(20, time.Date(2026, 9, 29, 2, 0, 0, 0, loc)),  // buffer start, inclusive
		human(30, time.Date(2026, 10, 6, 4, 29, 0, 0, loc)), // last minute of the buffer
	}
	outOfContext := []repository.TrackDuration{
		human(999, time.Date(2026, 10, 6, 1, 59, 0, 0, loc)), // one minute before the buffer
		human(999, time.Date(2026, 10, 6, 4, 30, 0, 0, loc)), // exclusive buffer end
		human(999, time.Date(2026, 10, 5, 3, 5, 0, 0, loc)),  // Monday, same clock time
		human(999, time.Date(2026, 10, 7, 3, 5, 0, 0, loc)),  // Wednesday, same clock time
		human(999, time.Date(2026, 10, 6, 15, 0, 0, 0, loc)), // Tuesday afternoon
	}

	matching, matchingAnomaly := trainTuesday0300(t, loc, inContext)
	mixed, mixedAnomaly := trainTuesday0300(t, loc, append(slices.Clone(inContext), outOfContext...))

	if matching.Weekday != 2 || matching.TimeSlot != 6 || matching.BufferMinutes != 60 || matching.Timezone != "Europe/Stockholm" {
		t.Fatalf("baseline parameters = weekday %d slot %d buffer %d tz %q; want Tuesday slot 6, 60 min, Europe/Stockholm", matching.Weekday, matching.TimeSlot, matching.BufferMinutes, matching.Timezone)
	}
	if matching.SampleCount != 3 || matching.Statistics.Avg != 20 || matching.Statistics.Max != 30 {
		t.Errorf("in-context baseline = %d samples %+v; want 3 samples with avg 20 and max 30", matching.SampleCount, matching.Statistics)
	}
	if mixed.SampleCount != matching.SampleCount || mixed.Statistics != matching.Statistics {
		t.Errorf("baseline with out-of-context history = %d samples %+v; want unchanged %d samples %+v", mixed.SampleCount, mixed.Statistics, matching.SampleCount, matching.Statistics)
	}
	if matchingAnomaly.ThresholdValue == nil || *matchingAnomaly.ThresholdValue != matching.Statistics.P99 ||
		mixedAnomaly.ThresholdValue == nil || *mixedAnomaly.ThresholdValue != matching.Statistics.P99 {
		t.Errorf("thresholds = %v and %v; want both equal to the in-context p99 %v", matchingAnomaly.ThresholdValue, mixedAnomaly.ThresholdValue, matching.Statistics.P99)
	}
}

// runHumanAboveP99 processes one batch at rowsNow with a 100 s human track
// ("loiterer") and two short tracks against Tuesday slot-21 history of 10, 20
// and 30 s (P99 = 29.8 s), and returns the written rows.
func runHumanAboveP99(t *testing.T) *mockWriter {
	t.Helper()
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "passer-by", Duration: 5, Time: rowsNow.Add(-2 * time.Minute)},
			{ChannelID: "1", ObjectType: "human", TrackID: "loiterer", Duration: 100, Time: rowsNow.Add(-time.Minute)},
			{ChannelID: "1", ObjectType: "human", TrackID: "visitor", Duration: 25, Time: rowsNow.Add(-time.Minute)},
		},
		history: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", Duration: 10, Time: rowsNow.AddDate(0, 0, -7)},
			{ChannelID: "1", ObjectType: "human", Duration: 20, Time: rowsNow.AddDate(0, 0, -14)},
			{ChannelID: "1", ObjectType: "human", Duration: 30, Time: rowsNow.AddDate(0, 0, -21)},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return rowsNow }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// Requirement: U2-05-03
// WHEN a significant human dwell-time event is identified, THE system SHALL
// record a "significant dwell time" anomaly. One human track above the human
// P99 produces exactly one anomaly of type significant_dwell_time, one event,
// and one track link: the event carries the source track ID and the anomaly
// references that event. The shorter tracks in the same batch produce nothing.
func TestU2_05_03_HumanAboveP99RecordsSignificantDwellTime(t *testing.T) {
	writer := runHumanAboveP99(t)

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want exactly one anomaly for the loiterer", writer.anomalies)
	}
	var loitererEvent *domain.EventRecord
	for i := range writer.events {
		if writer.events[i].TrackID == "loiterer" {
			loitererEvent = &writer.events[i]
			break
		}
	}
	if loitererEvent == nil {
		t.Fatalf("loiterer event not found in events = %+v", writer.events)
	}
	anomaly, event := writer.anomalies[0], *loitererEvent
	if anomaly.AnomalyType != "significant_dwell_time" || anomaly.ObjectType != "human" || anomaly.ObservedValue != 100 {
		t.Errorf("anomaly = %+v; want significant_dwell_time for the 100 s human", anomaly)
	}
	if event.TrackID != "loiterer" || event.ChannelID != "1" || event.EventTypeID != 1 || anomaly.EventID != event.EventID {
		t.Errorf("event = %+v linked from anomaly event %q; want one event for track loiterer on channel 1, event type 1", event, anomaly.EventID)
	}
	if event.EndTime == nil || !event.EndTime.Equal(rowsNow.Add(-time.Minute)) || !event.StartTime.Equal(rowsNow.Add(-time.Minute).Add(-100*time.Second)) {
		t.Errorf("event interval = %v..%v; want the 100 s track ending one minute before the run", event.StartTime, event.EndTime)
	}
}

// Requirement: U2-05-06
// WHEN a dwell-time anomaly is recorded, THE system SHALL store the baseline
// parameters associated with the observation. The anomaly references the
// baseline written for the observation's context (channel, class, weekday,
// slot) and carries that baseline's P99 as threshold_value, its P95 as
// baseline_p95, and the rule version.
func TestU2_05_06_AnomalyStoresBaselineReferenceAndThreshold(t *testing.T) {
	writer := runHumanAboveP99(t)

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one anomaly", writer.anomalies)
	}
	baseline, anomaly := findBaseline(t, writer, "1", "human"), writer.anomalies[0]
	if baseline.ChannelID != "1" || baseline.ObjectType != "human" || baseline.Weekday != 2 || baseline.TimeSlot != 21 || baseline.SampleCount != 3 {
		t.Fatalf("baseline = %+v; want the human channel-1 Tuesday slot-21 baseline with 3 samples", baseline)
	}
	if baseline.BaselineID == "" || anomaly.BaselineID != baseline.BaselineID {
		t.Errorf("anomaly baseline_id = %q; want the written baseline %q", anomaly.BaselineID, baseline.BaselineID)
	}
	if anomaly.ThresholdValue == nil || *anomaly.ThresholdValue != baseline.Statistics.P99 || !closeTo(*anomaly.ThresholdValue, 29.8) {
		t.Errorf("threshold_value = %v; want the baseline p99 %v", anomaly.ThresholdValue, baseline.Statistics.P99)
	}
	if anomaly.BaselineP95 != baseline.Statistics.P95 || anomaly.BaselineP95 <= 0 {
		t.Errorf("baseline_p95 = %v; want the baseline p95 %v", anomaly.BaselineP95, baseline.Statistics.P95)
	}
	if anomaly.RuleVersion != (DwellRule{}).RuleVersion() || anomaly.ScoreMethod != "percentile" {
		t.Errorf("rule_version/score_method = %q/%q; want %q/percentile", anomaly.RuleVersion, anomaly.ScoreMethod, (DwellRule{}).RuleVersion())
	}
}
