package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Tuesday 2026-10-13 10:35 UTC; observations one minute earlier fall in slot 21.
var rowsNow = time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)

// newRowsFixture returns a processor whose history yields the same percentiles on
// every run, plus the reader so tests can add observations between runs.
func newRowsFixture(t *testing.T, demoStubs bool) (*Processor, *mockReader, *mockWriter) {
	t.Helper()
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "first", Duration: 100, Time: rowsNow.Add(-time.Minute)},
		},
		history: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", Duration: 10, Time: rowsNow.AddDate(0, 0, -7)},
			{ChannelID: "1", ObjectType: "human", Duration: 20, Time: rowsNow.AddDate(0, 0, -14)},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, demoStubs, zap.NewNop())
	proc.now = func() time.Time { return rowsNow }
	proc.rules = []Rule{DwellRule{}}
	return proc, reader, writer
}

func runAt(t *testing.T, proc *Processor, at time.Time) {
	t.Helper()
	proc.now = func() time.Time { return at }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run at %v failed: %v", at, err)
	}
}

func baselinesForSlot(writer *mockWriter, weekday, slot int16) []domain.BaselineRecord {
	var out []domain.BaselineRecord
	for _, b := range writer.baselines {
		if b.Weekday == weekday && b.TimeSlot == slot {
			out = append(out, b)
		}
	}
	return out
}

func TestRun_UnchangedBaselineAcrossRuns_WritesOneRow(t *testing.T) {
	proc, reader, writer := newRowsFixture(t, false)
	runAt(t, proc, rowsNow)
	// A second anomalous track arrives; the training history is identical.
	reader.durations = append(reader.durations, repository.TrackDuration{ChannelID: "1", ObjectType: "human", TrackID: "second", Duration: 100, Time: rowsNow})

	runAt(t, proc, rowsNow.Add(time.Minute))

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 1 {
		t.Fatalf("expected one baseline row for slot 21 across two runs, got %d", len(slotRows))
	}
	if len(writer.anomalies) != 2 {
		t.Fatalf("expected two anomalies, got %d", len(writer.anomalies))
	}
	for _, anomaly := range writer.anomalies {
		if anomaly.BaselineID != slotRows[0].BaselineID {
			t.Errorf("anomaly %s links to %q; want open baseline %q", anomaly.EventID, anomaly.BaselineID, slotRows[0].BaselineID)
		}
	}
}

func TestRun_ChangedBaselineAcrossRuns_WritesSecondRow(t *testing.T) {
	proc, reader, writer := newRowsFixture(t, false)
	runAt(t, proc, rowsNow)
	// New training sample changes the percentiles and the sample count on the next scheduled 14-day run.
	reader.history = append(reader.history, repository.TrackDuration{ChannelID: "1", ObjectType: "human", Duration: 30, Time: rowsNow.AddDate(0, 0, -21)})

	// One minute later (between 14-day intervals), no recalculation occurs (U2-14-20).
	runAt(t, proc, rowsNow.Add(time.Minute))
	if got := baselinesForSlot(writer, 2, 21); len(got) != 1 {
		t.Fatalf("expected no recalculation after 1 minute, got %d rows for slot 21", len(got))
	}

	// Fourteen days later, the scheduled recalculation writes a second row with its own ID.
	twoWeeks := rowsNow.AddDate(0, 0, 14)
	reader.durations = []repository.TrackDuration{{ChannelID: "1", ObjectType: "human", TrackID: "second", Duration: 100, Time: twoWeeks.Add(-time.Minute)}}
	runAt(t, proc, twoWeeks)

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 2 || slotRows[0].BaselineID == slotRows[1].BaselineID {
		t.Fatalf("expected a second baseline row with its own ID after 14 days, got %+v", slotRows)
	}
	if slotRows[1].SampleCount != 3 {
		t.Errorf("second row sample_count = %d; want 3", slotRows[1].SampleCount)
	}
	if len(writer.anomalies) != 2 || writer.anomalies[0].BaselineID != slotRows[0].BaselineID || writer.anomalies[1].BaselineID != slotRows[1].BaselineID {
		t.Fatalf("anomalies must link to the baseline open at detection time: %+v", writer.anomalies)
	}
}

func TestBaselineStub_RepeatedRunsInSameSlot_WriteOnce(t *testing.T) {
	proc, reader, writer := newRowsFixture(t, true)
	reader.durations = nil
	reader.history = []repository.TrackDuration{}
	runAt(t, proc, rowsNow)

	runAt(t, proc, rowsNow.Add(time.Minute))
	runAt(t, proc, rowsNow.Add(2*time.Minute))

	if len(writer.baselines) != 2 {
		t.Fatalf("expected two stub rows (human, vehicle) across three runs, got %d", len(writer.baselines))
	}
}

// Requirement: U2-14-02 (superseded by U2-14-16 / U2-14-20)
// An unchanged baseline is still rewritten once the 14-day schedule elapses.
func TestU2_14_02_UnchangedBaselineRewrittenAfterMaxAge(t *testing.T) {
	proc, reader, writer := newRowsFixture(t, false)
	runAt(t, proc, rowsNow)
	// Two weeks later: same weekday, same slot, same training percentiles.
	twoWeeks := rowsNow.AddDate(0, 0, 14)
	reader.durations[0].Time = twoWeeks.Add(-time.Minute)

	runAt(t, proc, twoWeeks)

	slotRows := baselinesForSlot(writer, 2, 21)
	if len(slotRows) != 2 {
		t.Fatalf("expected a scheduled refresh after %v, got %d rows for slot 21", repository.DefaultBaselineMaxAge, len(slotRows))
	}
	if slotRows[0].Weekday != slotRows[1].Weekday || slotRows[0].TimeSlot != slotRows[1].TimeSlot {
		t.Fatalf("fixture error: runs must share one context, got %+v", slotRows)
	}
	if slotRows[0].Statistics != slotRows[1].Statistics {
		t.Fatalf("fixture error: statistics must be unchanged, got %+v", slotRows)
	}
}
