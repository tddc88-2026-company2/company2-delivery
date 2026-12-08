package processor

import (
	"context"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
	"go.uber.org/zap"
)

func TestGroupObservations_FiltersOutOfWindowAndGroups(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	start := now.Add(-1 * time.Hour)
	end := now

	rule := DefaultRules()[0]

	in := Observation{ChannelID: "ch1", ObjectType: "human", TrackID: "t1", Value: 10, Time: now.Add(-30 * time.Minute)}
	before := Observation{ChannelID: "ch1", ObjectType: "human", TrackID: "t2", Value: 5, Time: start.Add(-1 * time.Second)}
	after := Observation{ChannelID: "ch1", ObjectType: "human", TrackID: "t3", Value: 5, Time: end}

	groups, err := groupObservations([]Observation{in, before, after}, start, end, time.UTC, rule)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	total := 0
	for _, batch := range groups {
		total += len(batch)
	}
	if total != 1 {
		t.Errorf("expected 1 in-window observation, got %d", total)
	}
}

func TestGroupObservations_RejectsEmptyChannelID(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	start := now.Add(-1 * time.Hour)
	rule := DefaultRules()[0]

	obs := Observation{ChannelID: "", ObjectType: "human", TrackID: "t1", Value: 10, Time: now.Add(-30 * time.Minute)}
	_, err := groupObservations([]Observation{obs}, start, now, time.UTC, rule)
	if err == nil {
		t.Error("expected error for empty channel ID, got nil")
	}
}

func TestRun_PreservesChannelIdentity(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	reader := &mockReader{history: []repository.TrackDuration{}}
	for i, channel := range []string{"entrance", "gate-1", "01", "1"} {
		reader.durations = append(reader.durations, repository.TrackDuration{ChannelID: channel, ObjectType: "human", TrackID: channel, Duration: 100, Time: now.Add(-time.Minute)})
		reader.history = append(reader.history, repository.TrackDuration{ChannelID: channel, ObjectType: "human", Duration: float64(i + 1), Time: now.AddDate(0, 0, -7)})
	}
	writer := &mockWriter{}
	p := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	p.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	p.now = func() time.Time { return now }
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 4 || len(writer.events) != 4 {
		t.Fatalf("merged channels: slot21_baselines=%v events=%v", slotRows, writer.events)
	}
	for _, baseline := range slotRows {
		var want float64
		for i, record := range reader.history {
			if record.ChannelID == baseline.ChannelID {
				want = float64(i + 1)
			}
		}
		if want == 0 || baseline.Statistics.P95 != want || baseline.SampleCount != 1 {
			t.Fatalf("incorrect channel baseline: %+v", baseline)
		}
	}
	for _, event := range writer.events {
		if event.ChannelID != event.TrackID {
			t.Fatalf("channel changed: %+v", event)
		}
	}
	reader.durations[0].ChannelID = " "
	if err := p.Run(context.Background()); err == nil {
		t.Fatal("empty channel accepted")
	}
}

func TestRun_ObservationSlotsUseDifferentHistoricalBaselines(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, loc)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "earlier", Duration: 20, Time: now.Add(-45 * time.Minute)},
			{ChannelID: "1", ObjectType: "human", TrackID: "later", Duration: 20, Time: now.Add(-3 * time.Minute)},
		},
		history: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "old-short", Duration: 10, Time: time.Date(2026, 10, 6, 8, 45, 0, 0, loc)},
			{ChannelID: "1", ObjectType: "human", TrackID: "old-long", Duration: 100, Time: time.Date(2026, 10, 6, 11, 45, 0, 0, loc)},
		},
	}
	writer := &mockWriter{}
	p := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	p.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	p.now = func() time.Time { return now }
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	slot19 := findBaselineAtSlot(t, writer, "1", "human", 2, 19)
	slot21 := findBaselineAtSlot(t, writer, "1", "human", 2, 21)
	if slot19.BaselineID == slot21.BaselineID || len(writer.anomalies) != 1 || writer.events[0].TrackID != "earlier" {
		t.Fatalf("slot19=%+v slot21=%+v anomalies=%+v events=%+v", slot19, slot21, writer.anomalies, writer.events)
	}
}

func TestHistoricalContext_MidnightAndDST(t *testing.T) {
	p := New(nil, nil, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	p.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	for _, tc := range []struct {
		name          string
		sample        time.Time
		weekday, slot int16
		want          bool
	}{
		{"previous weekday contributes across midnight", time.Date(2026, 10, 12, 23, 45, 0, 0, p.loc), 2, 0, true},
		{"next weekday contributes across midnight", time.Date(2026, 10, 13, 0, 15, 0, 0, p.loc), 1, 47, true},
		{"buffer end excluded", time.Date(2026, 10, 13, 1, 30, 0, 0, p.loc), 2, 0, false},
		{"unrelated weekday", time.Date(2026, 10, 11, 23, 45, 0, 0, p.loc), 2, 0, false},
		{"summer local slot", time.Date(2026, 7, 7, 8, 0, 0, 0, time.UTC), 2, 20, true},
		{"winter local slot", time.Date(2026, 1, 6, 9, 0, 0, 0, time.UTC), 2, 20, true},
		{"first repeated autumn 02:15", time.Date(2026, 10, 25, 0, 15, 0, 0, time.UTC), 7, 4, true},
		{"second repeated autumn 02:15", time.Date(2026, 10, 25, 1, 15, 0, 0, time.UTC), 7, 4, true},
		{"spring jump maps to 03:15", time.Date(2026, 3, 29, 1, 15, 0, 0, time.UTC), 7, 6, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := p.historicalContext(tc.sample, tc.weekday, tc.slot); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestRun_ConfiguredHistoryBoundsAndUnknownClass(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	reader := &mockReader{
		durations: []repository.TrackDuration{{ChannelID: "1", ObjectType: " ", TrackID: "new", Duration: 100, Time: now.Add(-time.Minute)}},
		history: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "", Duration: 10, Time: now.AddDate(0, 0, -7)},
			{ChannelID: "1", ObjectType: "", Duration: 999, Time: now.AddDate(0, -3, 0)},
			{ChannelID: "1", ObjectType: "", Duration: 999, Time: now.Add(-queryWindow)},
		},
	}
	writer := &mockWriter{}
	p := New(reader, writer, "camera", "UTC", 60, 2, false, zap.NewNop())
	p.now = func() time.Time { return now }
	// ZoneDwellRule reads the same durations; this test counts the dwell rule's queries only.
	p.rules = []Rule{DwellRule{}}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The cycle reads the latest batch first to find the cameras, then the
	// training history; evaluation reuses the batch it already read.
	want := [][2]time.Time{{now.Add(-queryWindow), now}, {now.AddDate(0, -2, 0), now.Add(-queryWindow)}}
	if len(reader.queries) != len(want) {
		t.Fatalf("queries=%v", reader.queries)
	}
	for i := range want {
		if reader.queries[i] != want[i] {
			t.Fatalf("query %d: got %v want %v", i, reader.queries[i], want[i])
		}
	}
	b := findBaseline(t, writer, "1", "unknown")
	if b.SampleCount != 1 || b.ObjectType != "unknown" || b.Statistics.P95 != 10 {
		t.Fatalf("unexpected training samples: %+v", b)
	}
}

func TestRun_NoHistorySkipsDetectionUnlessDemoOptIn(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, loc)
	for _, demo := range []bool{false, true} {
		reader := &mockReader{
			durations:     []repository.TrackDuration{{ChannelID: "1", ObjectType: "human", TrackID: "new", Duration: 100, Time: now.Add(-time.Minute)}},
			history:       []repository.TrackDuration{},
			accelerations: []repository.TrackAcceleration{},
		}
		writer := &mockWriter{}
		p := New(reader, writer, "camera", "Europe/Stockholm", 60, 4, demo, zap.NewNop())
		p.rules = []Rule{DwellRule{}}
		p.now = func() time.Time { return now }
		if err := p.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !demo && (len(writer.baselines) != 0 || len(writer.anomalies) != 0) {
			t.Fatal("invented learned baseline without history")
		}
		if demo && (len(writer.baselines) != 1 || writer.baselines[0].SampleCount != 0 || writer.baselines[0].CalculationVersion != "demo-stub-v1") {
			t.Fatalf("unmarked demo stub: %+v", writer.baselines)
		}
	}
}
