package processor

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// viewWriter is mockWriter with the camera's latest zoom change (T1-21).
type viewWriter struct {
	*mockWriter
	changedAt time.Time
	hasChange bool
	closedAt  []time.Time
}

func (w *viewWriter) LatestViewChange(context.Context, string) (time.Time, bool, error) {
	return w.changedAt, w.hasChange, nil
}

func (w *viewWriter) CloseBaselines(ctx context.Context, cameraID string, at time.Time) error {
	w.closedAt = append(w.closedAt, at)
	return w.WriteRecalculatedBaselines(ctx, cameraID, at, nil)
}

func openBaselines(w *viewWriter) int {
	n := 0
	for _, b := range w.baselines {
		if b.ValidTo == nil {
			n++
		}
	}
	return n
}

func historicalStarts(r *mockReader) []time.Time {
	var starts []time.Time
	for _, q := range r.queries {
		if q[1].Sub(q[0]) > time.Hour {
			starts = append(starts, q[0])
		}
	}
	return starts
}

func TestU1_21_09_AZoomAfterTheBaselinesClosesThemWithoutNewData(t *testing.T) {
	// Arrange: baselines learned at t0, then the camera is zoomed
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	cameraID := "00000000-0000-0000-0000-0000000000c1"
	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: t0.AddDate(0, 0, -7)},
			{TrackID: "h-2", ChannelID: "ch-1", ObjectType: "human", Duration: 20, Time: t0.AddDate(0, 0, -14)},
		},
	}
	writer := &viewWriter{mockWriter: &mockWriter{}}
	now := t0
	proc := New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return now }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("t0 Run: %v", err)
	}
	if openBaselines(writer) == 0 {
		t.Fatal("no baselines learned at t0")
	}
	writer.changedAt, writer.hasChange = t0.Add(time.Hour), true

	// Act: the next cycle, long before the 14-day recalculation
	now = t0.Add(2 * time.Hour)
	reader.queries = nil
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run after the zoom: %v", err)
	}

	// Assert: learned again from the zoom on, and with no data from the new
	// view the old baselines are closed instead of applied to it
	fromZoom := false
	for _, q := range reader.queries {
		fromZoom = fromZoom || q[0].Equal(writer.changedAt)
	}
	if !fromZoom {
		t.Fatalf("queries %v, want one from the zoom time %v", reader.queries, writer.changedAt)
	}
	if open := openBaselines(writer); open != 0 {
		t.Errorf("%d baselines still open after the zoom, want 0", open)
	}
	if len(writer.closedAt) != 1 || !writer.closedAt[0].Equal(now) {
		t.Errorf("closed at %v, want once at %v", writer.closedAt, now)
	}
}

func TestU1_21_09_BaselinesLearnOnlyFromDataAfterTheZoom(t *testing.T) {
	// Arrange: the camera was zoomed three days ago; one stay before it
	// and one after it
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	cameraID := "00000000-0000-0000-0000-0000000000c1"
	zoomed := t0.AddDate(0, 0, -3)
	reader := &mockReader{
		history: []repository.TrackDuration{
			{TrackID: "before", ChannelID: "ch-1", ObjectType: "human", Duration: 500, Time: t0.AddDate(0, 0, -7)},
			{TrackID: "after", ChannelID: "ch-1", ObjectType: "human", Duration: 20, Time: t0.AddDate(0, 0, -1)},
		},
	}
	writer := &viewWriter{mockWriter: &mockWriter{}, changedAt: zoomed, hasChange: true}
	proc := New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}

	// Act
	if err := proc.recalculateBaselinesAt(context.Background(), t0); err != nil {
		t.Fatalf("recalculate: %v", err)
	}

	// Assert: only the stay after the zoom was learned from
	if len(writer.baselines) == 0 {
		t.Fatal("no baselines learned")
	}
	for _, b := range writer.baselines {
		if !b.TrainingStart.Equal(zoomed) {
			t.Errorf("training starts %v, want the zoom time %v", b.TrainingStart, zoomed)
		}
		if b.Statistics.Max > 20 {
			t.Errorf("max %v learned from data before the zoom", b.Statistics.Max)
		}
	}
	if len(writer.closedAt) != 0 {
		t.Errorf("closed at %v, want new baselines written instead", writer.closedAt)
	}
}

func TestU1_21_09_AZoomBeforeTheBaselinesChangesNothing(t *testing.T) {
	// Arrange: baselines learned after the zoom
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	cameraID := "00000000-0000-0000-0000-0000000000c1"
	reader := &mockReader{history: []repository.TrackDuration{
		{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: t0.AddDate(0, 0, -1)},
	}}
	writer := &viewWriter{mockWriter: &mockWriter{}, changedAt: t0.AddDate(0, 0, -3), hasChange: true}
	now := t0
	proc := New(reader, writer, cameraID, "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return now }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("t0 Run: %v", err)
	}
	learned := len(writer.baselines)

	// Act: a later cycle
	now = t0.Add(time.Hour)
	reader.queries = nil
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Assert: not learned again within the day
	if len(historicalStarts(reader)) != 0 || len(writer.baselines) != learned {
		t.Errorf("recalculated again: queries %v, baselines %d → %d", reader.queries, learned, len(writer.baselines))
	}
}

// zoomedCamera is a processor whose camera was zoomed at zoomed, with one
// stay after it, and whose baselines were learned at t0.
func zoomedCamera(t *testing.T, t0, zoomed time.Time) (*Processor, *mockReader, *viewWriter, *time.Time) {
	t.Helper()
	reader := &mockReader{history: []repository.TrackDuration{
		{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: zoomed.Add(10 * time.Minute)},
	}}
	writer := &viewWriter{mockWriter: &mockWriter{}, changedAt: zoomed, hasChange: true}
	now := t0
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return now }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("t0 Run: %v", err)
	}
	if openBaselines(writer) == 0 {
		t.Fatal("no baselines learned at t0")
	}
	return proc, reader, writer, &now
}

func TestU1_21_09_BaselinesAreLearnedAgainDailyAfterAZoom(t *testing.T) {
	// Arrange: zoomed two days before the baselines were learned, so they
	// come from two days of the new view, not from a full 14 days
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	zoomed := t0.AddDate(0, 0, -2)
	proc, reader, _, now := zoomedCamera(t, t0, zoomed)

	// Act and assert: not again within the day, but again a day later,
	// still from the zoom on
	*now = t0.Add(23 * time.Hour)
	reader.queries = nil
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run after 23 h: %v", err)
	}
	if starts := historicalStarts(reader); len(starts) != 0 {
		t.Fatalf("learned again after 23 h: %v", starts)
	}

	*now = t0.Add(24 * time.Hour)
	reader.queries = nil
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run after 24 h: %v", err)
	}
	starts := historicalStarts(reader)
	if len(starts) == 0 {
		t.Fatal("not learned again a day after the first baselines of the new view")
	}
	for _, start := range starts {
		if !start.Equal(zoomed) {
			t.Errorf("learned from %v, want from the zoom at %v", start, zoomed)
		}
	}
}

func TestU1_21_09_AFullIntervalAfterAZoomTheNormalScheduleApplies(t *testing.T) {
	// Arrange: zoomed 15 days before the baselines were learned
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	proc, reader, _, now := zoomedCamera(t, t0, t0.AddDate(0, 0, -15))

	// Act: a day later
	*now = t0.Add(24 * time.Hour)
	reader.queries = nil
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Assert: the 14-day schedule, not the daily one
	if starts := historicalStarts(reader); len(starts) != 0 {
		t.Errorf("learned again after a day: %v", starts)
	}
}

// strictReader refuses an empty interval, as InfluxDBReader does.
type strictReader struct{ *mockReader }

func (r strictReader) QueryTrackDurations(ctx context.Context, start, stop time.Time) ([]repository.TrackDuration, error) {
	if !stop.After(start) {
		return nil, errors.New("query requires a nonempty start/stop interval")
	}
	return r.mockReader.QueryTrackDurations(ctx, start, stop)
}

// justLearnedCamera is a camera whose baselines were learned at t0, with a stay
// of 50 s a minute earlier that those baselines flag, and no zoom yet.
func justLearnedCamera(t *testing.T, t0 time.Time) (*Processor, *viewWriter, func(time.Duration)) {
	t.Helper()
	reader := &mockReader{history: []repository.TrackDuration{
		{TrackID: "h-1", ChannelID: "ch-1", ObjectType: "human", Duration: 10, Time: t0.AddDate(0, 0, -7)},
	}, durations: []repository.TrackDuration{}}
	writer := &viewWriter{mockWriter: &mockWriter{}}
	now := t0
	proc := New(strictReader{reader}, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 1, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}}
	proc.now = func() time.Time { return now }
	runAt := func(after time.Duration) {
		t.Helper()
		now = t0.Add(after)
		if err := proc.Run(context.Background()); err != nil {
			t.Fatalf("Run %v after t0: %v", after, err)
		}
	}
	runAt(0)
	if openBaselines(writer) == 0 {
		t.Fatal("no baselines learned at t0")
	}
	reader.durations = []repository.TrackDuration{
		{TrackID: "long", ChannelID: "ch-1", ObjectType: "human", Duration: 50, Time: t0.Add(time.Second)},
	}
	return proc, writer, runAt
}

func TestU1_21_09_AZoomRightAfterTrainingIsNotHeldBack(t *testing.T) {
	// Arrange: baselines learned at t0, the camera zoomed a second later
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	_, writer, runAt := justLearnedCamera(t, t0)
	writer.changedAt, writer.hasChange = t0.Add(time.Second), true

	// Act: the next one-second cycle, with no history of the new view yet
	runAt(2 * time.Second)

	// Assert: the old view's baselines are closed and flag nothing
	if open := openBaselines(writer); open != 0 {
		t.Errorf("%d baselines of the old view still open, want 0", open)
	}
	if len(writer.anomalies) != 0 {
		t.Errorf("anomalies %+v flagged with the old view's baselines, want none", writer.anomalies)
	}
}

func TestU1_21_09_RetriesAfterAZoomWaitUntilTheNextZoom(t *testing.T) {
	// Arrange: the camera is zoomed, but its baselines cannot be closed
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	_, writer, runAt := justLearnedCamera(t, t0)
	writer.changedAt, writer.hasChange = t0.Add(time.Second), true
	writer.recalcErr = errors.New("postgres unavailable")

	// Act: a cycle every second, with a second zoom 15 s after t0
	for s := 2; s <= 30; s++ {
		if s == 15 {
			writer.changedAt = t0.Add(14500 * time.Millisecond)
		}
		runAt(time.Duration(s) * time.Second)
	}

	// Assert: at once for each zoom, then every baselineAttemptInterval
	var got []int
	for _, at := range writer.closedAt {
		got = append(got, int(at.Sub(t0).Seconds()))
	}
	if want := []int{2, 12, 15, 25}; !slices.Equal(got, want) {
		t.Errorf("attempts %v seconds after t0, want %v", got, want)
	}
}

func TestU1_21_09_AnHourAfterAZoomTheNewViewIsLearned(t *testing.T) {
	// Arrange: zoomed a second after the baselines were learned, and closed
	t0 := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	proc, writer, runAt := justLearnedCamera(t, t0)
	writer.changedAt, writer.hasChange = t0.Add(time.Second), true
	runAt(2 * time.Second)

	// Act: the first stay in the new view leaves the one-hour batch
	proc.reader.(strictReader).durations = []repository.TrackDuration{
		{TrackID: "new", ChannelID: "ch-1", ObjectType: "human", Duration: 30, Time: t0.Add(time.Minute)},
	}
	runAt(62 * time.Minute)

	// Assert: learned from the new view only
	if openBaselines(writer) == 0 {
		t.Fatal("no baselines learned from the new view")
	}
	for _, b := range writer.baselines {
		if b.ValidTo == nil && (!b.TrainingStart.Equal(writer.changedAt) || b.Statistics.Max != 30) {
			t.Errorf("baseline from %v with max %v, want from the zoom with max 30", b.TrainingStart, b.Statistics.Max)
		}
	}
}
