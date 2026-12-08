package processor

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

func TestRun_TrackDurationExplanationPreservesCompatibility(t *testing.T) {
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "car", TrackID: "car-a", Duration: 90, Time: now.Add(-time.Minute)},
			{ChannelID: "1", ObjectType: "car", TrackID: "car-b", Duration: 90, Time: now.Add(-time.Minute)},
		},
		history: []repository.TrackDuration{{ChannelID: "1", ObjectType: "car", Duration: 60, Time: now.AddDate(0, 0, -7)}},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	b := findBaseline(t, writer, "1", "car")
	if b.MetricName != "stationary_duration" || len(writer.anomalies) != 2 {
		t.Fatalf("compatibility changed: baseline=%+v anomalies=%+v", b, writer.anomalies)
	}
	for _, anomaly := range writer.anomalies {
		if anomaly.AnomalyType != "unusual_stationary_vehicle" || anomaly.RuleVersion != "v1" || anomaly.ObservedValue != 90 || anomaly.ThresholdValue == nil || *anomaly.ThresholdValue != 60 {
			t.Fatalf("duration evaluation changed: %+v", anomaly)
		}
		if !strings.Contains(anomaly.Explanation, "Car track observed for 90.0s") || strings.Contains(anomaly.Explanation, "stationary") {
			t.Fatalf("misleading explanation: %s", anomaly.Explanation)
		}
	}
}

// Requirement: U2-14-06
// THE anomaly detection system SHALL divide each 24-hour day into 48 distinct 30-minute intervals.
func TestU2_14_06_TimeSlotsDivision48(t *testing.T) {
	tests := []struct {
		hour   int
		minute int
		want   int16
	}{
		{hour: 0, minute: 0, want: 0},
		{hour: 0, minute: 29, want: 0},
		{hour: 0, minute: 30, want: 1},
		{hour: 1, minute: 15, want: 2},
		{hour: 10, minute: 0, want: 20},
		{hour: 10, minute: 25, want: 20},
		{hour: 12, minute: 0, want: 24},
		{hour: 23, minute: 29, want: 46},
		{hour: 23, minute: 59, want: 47},
	}

	for _, tt := range tests {
		tm := time.Date(2026, 10, 12, tt.hour, tt.minute, 0, 0, time.UTC)
		got := TimeSlot(tm)
		if got != tt.want {
			t.Errorf("TimeSlot(%02d:%02d) = %d; want %d", tt.hour, tt.minute, got, tt.want)
		}
	}
}

// Requirement: U2-14-08
// THE anomaly detection system SHALL establish separate statistical baselines for each day of the week.
func TestU2_14_08_WeekdayPartitioning(t *testing.T) {
	tests := []struct {
		name string
		tm   time.Time
		want int16
	}{
		{name: "Monday", tm: time.Date(2026, 10, 12, 10, 0, 0, 0, time.UTC), want: 1},
		{name: "Tuesday", tm: time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC), want: 2},
		{name: "Wednesday", tm: time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC), want: 3},
		{name: "Thursday", tm: time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC), want: 4},
		{name: "Friday", tm: time.Date(2026, 10, 16, 10, 0, 0, 0, time.UTC), want: 5},
		{name: "Saturday", tm: time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC), want: 6},
		{name: "Sunday", tm: time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC), want: 7},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ISOWeekday(tt.tm)
			if got != tt.want {
				t.Errorf("ISOWeekday(%s) = %d; want %d", tt.name, got, tt.want)
			}
		})
	}
}

// Requirement: U2-14-07
// Include historical observations from within 1 hour before and 1 hour after the corresponding interval.
func TestU2_14_07_BufferWindowLookback(t *testing.T) {
	utc := New(nil, nil, "camera", "UTC", 60, 4, false, zap.NewNop())
	stockholm := New(nil, nil, "camera", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	// mondayUTC is a time on Monday 2026-10-12 (weekday 1) in UTC. That day is
	// summer time in Stockholm (UTC+2), so 08:15 UTC is 10:15 local there.
	mondayUTC := func(hour, minute int) time.Time {
		return time.Date(2026, 10, 12, hour, minute, 0, 0, time.UTC)
	}
	// sortedContexts orders (weekday, slot) pairs so they can be compared.
	sortedContexts := func(c [][2]int16) [][2]int16 {
		slices.SortFunc(c, func(a, b [2]int16) int {
			if a[0] != b[0] {
				return int(a[0]) - int(b[0])
			}
			return int(a[1]) - int(b[1])
		})
		return c
	}

	// Slot 20 is 10:00 to 10:30. The 60-minute buffer widens it to 09:00 up
	// to, but not including, 11:30 on the local clock of the same weekday.
	t.Run("historicalContext", func(t *testing.T) {
		tests := []struct {
			name          string
			p             *Processor
			tm            time.Time
			weekday, slot int16
			want          bool
		}{
			{"outside buffer before 08:50", utc, mondayUTC(8, 50), 1, 20, false},
			{"buffer start 09:00", utc, mondayUTC(9, 0), 1, 20, true},
			{"inside buffer before 09:15", utc, mondayUTC(9, 15), 1, 20, true},
			{"slot start 10:00", utc, mondayUTC(10, 0), 1, 20, true},
			{"inside slot 10:15", utc, mondayUTC(10, 15), 1, 20, true},
			{"inside buffer after 11:15", utc, mondayUTC(11, 15), 1, 20, true},
			{"last minute of buffer 11:29", utc, mondayUTC(11, 29), 1, 20, true},
			{"exclusive buffer end 11:30", utc, mondayUTC(11, 30), 1, 20, false},
			{"outside buffer after 11:45", utc, mondayUTC(11, 45), 1, 20, false},
			{"same time on another weekday", utc, mondayUTC(10, 15), 2, 20, false},
			{"Stockholm local slot 10:15", stockholm, mondayUTC(8, 15), 1, 20, true},
			{"Stockholm not the UTC slot", stockholm, mondayUTC(8, 15), 1, 16, false},
			{"Stockholm buffer start 09:00 local", stockholm, mondayUTC(7, 0), 1, 20, true},
			{"Stockholm exclusive end 11:30 local", stockholm, mondayUTC(9, 30), 1, 20, false},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if got := tt.p.historicalContext(tt.tm, tt.weekday, tt.slot); got != tt.want {
					t.Errorf("historicalContext(%s, weekday %d, slot %d) = %v; want %v",
						tt.tm.Format(time.RFC3339), tt.weekday, tt.slot, got, tt.want)
				}
			})
		}
	})

	// A Monday 10:15 local observation lies in the buffered window of slots 18
	// to 22 (the slots starting 09:00 to 11:00) and of no other slot or weekday.
	t.Run("baselineContexts", func(t *testing.T) {
		want := [][2]int16{{1, 18}, {1, 19}, {1, 20}, {1, 21}, {1, 22}}
		for _, tc := range []struct {
			name string
			p    *Processor
			tm   time.Time
		}{
			{"UTC", utc, mondayUTC(10, 15)},
			{"Stockholm", stockholm, mondayUTC(8, 15)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := sortedContexts(tc.p.baselineContexts(tc.tm))
				if !slices.Equal(got, want) {
					t.Errorf("baselineContexts(%s) = %v; want %v", tc.tm.Format(time.RFC3339), got, want)
				}
			})
		}
	})

	// A 45-minute buffer is not a whole number of slots. Slot 20 then covers
	// 09:15 up to, but not including, 11:15, and an observation trains slots
	// up to two slots away from its own, so slotRadius must not round 45/30
	// down to one slot.
	t.Run("buffer 45 minutes", func(t *testing.T) {
		p := New(nil, nil, "camera", "UTC", 45, 4, false, zap.NewNop())
		for _, tc := range []struct {
			name string
			tm   time.Time
			want bool
		}{
			{"outside buffer before 09:14", mondayUTC(9, 14), false},
			{"buffer start 09:15", mondayUTC(9, 15), true},
			{"last minute of buffer 11:14", mondayUTC(11, 14), true},
			{"exclusive buffer end 11:15", mondayUTC(11, 15), false},
		} {
			t.Run("historicalContext "+tc.name, func(t *testing.T) {
				if got := p.historicalContext(tc.tm, 1, 20); got != tc.want {
					t.Errorf("historicalContext(%s, weekday 1, slot 20) = %v; want %v",
						tc.tm.Format(time.RFC3339), got, tc.want)
				}
			})
		}
		// 10:05 is in the windows of slots 18 (08:15 to 10:15) through 21
		// (09:45 to 11:45). 10:20 is in those of slots 19 (08:45 to 10:45)
		// through 22 (10:15 to 12:15). Both reach two slots from slot 20.
		for _, tc := range []struct {
			name string
			tm   time.Time
			want [][2]int16
		}{
			{"baselineContexts 10:05", mondayUTC(10, 5), [][2]int16{{1, 18}, {1, 19}, {1, 20}, {1, 21}}},
			{"baselineContexts 10:20", mondayUTC(10, 20), [][2]int16{{1, 19}, {1, 20}, {1, 21}, {1, 22}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := sortedContexts(p.baselineContexts(tc.tm))
				if !slices.Equal(got, tc.want) {
					t.Errorf("baselineContexts(%s) = %v; want %v", tc.tm.Format(time.RFC3339), got, tc.want)
				}
			})
		}
	})
}

// Requirement: U2-14-15
// Outlier algorithms based on percentile thresholds such as the 95th percentile.
func TestU2_14_15_PercentileOutliers(t *testing.T) {
	values := []float64{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
	original := slices.Clone(values)

	p50 := percentile(values, 50)
	p95 := percentile(values, 95)
	p99 := percentile(values, 99)

	if p50 != 55.0 {
		t.Errorf("percentile(p50) = %v; want 55.0", p50)
	}
	if p95 < 90.0 || p95 > 100.0 {
		t.Errorf("percentile(p95) = %v; expected between 90 and 100", p95)
	}
	if p99 < p95 {
		t.Errorf("percentile(p99) %v should be >= p95 %v", p99, p95)
	}

	if !slices.Equal(values, original) {
		t.Errorf("percentile mutated original input slice")
	}
}

func TestPercentile_EdgeCases(t *testing.T) {
	if got := percentile(nil, 95); got != 0 {
		t.Errorf("percentile(nil) = %v; want 0", got)
	}
	if got := percentile([]float64{42}, 95); got != 42 {
		t.Errorf("percentile(single) = %v; want 42", got)
	}
}

func TestMean(t *testing.T) {
	if got := mean(nil); got != 0 {
		t.Errorf("mean(nil) = %v; want 0", got)
	}
	if got := mean([]float64{2, 4, 9}); got != 5 {
		t.Errorf("mean([2,4,9]) = %v; want 5", got)
	}
}

func TestMinMax(t *testing.T) {
	vals := []float64{3, -2, 10, 4}
	if got := min(vals); got != -2 {
		t.Errorf("min = %v; want -2", got)
	}
	if got := max(vals); got != 10 {
		t.Errorf("max = %v; want 10", got)
	}
	if got := min(nil); got != 0 {
		t.Errorf("min(nil) = %v; want 0", got)
	}
	if got := max(nil); got != 0 {
		t.Errorf("max(nil) = %v; want 0", got)
	}
}

// Mock InfluxReader
type mockReader struct {
	durations  []repository.TrackDuration
	history    []repository.TrackDuration
	velocities []repository.TrackVelocity
	velHistory []repository.TrackVelocity
	pickups    []repository.BagPickup
	lefts      []repository.BagLeft
	err        error
	queries    [][2]time.Time

	accelerations []repository.TrackAcceleration
	accelHistory  []repository.TrackAcceleration
	sharpTurns    []repository.TrackSharpTurn
	turnHistory   []repository.TrackSharpTurn
	zoneCounts    []repository.ZoneObjectCount
	zoneCountHist []repository.ZoneObjectCount
	zoneCountErr  error

	zoneEvents     []repository.ZoneEvent
	lineCrossings  []repository.LineCrossing
	postureChanges []repository.TrackPostureChange
	nearOthers     []repository.NearOtherTrack
	motionStops    []repository.TrackMotionStop
	motionStarts   []repository.TrackMotionStart
	soundLevels    []repository.SoundLevel

	// cameraIDsErr fails QueryCameraIDs, which counts its calls in
	// cameraIDCalls and keeps the time its context left in cameraIDTimeout.
	cameraIDsErr    error
	cameraIDCalls   int
	cameraIDTimeout time.Duration
}

// QueryCameraIDs lists the tagged cameras of lefts in [start, stop), which is
// the data the event lookback tests give a camera.
func (m *mockReader) QueryCameraIDs(ctx context.Context, start, stop time.Time) ([]string, error) {
	m.cameraIDCalls++
	if deadline, ok := ctx.Deadline(); ok {
		m.cameraIDTimeout = time.Until(deadline)
	}
	if m.cameraIDsErr != nil {
		return nil, m.cameraIDsErr
	}
	var cameras []string
	for _, l := range m.lefts {
		if l.CameraID != "" && !l.Time.Before(start) && l.Time.Before(stop) {
			cameras = append(cameras, l.CameraID)
		}
	}
	return cameras, nil
}

func (m *mockReader) QueryZoneEvents(_ context.Context, start, stop time.Time) ([]repository.ZoneEvent, error) {
	var result []repository.ZoneEvent
	for _, e := range m.zoneEvents {
		if !e.Time.Before(start) && e.Time.Before(stop) {
			result = append(result, e)
		}
	}
	return result, m.err
}

func (m *mockReader) QueryLineCrossings(_ context.Context, start, stop time.Time) ([]repository.LineCrossing, error) {
	var result []repository.LineCrossing
	for _, c := range m.lineCrossings {
		if !c.Time.Before(start) && c.Time.Before(stop) {
			result = append(result, c)
		}
	}
	return result, m.err
}

func (m *mockReader) QuerySoundLevels(_ context.Context, start, stop time.Time) ([]repository.SoundLevel, error) {
	var result []repository.SoundLevel
	for _, s := range m.soundLevels {
		if !s.Time.Before(start) && s.Time.Before(stop) {
			result = append(result, s)
		}
	}
	return result, m.err
}

func (m *mockReader) QueryBagPickups(_ context.Context, start, stop time.Time) ([]repository.BagPickup, error) {
	var result []repository.BagPickup
	for _, p := range m.pickups {
		if !p.Time.Before(start) && p.Time.Before(stop) {
			result = append(result, p)
		}
	}
	return result, nil
}

func (m *mockReader) QueryBagLefts(_ context.Context, start, stop time.Time) ([]repository.BagLeft, error) {
	var result []repository.BagLeft
	for _, l := range m.lefts {
		if !l.Time.Before(start) && l.Time.Before(stop) {
			result = append(result, l)
		}
	}
	return result, nil
}

func (m *mockReader) QueryTrackDurations(_ context.Context, start, stop time.Time) ([]repository.TrackDuration, error) {
	m.queries = append(m.queries, [2]time.Time{start, stop})
	records := m.durations
	if stop.Sub(start) > 24*time.Hour {
		records = m.history
		if records == nil {
			// Legacy scenario fixtures get separate historical observations.
			for _, r := range m.durations {
				r.Time = r.Time.AddDate(0, 0, -7)
				records = append(records, r)
			}
		}
	}
	var result []repository.TrackDuration
	for _, r := range records {
		if !r.Time.Before(start) && r.Time.Before(stop) {
			result = append(result, r)
		}
	}
	return result, m.err
}

func (m *mockReader) QueryAccelerations(_ context.Context, start, stop time.Time) ([]repository.TrackAcceleration, error) {
	if stop.Sub(start) > 24*time.Hour {
		return m.accelHistory, m.err
	}
	return m.accelerations, m.err
}

func (m *mockReader) QueryVelocities(_ context.Context, start, stop time.Time) ([]repository.TrackVelocity, error) {
	records := m.velocities
	if stop.Sub(start) > 24*time.Hour {
		records = m.velHistory
	}
	var result []repository.TrackVelocity
	for _, r := range records {
		if !r.Time.Before(start) && r.Time.Before(stop) {
			result = append(result, r)
		}
	}
	return result, m.err
}

func (m *mockReader) QuerySharpTurns(_ context.Context, start, stop time.Time) ([]repository.TrackSharpTurn, error) {
	if stop.Sub(start) > 24*time.Hour {
		return m.turnHistory, m.err
	}
	return m.sharpTurns, m.err
}

func (m *mockReader) QueryZoneObjectCounts(_ context.Context, start, stop time.Time) ([]repository.ZoneObjectCount, error) {
	if m.zoneCountErr != nil {
		return nil, m.zoneCountErr
	}
	records := m.zoneCounts
	if stop.Sub(start) > 24*time.Hour && m.zoneCountHist != nil {
		records = m.zoneCountHist
	}
	var result []repository.ZoneObjectCount
	for _, c := range records {
		if !c.Time.Before(start) && c.Time.Before(stop) {
			result = append(result, c)
		}
	}
	return result, nil
}

func (m *mockReader) QueryLatestZoneObjectCounts(_ context.Context, from, before time.Time) ([]repository.ZoneObjectCount, error) {
	if m.zoneCountErr != nil {
		return nil, m.zoneCountErr
	}
	return latestZoneCounts(m.zoneCounts, from, before), nil
}

// latestZoneCounts does what QueryLatestZoneObjectCounts does in InfluxDB:
// it returns the last count of each series (camera, channel, zone and class,
// all tags) in [from, before), without its event ID, which last() of the
// object_count field does not return.
func latestZoneCounts(counts []repository.ZoneObjectCount, from, before time.Time) []repository.ZoneObjectCount {
	// Like the query: the last count of each series, and for a series that
	// ends in a count marked stream_lost, the count before it and then the
	// marked one with its reason. No event IDs.
	type series struct{ camera, channel, zone, class string }
	var order []series
	bySeries := map[series][]repository.ZoneObjectCount{}
	for _, c := range counts {
		if c.Time.Before(from) || !c.Time.Before(before) {
			continue
		}
		c.EventID = ""
		key := series{c.CameraID, c.ChannelID, c.ZoneID, c.ObjectType}
		if _, seen := bySeries[key]; !seen {
			order = append(order, key)
		}
		bySeries[key] = append(bySeries[key], c)
	}
	var latest []repository.ZoneObjectCount
	for _, key := range order {
		rows := bySeries[key]
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Time.Before(rows[j].Time) })
		last := rows[len(rows)-1]
		if last.Reason == repository.ZoneCountReasonStreamLost && len(rows) > 1 {
			latest = append(latest, rows[len(rows)-2])
		}
		latest = append(latest, last)
	}
	return latest
}

func (m *mockReader) QueryPostureChanges(_ context.Context, start, stop time.Time) ([]repository.TrackPostureChange, error) {
	var result []repository.TrackPostureChange
	for _, c := range m.postureChanges {
		if !c.Time.Before(start) && c.Time.Before(stop) {
			result = append(result, c)
		}
	}
	return result, nil
}

func (m *mockReader) QueryNearOtherTracks(_ context.Context, start, stop time.Time) ([]repository.NearOtherTrack, error) {
	var result []repository.NearOtherTrack
	for _, n := range m.nearOthers {
		if !n.Time.Before(start) && n.Time.Before(stop) {
			result = append(result, n)
		}
	}
	return result, m.err
}

func (m *mockReader) QueryMotionStops(_ context.Context, start, stop time.Time) ([]repository.TrackMotionStop, error) {
	var result []repository.TrackMotionStop
	for _, ms := range m.motionStops {
		if !ms.Time.Before(start) && ms.Time.Before(stop) {
			result = append(result, ms)
		}
	}
	return result, nil
}

func (m *mockReader) QueryMotionStarts(_ context.Context, start, stop time.Time) ([]repository.TrackMotionStart, error) {
	var result []repository.TrackMotionStart
	for _, ms := range m.motionStarts {
		if !ms.Time.Before(start) && ms.Time.Before(stop) {
			result = append(result, ms)
		}
	}
	return result, nil
}

func (m *mockReader) Close() {}

// Mock PostgresWriter. It keeps one open baseline per context and applies the
// repository's skip-write rule, so baselines holds only the rows a database would get.
type mockWriter struct {
	baselines      []domain.BaselineRecord
	events         []domain.EventRecord
	anomalies      []domain.AnomalyRecord
	zoneVersions   []domain.ZoneVersion
	open           map[baselineContext]domain.BaselineRecord
	recalcErr      error
	latestErr      error
	lastRecalcErr  error
	writeEventErr  error
	activeZoneErr  error
	pingErr        error
	zoneQueryCount int
	pings          int
	// latestBaselineCount counts the LatestBaseline calls.
	latestBaselineCount int
}

type baselineContext struct {
	camera, channel, zoneVersionID, objectType, metric string
	eventType, weekday, slot                           int16
}

func (m *mockWriter) WriteBaseline(_ context.Context, rec domain.BaselineRecord) (string, error) {
	if rec.CameraID == "" {
		rec.CameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if rec.ValidFrom.IsZero() {
		rec.ValidFrom = rec.ComputedAt
	}
	var zvID string
	if rec.ZoneVersionID != nil {
		zvID = *rec.ZoneVersionID
	}
	key := baselineContext{rec.CameraID, rec.ChannelID, zvID, rec.ObjectType, rec.MetricName, rec.EventTypeID, rec.Weekday, rec.TimeSlot}
	if open, ok := m.open[key]; ok {
		current := repository.OpenBaseline{
			BaselineID: open.BaselineID, Statistics: open.Statistics, SampleCount: open.SampleCount,
			TrainingStart: open.TrainingStart, TrainingEnd: open.TrainingEnd, ValidFrom: open.ValidFrom,
			CalculationVersion: open.CalculationVersion, Unit: open.Unit, Timezone: open.Timezone,
			BufferMinutes: open.BufferMinutes, ZoneVersionID: open.ZoneVersionID,
		}
		if repository.BaselineUnchanged(current, rec, repository.DefaultBaselineMaxAge) {
			return open.BaselineID, nil
		}
		closedAt := rec.ValidFrom
		for i := range m.baselines {
			if m.baselines[i].BaselineID == open.BaselineID {
				m.baselines[i].ValidTo = &closedAt
			}
		}
	}
	rec.BaselineID = uuid.New().String()
	rec.ValidTo = nil
	m.baselines = append(m.baselines, rec)
	if m.open == nil {
		m.open = make(map[baselineContext]domain.BaselineRecord)
	}
	m.open[key] = rec
	return rec.BaselineID, nil
}

func (m *mockWriter) WriteRecalculatedBaselines(_ context.Context, cameraID string, recalcNow time.Time, recs []domain.BaselineRecord) error {
	if m.recalcErr != nil {
		return m.recalcErr
	}
	if cameraID == "" {
		cameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	recalcNow = recalcNow.UTC()
	if m.open == nil {
		m.open = make(map[baselineContext]domain.BaselineRecord)
	}
	for i := range m.baselines {
		b := &m.baselines[i]
		if b.CameraID != cameraID {
			continue
		}
		if len(recs) == 0 && b.CalculationVersion == "demo-stub-v1" {
			continue
		}
		if b.ValidTo == nil || b.ValidTo.After(recalcNow) {
			closedAt := recalcNow
			b.ValidTo = &closedAt
			var oldZvID string
			if b.ZoneVersionID != nil {
				oldZvID = *b.ZoneVersionID
			}
			key := baselineContext{b.CameraID, b.ChannelID, oldZvID, b.ObjectType, b.MetricName, b.EventTypeID, b.Weekday, b.TimeSlot}
			delete(m.open, key)
		}
	}
	for _, rec := range recs {
		if rec.CameraID == "" {
			rec.CameraID = cameraID
		}
		if rec.EventTypeID <= 0 {
			rec.EventTypeID = 1
		}
		if rec.Timezone == "" {
			rec.Timezone = "Europe/Stockholm"
		}
		if rec.BufferMinutes <= 0 {
			rec.BufferMinutes = 60
		}
		if rec.CalculationVersion == "" {
			rec.CalculationVersion = "v1"
		}
		if rec.BaselineID == "" {
			rec.BaselineID = uuid.New().String()
		}
		if rec.ComputedAt.IsZero() {
			rec.ComputedAt = recalcNow
		}
		if rec.ValidFrom.IsZero() {
			rec.ValidFrom = recalcNow
		}
		rec.ValidTo = nil
		m.baselines = append(m.baselines, rec)
		var zvID string
		if rec.ZoneVersionID != nil {
			zvID = *rec.ZoneVersionID
		}
		key := baselineContext{rec.CameraID, rec.ChannelID, zvID, rec.ObjectType, rec.MetricName, rec.EventTypeID, rec.Weekday, rec.TimeSlot}
		m.open[key] = rec
	}
	return nil
}

func (m *mockWriter) LatestBaseline(_ context.Context, q repository.BaselineLookup) (domain.BaselineRecord, bool, error) {
	m.latestBaselineCount++
	if m.latestErr != nil {
		return domain.BaselineRecord{}, false, m.latestErr
	}
	if q.CameraID == "" {
		q.CameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if q.EventTypeID <= 0 {
		q.EventTypeID = 1
	}
	if q.Timezone == "" {
		q.Timezone = "Europe/Stockholm"
	}
	if q.BufferMinutes <= 0 {
		q.BufferMinutes = 60
	}
	var zvID string
	if q.ZoneVersionID != nil {
		zvID = *q.ZoneVersionID
	}
	key := baselineContext{q.CameraID, q.ChannelID, zvID, q.ObjectType, q.MetricName, q.EventTypeID, q.Weekday, q.TimeSlot}
	if open, ok := m.open[key]; ok {
		if open.ValidTo == nil &&
			open.Timezone == q.Timezone &&
			open.BufferMinutes == q.BufferMinutes &&
			(q.IncludeStubs || open.CalculationVersion != "demo-stub-v1") {
			return open, true, nil
		}
	}
	return domain.BaselineRecord{}, false, nil
}

func (m *mockWriter) ActiveZoneVersions(_ context.Context, cameraID, channelID string, at time.Time) ([]domain.ZoneVersion, error) {
	m.zoneQueryCount++
	if m.activeZoneErr != nil {
		return nil, m.activeZoneErr
	}
	var result []domain.ZoneVersion
	for _, zv := range m.zoneVersions {
		if !zv.ValidFrom.After(at) && (zv.ValidTo == nil || zv.ValidTo.After(at)) {
			result = append(result, zv)
		}
	}
	return result, nil
}

func (m *mockWriter) ZoneVersionsInWindow(_ context.Context, cameraID, channelID string, start, end time.Time) ([]domain.ZoneVersion, error) {
	m.zoneQueryCount++
	if m.activeZoneErr != nil {
		return nil, m.activeZoneErr
	}
	var result []domain.ZoneVersion
	for _, zv := range m.zoneVersions {
		if zv.ValidFrom.Before(end) && (zv.ValidTo == nil || zv.ValidTo.After(start)) {
			result = append(result, zv)
		}
	}
	return result, nil
}

func (m *mockWriter) LastBaselineRecalculation(_ context.Context, cameraID, timezone string, bufferMinutes int16) (time.Time, bool, error) {
	if m.lastRecalcErr != nil {
		return time.Time{}, false, m.lastRecalcErr
	}
	if cameraID == "" {
		cameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if timezone == "" {
		timezone = "Europe/Stockholm"
	}
	if bufferMinutes <= 0 {
		bufferMinutes = 60
	}
	var maxAt time.Time
	var found bool
	for _, b := range m.baselines {
		if b.CameraID == cameraID &&
			b.Timezone == timezone &&
			b.BufferMinutes == bufferMinutes &&
			b.CalculationVersion != "demo-stub-v1" &&
			b.ValidTo == nil {
			if !found || b.ComputedAt.After(maxAt) {
				maxAt = b.ComputedAt
				found = true
			}
		}
	}
	if !found {
		return time.Time{}, false, nil
	}
	return maxAt.UTC(), true, nil
}

func (m *mockWriter) WriteAnomaly(_ context.Context, event domain.EventRecord, anomaly domain.AnomalyRecord) (bool, error) {
	// Same as the events CHECK in migration 000002, which Postgres would reject.
	if event.EndTime != nil && event.EndTime.Before(event.StartTime) {
		return false, fmt.Errorf("event %s ends before it starts", event.EventID)
	}
	event.IsAnomaly = true
	if anomaly.BaselineID != "" && !slices.Contains(event.BaselineIDs, anomaly.BaselineID) {
		event.BaselineIDs = append(event.BaselineIDs, anomaly.BaselineID)
	}
	found := false
	for i, e := range m.events {
		if e.EventID == event.EventID {
			m.events[i].IsAnomaly = true
			for _, b := range event.BaselineIDs {
				if !slices.Contains(m.events[i].BaselineIDs, b) {
					m.events[i].BaselineIDs = append(m.events[i].BaselineIDs, b)
				}
			}
			found = true
			break
		}
	}
	if !found {
		m.events = append(m.events, event)
	}
	for _, a := range m.anomalies {
		if a.AnomalyID == anomaly.AnomalyID || (a.EventID == anomaly.EventID && a.AnomalyType == anomaly.AnomalyType && a.RuleVersion == anomaly.RuleVersion) {
			return false, nil
		}
	}
	m.anomalies = append(m.anomalies, anomaly)
	return true, nil
}

func (m *mockWriter) UpdateSuddenCrowdAnomaly(_ context.Context, update repository.SuddenCrowdUpdate) (repository.SuddenCrowdUpdateResult, error) {
	if update.EventTypeID <= 0 {
		update.EventTypeID = suddenCrowdEventTypeID
	}
	for i := len(m.anomalies) - 1; i >= 0; i-- {
		a := &m.anomalies[i]
		if a.AnomalyType != suddenCrowdAnomalyType || a.ObjectType != update.ObjectType || a.DetectedAt.After(update.WindowEnd) {
			continue
		}
		ev := m.findMatchingSuddenCrowdEvent(a.EventID, update)
		if ev == nil {
			continue
		}
		if a.ObservedValue >= float64(update.PeakDecrease) {
			return repository.SuddenCrowdUpdateResult{Found: true, Updated: false}, nil
		}
		a.ObservedValue = float64(update.PeakDecrease)
		a.Score = update.Score
		a.Explanation = update.Explanation
		if update.ThresholdValue != nil {
			v := *update.ThresholdValue
			a.ThresholdValue = &v
		}
		if update.ThresholdSource != nil {
			a.ThresholdSource = *update.ThresholdSource
		}
		if update.DefaultThreshold != nil {
			v := *update.DefaultThreshold
			a.DefaultThreshold = &v
		} else {
			a.DefaultThreshold = nil
		}
		if update.BaselineID != nil {
			a.BaselineID = *update.BaselineID
		} else {
			a.BaselineID = ""
		}
		a.ScoreMethod = update.ScoreMethod
		a.BaselineP95 = update.BaselineP95
		m.applySuddenCrowdEventUpdate(ev, update)
		return repository.SuddenCrowdUpdateResult{Found: true, Updated: true}, nil
	}
	return repository.SuddenCrowdUpdateResult{}, nil
}

func (m *mockWriter) findMatchingSuddenCrowdEvent(eventID string, u repository.SuddenCrowdUpdate) *domain.EventRecord {
	for j := range m.events {
		ev := &m.events[j]
		if !matchesSuddenCrowdEvent(ev, eventID, u) {
			continue
		}
		end := ev.CreatedAt
		if ev.EndTime != nil {
			end = *ev.EndTime
		}
		if end.Before(u.WindowStart) {
			continue
		}
		return ev
	}
	return nil
}

func matchesSuddenCrowdEvent(ev *domain.EventRecord, eventID string, u repository.SuddenCrowdUpdate) bool {
	return ev.EventID == eventID &&
		ev.EventTypeID == u.EventTypeID &&
		ev.ChannelID == u.ChannelID &&
		ev.ZoneVersionID != nil &&
		*ev.ZoneVersionID == u.ZoneVersionID
}

func (m *mockWriter) applySuddenCrowdEventUpdate(ev *domain.EventRecord, u repository.SuddenCrowdUpdate) {
	if ev.EndTime == nil || u.WindowEnd.After(*ev.EndTime) {
		endCopy := u.WindowEnd
		ev.EndTime = &endCopy
	}
	if ev.Attributes != nil {
		ev.Attributes["count_decrease"] = u.PeakDecrease
		ev.Attributes["highest_count"] = u.HighestCount
		ev.Attributes["latest_count"] = u.LatestCount
		ev.Attributes["window_end"] = u.WindowEnd.Format(time.RFC3339Nano)
	}
	updates := map[string]float64{
		"count_decrease": float64(u.PeakDecrease),
		"highest_count":  float64(u.HighestCount),
		"latest_count":   float64(u.LatestCount),
	}
	for k := range ev.Metrics {
		if v, ok := updates[ev.Metrics[k].Name]; ok {
			ev.Metrics[k].Value = v
		}
	}
}

func (m *mockWriter) WriteEvent(_ context.Context, event domain.EventRecord) error {
	if m.writeEventErr != nil {
		return m.writeEventErr
	}
	if event.EndTime != nil && event.EndTime.Before(event.StartTime) {
		return fmt.Errorf("event %s ends before it starts", event.EventID)
	}
	for i, e := range m.events {
		if e.EventID == event.EventID {
			if event.IsAnomaly {
				m.events[i].IsAnomaly = true
			}
			for _, b := range event.BaselineIDs {
				if !slices.Contains(m.events[i].BaselineIDs, b) {
					m.events[i].BaselineIDs = append(m.events[i].BaselineIDs, b)
				}
			}
			return nil
		}
	}
	m.events = append(m.events, event)
	return nil
}

func (m *mockWriter) Ping(_ context.Context) error {
	m.pings++
	return m.pingErr
}

func (m *mockWriter) Close() {}

// Requirement: U2-05-02 & U2-14-01
// Tracked Human dwell time exceeding P99 triggers a significant dwell time anomaly.
func TestU2_05_02_HumanDwellP99(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	// Create sample track durations for a human: 10 samples from 2s to 20s
	// Plus 1 anomalous sample at 60s
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "h-01", Duration: 3.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-02", Duration: 4.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-03", Duration: 5.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-04", Duration: 6.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-05", Duration: 7.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-06", Duration: 8.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-07", Duration: 9.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-08", Duration: 10.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-09", Duration: 12.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-10", Duration: 15.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-anomaly", Duration: 60.0, Time: obsTime},
		},
	}
	writer := &mockWriter{}
	logger := zap.NewNop()
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, logger)
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	err := proc.Run(context.Background())
	if err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	slotRows := baselinesForSlot(writer, 3, 28)
	if len(slotRows) != 1 {
		t.Fatalf("expected 1 baseline for Wednesday slot 28 (14:20 CEST), got %d", len(slotRows))
	}
	b := slotRows[0]
	if b.ObjectType != "human" {
		t.Errorf("baseline object type = %q; want 'human'", b.ObjectType)
	}
	if b.Statistics.P99 <= 0 {
		t.Errorf("baseline p99 = %v; want > 0", b.Statistics.P99)
	}

	// Verify Anomaly was detected
	if len(writer.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly for 60s human dwell, got %d", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ObservedValue != 60.0 {
		t.Errorf("anomaly observed value = %v; want 60.0", a.ObservedValue)
	}
	if a.AnomalyType != "significant_dwell_time" {
		t.Errorf("anomaly type = %q; want 'significant_dwell_time'", a.AnomalyType)
	}
	want := 0.5 + 0.5*(60-b.Statistics.P99)/(b.Statistics.P99-b.Statistics.P50)
	if math.Abs(a.Score-want) > 1e-9 || want >= 0.75 {
		t.Errorf("anomaly score = %v; want %v (Low), just above the P99 of %v", a.Score, want, b.Statistics.P99)
	}
}

// Requirement: U2-05-04 & U2-14-01 (all classes use P99)
// Tests the P99 threshold using the current track-duration proxy, not zone membership or stationarity.
func TestU2_05_04_VehicleDwellP99(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "car", TrackID: "c-01", Duration: 5.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-02", Duration: 6.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-03", Duration: 8.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-04", Duration: 10.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-05", Duration: 12.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-06", Duration: 15.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-07", Duration: 16.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-08", Duration: 18.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-09", Duration: 19.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-10", Duration: 20.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-long", Duration: 180.0, Time: obsTime},
		},
	}
	writer := &mockWriter{}
	logger := zap.NewNop()
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, logger)
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	err := proc.Run(context.Background())
	if err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly for long vehicle track, got %d", len(writer.anomalies))
	}
	a := writer.anomalies[0]
	if a.ObservedValue != 180.0 {
		t.Errorf("anomaly observed value = %v; want 180.0", a.ObservedValue)
	}
	if a.AnomalyType != "unusual_stationary_vehicle" {
		t.Errorf("anomaly type = %q; want 'unusual_stationary_vehicle'", a.AnomalyType)
	}
}

// Requirement: Walking Skeleton / Cold Start
// When 0 track durations are present, stub baselines are written to prevent empty downstream states.
func TestBaselineStub_ColdStart(t *testing.T) {
	reader := &mockReader{durations: nil}
	writer := &mockWriter{}
	logger := zap.NewNop()
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, true, logger)
	proc.rules = []Rule{DwellRule{}}

	err := proc.Run(context.Background())
	if err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	if len(writer.baselines) != 2 {
		t.Fatalf("expected 2 stub baselines (human, vehicle), got %d", len(writer.baselines))
	}
	for _, b := range writer.baselines {
		if !b.TrainingStart.Before(b.TrainingEnd) {
			t.Errorf("expected TrainingStart (%v) < TrainingEnd (%v)", b.TrainingStart, b.TrainingEnd)
		}
		queryWindow := time.Duration(proc.bufferMinutes) * time.Minute
		if b.TrainingEnd.After(b.ComputedAt.Add(-queryWindow)) {
			t.Errorf("expected TrainingEnd (%v) <= observation window start (%v)", b.TrainingEnd, b.ComputedAt.Add(-queryWindow))
		}
	}
	if len(writer.anomalies) != 0 {
		t.Errorf("expected 0 anomalies on cold start, got %d", len(writer.anomalies))
	}
}

// Review Comment 1:
// Historical context selection: Run() must filter historical samples for the relevant weekday, slot,
// and buffer window, converting timestamps to the configured timezone.
func TestRun_MixedContextObservations(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		loc = time.UTC
	}
	now := time.Date(2026, 10, 13, 10, 35, 0, 0, loc)
	observation := now.Add(-45 * time.Minute)
	currentSlot := TimeSlot(observation)
	currentWeekday := ISOWeekday(observation)

	reader := &mockReader{
		durations: []repository.TrackDuration{{ChannelID: "1", ObjectType: "human", TrackID: "candidate", Duration: 100, Time: observation}},
		history: []repository.TrackDuration{
			// 3 samples in matching context (same weekday, inside buffer window)
			{ChannelID: "1", ObjectType: "human", TrackID: "h-valid-1", Duration: 10.0, Time: observation.AddDate(0, 0, -7)},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-valid-2", Duration: 20.0, Time: observation.AddDate(0, 0, -14)},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-valid-3", Duration: 30.0, Time: observation.AddDate(0, 0, -21)},
			// 1 sample on a DIFFERENT weekday (yesterday)
			{ChannelID: "1", ObjectType: "human", TrackID: "h-other-day", Duration: 999.0, Time: now.AddDate(0, 0, -1)},
			// 1 sample on the same day, but far OUTSIDE the buffer window (e.g. 8 hours earlier)
			{ChannelID: "1", ObjectType: "human", TrackID: "h-out-of-buffer", Duration: 888.0, Time: now.Add(-8 * time.Hour)},
		},
	}
	writer := &mockWriter{}
	logger := zap.NewNop()
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, logger)
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }
	proc.now = func() time.Time { return now }

	err = proc.Run(context.Background())
	if err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	b := findBaselineAtSlot(t, writer, "1", "human", currentWeekday, currentSlot)
	if b.Weekday != currentWeekday {
		t.Errorf("baseline weekday = %d; want %d", b.Weekday, currentWeekday)
	}
	if b.TimeSlot != currentSlot {
		t.Errorf("baseline time_slot = %d; want %d", b.TimeSlot, currentSlot)
	}
	// Historical filtering must include ONLY the 3 valid samples!
	if b.SampleCount != 3 {
		t.Errorf("baseline sample_count = %d; want 3 (mixed context samples must be filtered)", b.SampleCount)
	}
	if b.Statistics.Max != 30.0 {
		t.Errorf("baseline max = %v; want 30.0 (non-context samples of 999.0 and 888.0 leaked into baseline)", b.Statistics.Max)
	}
	if b.Statistics.Avg != 20.0 {
		t.Errorf("baseline avg = %v; want 20.0", b.Statistics.Avg)
	}
}

// Review Comment 2:
// Duplicate anomalies: Define a stable observation identity (deterministic UUID v5) and enforce deduplication.
// Processing the same input twice verifies no duplicate anomaly is stored.
func TestRun_DuplicateDeduplication(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)

	// 1. Verify determinism of StableEventID and StableAnomalyID
	cam := "00000000-0000-0000-0000-0000000000c1"
	eid1 := StableEventID(cam, "1", "track-42", now, 1)
	eid2 := StableEventID(cam, "1", "track-42", now, 1)
	if eid1 != eid2 {
		t.Fatalf("StableEventID not deterministic: %q != %q", eid1, eid2)
	}

	aid1 := StableAnomalyID(eid1, "significant_dwell_time", "v1")
	aid2 := StableAnomalyID(eid1, "significant_dwell_time", "v1")
	if aid1 != aid2 {
		t.Fatalf("StableAnomalyID not deterministic: %q != %q", aid1, aid2)
	}
	if aid1 == StableAnomalyID(eid1, "other_category", "v1") || aid1 == StableAnomalyID(eid1, "significant_dwell_time", "v2") {
		t.Fatal("different categories or rule versions must have distinct identities")
	}

	// 2. Process identical input twice through Run()
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "human", TrackID: "h-01", Duration: 5.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-02", Duration: 10.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "human", TrackID: "h-anomaly", Duration: 100.0, Time: obsTime},
		},
	}
	writer := &mockWriter{}
	logger := zap.NewNop()
	proc := New(reader, writer, cam, "Europe/Stockholm", 60, 4, false, logger)
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	// First pass
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("first Run failed: %v", err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly after first run, got %d", len(writer.anomalies))
	}
	firstAnomalyID := writer.anomalies[0].AnomalyID

	// Second pass with same inputs
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("second Run failed: %v", err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("expected still exactly 1 anomaly after second run (no duplicate), got %d", len(writer.anomalies))
	}
	if writer.anomalies[0].AnomalyID != firstAnomalyID {
		t.Errorf("anomaly ID changed: got %q, want %q", writer.anomalies[0].AnomalyID, firstAnomalyID)
	}
	slotRows := baselinesForSlot(writer, 3, 28)
	if len(slotRows) != 1 {
		t.Fatalf("unchanged baseline must not get a new row per run; got %d rows for slot 28", len(slotRows))
	}
	if writer.anomalies[0].BaselineID != slotRows[0].BaselineID {
		t.Fatal("retry replaced the original alarm evidence")
	}
}

// Review Comment 3:
// Undocumented minimum thresholds removed: Observations above percentiles but below previous arbitrary floors
// (15s for Human, 20s for Vehicle) are now properly flagged.
func TestThreshold_HumanDwell_AboveP99_BelowPreviousFloor(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	// Samples 1s..10s -> P99 is ~9.9s (<= 10s)
	durations := make([]repository.TrackDuration, 10)
	for i := 1; i <= 10; i++ {
		durations[i-1] = repository.TrackDuration{
			ChannelID: "1", ObjectType: "human", TrackID: fmt.Sprintf("h-%02d", i),
			Duration: float64(i), Time: obsTime,
		}
	}
	// Observation of 12.0s exceeds P99 (10.0s), but is below the old arbitrary floor (15s)
	durations = append(durations, repository.TrackDuration{
		ChannelID: "1", ObjectType: "human", TrackID: "h-border",
		Duration: 12.0, Time: obsTime,
	})

	reader := &mockReader{durations: durations}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly for 12s human dwell (above P99 but below previous 15s floor), got %d", len(writer.anomalies))
	}
	if writer.anomalies[0].ObservedValue != 12.0 {
		t.Errorf("observed value = %v; want 12.0", writer.anomalies[0].ObservedValue)
	}
}

func TestThreshold_VehicleDwell_AboveP99_BelowPreviousFloor(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	// Samples 1s..15s -> P99 is ~14.86s (<= 15s)
	durations := make([]repository.TrackDuration, 15)
	for i := 1; i <= 15; i++ {
		durations[i-1] = repository.TrackDuration{
			ChannelID: "1", ObjectType: "car", TrackID: fmt.Sprintf("c-%02d", i),
			Duration: float64(i), Time: obsTime,
		}
	}
	// Observation of 18.0s exceeds P99 (14.86s), but is below the old arbitrary floor (20s)
	durations = append(durations, repository.TrackDuration{
		ChannelID: "1", ObjectType: "car", TrackID: "c-border",
		Duration: 18.0, Time: obsTime,
	})

	reader := &mockReader{durations: durations}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly for 18s vehicle dwell (above P99 but below previous 20s floor), got %d", len(writer.anomalies))
	}
	if writer.anomalies[0].ObservedValue != 18.0 {
		t.Errorf("observed value = %v; want 18.0", writer.anomalies[0].ObservedValue)
	}
}

// Requirement: U2-05-02, U2-05-04, U2-14-15
// Tracks for vehicles and non-human classes strictly between P95 and P99, or equal to P99,
// must NOT trigger dwell anomalies; only durations strictly above P99 do.
func TestGL388_NonHumanDwellRequiresAboveP99(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	histTime := now.AddDate(0, 0, -7).Add(-10 * time.Minute)

	var history []repository.TrackDuration
	for _, class := range []string{"car", "unknown"} {
		for i := 0; i <= 100; i++ {
			history = append(history, repository.TrackDuration{
				ChannelID: "1", ObjectType: class, TrackID: fmt.Sprintf("hist-%s-%d", class, i),
				Duration: float64(i), Time: histTime,
			})
		}
	}

	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "car", TrackID: "car-between-p95-p99", Duration: 97, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "car-at-p99", Duration: 99, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "car-above-p99", Duration: 100, Time: obsTime},
			{ChannelID: "1", ObjectType: "unknown", TrackID: "unk-between-p95-p99", Duration: 97, Time: obsTime},
			{ChannelID: "1", ObjectType: "unknown", TrackID: "unk-at-p99", Duration: 99, Time: obsTime},
			{ChannelID: "1", ObjectType: "unknown", TrackID: "unk-above-p99", Duration: 100, Time: obsTime},
		},
		history: history,
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{DwellRule{}}

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}
	if len(writer.anomalies) != 2 {
		t.Fatalf("anomalies = %+v; want exactly 2 (only car-above-p99 and unk-above-p99)", writer.anomalies)
	}
	wantByType := map[string]string{
		"car":     "unusual_stationary_vehicle",
		"unknown": "unusually_long_duration",
	}
	for _, a := range writer.anomalies {
		if wantType, ok := wantByType[a.ObjectType]; !ok || a.AnomalyType != wantType {
			t.Errorf("unexpected anomaly %+v", a)
		} else {
			delete(wantByType, a.ObjectType)
		}
		if a.ObservedValue != 100 || a.ThresholdValue == nil || *a.ThresholdValue != 99 {
			t.Errorf("anomaly = %+v; want observed=100, threshold=99 (P99)", a)
		}
	}
	if len(wantByType) != 0 {
		t.Errorf("missing expected class anomalies: %v", wantByType)
	}
}

// Review Comment 4:
// Carry actual object class into tracks.object_type and anomalies.object_type,
// and actual P95 into baseline_p95.
func TestPersistedFields_ActualObjectClassAndBaselineP95(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 30, 0, 0, time.UTC)
	obsTime := now.Add(-10 * time.Minute)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "car", TrackID: "c-01", Duration: 10.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-02", Duration: 15.0, Time: obsTime},
			{ChannelID: "1", ObjectType: "car", TrackID: "c-anomaly", Duration: 100.0, Time: obsTime},
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.rules = []Rule{DwellRule{}} // whole-camera track duration is this test's input
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("proc.Run failed: %v", err)
	}

	if len(writer.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly, got %d", len(writer.anomalies))
	}

	a := writer.anomalies[0]
	e := writer.events[0]

	if a.ObjectType != "car" {
		t.Errorf("anomalies.object_type = %q; want 'car' (must be actual object class, not anomaly_type)", a.ObjectType)
	}
	if e.ObjectType != "car" {
		t.Errorf("events.object_type = %q; want 'car'", e.ObjectType)
	}
	if a.BaselineP95 <= 0 {
		t.Errorf("anomalies.baseline_p95 = %v; want > 0 (must carry actual P95)", a.BaselineP95)
	}
	if a.AnomalyType != "unusual_stationary_vehicle" {
		t.Errorf("anomalies.anomaly_type = %q; want 'unusual_stationary_vehicle'", a.AnomalyType)
	}
}
