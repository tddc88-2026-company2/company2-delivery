package processor

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

type failingObservationRule struct {
	Rule
	err error
}

func (f failingObservationRule) Observations(_ context.Context, _ repository.InfluxReader, _, _ time.Time) ([]Observation, error) {
	return nil, f.err
}

// Requirement: U2-14-16
// WHEN performing a scheduled baseline recalculation, THE system SHALL retrieve
// the required historical observations from InfluxDB and train all covered contexts.
func TestU2_14_16_ScheduledRecalculationQueriesInfluxAndTrainsAllContexts(t *testing.T) {
	recalcNow := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	// 2026-09-16T10:10:00Z is Wednesday 12:10 CEST (weekday 3, slot 24 in Europe/Stockholm).
	histTime := time.Date(2026, 9, 16, 10, 10, 0, 0, time.UTC)

	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "Human", Duration: 10, Time: histTime},
			{TrackID: "h-2", ChannelID: "ch-1", ObjectType: "Human", Duration: 20, Time: histTime.Add(5 * time.Minute)},
		},
		velHistory: []repository.TrackVelocity{
			{TrackID: "v-1", ChannelID: "ch-1", ObjectType: "Car", Velocity: 8, Time: histTime},
		},
		accelHistory: []repository.TrackAcceleration{
			{TrackID: "a-1", ChannelID: "ch-2", ObjectType: "Human", Acceleration: -6, Time: histTime},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 2, false, zap.NewNop())
	proc.now = func() time.Time { return recalcNow }

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines failed: %v", err)
	}

	if len(reader.queries) == 0 {
		t.Fatalf("expected historical InfluxDB queries, got 0")
	}
	wantStart := recalcNow.AddDate(0, -2, 0)
	wantStop := recalcNow.Add(-time.Hour)
	if !reader.queries[0][0].Equal(wantStart) || !reader.queries[0][1].Equal(wantStop) {
		t.Errorf("historical query window = [%v, %v), want [%v, %v)", reader.queries[0][0], reader.queries[0][1], wantStart, wantStop)
	}

	// Each of the 2 rule/channel/class series at slot 24 covers slots 22..26 (5 slots) = 10 rows total:
	// the velocity trains fast movement and the braking acceleration trains collision braking.
	// The track durations train nothing, as whole-camera dwell is not a default rule (U2-05-07).
	if len(writer.baselines) != 10 {
		t.Fatalf("len(writer.baselines) = %d, want 10", len(writer.baselines))
	}
	for _, b := range writer.baselines {
		if b.CalculationVersion != "v1" {
			t.Errorf("CalculationVersion = %q, want v1", b.CalculationVersion)
		}
		if !b.ComputedAt.Equal(recalcNow) || !b.ValidFrom.Equal(recalcNow) || b.ValidTo != nil {
			t.Errorf("unexpected baseline timestamps: computed_at=%v valid_from=%v valid_to=%v", b.ComputedAt, b.ValidFrom, b.ValidTo)
		}
		if b.Weekday != 3 || b.TimeSlot < 22 || b.TimeSlot > 26 {
			t.Errorf("unexpected context weekday=%d slot=%d, want weekday=3 slot in 22..26", b.Weekday, b.TimeSlot)
		}
	}
}

// Requirement: U2-14-16 (Review Focus #1: Midnight buffer spillover across weekdays)
func TestU2_14_16_MidnightBufferSpilloverAcrossWeekdays(t *testing.T) {
	recalcNow := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	// 2026-10-05T23:45:00Z is Monday 23:45 UTC (weekday 1, slot 47) -> spills into Tuesday slots 0, 1.
	mondayLate := time.Date(2026, 10, 5, 23, 45, 0, 0, time.UTC)
	// 2026-10-07T00:15:00Z is Wednesday 00:15 UTC (weekday 3, slot 0) -> spills into Tuesday slots 46, 47.
	wednesdayEarly := time.Date(2026, 10, 7, 0, 15, 0, 0, time.UTC)

	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "late-1", ChannelID: "1", ObjectType: "human", Duration: 15, Time: mondayLate},
			{TrackID: "early-3", ChannelID: "1", ObjectType: "human", Duration: 25, Time: wednesdayEarly},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return recalcNow }

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines failed: %v", err)
	}

	got := make(map[[2]int16]bool)
	for _, b := range writer.baselines {
		got[[2]int16{b.Weekday, b.TimeSlot}] = true
	}
	want := [][2]int16{
		{1, 45}, {1, 46}, {1, 47},
		{2, 0}, {2, 1},
		{2, 46}, {2, 47},
		{3, 0}, {3, 1}, {3, 2},
	}
	if len(got) != len(want) {
		t.Fatalf("written contexts = %v, want %v", got, want)
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing expected midnight-spillover context weekday=%d slot=%d", w[0], w[1])
		}
	}
}

// Requirement: U2-14-16 (Review Focus #2: Skips invalid observations and excludes latest hour)
func TestU2_14_16_SkipsInvalidObservationsAndExcludesLatestHour(t *testing.T) {
	recalcNow := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	validTime := time.Date(2026, 10, 7, 10, 10, 0, 0, time.UTC) // Wednesday 10:10 UTC -> slot 20

	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "bad-ch", ChannelID: "   ", ObjectType: "human", Duration: 50, Time: validTime},
			{TrackID: "bad-nan", ChannelID: "1", ObjectType: "human", Duration: math.NaN(), Time: validTime},
			{TrackID: "bad-inf", ChannelID: "1", ObjectType: "human", Duration: math.Inf(1), Time: validTime},
			{TrackID: "in-last-hour", ChannelID: "1", ObjectType: "human", Duration: 999, Time: recalcNow.Add(-30 * time.Minute)},
			{TrackID: "good", ChannelID: "1", ObjectType: "human", Duration: 12, Time: validTime},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return recalcNow }

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("RecalculateBaselines failed: %v", err)
	}
	if len(writer.baselines) != 5 {
		t.Fatalf("len(writer.baselines) = %d, want 5 (slots 18..22 for the single valid observation)", len(writer.baselines))
	}
	for _, b := range writer.baselines {
		if b.SampleCount != 1 || b.Statistics.Max != 12 {
			t.Errorf("baseline slot %d corrupted by invalid/latest-hour observations: sample_count=%d max=%v", b.TimeSlot, b.SampleCount, b.Statistics.Max)
		}
	}
}

// Requirement: U2-14-16 (Review Focus #3: Partial rule failure aborts before writing baselines)
func TestU2_14_16_RuleReadErrorAbortsBeforeWritingBaselines(t *testing.T) {
	recalcNow := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	histTime := time.Date(2026, 10, 7, 10, 10, 0, 0, time.UTC)

	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "good", ChannelID: "1", ObjectType: "human", Duration: 12, Time: histTime},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{
		DwellRule{},
		failingObservationRule{Rule: FastMovementRule{}, err: errors.New("influxdb timeout on fast_movement")},
	}
	proc.now = func() time.Time { return recalcNow }

	if err := proc.RecalculateBaselines(context.Background()); err == nil {
		t.Fatalf("expected error when 2nd rule fails, got nil")
	}
	if len(writer.baselines) != 0 {
		t.Errorf("expected 0 baseline rows written when any rule fails, got %d", len(writer.baselines))
	}
}

// Requirement: U2-14-17
// WHEN a statistical baseline is recalculated, THE system SHALL store the calculated
// baseline as a new row in PostgreSQL without overwriting previous baseline records,
// and close contexts with 0 samples in the new window.
func TestU2_14_17_RecalculationAppendsNewRowsAndClosesPriorOnes(t *testing.T) {
	t0 := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(14 * 24 * time.Hour)

	wedTime := time.Date(2026, 10, 7, 12, 10, 0, 0, time.UTC)   // Wednesday (3), slot 24 UTC
	thuTime := time.Date(2026, 10, 8, 5, 10, 0, 0, time.UTC)    // Thursday (4), slot 10 UTC
	wedTime2 := time.Date(2026, 10, 21, 12, 10, 0, 0, time.UTC) // Wednesday (3), slot 24 UTC

	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "w-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: wedTime},
			{TrackID: "t-1", ChannelID: "ch-2", ObjectType: "human", Duration: 25, Time: thuTime},
		},
	}
	writer := &mockWriter{}
	now := t0
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return now }

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("t0 RecalculateBaselines failed: %v", err)
	}
	if len(writer.baselines) != 10 {
		t.Fatalf("t0 baselines = %d, want 10 (5 buffered slots for ch-1 Wed + 5 for ch-2 Thu)", len(writer.baselines))
	}
	t0Snapshot := append([]domain.BaselineRecord(nil), writer.baselines...)

	// At t1, ch-1 Wednesday has new observations (value 40), while ch-2 Thursday has 0 observations.
	now = t1
	reader.history = []repository.TrackDuration{
		{TrackID: "w-2", ChannelID: "ch-1", ObjectType: "human", Duration: 40, Time: wedTime2},
	}
	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatalf("t1 RecalculateBaselines failed: %v", err)
	}

	// Total rows should now be 10 (t0) + 5 (t1 ch-1 Wed) = 15.
	if len(writer.baselines) != 15 {
		t.Fatalf("total baselines after t1 = %d, want 15", len(writer.baselines))
	}

	// Verify the first 10 rows were NOT overwritten (same IDs, stats, ComputedAt) and were closed at t1.
	for i, orig := range t0Snapshot {
		got := writer.baselines[i]
		if got.BaselineID != orig.BaselineID {
			t.Errorf("row %d BaselineID changed: got %s, want %s", i, got.BaselineID, orig.BaselineID)
		}
		if got.Statistics != orig.Statistics || !got.ComputedAt.Equal(t0) {
			t.Errorf("row %d overwritten: got stats=%+v computed_at=%v, want stats=%+v computed_at=%v", i, got.Statistics, got.ComputedAt, orig.Statistics, t0)
		}
		if got.ValidTo == nil || !got.ValidTo.Equal(t1) {
			t.Errorf("row %d ValidTo = %v, want %v", i, got.ValidTo, t1)
		}
	}

	// Verify the 5 new rows are open at t1 and ch-2 has 0 open rows.
	openCh1, openCh2 := 0, 0
	for _, b := range writer.baselines {
		if b.ValidTo == nil {
			if b.ChannelID == "ch-1" && b.ValidFrom.Equal(t1) && b.Statistics.Max == 40 {
				openCh1++
			}
			if b.ChannelID == "ch-2" {
				openCh2++
			}
		}
	}
	if openCh1 != 5 {
		t.Errorf("open ch-1 rows at t1 = %d, want 5", openCh1)
	}
	if openCh2 != 0 {
		t.Errorf("open ch-2 (0-sample) rows at t1 = %d, want 0", openCh2)
	}
}

// Requirement: U2-14-18
// WHEN a new event requires statistical anomaly evaluation, THE system SHALL retrieve
// the latest matching baseline row from PostgreSQL using the relevant baseline parameters.
func TestU2_14_18_EvaluationRetrievesLatestMatchingPostgresBaseline(t *testing.T) {
	t0 := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(14 * 24 * time.Hour)
	evalNow := t1.Add(30 * time.Minute)
	// 2026-10-15T12:10:00Z is Thursday (weekday 4), slot 24 in UTC.
	obsTime := time.Date(2026, 10, 15, 12, 10, 0, 0, time.UTC)
	closedSlotTime := time.Date(2026, 10, 15, 10, 10, 0, 0, time.UTC) // slot 20

	writer := &mockWriter{}
	cameraID := "00000000-0000-0000-0000-0000000000c1"

	// t0: slot 24 has P99=50, slot 20 has P99=10.
	if err := writer.WriteRecalculatedBaselines(context.Background(), cameraID, t0, []domain.BaselineRecord{
		{
			CameraID:           cameraID,
			ChannelID:          "ch-1",
			ObjectType:         "human",
			EventTypeID:        1,
			MetricName:         "stationary_duration",
			Unit:               "seconds",
			Weekday:            4,
			TimeSlot:           24,
			Timezone:           "UTC",
			BufferMinutes:      60,
			TrainingStart:      t0.AddDate(0, -1, 0),
			TrainingEnd:        t0.Add(-time.Hour),
			SampleCount:        20,
			Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 40, P99: 50, Min: 5, Max: 60},
			CalculationVersion: "v1",
		},
		{
			CameraID:           cameraID,
			ChannelID:          "ch-1",
			ObjectType:         "human",
			EventTypeID:        1,
			MetricName:         "stationary_duration",
			Unit:               "seconds",
			Weekday:            4,
			TimeSlot:           20,
			Timezone:           "UTC",
			BufferMinutes:      60,
			TrainingStart:      t0.AddDate(0, -1, 0),
			TrainingEnd:        t0.Add(-time.Hour),
			SampleCount:        20,
			Statistics:         domain.BaselineStatistics{Avg: 5, P50: 5, P95: 8, P99: 10, Min: 1, Max: 12},
			CalculationVersion: "v1",
		},
	}); err != nil {
		t.Fatalf("t0 WriteRecalculatedBaselines: %v", err)
	}

	// t1: slot 24 updated to P99=25 (so duration=35 exceeds t1 P99=25, whereas it was below t0 P99=50);
	// slot 20 had 0 samples and is closed; also write a mismatched-timezone row for slot 24 with P99=100.
	if err := writer.WriteRecalculatedBaselines(context.Background(), cameraID, t1, []domain.BaselineRecord{
		{
			CameraID:           cameraID,
			ChannelID:          "ch-1",
			ObjectType:         "human",
			EventTypeID:        1,
			MetricName:         "stationary_duration",
			Unit:               "seconds",
			Weekday:            4,
			TimeSlot:           24,
			Timezone:           "UTC",
			BufferMinutes:      60,
			TrainingStart:      t1.AddDate(0, -1, 0),
			TrainingEnd:        t1.Add(-time.Hour),
			SampleCount:        25,
			Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
			CalculationVersion: "v1",
		},
	}); err != nil {
		t.Fatalf("t1 WriteRecalculatedBaselines: %v", err)
	}
	t1BaselineID := writer.baselines[len(writer.baselines)-1].BaselineID

	reader := &mockReader{
		durations: []repository.TrackDuration{
			{TrackID: "trk-slot24", ChannelID: "ch-1", ObjectType: "human", Duration: 35, Time: obsTime},
			{TrackID: "trk-closed-slot20", ChannelID: "ch-1", ObjectType: "human", Duration: 35, Time: closedSlotTime},
		},
	}
	proc := New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return evalNow }

	// Adjust evalNow so both obsTime and closedSlotTime are within the 1-hour batch if we test them separately:
	// First evaluate at obsTime + 10m (covers slot 24).
	proc.now = func() time.Time { return obsTime.Add(10 * time.Minute) }
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents slot 24 failed: %v", err)
	}
	// Second evaluate at closedSlotTime + 10m (covers closed slot 20).
	proc.now = func() time.Time { return closedSlotTime.Add(10 * time.Minute) }
	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents closed slot 20 failed: %v", err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %d, want 1 (only slot 24 with active t1 baseline)", len(writer.anomalies))
	}
	if writer.anomalies[0].BaselineID != t1BaselineID {
		t.Errorf("anomaly linked to BaselineID %s, want latest t1 BaselineID %s", writer.anomalies[0].BaselineID, t1BaselineID)
	}

	// Verify cold-start demo stubs normalize ComputedAt and ValidFrom to UTC even when timezone is non-UTC.
	stubWriter := &mockWriter{}
	stubProc := New(reader, stubWriter, cameraID, "Europe/Stockholm", 60, 1, true, zap.NewNop())
	stubProc.rules = []Rule{DwellRule{}}
	stubProc.now = func() time.Time { return obsTime.Add(10 * time.Minute) }
	if err := stubProc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents with demoStubs=true failed: %v", err)
	}
	if len(stubWriter.baselines) != 1 {
		t.Fatalf("stubWriter.baselines = %d, want 1", len(stubWriter.baselines))
	}
	if stubWriter.baselines[0].ComputedAt.Location() != time.UTC || stubWriter.baselines[0].ValidFrom.Location() != time.UTC {
		t.Errorf("cold-start stub timestamps locations = (%v, %v), want (UTC, UTC)", stubWriter.baselines[0].ComputedAt.Location(), stubWriter.baselines[0].ValidFrom.Location())
	}
}

// Requirement: U2-14-19
// WHEN evaluating an incoming event, THE system SHALL compare the event against the
// retrieved PostgreSQL baseline values without recalculating the baseline or querying
// historical observations from InfluxDB.
func TestU2_14_19_EvaluationNeverQueriesHistoryOrRecalculates(t *testing.T) {
	t0 := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	evalNow := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := time.Date(2026, 10, 14, 12, 10, 0, 0, time.UTC) // Wednesday (3), slot 24 UTC

	writer := &mockWriter{}
	cameraID := "00000000-0000-0000-0000-0000000000c1"
	if err := writer.WriteRecalculatedBaselines(context.Background(), cameraID, t0, []domain.BaselineRecord{
		{
			CameraID:           cameraID,
			ChannelID:          "ch-1",
			ObjectType:         "human",
			EventTypeID:        1,
			MetricName:         "stationary_duration",
			Unit:               "seconds",
			Weekday:            3,
			TimeSlot:           24,
			Timezone:           "UTC",
			BufferMinutes:      60,
			TrainingStart:      t0.AddDate(0, -1, 0),
			TrainingEnd:        t0.Add(-time.Hour),
			SampleCount:        15,
			Statistics:         domain.BaselineStatistics{Avg: 10, P50: 10, P95: 20, P99: 25, Min: 5, Max: 30},
			CalculationVersion: "v1",
		},
	}); err != nil {
		t.Fatalf("WriteRecalculatedBaselines: %v", err)
	}
	storedBaselineID := writer.baselines[0].BaselineID

	// Seed conflicting InfluxDB history (P99=900) that would suppress the anomaly if history were queried.
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{TrackID: "live-1", ChannelID: "ch-1", ObjectType: "human", Duration: 40, Time: obsTime},
		},
		history: []repository.TrackDuration{
			{TrackID: "hist-conflict", ChannelID: "ch-1", ObjectType: "human", Duration: 900, Time: obsTime.AddDate(0, 0, -7)},
		},
	}

	proc := New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return evalNow }

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatalf("EvaluateEvents failed: %v", err)
	}

	// Assert zero historical InfluxDB queries (only the 1-hour evaluation window).
	if len(reader.queries) != 1 {
		t.Fatalf("InfluxDB query count = %d, want 1 (only 1-hour batch)", len(reader.queries))
	}
	if reader.queries[0][1].Sub(reader.queries[0][0]) != time.Hour {
		t.Errorf("query window = %v, want 1h (no historical query)", reader.queries[0][1].Sub(reader.queries[0][0]))
	}
	// Assert no new baseline rows were written.
	if len(writer.baselines) != 1 {
		t.Errorf("baseline row count = %d, want 1 (no recalculation during evaluation)", len(writer.baselines))
	}
	// Assert anomaly was flagged against the stored PostgreSQL baseline (P99=25), not InfluxDB history (900).
	if len(writer.anomalies) != 1 || writer.anomalies[0].BaselineID != storedBaselineID {
		t.Fatalf("anomalies = %+v, want 1 anomaly linked to %s", writer.anomalies, storedBaselineID)
	}
}

// Requirement: U2-14-20
// WHEN 14 days have elapsed since the previous scheduled baseline calculation,
// THE system SHALL automatically recalculate the statistical baselines, without
// performing additional recalculations between scheduled intervals (unless active
// TIMEZONE or BUFFER_MINUTES config changes).
func TestU2_14_20_RecalculatesEvery14DaysAndOnConfigChange(t *testing.T) {
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC) // Wednesday (3), slot 25 UTC
	cameraID := "00000000-0000-0000-0000-0000000000c1"

	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: t0.AddDate(0, 0, -7)},
			{TrackID: "h-2", ChannelID: "ch-1", ObjectType: "human", Duration: 20, Time: t0.AddDate(0, 0, -14)},
		},
		durations: []repository.TrackDuration{
			{TrackID: "ev-t0", ChannelID: "ch-1", ObjectType: "human", Duration: 50, Time: t0.Add(-10 * time.Minute)},
		},
	}
	writer := &mockWriter{}
	now := t0
	proc := New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return now }

	// 1. Initial Run at t0: no active baseline exists -> recalculates from InfluxDB and evaluates batch.
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("t0 Run failed: %v", err)
	}
	initialBaselines := len(writer.baselines)
	if initialBaselines != 5 {
		t.Fatalf("initial baselines = %d, want 5", initialBaselines)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("t0 anomalies = %d, want 1", len(writer.anomalies))
	}
	t0BaselineID := writer.anomalies[0].BaselineID

	// Mutate InfluxDB history so if a recalculation happened early, P99 would jump to 500.
	reader.history = []repository.TrackDuration{
		{TrackID: "h-high", ChannelID: "ch-1", ObjectType: "human", Duration: 500, Time: t0.AddDate(0, 0, -7)},
		{TrackID: "h-high-2", ChannelID: "ch-1", ObjectType: "human", Duration: 500, Time: t0},
	}

	// 2. Run at t0 + 1m, t0 + 7d (with fresh Processor simulating restart), and t0 + 14d - 1s:
	// Must NOT query historical InfluxDB or write new baselines.
	for _, offset := range []time.Duration{
		1 * time.Minute,
		7 * 24 * time.Hour,
		14*24*time.Hour - time.Second,
	} {
		now = t0.Add(offset)
		reader.queries = nil
		// Simulate a fresh Processor restart at 7d to prove schedule state comes from Postgres.
		if offset == 7*24*time.Hour {
			proc = New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
			proc.rules = []Rule{DwellRule{}}
			proc.now = func() time.Time { return now }
		}
		if err := proc.Run(context.Background()); err != nil {
			t.Fatalf("Run at +%v failed: %v", offset, err)
		}
		for _, q := range reader.queries {
			if q[1].Sub(q[0]) > time.Hour {
				t.Fatalf("unexpected historical InfluxDB query [%v, %v) at +%v before 14 days elapsed", q[0], q[1], offset)
			}
		}
		if len(writer.baselines) != initialBaselines {
			t.Fatalf("baselines count at +%v = %d, want %d (no recalculation between 14d intervals)", offset, len(writer.baselines), initialBaselines)
		}
	}

	// 3. Run at exactly t1 = t0 + 14d: 14 days have elapsed -> recalculates and writes new rows!
	t1 := t0.Add(14 * 24 * time.Hour)
	now = t1
	reader.queries = nil
	reader.durations = []repository.TrackDuration{
		{TrackID: "ev-t1", ChannelID: "ch-1", ObjectType: "human", Duration: 600, Time: t1.Add(-10 * time.Minute)},
	}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("t1 (14d) Run failed: %v", err)
	}
	hasHistQuery := false
	for _, q := range reader.queries {
		if q[1].Sub(q[0]) > time.Hour {
			hasHistQuery = true
		}
	}
	if !hasHistQuery {
		t.Fatalf("expected historical InfluxDB query at t0 + 14d")
	}
	if len(writer.baselines) != initialBaselines+5 {
		t.Fatalf("baselines count at 14d = %d, want %d", len(writer.baselines), initialBaselines+5)
	}
	latestAnom := writer.anomalies[len(writer.anomalies)-1]
	if latestAnom.BaselineID == t0BaselineID {
		t.Errorf("anomaly at 14d still linked to t0 BaselineID %s, want new t1 BaselineID", latestAnom.BaselineID)
	}

	// 4. Config change (BUFFER_MINUTES=30 at t1 + 1h, then reverted back to BUFFER_MINUTES=60 at t1 + 2h):
	// Both must immediately recalculate because no active (valid_to IS NULL) baseline matches the active config.
	tConfig1 := t1.Add(time.Hour)
	procBuf30 := New(reader, writer, cameraID, "UTC", 30, 1, false, zap.NewNop())
	procBuf30.rules = []Rule{DwellRule{}}
	procBuf30.now = func() time.Time { return tConfig1 }
	beforeBuf30 := len(writer.baselines)
	if err := procBuf30.Run(context.Background()); err != nil {
		t.Fatalf("Run after BUFFER_MINUTES=30 change failed: %v", err)
	}
	if len(writer.baselines) <= beforeBuf30 {
		t.Fatalf("expected immediate recalculation when BUFFER_MINUTES changed to 30")
	}

	tConfigRevert := t1.Add(2 * time.Hour)
	procBuf60Reverted := New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
	procBuf60Reverted.rules = []Rule{DwellRule{}}
	procBuf60Reverted.now = func() time.Time { return tConfigRevert }
	beforeRevert := len(writer.baselines)
	if err := procBuf60Reverted.Run(context.Background()); err != nil {
		t.Fatalf("Run after reverting BUFFER_MINUTES=60 failed: %v", err)
	}
	if len(writer.baselines) <= beforeRevert {
		t.Fatalf("expected immediate recalculation when reverting BUFFER_MINUTES back to 60 after prior 60m rows were closed")
	}
}

// Requirement: U2-14-20 (Review Focus #4: Transient recalculation error logs and continues evaluation, retrying next tick)
func TestU2_14_20_RecalculationErrorContinuesEvaluationAndRetriesNextTick(t *testing.T) {
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	t1 := t0.Add(14 * 24 * time.Hour)
	cameraID := "00000000-0000-0000-0000-0000000000c1"

	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: t0.AddDate(0, 0, -7)},
			{TrackID: "h-2", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: t1.AddDate(0, 0, -7)},
		},
	}
	writer := &mockWriter{}
	now := t0
	proc := New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("t0 Run failed: %v", err)
	}
	t0Count := len(writer.baselines)

	// At t1 (14d later), inject a transient recalculation error while a live anomaly arrives.
	now = t1
	writer.recalcErr = errors.New("transient database write error during recalculation")
	reader.durations = []repository.TrackDuration{
		{TrackID: "live-during-recalc-err", ChannelID: "ch-1", ObjectType: "human", Duration: 50, Time: t1.Add(-5 * time.Minute)},
	}
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("expected Run to continue evaluating stored baselines on transient recalculation error, got: %v", err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("expected live anomaly to be evaluated against stored t0 baseline despite recalc failure, got %d anomalies", len(writer.anomalies))
	}
	if len(writer.baselines) != t0Count {
		t.Fatalf("baselines count = %d, want %d (failed recalc must not advance schedule)", len(writer.baselines), t0Count)
	}

	// Next tick (t1 + 1m): transient error clears -> recalculation retries and succeeds.
	now = t1.Add(time.Minute)
	writer.recalcErr = nil
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("t1+1m retry Run failed: %v", err)
	}
	if len(writer.baselines) <= t0Count {
		t.Fatalf("expected recalculation retry to succeed on next tick, baselines = %d", len(writer.baselines))
	}
}

// countRecalculations runs a cycle every second from start up to, not including,
// stop and returns the seconds after start of the cycles that read the training
// window.
func countRecalculations(t *testing.T, proc *Processor, reader *mockReader, start, stop time.Time) []int {
	t.Helper()
	var attempts []int
	for now := start; now.Before(stop); now = now.Add(time.Second) {
		reader.queries = nil
		proc.now = func() time.Time { return now }
		if err := proc.Run(context.Background()); err != nil {
			t.Fatalf("Run at %v: %v", now, err)
		}
		for _, q := range reader.queries {
			if q[1].Equal(now.Add(-time.Hour)) {
				attempts = append(attempts, int(now.Sub(start).Seconds()))
				break
			}
		}
	}
	return attempts
}

func newAttemptProcessor(history []repository.TrackDuration) (*Processor, *mockReader, *mockWriter) {
	reader := &mockReader{history: history}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	return proc, reader, writer
}

// Requirement: U2-14-16, U2-14-20
// Each attempt reads the whole training window, so with a cycle every second a
// recalculation that keeps failing, or finds no history, is attempted only every
// baselineAttemptInterval, and one that succeeds is not attempted again.
func TestU2_14_20_DueRecalculationIsNotAttemptedInEveryOneSecondCycle(t *testing.T) {
	start := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	history := []repository.TrackDuration{
		{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: start.AddDate(0, 0, -7)},
	}
	want := []int{0, 10, 20}
	for name, tc := range map[string]struct {
		history []repository.TrackDuration
		err     error
		want    []int
	}{
		"fails":       {history, errors.New("postgres unavailable"), want},
		"no history":  {nil, nil, want},
		"it succeeds": {history, nil, []int{0}},
	} {
		t.Run(name, func(t *testing.T) {
			proc, reader, writer := newAttemptProcessor(tc.history)
			writer.recalcErr = tc.err
			if got := countRecalculations(t, proc, reader, start, start.Add(30*time.Second)); !slices.Equal(got, tc.want) {
				t.Fatalf("attempts at seconds %v, want %v", got, tc.want)
			}
		})
	}
}

// Requirement: U2-14-20
// The attempt that follows a failure succeeds as soon as the error clears and the
// wait is over.
func TestU2_14_20_FailedRecalculationRecoversAfterTheAttemptInterval(t *testing.T) {
	start := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	proc, reader, writer := newAttemptProcessor([]repository.TrackDuration{
		{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: start.AddDate(0, 0, -7)},
	})
	writer.recalcErr = errors.New("postgres unavailable")
	countRecalculations(t, proc, reader, start, start.Add(5*time.Second))
	writer.recalcErr = nil
	if got := countRecalculations(t, proc, reader, start.Add(5*time.Second), start.Add(20*time.Second)); !slices.Equal(got, []int{5}) {
		t.Fatalf("attempts %v seconds after the error cleared, want one, after 5 (10 s after the failure)", got)
	}
	if len(writer.baselines) == 0 {
		t.Fatal("the attempt after the failure wrote no baselines")
	}
}

// One camera's wait does not delay another's, a new zoom does not wait, and a
// clock that was set back does not block attempts until it has caught up.
func TestRecalculationAttemptsWaitPerCameraExceptForANewZoom(t *testing.T) {
	proc, _, _ := newAttemptProcessor(nil)
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	other := proc.forCamera("00000000-0000-0000-0000-0000000000c2", newCycleReader(&mockReader{}, proc.cameraID, true))
	zoom := now.Add(5 * time.Second)
	for _, step := range []struct {
		name        string
		proc        *Processor
		at          time.Time
		viewChanged time.Time
		want        bool
	}{
		{"first attempt", proc, now, time.Time{}, true},
		{"one second later", proc, now.Add(time.Second), time.Time{}, false},
		{"another camera", other, now.Add(time.Second), time.Time{}, true},
		{"just before the wait is over", proc, now.Add(baselineAttemptInterval - time.Nanosecond), time.Time{}, false},
		{"when the wait is over", proc, now.Add(baselineAttemptInterval), time.Time{}, true},
		{"a zoom since the last attempt", proc, now.Add(baselineAttemptInterval + time.Second), zoom, true},
		{"the same zoom again", proc, now.Add(baselineAttemptInterval + 2*time.Second), zoom, false},
		{"clock set back an hour", proc, now.Add(-time.Hour), zoom, true},
	} {
		if got := step.proc.mayAttemptRecalculation(step.at, step.viewChanged); got != step.want {
			t.Errorf("%s: may attempt = %v, want %v", step.name, got, step.want)
		}
	}
}

// slowCameraWriter fails every recalculation and notes when each camera tried.
// Camera A's first schedule check takes 9 s, so later cameras in that cycle are
// reached 9 s after it started.
type slowCameraWriter struct {
	*mockWriter
	now      *time.Time
	slowed   bool
	attempts map[string][]time.Time
}

func (w *slowCameraWriter) LastBaselineRecalculation(ctx context.Context, camera, tz string, buffer int16) (time.Time, bool, error) {
	if camera == cameraA && !w.slowed {
		w.slowed = true
		*w.now = w.now.Add(9 * time.Second)
	}
	return w.mockWriter.LastBaselineRecalculation(ctx, camera, tz, buffer)
}

func (w *slowCameraWriter) WriteRecalculatedBaselines(_ context.Context, camera string, _ time.Time, _ []domain.BaselineRecord) error {
	w.attempts[camera] = append(w.attempts[camera], *w.now)
	return errors.New("postgres unavailable")
}

// Requirement: U2-14-20
// The wait counts from a camera's own attempt, not from the start of the cycle,
// so a camera reached late in a slow cycle does not try again a second later.
func TestU2_14_20_ACameraReachedLateInACycleStillWaits(t *testing.T) {
	start := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	now := start
	reader := &mockReader{durations: []repository.TrackDuration{
		{CameraID: cameraB, TrackID: "b-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: start.Add(-time.Minute)},
	}}
	writer := &slowCameraWriter{mockWriter: &mockWriter{}, now: &now, attempts: map[string][]time.Time{}}
	proc := New(reader, writer, cameraA, "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return now }

	for s := 0; s <= 19; s++ {
		if s > 0 && s < 10 {
			continue // the first cycle takes until second 9
		}
		now = start.Add(time.Duration(s) * time.Second)
		if err := proc.Run(context.Background()); err != nil {
			t.Fatalf("Run at second %d: %v", s, err)
		}
	}

	var got []int
	for _, at := range writer.attempts[cameraB] {
		got = append(got, int(at.Sub(start).Seconds()))
	}
	if want := []int{9, 19}; !slices.Equal(got, want) {
		t.Fatalf("camera B attempted at seconds %v, want %v", got, want)
	}
}
