package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Requirement: U2-19-03
// WHEN an event is not identified as an anomaly, THE system SHALL set is_anomaly
// to FALSE and SHALL not create an anomaly record for that event.
func TestU2_19_03_NormalObservationStoresEventWithoutAnomaly(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)

	history := []repository.TrackDuration{
		{ChannelID: "1", ObjectType: "human", Duration: 20, Time: now.AddDate(0, 0, -7)},
		{ChannelID: "1", ObjectType: "human", Duration: 25, Time: now.AddDate(0, 0, -14)},
		{ChannelID: "1", ObjectType: "human", Duration: 30, Time: now.AddDate(0, 0, -21)},
	}

	reader := &mockReader{
		durations: []repository.TrackDuration{
			{
				TrackID:    "human-normal",
				ChannelID:  "1",
				ObjectType: "human",
				Duration:   10.0, // Below P99 of 29.8s
				Time:       obsTime,
			},
		},
		history: history,
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	// 1. Verify zero anomalies recorded
	if len(writer.anomalies) != 0 {
		t.Fatalf("expected 0 anomalies for normal observation, got %d: %+v", len(writer.anomalies), writer.anomalies)
	}

	// 2. Verify exactly one event recorded with is_anomaly=false
	if len(writer.events) != 1 {
		t.Fatalf("expected 1 event for normal observation, got %d: %+v", len(writer.events), writer.events)
	}
	event := writer.events[0]
	if event.TrackID != "human-normal" {
		t.Errorf("event.TrackID = %q; want 'human-normal'", event.TrackID)
	}
	if event.IsAnomaly {
		t.Errorf("event.IsAnomaly = true; want false for normal observation")
	}

	// 3. Verify event is associated with the evaluated baseline
	if len(event.BaselineIDs) != 1 {
		t.Fatalf("expected 1 baseline association, got %d: %v", len(event.BaselineIDs), event.BaselineIDs)
	}
	baseline := findBaseline(t, writer, "1", "human")
	if event.BaselineIDs[0] != baseline.BaselineID {
		t.Errorf("event.BaselineIDs[0] = %q; want baseline %q", event.BaselineIDs[0], baseline.BaselineID)
	}
}

// Requirement: U2-19-02
// WHEN an event is identified as an anomaly, THE system SHALL set is_anomaly
// to TRUE and create a corresponding record in the anomalies table linked to the event.
func TestU2_19_02_AnomalousObservationStoresEventAndAnomaly(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)

	history := []repository.TrackDuration{
		{ChannelID: "1", ObjectType: "human", Duration: 20, Time: now.AddDate(0, 0, -7)},
		{ChannelID: "1", ObjectType: "human", Duration: 25, Time: now.AddDate(0, 0, -14)},
		{ChannelID: "1", ObjectType: "human", Duration: 30, Time: now.AddDate(0, 0, -21)},
	}

	reader := &mockReader{
		durations: []repository.TrackDuration{
			{
				TrackID:    "human-loiterer",
				ChannelID:  "1",
				ObjectType: "human",
				Duration:   50.0, // Above P99 of 29.8s
				Time:       obsTime,
			},
		},
		history: history,
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	// 1. Verify exactly one anomaly recorded
	if len(writer.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly, got %d", len(writer.anomalies))
	}
	anomaly := writer.anomalies[0]
	if anomaly.AnomalyType != "significant_dwell_time" {
		t.Errorf("anomaly.AnomalyType = %q; want 'significant_dwell_time'", anomaly.AnomalyType)
	}

	// 2. Verify exactly one event recorded with is_anomaly=true
	if len(writer.events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(writer.events))
	}
	event := writer.events[0]
	if event.TrackID != "human-loiterer" {
		t.Errorf("event.TrackID = %q; want 'human-loiterer'", event.TrackID)
	}
	if !event.IsAnomaly {
		t.Errorf("event.IsAnomaly = false; want true for anomalous observation")
	}

	// 3. Verify anomaly links to event and baseline
	baseline := findBaseline(t, writer, "1", "human")
	if anomaly.EventID != event.EventID {
		t.Errorf("anomaly.EventID = %q; want event.EventID %q", anomaly.EventID, event.EventID)
	}
	if anomaly.BaselineID != baseline.BaselineID {
		t.Errorf("anomaly.BaselineID = %q; want %q", anomaly.BaselineID, baseline.BaselineID)
	}
	if len(event.BaselineIDs) != 1 || event.BaselineIDs[0] != baseline.BaselineID {
		t.Errorf("event.BaselineIDs = %v; want [%q]", event.BaselineIDs, baseline.BaselineID)
	}
}

// Requirement: U2-19-06
// WHEN one or more statistical baseline evaluations identify an anomaly,
// THE system SHALL create a separate anomaly record for each anomalous evaluation,
// linked to the event and the specific baseline used through anomalies.baseline_id.
func TestU2_19_06_MultipleBaselinesAssociateAllBaselinesAndExceededAnomalies(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)

	history := []repository.TrackDuration{
		{ChannelID: "1", ObjectType: "human", Duration: 20, Time: now.AddDate(0, 0, -7)},
		{ChannelID: "1", ObjectType: "human", Duration: 25, Time: now.AddDate(0, 0, -14)},
		{ChannelID: "1", ObjectType: "human", Duration: 30, Time: now.AddDate(0, 0, -21)},
	}
	durations := []repository.TrackDuration{
		{TrackID: "multi-rule-track", ChannelID: "1", ObjectType: "human", Duration: 100, Time: obsTime},
	}

	writer := &mockWriter{}
	proc := New(&mockReader{durations: durations, history: history}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{DwellRule{}, fakeRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	// Verify two anomalies recorded (one per rule/baseline)
	if len(writer.anomalies) != 2 {
		t.Fatalf("expected 2 anomalies, got %d: %+v", len(writer.anomalies), writer.anomalies)
	}

	slotRows := baselinesForSlot(writer, 2, 21)
	var dwellBaseline, fakeBaseline domain.BaselineRecord
	for _, b := range slotRows {
		if b.MetricName == "stationary_duration" {
			dwellBaseline = b
		}
		if b.MetricName == "fake_metric" {
			fakeBaseline = b
		}
	}
	if dwellBaseline.BaselineID == "" || fakeBaseline.BaselineID == "" {
		t.Fatalf("expected both baselines for slot 21, got dwell=%+v, fake=%+v", dwellBaseline, fakeBaseline)
	}

	// Verify both anomalies link to their respective baselines
	foundDwell, foundFake := false, false
	for _, a := range writer.anomalies {
		if a.AnomalyType == "significant_dwell_time" && a.BaselineID == dwellBaseline.BaselineID {
			foundDwell = true
		}
		if a.AnomalyType == "fake_anomaly" && a.BaselineID == fakeBaseline.BaselineID {
			foundFake = true
		}
	}
	if !foundDwell || !foundFake {
		t.Errorf("anomalies did not link both baselines: foundDwell=%v, foundFake=%v", foundDwell, foundFake)
	}

	// Verify that when two rules share the same event type (same EventID), both baselines
	// are associated with that single event and each produces its own anomaly record.
	sharedWriter := &mockWriter{}
	sharedProc := New(&mockReader{durations: durations, history: history}, sharedWriter, "camera", "UTC", 60, 4, false, zap.NewNop())
	sharedProc.now = func() time.Time { return now }
	sharedProc.rules = []Rule{DwellRule{}, sharedEventFakeRule{}}
	if err := sharedProc.Run(context.Background()); err != nil {
		t.Fatalf("sharedProc.Run failed: %v", err)
	}
	if len(sharedWriter.anomalies) != 2 {
		t.Fatalf("shared-event anomalies = %d; want 2", len(sharedWriter.anomalies))
	}
	if sharedWriter.anomalies[0].EventID != sharedWriter.anomalies[1].EventID {
		t.Errorf("expected both anomalies to reference the same event_id, got %q and %q", sharedWriter.anomalies[0].EventID, sharedWriter.anomalies[1].EventID)
	}
	if sharedWriter.anomalies[0].BaselineID == sharedWriter.anomalies[1].BaselineID {
		t.Errorf("expected distinct baseline_ids on the two anomalies, both got %q", sharedWriter.anomalies[0].BaselineID)
	}
	linkedBaselines := map[string]bool{}
	for _, ev := range sharedWriter.events {
		if ev.EventID == sharedWriter.anomalies[0].EventID {
			for _, bid := range ev.BaselineIDs {
				linkedBaselines[bid] = true
			}
		}
	}
	if len(linkedBaselines) != 2 {
		t.Errorf("expected 2 distinct baselines linked to shared event_id, got %d: %v", len(linkedBaselines), linkedBaselines)
	}
}

type sharedEventFakeRule struct{ fakeRule }

func (sharedEventFakeRule) Name() string               { return "shared_fake" }
func (sharedEventFakeRule) EventTypeID(_ string) int16 { return dwellEventTypeID }
func (sharedEventFakeRule) RuleVersion() string        { return "shared-fake-v1" }

// Requirement: U2-19-01
// When no active baseline exists and demo stubs are disabled, evaluated observations
// are still persisted in events with is_anomaly=false and no baseline associations.
func TestU2_19_01_NoActiveBaselinePersistsNormalEventWithoutBaseline(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{TrackID: "cold-track", ChannelID: "1", ObjectType: "human", Duration: 10.0, Time: obsTime},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{DwellRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents failed: %v", err)
	}
	if len(writer.events) != 1 {
		t.Fatalf("expected 1 normal event persisted without baseline, got %d", len(writer.events))
	}
	if writer.events[0].IsAnomaly || len(writer.events[0].BaselineIDs) != 0 {
		t.Errorf("unexpected event state: %+v", writer.events[0])
	}
}

// Requirement: U2-19-01
// WriteEvent persistence failures must propagate from EvaluateEvents.
func TestU2_19_01_WriteEventErrorPropagates(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	obsTime := now.Add(-2 * time.Minute)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{TrackID: "err-track", ChannelID: "1", ObjectType: "human", Duration: 10.0, Time: obsTime},
		},
	}
	writer := &mockWriter{writeEventErr: context.DeadlineExceeded}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{DwellRule{}}

	if err := proc.EvaluateEvents(context.Background()); err == nil {
		t.Errorf("EvaluateEvents succeeded despite WriteEvent error, want propagated error")
	}
}
