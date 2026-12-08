package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	testZoneA        = "00000000-0000-0000-0000-00000000aa01"
	testZoneAVersion = "00000000-0000-0000-0000-00000000aa02"
	testZoneB        = "00000000-0000-0000-0000-00000000bb01"
	testZoneBVersion = "00000000-0000-0000-0000-00000000bb02"
)

// totalOf sums intervals, to check zoneIntervals' bookkeeping per zone.
func totalOf(intervals []timeInterval) time.Duration {
	var total time.Duration
	for _, iv := range intervals {
		total += iv.End.Sub(iv.Start)
	}
	return total
}

func zoneEvent(track, zone string, entered bool, at time.Time) repository.ZoneEvent {
	return repository.ZoneEvent{ChannelID: "1", ObjectType: "Human", TrackID: track, ZoneID: zone, Entered: entered, Time: at}
}

func testZoneVersions(validFrom time.Time) []domain.ZoneVersion {
	return []domain.ZoneVersion{
		{ZoneVersionID: testZoneAVersion, ZoneID: testZoneA, VersionNumber: 1, ValidFrom: validFrom},
		{ZoneVersionID: testZoneBVersion, ZoneID: testZoneB, VersionNumber: 1, ValidFrom: validFrom},
	}
}

// Requirement: U2-05-02
// T2-05 defines dwell time as time within the same configured camera zone, and
// movement does not stop it. This test proves that a track's zone events become one
// list of intervals per zone: each visit is kept, a track that ends inside a zone (no
// exited_zone) is closed at its end, an exit without a recorded entry counts from the
// track's start, and overlapping zones keep separate clocks.
func TestU2_05_02_ZoneIntervalsKeepEachVisitAndCloseAtTrackEnd(t *testing.T) {
	start := time.Date(2026, 11, 17, 21, 40, 0, 0, time.UTC)
	end := start.Add(70 * time.Minute)
	at := func(min int) time.Time { return start.Add(time.Duration(min) * time.Minute) }

	cases := []struct {
		name   string
		events []repository.ZoneEvent
		want   map[string]time.Duration
	}{
		{
			name: "back and forth between two zones, ends inside A",
			events: []repository.ZoneEvent{
				zoneEvent("t", testZoneA, true, at(10)),
				zoneEvent("t", testZoneA, false, at(30)),
				zoneEvent("t", testZoneB, true, at(30)),
				zoneEvent("t", testZoneB, false, at(50)),
				zoneEvent("t", testZoneA, true, at(50)),
			},
			want: map[string]time.Duration{testZoneA: 40 * time.Minute, testZoneB: 20 * time.Minute},
		},
		{
			name:   "starts inside a zone",
			events: []repository.ZoneEvent{zoneEvent("t", testZoneA, true, start), zoneEvent("t", testZoneA, false, at(5))},
			want:   map[string]time.Duration{testZoneA: 5 * time.Minute},
		},
		{
			name:   "exit without an entry counts from the track start",
			events: []repository.ZoneEvent{zoneEvent("t", testZoneA, false, at(15))},
			want:   map[string]time.Duration{testZoneA: 15 * time.Minute},
		},
		{
			name: "an exit after a closed visit adds nothing",
			events: []repository.ZoneEvent{
				zoneEvent("t", testZoneA, true, at(10)),
				zoneEvent("t", testZoneA, false, at(20)),
				zoneEvent("t", testZoneA, false, at(21)),
			},
			want: map[string]time.Duration{testZoneA: 10 * time.Minute},
		},
		{
			name: "overlapping zones each get their own time",
			events: []repository.ZoneEvent{
				zoneEvent("t", testZoneA, true, at(10)),
				zoneEvent("t", testZoneB, true, at(10)),
				zoneEvent("t", testZoneB, false, at(20)),
			},
			want: map[string]time.Duration{testZoneA: 60 * time.Minute, testZoneB: 10 * time.Minute},
		},
		{
			name:   "unsorted events are ordered by time",
			events: []repository.ZoneEvent{zoneEvent("t", testZoneA, false, at(40)), zoneEvent("t", testZoneA, true, at(10))},
			want:   map[string]time.Duration{testZoneA: 30 * time.Minute},
		},
		{
			name:   "no zone events",
			events: nil,
			want:   map[string]time.Duration{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := zoneIntervals(tc.events, start, end)
			if len(got) != len(tc.want) {
				t.Fatalf("zones = %+v; want %+v", got, tc.want)
			}
			for zone, want := range tc.want {
				if total := totalOf(got[zone]); total != want {
					t.Errorf("zone %s total = %s; want %s (intervals %+v)", zone, total, want, got[zone])
				}
			}
		})
	}
}

// Requirement: U2-05-02, U2-05-04
// WHEN a track has visited configured zones, THE dwell measurement SHALL be the time
// within each zone. This test proves that ZoneDwellRule gives one observation per
// visited zone valued by its longest visit, and that a track or camera without zone
// events gets no zone observation.
func TestU2_05_02_ZoneDwellObservationsOnePerVisitedZone(t *testing.T) {
	end := time.Date(2026, 11, 17, 22, 50, 0, 0, time.UTC)
	start := end.Add(-70 * time.Minute)
	at := func(min int) time.Time { return start.Add(time.Duration(min) * time.Minute) }
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "walker", Duration: 4200, Time: end},
			{ChannelID: "1", ObjectType: "Car", TrackID: "no-zones", Duration: 600, Time: end},
		},
		zoneEvents: []repository.ZoneEvent{
			zoneEvent("walker", testZoneA, true, at(10)),
			zoneEvent("walker", testZoneA, false, at(30)),
			zoneEvent("walker", testZoneB, true, at(30)),
			zoneEvent("walker", testZoneB, false, at(50)),
			zoneEvent("walker", testZoneA, true, at(50)),
		},
	}
	window := [2]time.Time{end.Add(-time.Hour), end.Add(time.Minute)}

	zoned, err := ZoneDwellRule{}.Observations(context.Background(), reader, window[0], window[1])
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Observation{}
	for _, o := range zoned {
		got[o.ZoneID] = o
	}
	if len(zoned) != 2 {
		t.Fatalf("ZoneDwellRule observations = %+v; want one for zone A and one for zone B", zoned)
	}
	if a := got[testZoneA]; a.Value != 1200 || a.TrackID != "walker" || !a.Time.Equal(end) || !a.Start.Equal(at(10)) {
		t.Errorf("zone A observation = %+v; want 1200 s (two visits of 1200 s, not added up) starting %s, at track end %s", a, at(10), end)
	}
	if b := got[testZoneB]; b.Value != 1200 {
		t.Errorf("zone B observation value = %v; want 1200", b.Value)
	}
	if attrs := (ZoneDwellRule{}).EventAttributes(got[testZoneA]); attrs["zone_visits"] != 2 || attrs["zone_dwell_seconds"] != 1200.0 || attrs["track_duration"] != 4200.0 {
		t.Errorf("zone A attributes = %+v; want zone_visits 2, zone_dwell_seconds 1200, track_duration 4200", attrs)
	}

	noZones := &mockReader{durations: reader.durations}
	if obs, err := (ZoneDwellRule{}).Observations(context.Background(), noZones, window[0], window[1]); err != nil || len(obs) != 0 {
		t.Fatalf("camera without zone events: observations = %+v, err = %v; want none", obs, err)
	}
}

// Requirement: U2-05-02
// Axis uses a track ID again after the track has ended, so one channel's zone events
// for a track ID can belong to several track lifetimes. This test proves that each
// lifetime only counts the zone events between its own start and end: an earlier
// lifetime that ended inside zone A gives the later one no time in A.
func TestU2_05_02_ZoneVisitsKeepReusedTrackIDsApart(t *testing.T) {
	base := time.Date(2026, 11, 17, 21, 0, 0, 0, time.UTC)
	at := func(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }
	reader := &mockReader{zoneEvents: []repository.ZoneEvent{
		zoneEvent("7", testZoneA, true, at(2)), // first lifetime ends inside A, so no exit
		zoneEvent("7", testZoneB, true, at(22)),
		zoneEvent("7", testZoneB, false, at(25)),
	}}
	durations := []repository.TrackDuration{
		{ChannelID: "1", ObjectType: "Human", TrackID: "7", Duration: 600, Time: at(10)},
		{ChannelID: "1", ObjectType: "Human", TrackID: "7", Duration: 600, Time: at(30)},
	}
	visits, err := zoneVisits(context.Background(), reader, durations, at(5), at(31))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]time.Duration{}
	for _, v := range visits {
		got[v.track.Time.Format("15:04")+" "+v.zoneID] = totalOf(v.intervals)
	}
	want := map[string]time.Duration{
		"21:10 " + testZoneA: 8 * time.Minute,
		"21:30 " + testZoneB: 3 * time.Minute,
	}
	if len(got) != len(want) || got["21:10 "+testZoneA] != want["21:10 "+testZoneA] || got["21:30 "+testZoneB] != want["21:30 "+testZoneB] {
		t.Fatalf("visits = %+v; want %+v", got, want)
	}
}

// Requirement: U2-05-02, U2-14-09
// THE system SHALL compare each observation against the baseline of the zone in which
// it occurs. This test proves that the dwell rule family stays separate: zone dwell is
// its own metric, compared with the P99 dwell threshold for every class.
func TestU2_05_02_ZoneDwellRuleUsesDwellThresholdsAndOwnMetric(t *testing.T) {
	r := ZoneDwellRule{}
	if r.Name() != "zone_dwell" || r.MetricName() != "zone_dwell_duration" || r.Unit() != "seconds" {
		t.Fatalf("rule identity = %s/%s/%s; want zone_dwell/zone_dwell_duration/seconds", r.Name(), r.MetricName(), r.Unit())
	}
	if r.EventTypeID("human") != dwellEventTypeID {
		t.Errorf("EventTypeID = %d; want the loitering type %d", r.EventTypeID("human"), dwellEventTypeID)
	}
	stats := domain.BaselineStatistics{P50: 10, P95: 50, P99: 90}
	for _, class := range []string{"human", "car", "unknown"} {
		wantT, wantType, _ := DwellRule{}.ThresholdFor(class, stats)
		gotT, gotType, ok := r.ThresholdFor(class, stats)
		if !ok || gotT != wantT || gotType != wantType || gotT != 90 {
			t.Errorf("ThresholdFor(%s) = %v %s %v; want %v (P99) %s", class, gotT, gotType, ok, wantT, wantType)
		}
	}
}

// Requirement: U2-05-02, U2-05-04, U2-14-15
// Under DEMO_BASELINE_STUBS the dwell cold-start statistics decide when a zone visit is
// flagged. This test proves that every class isVehicleClass accepts, including Bike and
// VehicleOther in any case, gets the vehicle values (P95 120 s, P99 300 s) from both
// DwellRule and ZoneDwellRule, and that other classes keep the human values.
func TestU2_05_04_DwellColdStartGivesEveryVehicleClassVehicleValues(t *testing.T) {
	type limits struct{ Avg, P95, P99 float64 }
	vehicle := limits{Avg: 45, P95: 120, P99: 300}
	human := limits{Avg: 7.5, P95: 20, P99: 35}
	cases := []struct {
		class     string
		isVehicle bool
	}{
		{"vehicle", true}, {"car", true}, {"bus", true}, {"truck", true},
		{"bike", true}, {"vehicleother", true}, {"Bike", true}, {"VehicleOther", true},
		{"human", false}, {"Human", false}, {"animal", false}, {"unknown", false},
	}
	for _, tc := range cases {
		want := human
		if tc.isVehicle {
			want = vehicle
		}
		if got := isVehicleClass(tc.class); got != tc.isVehicle {
			t.Errorf("isVehicleClass(%q) = %v; want %v", tc.class, got, tc.isVehicle)
		}
		for name, rule := range map[string]Rule{"DwellRule": DwellRule{}, "ZoneDwellRule": ZoneDwellRule{}} {
			s := rule.ColdStart(tc.class)
			if got := (limits{Avg: s.Avg, P95: s.P95, P99: s.P99}); got != want {
				t.Errorf("%s.ColdStart(%q) avg/p95/p99 = %+v; want %+v", name, tc.class, got, want)
			}
		}
	}
}

// Requirement: U2-05-07
// WHEN a tracked object is outside all configured camera zones, THE system SHALL NOT
// generate a dwell-time anomaly for that object. This test proves that with the default
// rules an hour outside every zone writes no dwell event or anomaly, even with a
// whole-camera baseline it would exceed, while a long visit in zone A is still flagged.
func TestU2_05_07_NoDwellAnomalyOutsideAllZones(t *testing.T) {
	now := time.Date(2026, 11, 17, 23, 10, 0, 0, time.UTC)
	trackEnd := now.Add(-10 * time.Minute)
	trackStart := trackEnd.Add(-60 * time.Minute)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "outside", Duration: 3600, Time: trackEnd},
			{ChannelID: "1", ObjectType: "Human", TrackID: "inside", Duration: 3600, Time: trackEnd},
		},
		zoneEvents: []repository.ZoneEvent{zoneEvent("inside", testZoneA, true, trackStart.Add(10*time.Minute))},
	}
	writer := &mockWriter{zoneVersions: testZoneVersions(now.AddDate(0, -1, 0))}
	local := trackEnd.In(time.FixedZone("CET", 3600))
	zoneVersion := testZoneAVersion
	for _, b := range []domain.BaselineRecord{
		{ChannelID: "1", ObjectType: "human", EventTypeID: 1, MetricName: "zone_dwell_duration", ZoneVersionID: &zoneVersion},
		// The old whole-camera baseline: 3600 s would be far above its P99.
		{ChannelID: "1", ObjectType: "human", EventTypeID: 1, MetricName: "stationary_duration"},
	} {
		b.Weekday, b.TimeSlot, b.Unit = ISOWeekday(local), TimeSlot(local), "seconds"
		b.Timezone, b.BufferMinutes, b.CalculationVersion = "Europe/Stockholm", 60, "v1"
		b.ComputedAt, b.ValidFrom = now.AddDate(0, 0, -1), now.AddDate(0, 0, -1)
		b.SampleCount = 20
		b.Statistics = domain.BaselineStatistics{P50: 10, P95: 20, P99: 35, Max: 40}
		if _, err := writer.WriteBaseline(context.Background(), b); err != nil {
			t.Fatal(err)
		}
	}
	proc := New(reader, writer, "", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, e := range writer.events {
		if e.EventTypeID == dwellEventTypeID && e.ZoneVersionID == nil {
			t.Errorf("dwell event outside all zones = %+v; want none", e)
		}
	}
	if len(writer.anomalies) != 1 || writer.anomalies[0].ObservedValue != 3000 {
		t.Fatalf("anomalies = %+v; want only the 3000 s visit in zone A", writer.anomalies)
	}
}

// Requirement: U2-14-09
// THE system SHALL compare each observation against the baseline associated with the
// zone in which it occurs. This test proves that zone dwell history trains only the
// baseline of the zone version active at the track's end, never a whole-camera
// zone_dwell baseline, and that a zone unknown to PostgreSQL is skipped.
func TestU2_14_09_ZoneDwellTrainsOnlyItsZoneBaseline(t *testing.T) {
	now := time.Date(2026, 11, 17, 23, 10, 0, 0, time.UTC)
	trackEnd := now.AddDate(0, 0, -7).Add(-20 * time.Minute)
	trackStart := trackEnd.Add(-30 * time.Minute)
	reader := &mockReader{
		history: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "h1", Duration: 1800, Time: trackEnd},
		},
		zoneEvents: []repository.ZoneEvent{
			zoneEvent("h1", testZoneA, true, trackStart.Add(5*time.Minute)),
			zoneEvent("h1", "deleted-zone", true, trackStart.Add(5*time.Minute)),
		},
	}
	writer := &mockWriter{zoneVersions: testZoneVersions(now.AddDate(0, -1, 0))}
	proc := New(reader, writer, "", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{ZoneDwellRule{}}

	if err := proc.RecalculateBaselines(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.baselines) == 0 {
		t.Fatal("no baselines written; want zone A baselines")
	}
	for _, b := range writer.baselines {
		if b.ZoneVersionID == nil || *b.ZoneVersionID != testZoneAVersion {
			t.Fatalf("baseline %+v; want every zone_dwell baseline on zone A's version", b)
		}
		if b.MetricName != "zone_dwell_duration" || b.Statistics.Max != 1500 {
			t.Errorf("baseline metric/max = %s/%v; want zone_dwell_duration/1500", b.MetricName, b.Statistics.Max)
		}
	}
}

// Requirement: U2-05-02, U2-14-09
// WHEN a human's time in a zone exceeds P99 of that zone's baseline, THE system SHALL
// record a dwell anomaly for the zone. This test proves the zone anomaly is written
// against the zone baseline with the zone on the event, and that its event ID never
// collides with a whole-camera dwell event stored for the same track by earlier versions.
func TestU2_05_02_RecordsZoneDwellAnomaly(t *testing.T) {
	now := time.Date(2026, 11, 17, 23, 10, 0, 0, time.UTC)
	trackEnd := now.Add(-10 * time.Minute)
	trackStart := trackEnd.Add(-60 * time.Minute)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{ChannelID: "1", ObjectType: "Human", TrackID: "loiterer", Duration: 3600, Time: trackEnd},
		},
		zoneEvents: []repository.ZoneEvent{zoneEvent("loiterer", testZoneA, true, trackStart.Add(10*time.Minute))},
	}
	writer := &mockWriter{zoneVersions: testZoneVersions(now.AddDate(0, -1, 0))}
	local := trackEnd.In(time.FixedZone("CET", 3600))
	zoneVersion := testZoneAVersion
	b := domain.BaselineRecord{ChannelID: "1", ObjectType: "human", EventTypeID: 1, MetricName: "zone_dwell_duration", ZoneVersionID: &zoneVersion}
	b.Weekday, b.TimeSlot, b.Unit = ISOWeekday(local), TimeSlot(local), "seconds"
	b.Timezone, b.BufferMinutes, b.CalculationVersion = "Europe/Stockholm", 60, "v1"
	b.ComputedAt, b.ValidFrom = now.AddDate(0, 0, -1), now.AddDate(0, 0, -1)
	b.SampleCount = 20
	b.Statistics = domain.BaselineStatistics{P50: 300, P95: 900, P99: 1200, Max: 1500}
	if _, err := writer.WriteBaseline(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	proc := New(reader, writer, "", "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = []Rule{ZoneDwellRule{}}

	if err := proc.EvaluateEvents(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(writer.anomalies) != 1 {
		t.Fatalf("anomalies = %+v; want exactly one, for zone A", writer.anomalies)
	}
	a := writer.anomalies[0]
	if a.ObservedValue != 3000 || a.ThresholdValue == nil || *a.ThresholdValue != 1200 || a.AnomalyType != "significant_dwell_time" {
		t.Errorf("anomaly = %+v; want 3000 s above zone P99 1200 s, type significant_dwell_time", a)
	}
	if len(writer.events) != 1 {
		t.Fatalf("events = %+v; want one zone event", writer.events)
	}
	zoneEvent := writer.events[0]
	if zoneEvent.ZoneVersionID == nil || *zoneEvent.ZoneVersionID != testZoneAVersion || zoneEvent.Attributes["zone_id"] != testZoneA || zoneEvent.EventID != a.EventID {
		t.Errorf("zone event = %+v; want zone A version, zone_id attribute and the anomaly's event", zoneEvent)
	}
	if legacy := StableEventID(proc.cameraID, "1", "loiterer", trackEnd, 1); zoneEvent.EventID == legacy {
		t.Error("zone dwell event has the legacy whole-camera dwell ID; want a separate ID")
	}
}

// Requirement: U2-05-02
// T2-05 defines dwell time as the continuous time within the same configured zone.
// This test proves the case from T2-05 test 02-g: 57.6 s in zone A, 20 s
// outside and 57.6 s more give one observation of 57.6 s, not 115.2 s, so a 100 s
// threshold is not exceeded.
func TestU2_05_02_LeavingAndReturningStartsANewVisit(t *testing.T) {
	end := time.Date(2026, 11, 19, 3, 10, 0, 0, time.UTC)
	start := end.Add(-135200 * time.Millisecond)
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	reader := &mockReader{
		durations: []repository.TrackDuration{{ChannelID: "1", ObjectType: "Human", TrackID: "7", Duration: 135.2, Time: end}},
		zoneEvents: []repository.ZoneEvent{
			zoneEvent("7", testZoneA, true, at(0)),
			zoneEvent("7", testZoneA, false, at(57600)),
			zoneEvent("7", testZoneA, true, at(77600)),
		},
	}

	obs, err := ZoneDwellRule{}.Observations(context.Background(), reader, end.Add(-time.Hour), end.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 1 || obs[0].Value < 57.599 || obs[0].Value > 57.601 || obs[0].Attributes["zone_visits"] != 2 {
		t.Fatalf("observations = %+v; want one of 57.6 s with zone_visits 2", obs)
	}
}
