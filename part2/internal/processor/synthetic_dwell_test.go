package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/synth"
)

// Requirement: U2-05-02 (with U2-14-06, U2-14-07, U2-14-08 context selection)
// The customer scenario: a human stands about 40 s at the loading dock at 03:00 on a
// Tuesday, where eight weeks of synthetic Tuesday 03:00 +-60 min history shows
// dwell times of a few seconds. Exactly that track is flagged; the ordinary
// tracks in the same batch are not.
func TestU2_05_02_HumanDwellP99_SyntheticTuesday0300(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 13, 3, 10, 0, 0, loc) // Tuesday; the batch ends 03:04-03:08:30, all in slot 6
	fixture, err := synth.Generate(synth.Config{
		Seed: 1, Weeks: 8, Channels: []string{"1"}, TracksPerSlot: 6, Classes: []string{"human"}, Anchor: now, Location: loc,
	})
	if err != nil {
		t.Fatal(err)
	}
	reader := &mockReader{
		history:   synth.AsDurations(fixture.History),
		durations: synth.AsDurations(fixture.Batch()),
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	baseline := findBaselineAtSlot(t, writer, "1", "human", 2, 6)
	if baseline.ObjectType != "human" || baseline.Weekday != 2 || baseline.TimeSlot != 6 || baseline.SampleCount == 0 {
		t.Fatalf("baseline = %+v; want a learned human baseline for Tuesday slot 6", baseline)
	}
	scripted := fixture.Anomalies[0].Track.Duration
	if baseline.Statistics.P99 >= scripted || baseline.Statistics.P99 > 12 {
		t.Fatalf("p99 = %.1f; want a few seconds, below the %.1f s observation", baseline.Statistics.P99, scripted)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want exactly the scripted human track", writer.anomalies)
	}
	anomaly := writer.anomalies[0]
	if anomaly.AnomalyType != "significant_dwell_time" || anomaly.BaselineID == "" || anomaly.BaselineID != baseline.BaselineID {
		t.Errorf("anomaly type/baseline = %q/%q; want significant_dwell_time referencing baseline %q", anomaly.AnomalyType, anomaly.BaselineID, baseline.BaselineID)
	}
	if anomaly.ObservedValue != scripted || anomaly.ThresholdValue == nil || *anomaly.ThresholdValue != baseline.Statistics.P99 || anomaly.Score != 1.0 {
		t.Errorf("anomaly assessment = %+v; want observed %.1f, threshold p99 %.1f, score 1.0", anomaly, scripted, baseline.Statistics.P99)
	}
	var anomalousEvent *domain.EventRecord
	for i := range writer.events {
		if writer.events[i].TrackID == fixture.Anomalies[0].Track.TrackID {
			anomalousEvent = &writer.events[i]
			break
		}
	}
	if anomalousEvent == nil || !anomalousEvent.IsAnomaly {
		t.Errorf("events = %+v; want track %s with is_anomaly true", writer.events, fixture.Anomalies[0].Track.TrackID)
	}
	for _, normal := range fixture.Normal {
		if normal.Duration > baseline.Statistics.P99 {
			t.Errorf("normal track %s (%.1f s) exceeds p99 %.1f s and would be flagged", normal.TrackID, normal.Duration, baseline.Statistics.P99)
		}
	}
}

// The quiet scenario with the sparsest supported history must not produce an
// anomaly: one week and one track per slot leave the context percentiles on a
// few samples, and the ordinary batch tracks still stay below them.
func TestRun_QuietScenarioWithSparseHistoryFlagsNothing(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 13, 0, 1, 0, 0, loc)
	for seed := int64(1); seed <= 5; seed++ {
		fixture, err := synth.Generate(synth.Config{Seed: seed, Weeks: 1, TracksPerSlot: 1, Scenario: "quiet", Anchor: now, Location: loc})
		if err != nil {
			t.Fatal(err)
		}
		reader := &mockReader{history: synth.AsDurations(fixture.History), durations: synth.AsDurations(fixture.Batch())}
		writer := &mockWriter{}
		proc := New(reader, writer, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())
		proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
		proc.now = func() time.Time { return now }

		if err := proc.Run(context.Background()); err != nil {
			t.Fatal(err)
		}

		if len(writer.anomalies) != 0 {
			t.Errorf("seed %d: anomalies = %+v; want none for the quiet scenario", seed, writer.anomalies)
		}
		if len(writer.baselines) == 0 {
			t.Errorf("seed %d: no baseline written for the batch contexts", seed)
		}
	}
}
