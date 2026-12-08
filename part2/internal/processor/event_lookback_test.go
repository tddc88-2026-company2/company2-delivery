package processor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// lookbackNow is the fixed clock of the late-event tests.
var lookbackNow = time.Date(2026, 11, 25, 14, 0, 0, 0, time.UTC)

// lateBagLeft is a bag_left whose timestamp is age before lookbackNow.
func lateBagLeft(camera string, age time.Duration) repository.BagLeft {
	return repository.BagLeft{
		CameraID: camera, ChannelID: "1", ObjectType: "Human", TrackID: "person_503",
		EventID: "e5030000-0000-0000-0000-000000000503",
		X:       0.4, Y: 0.7, Time: lookbackNow.Add(-age),
	}
}

func runLookbackCycle(t *testing.T, reader *mockReader, lookback time.Duration) *mockWriter {
	t.Helper()
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return lookbackNow }
	proc.rules = nil
	proc.SetEventLookback(lookback)
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

// Requirement: U2-03-01
// Test case 02-e of T2-03: a bag_left whose timestamp is two hours in the past gives
// an unattended item anomaly with the event's own timestamp, once EVENT_LOOKBACK
// covers it. With the default one hour it is still outside every cycle, which is the
// documented limit.
func TestU2_03_01_LateBagLeftIsRecordedWithinTheEventLookback(t *testing.T) {
	cases := []struct {
		name      string
		lookback  time.Duration
		age       time.Duration
		anomalies int
	}{
		{"30 min late, default lookback", 0, 30 * time.Minute, 1},
		{"59 min late, default lookback", 0, 59 * time.Minute, 1},
		{"2 h late, default lookback", 0, 2 * time.Hour, 0},
		{"2 h late, 3 h lookback", 3 * time.Hour, 2 * time.Hour, 1},
		{"3 h late, 6 h lookback", 6 * time.Hour, 3 * time.Hour, 1},
		{"7 h late, 6 h lookback", 6 * time.Hour, 7 * time.Hour, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			left := lateBagLeft("", c.age)

			writer := runLookbackCycle(t, &mockReader{lefts: []repository.BagLeft{left}}, c.lookback)

			if len(writer.anomalies) != c.anomalies {
				t.Fatalf("anomalies = %+v; want %d", writer.anomalies, c.anomalies)
			}
			if c.anomalies == 1 {
				a, e := writer.anomalies[0], writer.events[0]
				if a.AnomalyType != "unattended_item" || !a.DetectedAt.Equal(left.Time) || !e.StartTime.Equal(left.Time) {
					t.Fatalf("anomaly = %+v, event start = %v; want unattended_item at the event's own time %v", a, e.StartTime, left.Time)
				}
			}
		})
	}
}

// The configuration checks the range (TestEventLookbackConfiguration); a
// value of zero or less keeps the default lookback of one hour.
func TestEventLookback_NonPositiveKeepsTheDefault(t *testing.T) {
	for _, value := range []time.Duration{-time.Hour, 0} {
		proc := New(&mockReader{}, &mockWriter{}, "camera", "UTC", 60, 4, false, zap.NewNop())

		proc.SetEventLookback(value)

		if got := proc.EventLookback(); got != time.Hour {
			t.Errorf("SetEventLookback(%v): lookback = %v; want the default 1h", value, got)
		}
	}
}

// Requirement: U2-14-16
// The baseline training range ends where the lookback starts, so no event is both
// training and evaluated, also with a longer lookback.
func TestEventLookback_TrainingEndsWhereTheLookbackStarts(t *testing.T) {
	lookback := 3 * time.Hour
	reader := &mockReader{
		durations: []repository.TrackDuration{{ChannelID: "1", ObjectType: "human", TrackID: "new", Duration: 100, Time: lookbackNow.Add(-2 * time.Hour)}},
		history:   []repository.TrackDuration{{ChannelID: "1", ObjectType: "human", Duration: 10, Time: lookbackNow.AddDate(0, 0, -7)}},
	}
	proc := New(reader, &mockWriter{}, "camera", "UTC", 60, 2, false, zap.NewNop())
	proc.now = func() time.Time { return lookbackNow }
	proc.rules = []Rule{DwellRule{}}
	proc.SetEventLookback(lookback)

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	want := [][2]time.Time{{lookbackNow.Add(-lookback), lookbackNow}, {lookbackNow.AddDate(0, -2, 0), lookbackNow.Add(-lookback)}}
	if len(reader.queries) != len(want) || reader.queries[0] != want[0] || reader.queries[1] != want[1] {
		t.Fatalf("queries = %v; want the batch %v and the training range %v", reader.queries, want[0], want[1])
	}
}

// A demo stub baseline records the same training range as a learned one. The test
// proves that its training range also ends where a 3 h lookback starts.
func TestEventLookback_DemoStubTrainingEndsWhereTheLookbackStarts(t *testing.T) {
	lookback := 3 * time.Hour
	writer := &mockWriter{}
	proc := New(&mockReader{}, writer, "camera", "UTC", 60, 2, true, zap.NewNop())
	proc.now = func() time.Time { return lookbackNow }
	proc.rules = []Rule{DwellRule{}}
	proc.SetEventLookback(lookback)

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(writer.baselines) == 0 {
		t.Fatal("no demo stub baselines written")
	}
	for _, b := range writer.baselines {
		if b.CalculationVersion != "demo-stub-v1" || !b.TrainingEnd.Equal(lookbackNow.Add(-lookback)) || !b.TrainingStart.Equal(lookbackNow.AddDate(0, -2, 0)) {
			t.Fatalf("baseline %s %s: version %s, training [%v, %v); want demo-stub-v1 trained [%v, %v)", b.ObjectType, b.MetricName, b.CalculationVersion, b.TrainingStart, b.TrainingEnd, lookbackNow.AddDate(0, -2, 0), lookbackNow.Add(-lookback))
		}
	}
}

// A camera whose clock falls behind by more than the lookback, or whose
// data is delayed, has no data within the lookback. The test proves that Part 2 logs
// one warning when a camera that had data has none, not one per cycle, and warns
// again only after the camera's data came back and stopped once more. The fallback
// camera, which is processed every cycle anyway, is warned about too.
func TestEventLookback_WarnsOnceWhenACameraStopsHavingData(t *testing.T) {
	const tagged = "11111111-2222-3333-4444-555555555555"
	core, logs := observer.New(zap.WarnLevel)
	reader := &mockReader{}
	proc := New(reader, &mockWriter{}, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.New(core))
	proc.rules = nil
	cycle := func(at time.Time, rows ...repository.BagLeft) []string {
		t.Helper()
		logs.TakeAll()
		reader.lefts = rows
		proc.now = func() time.Time { return at }
		if err := proc.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		var warned []string
		for _, entry := range logs.FilterMessageSnippet("no data within the event lookback").All() {
			warned = append(warned, entry.ContextMap()["camera_id"].(string))
		}
		return warned
	}
	withData := func(camera string, at time.Time) repository.BagLeft {
		left := lateBagLeft(camera, 0)
		left.Time = at.Add(-time.Minute)
		return left
	}

	steps := []struct {
		name   string
		at     time.Time
		rows   []repository.BagLeft
		warned int
	}{
		{"both cameras have data", lookbackNow, []repository.BagLeft{withData(tagged, lookbackNow), withData("", lookbackNow)}, 0},
		{"no data from either within the lookback", lookbackNow.Add(2 * time.Hour), nil, 2},
		{"still none: no second warning", lookbackNow.Add(3 * time.Hour), nil, 0},
		{"tagged camera's data is back", lookbackNow.Add(4 * time.Hour), []repository.BagLeft{withData(tagged, lookbackNow.Add(4*time.Hour))}, 0},
		{"and stops again: warned again", lookbackNow.Add(6 * time.Hour), nil, 1},
	}
	for _, s := range steps {
		if warned := cycle(s.at, s.rows...); len(warned) != s.warned {
			t.Fatalf("%s: warnings for %v; want %d", s.name, warned, s.warned)
		}
	}
}

// The warning must also come for a camera that never had data within the
// lookback, such as the bug's own case of a first event two hours late, and after a
// restart, when Part 2 does not know which cameras had data before. The test proves
// that a camera with data only in the day before the lookback is warned about once
// in the first cycle, and that a camera with data within the lookback, or only
// longer ago, is not.
func TestEventLookback_WarnsAboutACameraWithDataOnlyBeforeTheLookback(t *testing.T) {
	const camera = "11111111-2222-3333-4444-555555555555"
	cases := []struct {
		name     string
		lookback time.Duration
		ages     []time.Duration
		warned   int
	}{
		{"first event 2 h late, default lookback", 0, []time.Duration{2 * time.Hour}, 1},
		{"data stopped 3 h before a restart", 0, []time.Duration{3 * time.Hour}, 1},
		{"2 h late within a 3 h lookback", 3 * time.Hour, []time.Duration{2 * time.Hour}, 0},
		{"data within the lookback and before it", 0, []time.Duration{30 * time.Minute, 2 * time.Hour}, 0},
		{"data only more than a day before the lookback", 0, []time.Duration{26 * time.Hour}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			core, logs := observer.New(zap.WarnLevel)
			reader := &mockReader{}
			for _, age := range c.ages {
				reader.lefts = append(reader.lefts, lateBagLeft(camera, age))
			}
			proc := New(reader, &mockWriter{}, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.New(core))
			proc.now = func() time.Time { return lookbackNow }
			proc.rules = nil
			proc.SetEventLookback(c.lookback)

			for cycle, want := range []int{c.warned, 0} {
				if err := proc.Run(context.Background()); err != nil {
					t.Fatal(err)
				}
				warned := logs.TakeAll()
				var count int
				for _, entry := range warned {
					if entry.Message == "camera has no data within the event lookback; events that reach InfluxDB later than the lookback are never evaluated" {
						if entry.ContextMap()["camera_id"] != camera {
							t.Fatalf("cycle %d: warning for %v; want %s", cycle+1, entry.ContextMap()["camera_id"], camera)
						}
						count++
					}
				}
				if count != want {
					t.Fatalf("cycle %d: %d warnings (%+v); want %d", cycle+1, count, warned, want)
				}
			}
		})
	}
}

// The read of the cameras with data before the lookback only serves the
// warning. The test proves that detection goes on in every cycle while it fails,
// that it runs at most once a minute with a short timeout, and that its failure is
// logged once, and again only after a read worked in between.
func TestEventLookback_FailedReadBeforeTheLookbackDoesNotStopDetection(t *testing.T) {
	const camera = "11111111-2222-3333-4444-555555555555"
	core, logs := observer.New(zap.WarnLevel)
	reader := &mockReader{}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.New(core))
	proc.rules = nil
	failed := errors.New("influxdb unavailable")

	steps := []struct {
		name          string
		after         time.Duration
		err           error
		reads, logged int
	}{
		{"first cycle, read fails", 0, failed, 1, 1},
		{"a second later: no read", time.Second, failed, 1, 0},
		{"a minute later, still failing: not logged again", 61 * time.Second, failed, 2, 0},
		{"read works again", 122 * time.Second, nil, 3, 0},
		{"fails again: logged again", 183 * time.Second, failed, 4, 1},
	}
	for i, s := range steps {
		at := lookbackNow.Add(s.after)
		left := lateBagLeft(camera, time.Minute)
		left.Time, left.EventID = at.Add(-time.Minute), fmt.Sprintf("e5030000-0000-0000-0000-%012d", i)
		reader.lefts, reader.cameraIDsErr = []repository.BagLeft{left}, s.err
		proc.now = func() time.Time { return at }

		if err := proc.Run(context.Background()); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}

		if len(writer.anomalies) != i+1 {
			t.Fatalf("%s: %d anomalies; want %d, one per cycle", s.name, len(writer.anomalies), i+1)
		}
		if reader.cameraIDCalls != s.reads {
			t.Fatalf("%s: %d reads; want %d", s.name, reader.cameraIDCalls, s.reads)
		}
		var logged int
		for _, entry := range logs.TakeAll() {
			if strings.HasPrefix(entry.Message, "read cameras with data before the event lookback") {
				logged++
			}
		}
		if logged != s.logged {
			t.Fatalf("%s: %d failure warnings; want %d", s.name, logged, s.logged)
		}
	}
	if reader.cameraIDTimeout <= 0 || reader.cameraIDTimeout > lateDataReadTimeout {
		t.Fatalf("read timeout = %v; want at most %v", reader.cameraIDTimeout, lateDataReadTimeout)
	}
}

// Requirement: U2-13-02
// A late event of a baseline rule goes through the Rule loop, not the boolean rules.
// The test proves that a velocity_of_object two hours late is evaluated against the
// baseline of its own slot once EVENT_LOOKBACK covers it, and not at all with the
// default one hour.
func TestU2_13_02_LateEventIsEvaluatedByTheRuleLoopWithinTheEventLookback(t *testing.T) {
	lateAt := lookbackNow.Add(-2 * time.Hour)
	cases := []struct {
		name              string
		lookback          time.Duration
		events, anomalies int
	}{
		{"default lookback", 0, 0, 0},
		{"3 h lookback", 3 * time.Hour, 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			late := repository.TrackVelocity{ChannelID: "1", ObjectType: "Human", TrackID: "late", Velocity: 50, Time: lateAt}
			// History in the late event's own slot on previous weeks; its P95 is 5.
			reader := &mockReader{velocities: []repository.TrackVelocity{late}, velHistory: historicalSpeeds(lateAt.Add(10*time.Minute), "1", "Human", 1.0)}
			writer := &mockWriter{}
			proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
			proc.now = func() time.Time { return lookbackNow }
			proc.rules = []Rule{FastMovementRule{}}
			proc.SetEventLookback(c.lookback)

			if err := proc.Run(context.Background()); err != nil {
				t.Fatal(err)
			}

			if len(writer.events) != c.events || len(writer.anomalies) != c.anomalies {
				t.Fatalf("events = %+v, anomalies = %+v; want %d and %d", writer.events, writer.anomalies, c.events, c.anomalies)
			}
			if c.anomalies == 1 && (!writer.anomalies[0].DetectedAt.Equal(lateAt) || writer.anomalies[0].AnomalyType != "fast_movement") {
				t.Fatalf("anomaly = %+v; want fast_movement at the event's own time %v", writer.anomalies[0], lateAt)
			}
		})
	}
}
