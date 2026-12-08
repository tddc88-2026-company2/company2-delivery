package processor

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

func stockholm(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// Requirement: U2-12-01
// WHEN a tracked object stays outside its configured normal operating hours, THE
// after-hours dwell SHALL be the time it accumulated outside them. This test proves the
// result in Stockholm local time with the default operating hours 08:00-17:00, also
// across midnight, over two nights, for operating hours that cross midnight, and on the
// night the clocks go back.
func TestU2_12_01_SecondsOutsideOperatingHours(t *testing.T) {
	loc := stockholm(t)
	at := func(day, hour, min int) time.Time { return time.Date(2026, 10, day, hour, min, 0, 0, loc) }
	night := AfterHoursLoiteringRule{Open: 8 * time.Hour, Close: 17 * time.Hour, Loc: loc}
	evening := AfterHoursLoiteringRule{Open: 18 * time.Hour, Close: 2 * time.Hour, Loc: loc}
	for _, tc := range []struct {
		name       string
		rule       AfterHoursLoiteringRule
		start, end time.Time
		want       time.Duration
	}{
		{"open hours only", night, at(13, 9, 0), at(13, 16, 0), 0},
		{"exactly the open day 08-17", night, at(13, 8, 0), at(13, 17, 0), 0},
		{"across closing 16:30-17:30", night, at(13, 16, 30), at(13, 17, 30), 30 * time.Minute},
		{"across opening 07:00-09:00", night, at(14, 7, 0), at(14, 9, 0), time.Hour},
		{"past midnight 23:00-01:00", night, at(13, 23, 0), at(14, 1, 0), 2 * time.Hour},
		{"two nights", night, at(12, 16, 0), at(14, 9, 0), 30 * time.Hour},
		{"operating hours crossing midnight 18-02", evening, at(13, 17, 0), at(14, 3, 0), 2 * time.Hour},
		{"night the clocks go back", night, at(24, 16, 0), at(25, 9, 0), 16 * time.Hour},
		{"zero length", night, at(13, 23, 0), at(13, 23, 0), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rule.afterHours(tc.start, tc.end); got != tc.want {
				t.Errorf("afterHours(%s, %s) = %s; want %s", tc.start, tc.end, got, tc.want)
			}
		})
	}
	if got := night.hours(); got != "08:00-17:00" {
		t.Errorf("hours() = %q; want 08:00-17:00", got)
	}
}

// Requirement: U2-12-01
// THE after-hours check SHALL check every zone a track visited, and only zones.
// This test proves one observation per visited zone valued by its single visit with the
// most time outside the operating hours (visits are not added up), none for the whole
// camera, that a track entirely inside the operating hours gives nothing, and that a
// camera without zones gives nothing.
func TestU2_12_01_ObservationsOnlyForZones(t *testing.T) {
	loc := stockholm(t)
	start := time.Date(2026, 11, 17, 16, 40, 0, 0, loc)
	end := start.Add(70 * time.Minute)
	at := func(min int) time.Time { return start.Add(time.Duration(min) * time.Minute) }
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "walker", Duration: 4200, Time: end},
			{ChannelID: "1", ObjectType: "Car", TrackID: "daytime", Duration: 600, Time: time.Date(2026, 11, 17, 16, 30, 0, 0, loc)},
		},
		zoneEvents: []repository.ZoneEvent{
			zoneEvent("walker", testZoneA, true, at(10)),  // 16:50
			zoneEvent("walker", testZoneA, false, at(30)), // 17:10
			zoneEvent("walker", testZoneB, true, at(30)),
			zoneEvent("walker", testZoneB, false, at(50)), // 17:30
			zoneEvent("walker", testZoneA, true, at(50)),
		},
	}
	rule := AfterHoursLoiteringRule{Open: 8 * time.Hour, Close: 17 * time.Hour, Loc: loc}

	obs, err := rule.Observations(context.Background(), reader, end.Add(-2*time.Hour), end.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Observation{}
	for _, o := range obs {
		if o.TrackID != "walker" {
			t.Fatalf("observation for %s = %+v; a track inside the operating hours must give none", o.TrackID, o)
		}
		got[o.ZoneID] = o
	}
	if len(obs) != 2 {
		t.Fatalf("observations = %+v; want zone A and zone B, none for the whole camera", obs)
	}
	// Zone A's visits give 600 s (17:00-17:10) and 1200 s (17:30-17:50), so the second
	// one counts; zone B 17:10-17:30.
	for zone, want := range map[string]float64{testZoneA: 1200, testZoneB: 1200} {
		if o := got[zone]; o.Value != want || !o.Time.Equal(end) {
			t.Errorf("zone %q observation = %+v; want %v s ending %s", zone, o, want, end)
		}
	}
	if zoneA := rule.EventAttributes(got[testZoneA]); zoneA["zone_dwell_seconds"] != 1200.0 || zoneA["operating_hours"] != "08:00-17:00" || zoneA["after_hours_dwell_seconds"] != 1200.0 || zoneA["zone"] != nil {
		t.Errorf("zone A attributes = %+v; want zone_dwell_seconds and after_hours_dwell_seconds 1200 (the counted visit), operating_hours 08:00-17:00, and no zone marker", zoneA)
	}

	noZones := &mockReader{durations: reader.durations}
	if obs, err := rule.Observations(context.Background(), noZones, end.Add(-2*time.Hour), end.Add(time.Minute)); err != nil || len(obs) != 0 {
		t.Fatalf("camera without zones: observations = %+v, err = %v; want none", obs, err)
	}
}

// Requirement: U2-12-01
// THE after-hours loitering rule SHALL use its own baseline of historical after-hours
// dwell times and P95 for every class. This test proves its identity, threshold and event
// type, that the metric names the operating hours it was measured with, and that
// SetOperatingHours registers it once with the processor's time zone.
func TestU2_12_01_RuleUsesOwnMetricP95AndSetOperatingHoursRegistersIt(t *testing.T) {
	r := AfterHoursLoiteringRule{Open: 8 * time.Hour, Close: 17 * time.Hour}
	if r.Name() != "after_hours_loitering" || r.MetricName() != "after_hours_dwell_duration_08:00-17:00" || r.Unit() != "seconds" {
		t.Fatalf("identity = %s/%s/%s; want after_hours_loitering/after_hours_dwell_duration_08:00-17:00/seconds", r.Name(), r.MetricName(), r.Unit())
	}
	stats := domain.BaselineStatistics{P95: 600, P99: 900}
	for _, class := range []string{"human", "car", "unknown"} {
		if th, typ, ok := r.ThresholdFor(class, stats); !ok || th != 600 || typ != "after_hours_loitering" {
			t.Errorf("ThresholdFor(%s) = %v %s %v; want 600 after_hours_loitering", class, th, typ, ok)
		}
		if r.EventTypeID(class) != afterHoursLoiteringEventTypeID {
			t.Errorf("EventTypeID(%s) = %d; want %d", class, r.EventTypeID(class), afterHoursLoiteringEventTypeID)
		}
	}

	proc := New(&mockReader{}, &mockWriter{}, "camera-x", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	count := func() (n int, last AfterHoursLoiteringRule) {
		for _, rule := range proc.rules {
			if ah, ok := rule.(AfterHoursLoiteringRule); ok {
				n, last = n+1, ah
			}
		}
		return n, last
	}
	if n, _ := count(); n != 0 {
		t.Fatalf("New registered %d after-hours rules; want none before SetOperatingHours", n)
	}
	proc.SetOperatingHours(8*time.Hour, 17*time.Hour)
	proc.SetOperatingHours(7*time.Hour, 22*time.Hour)
	if n, ah := count(); n != 1 || ah.Open != 7*time.Hour || ah.Close != 22*time.Hour || ah.Loc != proc.loc {
		t.Fatalf("after SetOperatingHours: %d rules, last %+v; want one with 07:00-22:00 in the processor's location", n, ah)
	}
}

// Requirement: U2-12-01
// WHEN the dwell time accumulated outside the operating hours exceeds P95 of historical
// after-hours dwell times, THE system SHALL record an "after-hours loitering" anomaly with
// camera ID, timestamp, zone, track ID, dwell time and the percentile threshold. This
// test runs the processor end to end: history trains the zone A after-hours baseline,
// and a new track in zone A above its P95 gets one anomaly, for zone A only.
func TestU2_12_01_RecordsAfterHoursLoiteringAboveP95(t *testing.T) {
	loc := stockholm(t)
	now := time.Date(2026, 11, 17, 23, 30, 0, 0, loc)
	trackEnd := time.Date(2026, 11, 17, 23, 0, 0, 0, loc)
	var history []repository.TrackDuration
	var events []repository.ZoneEvent
	for week, minutes := range []int{10, 15, 20} {
		end := trackEnd.AddDate(0, 0, -7*(week+1))
		id := "past-" + string(rune('a'+week))
		history = append(history, repository.TrackDuration{ChannelID: "1", ObjectType: "Human", TrackID: id, Duration: float64(minutes * 60), Time: end})
		events = append(events, zoneEvent(id, testZoneA, true, end.Add(-time.Duration(minutes)*time.Minute)))
	}
	reader := &mockReader{
		history:    history,
		durations:  []repository.TrackDuration{{ChannelID: "1", ObjectType: "Human", TrackID: "night-loiterer", Duration: 3600, Time: trackEnd}},
		zoneEvents: append(events, zoneEvent("night-loiterer", testZoneA, true, trackEnd.Add(-60*time.Minute))),
	}
	writer := &mockWriter{zoneVersions: testZoneVersions(now.AddDate(0, -2, 0))}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = nil
	proc.SetOperatingHours(8*time.Hour, 17*time.Hour)

	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want one, for zone A", writer.anomalies)
	}
	eventIDs := map[string]bool{}
	for _, a := range writer.anomalies {
		baseline := findBaselineByID(t, writer, a.BaselineID)
		if baseline.MetricName != "after_hours_dwell_duration_08:00-17:00" || baseline.EventTypeID != afterHoursLoiteringEventTypeID {
			t.Fatalf("baseline = %+v; want an after_hours_dwell_duration_08:00-17:00 baseline", baseline)
		}
		// Past tracks: 600, 900 and 1200 s, all after 17:00, in zone A.
		if baseline.SampleCount != 3 || baseline.Statistics.Max != 1200 {
			t.Errorf("baseline samples = %d, max = %v; want 3 samples with max 1200", baseline.SampleCount, baseline.Statistics.Max)
		}
		if a.AnomalyType != "after_hours_loitering" || a.ObservedValue != 3600 || a.ThresholdValue == nil || *a.ThresholdValue != baseline.Statistics.P95 {
			t.Errorf("anomaly = %+v; want after_hours_loitering, 3600 s above P95 %v", a, baseline.Statistics.P95)
		}
		if !strings.Contains(a.Explanation, "after hours") || !strings.Contains(a.Explanation, "p95") {
			t.Errorf("explanation = %q; want it to name after hours and p95", a.Explanation)
		}
		eventIDs[a.EventID] = true
	}
	var zoned int
	for _, e := range writer.events {
		if !eventIDs[e.EventID] {
			continue
		}
		if e.CameraID != proc.cameraID || e.TrackID != "night-loiterer" || e.EventTypeID != afterHoursLoiteringEventTypeID || !e.EndTime.Equal(trackEnd) || e.Attributes["after_hours_dwell_seconds"] != 3600.0 {
			t.Errorf("event = %+v; want camera, track night-loiterer, type %d, end %s, 3600 s", e, afterHoursLoiteringEventTypeID, trackEnd)
		}
		if e.ZoneVersionID != nil && *e.ZoneVersionID == testZoneAVersion && e.Attributes["zone_id"] == testZoneA {
			zoned++
		}
	}
	if zoned != 1 {
		t.Errorf("events for zone A = %d; want one", zoned)
	}
}

// Requirement: U2-12-01, U2-14-18, U2-14-20
// A baseline learned with other operating hours is not a baseline of after-hours dwell
// under the configured hours, so it is not a matching baseline. This test proves that
// after OPERATING_HOURS changes, the 08:00-17:00 baselines are no longer used, nothing is
// recalculated before the 14-day schedule, and so no after-hours anomaly is recorded.
func TestU2_12_01_ChangedOperatingHoursInvalidateBaselinesUntilRecalculation(t *testing.T) {
	loc := stockholm(t)
	now := time.Date(2026, 11, 17, 23, 30, 0, 0, loc)
	trackEnd := time.Date(2026, 11, 17, 23, 0, 0, 0, loc)
	var history []repository.TrackDuration
	for week, minutes := range []int{10, 15, 20} {
		history = append(history, repository.TrackDuration{ChannelID: "1", ObjectType: "Human", TrackID: "past-" + string(rune('a'+week)), Duration: float64(minutes * 60), Time: trackEnd.AddDate(0, 0, -7*(week+1))})
	}
	reader := inZones(history, testZoneA)
	reader.history, reader.durations = history, nil
	writer := &mockWriter{zoneVersions: testZoneVersions(now.AddDate(0, -2, 0))}
	run := func(open, closeAt time.Duration, at time.Time, durations []repository.TrackDuration) {
		reader.durations = durations
		reader.zoneEvents = append(reader.zoneEvents, inZones(durations, testZoneA).zoneEvents...)
		proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, false, zap.NewNop())
		proc.now = func() time.Time { return at }
		proc.rules = nil
		proc.SetOperatingHours(open, closeAt)
		if err := proc.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	run(8*time.Hour, 17*time.Hour, now, nil)
	trained := len(writer.baselines)
	if trained == 0 {
		t.Fatal("no after-hours baselines trained with 08:00-17:00")
	}

	later := now.Add(time.Hour)
	run(9*time.Hour, 18*time.Hour, later, []repository.TrackDuration{{ChannelID: "1", ObjectType: "Human", TrackID: "night-loiterer", Duration: 3600, Time: later.Add(-10 * time.Minute)}})
	if len(writer.anomalies) != 0 {
		t.Errorf("anomalies = %+v; want none until the baselines are recalculated for 09:00-18:00", writer.anomalies)
	}
	if len(writer.baselines) != trained {
		t.Errorf("baselines = %d; want %d (no recalculation before the 14-day schedule)", len(writer.baselines), trained)
	}
}

func findBaselineByID(t *testing.T, w *mockWriter, id string) domain.BaselineRecord {
	t.Helper()
	for _, b := range w.baselines {
		if b.BaselineID == id {
			return b
		}
	}
	t.Fatalf("baseline %s not found", id)
	return domain.BaselineRecord{}
}

// Requirement: U2-05-02, U2-05-03, U2-12-01
// A stay in a zone is split by the operating hours: dwell (loitering, significant
// dwell time) measures only its time inside them, after-hours loitering only its time
// outside them, so the same second is never judged by both, and a part with no time
// gives no observation. This test takes both rules as SetOperatingHours registers them
// and proves the split for stays inside, outside and across the hours, at the exact
// opening and closing times, over two days, for hours that cross midnight and for two
// stays on one track; without hours, dwell counts the whole stay.
func TestU2_05_02_U2_05_03_U2_12_01_StaySplitByOperatingHours(t *testing.T) {
	rules := func(open, closeAt time.Duration) (ZoneDwellRule, AfterHoursLoiteringRule) {
		proc := New(&mockReader{}, &mockWriter{}, "camera-x", "Europe/Stockholm", 60, 4, false, zap.NewNop())
		proc.SetOperatingHours(open, closeAt)
		var dwell ZoneDwellRule
		var afterHours AfterHoursLoiteringRule
		for _, r := range proc.rules {
			switch r := r.(type) {
			case ZoneDwellRule:
				dwell = r
			case AfterHoursLoiteringRule:
				afterHours = r
			}
		}
		if dwell.Hours == nil || *dwell.Hours != afterHours {
			t.Fatalf("zone dwell hours = %+v; want the after-hours rule's %+v", dwell.Hours, afterHours)
		}
		return dwell, afterHours
	}
	dwell, afterHours := rules(8*time.Hour, 17*time.Hour)
	eveningDwell, eveningAfter := rules(18*time.Hour, 2*time.Hour)

	loc := stockholm(t)
	at := func(day, hour, min int) time.Time { return time.Date(2026, 11, day, hour, min, 0, 0, loc) }
	stay := func(from, to time.Time) *mockReader {
		return inZones([]repository.TrackDuration{afterHoursTrack("t", "Human", to.Sub(from).Seconds(), to)}, testZoneA)
	}
	const h = 3600
	for _, tc := range []struct {
		name            string
		dwell           Rule
		afterHours      Rule // nil: no after-hours rule
		reader          *mockReader
		inside, outside float64 // seconds; 0 is no observation
	}{
		{"across closing 16:00-18:00", dwell, afterHours, stay(at(17, 16, 0), at(17, 18, 0)), 1 * h, 1 * h},
		{"across opening 07:00-09:00", dwell, afterHours, stay(at(17, 7, 0), at(17, 9, 0)), 1 * h, 1 * h},
		{"across both 07:00-18:00", dwell, afterHours, stay(at(17, 7, 0), at(17, 18, 0)), 9 * h, 2 * h},
		{"inside 10:00-12:00", dwell, afterHours, stay(at(17, 10, 0), at(17, 12, 0)), 2 * h, 0},
		{"outside 20:00-22:00", dwell, afterHours, stay(at(17, 20, 0), at(17, 22, 0)), 0, 2 * h},
		{"exactly the open day 08:00-17:00", dwell, afterHours, stay(at(17, 8, 0), at(17, 17, 0)), 9 * h, 0},
		{"from closing 17:00-18:00", dwell, afterHours, stay(at(17, 17, 0), at(17, 18, 0)), 0, 1 * h},
		{"until opening 06:00-08:00", dwell, afterHours, stay(at(17, 6, 0), at(17, 8, 0)), 0, 2 * h},
		{"two days 16:00-09:00", dwell, afterHours, stay(at(17, 16, 0), at(18, 9, 0)), 2 * h, 15 * h},
		{"hours 18:00-02:00, stay 17:00-03:00", eveningDwell, eveningAfter, stay(at(17, 17, 0), at(18, 3, 0)), 8 * h, 2 * h},
		{"two stays 16:00-16:30 and 17:30-18:00", dwell, afterHours, &mockReader{
			durations: []repository.TrackDuration{afterHoursTrack("t", "Human", 2*h, at(17, 18, 0))},
			zoneEvents: []repository.ZoneEvent{
				zoneEvent("t", testZoneA, true, at(17, 16, 0)),
				zoneEvent("t", testZoneA, false, at(17, 16, 30)),
				zoneEvent("t", testZoneA, true, at(17, 17, 30)),
			},
		}, h / 2, h / 2},
		{"no operating hours 16:00-18:00", ZoneDwellRule{}, nil, stay(at(17, 16, 0), at(17, 18, 0)), 2 * h, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end := tc.reader.durations[0].Time
			checks := []struct {
				rule Rule
				want float64
			}{{tc.dwell, tc.inside}}
			if tc.afterHours != nil {
				checks = append(checks, struct {
					rule Rule
					want float64
				}{tc.afterHours, tc.outside})
			}
			for _, c := range checks {
				obs, err := c.rule.Observations(context.Background(), tc.reader, end.Add(-time.Hour), end.Add(time.Minute))
				if err != nil {
					t.Fatal(err)
				}
				if c.want == 0 && len(obs) != 0 || c.want != 0 && (len(obs) != 1 || obs[0].Value != c.want) {
					t.Errorf("%s observations = %+v; want %v s (0: none)", c.rule.Name(), obs, c.want)
				}
			}
		})
	}
}
