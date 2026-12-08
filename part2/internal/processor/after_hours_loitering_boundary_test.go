package processor

import (
	"context"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// afterHoursNow is a Tuesday at 23:30 UTC; the tracks below end at 23:00.
var (
	afterHoursNow = time.Date(2026, 11, 17, 23, 30, 0, 0, time.UTC)
	afterHoursEnd = time.Date(2026, 11, 17, 23, 0, 0, 0, time.UTC)
)

// afterHoursTrack is a track that ends at end after the given number of seconds.
func afterHoursTrack(id, class string, seconds float64, end time.Time) repository.TrackDuration {
	return repository.TrackDuration{ChannelID: "1", ObjectType: class, TrackID: id, Duration: seconds, Time: end}
}

// inZones gives a reader with the tracks, each entering the zones when it starts and
// staying until it ends: after-hours loitering is only measured in zones.
func inZones(tracks []repository.TrackDuration, zones ...string) *mockReader {
	reader := &mockReader{durations: tracks}
	for _, d := range tracks {
		for _, zone := range zones {
			reader.zoneEvents = append(reader.zoneEvents, zoneEvent(d.TrackID, zone, true, trackStartOf(d)))
		}
	}
	return reader
}

// seedAfterHoursBaseline stores an after-hours baseline with the given P95 for the
// slot of end and one zone version.
func seedAfterHoursBaseline(t *testing.T, writer *mockWriter, end time.Time, zoneVerID string, class string, p95 float64) {
	t.Helper()
	rec := domain.BaselineRecord{
		CameraID:           "camera",
		ChannelID:          "1",
		ZoneVersionID:      &zoneVerID,
		ObjectType:         class,
		EventTypeID:        afterHoursLoiteringEventTypeID,
		MetricName:         "after_hours_dwell_duration_08:00-17:00",
		Unit:               "seconds",
		Weekday:            ISOWeekday(end),
		TimeSlot:           TimeSlot(end),
		Timezone:           "UTC",
		BufferMinutes:      60,
		SampleCount:        15,
		Statistics:         domain.BaselineStatistics{Avg: p95 / 2, P50: p95 / 2, P95: p95, P99: p95 * 1.2, Min: 1, Max: p95 * 1.5},
		CalculationVersion: "v1",
		ComputedAt:         afterHoursNow.Add(-time.Hour),
		ValidFrom:          afterHoursNow.AddDate(0, -1, 0),
	}
	if _, err := writer.WriteBaseline(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
}

// afterHoursEvents and afterHoursAnomalies leave out the entered_zone events the
// zone entries also give.
func afterHoursEvents(w *mockWriter) []domain.EventRecord {
	return slices.DeleteFunc(slices.Clone(w.events), func(e domain.EventRecord) bool { return e.EventTypeID != afterHoursLoiteringEventTypeID })
}

func afterHoursAnomalies(w *mockWriter) []domain.AnomalyRecord {
	return slices.DeleteFunc(slices.Clone(w.anomalies), func(a domain.AnomalyRecord) bool { return a.AnomalyType != "after_hours_loitering" })
}

// runAfterHours runs the processor once at now with operating hours 08:00-17:00 and
// the test zones.
func runAfterHours(t *testing.T, reader *mockReader, writer *mockWriter, now time.Time) {
	t.Helper()
	writer.zoneVersions = testZoneVersions(afterHoursNow.AddDate(0, -2, 0))
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	proc.rules = nil
	proc.SetOperatingHours(8*time.Hour, 17*time.Hour)
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

// Requirement: U2-12-01
// The anomaly needs the after-hours dwell to exceed P95. With P95 = 1800 s, a track with
// exactly 1800 s after hours is a normal event, and one with 1801 s is an anomaly that
// stores 1800 as its threshold.
func TestU2_12_01_AtP95IsNormalAboveP95IsAnomaly(t *testing.T) {
	writer := &mockWriter{}
	seedAfterHoursBaseline(t, writer, afterHoursEnd, testZoneAVersion, "human", 1800)
	reader := inZones([]repository.TrackDuration{
		afterHoursTrack("at-p95", "Human", 1800, afterHoursEnd),
		afterHoursTrack("above-p95", "Human", 1801, afterHoursEnd),
	}, testZoneA)

	runAfterHours(t, reader, writer, afterHoursNow)

	if len(afterHoursAnomalies(writer)) != 1 {
		t.Fatalf("anomalies = %+v; want one, for the track above P95", afterHoursAnomalies(writer))
	}
	a := afterHoursAnomalies(writer)[0]
	if a.ObservedValue != 1801 || a.ThresholdValue == nil || *a.ThresholdValue != 1800 {
		t.Errorf("anomaly = %+v; want observed 1801 and threshold 1800", a)
	}
	if len(afterHoursEvents(writer)) != 2 {
		t.Errorf("events = %d; want 2 (one normal, one anomalous)", len(afterHoursEvents(writer)))
	}
}

// Requirement: U2-12-01
// Only the time outside the operating hours counts. A stay in zone A from 09:00 to
// 18:30 lasts 34 200 s, but only 5400 s (17:00-18:30) are after hours. With P95 = 7200 there is
// no anomaly; with P95 = 5000 the anomaly stores 5400 as its dwell time.
func TestU2_12_01_OnlyTimeOutsideOperatingHoursCounts(t *testing.T) {
	end := time.Date(2026, 11, 17, 18, 30, 0, 0, time.UTC)
	now := end.Add(30 * time.Minute)
	for _, tc := range []struct {
		name        string
		p95         float64
		wantAnomaly bool
	}{
		{"P95 above the after-hours part", 7200, false},
		{"P95 below the after-hours part", 5000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer := &mockWriter{}
			seedAfterHoursBaseline(t, writer, end, testZoneAVersion, "human", tc.p95)
			reader := inZones([]repository.TrackDuration{afterHoursTrack("long-day", "Human", 34200, end)}, testZoneA)
			runAfterHours(t, reader, writer, now)
			if got := len(afterHoursAnomalies(writer)) == 1; got != tc.wantAnomaly {
				t.Fatalf("anomalies = %+v; want anomaly: %v", afterHoursAnomalies(writer), tc.wantAnomaly)
			}
			if tc.wantAnomaly && afterHoursAnomalies(writer)[0].ObservedValue != 5400 {
				t.Errorf("observed = %v; want 5400", afterHoursAnomalies(writer)[0].ObservedValue)
			}
		})
	}
}

// Requirement: U2-12-01
// A stay in a zone entirely inside the operating hours gives no after-hours observation,
// however long it is, so there is no event and no anomaly. Operating hours are the same every day: a
// Saturday afternoon is inside them too (not specified, question 2).
func TestU2_12_01_TrackInsideOperatingHoursGivesNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  time.Time
	}{
		{"nine hours on a Tuesday", time.Date(2026, 11, 17, 17, 0, 0, 0, time.UTC)},
		{"four hours on a Saturday", time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writer := &mockWriter{}
			seedAfterHoursBaseline(t, writer, tc.end, testZoneAVersion, "human", 10)
			reader := inZones([]repository.TrackDuration{afterHoursTrack("day", "Human", 4*3600, tc.end)}, testZoneA)
			runAfterHours(t, reader, writer, tc.end.Add(30*time.Minute))
			if len(afterHoursAnomalies(writer)) != 0 || len(afterHoursEvents(writer)) != 0 {
				t.Errorf("events = %d, anomalies = %d; want none inside the operating hours", len(afterHoursEvents(writer)), len(afterHoursAnomalies(writer)))
			}
		})
	}
}

// Requirement: U2-12-01
// Each class is compared with its own P95. A person and a car both stay 1800 s in zone A
// after hours; the person's P95 is 600 s and the car's is 3000 s, so only the person is an anomaly.
func TestU2_12_01_EachClassUsesItsOwnP95(t *testing.T) {
	writer := &mockWriter{}
	seedAfterHoursBaseline(t, writer, afterHoursEnd, testZoneAVersion, "human", 600)
	seedAfterHoursBaseline(t, writer, afterHoursEnd, testZoneAVersion, "car", 3000)
	reader := inZones([]repository.TrackDuration{
		afterHoursTrack("person", "Human", 1800, afterHoursEnd),
		afterHoursTrack("vehicle", "Car", 1800, afterHoursEnd),
	}, testZoneA)

	runAfterHours(t, reader, writer, afterHoursNow)

	if len(afterHoursAnomalies(writer)) != 1 || afterHoursAnomalies(writer)[0].ObjectType != "human" {
		t.Errorf("anomalies = %+v; want one, for the human", afterHoursAnomalies(writer))
	}
}

// Requirement: U2-12-01
// A zone has its own baseline. Zone A has P95 = 600 and zone B, which overlaps it,
// P95 = 7200; a person stays 1800 s in both, so only zone A produces a loitering anomaly.
func TestU2_12_01_ZoneUsesItsOwnBaseline(t *testing.T) {
	writer := &mockWriter{}
	zoneVer := testZoneAVersion
	seedAfterHoursBaseline(t, writer, afterHoursEnd, testZoneBVersion, "human", 7200)
	seedAfterHoursBaseline(t, writer, afterHoursEnd, zoneVer, "human", 600)
	reader := inZones([]repository.TrackDuration{afterHoursTrack("in-zone", "Human", 1800, afterHoursEnd)}, testZoneA, testZoneB)

	runAfterHours(t, reader, writer, afterHoursNow)

	loitering := afterHoursAnomalies(writer)
	if len(loitering) != 1 {
		t.Fatalf("loitering anomalies = %+v; want one, for zone A", loitering)
	}
	anomaly := loitering[0]
	if anomaly.BaselineP95 != 600 {
		t.Errorf("baseline P95 = %v; want 600 for zone A", anomaly.BaselineP95)
	}
	for _, event := range afterHoursEvents(writer) {
		if event.EventID == anomaly.EventID && event.ZoneVersionID != nil && *event.ZoneVersionID == zoneVer {
			return
		}
	}
	t.Errorf("loitering anomaly is not on a zone A event: %+v", afterHoursEvents(writer))
}

// Requirement: U2-12-01
// Without a baseline for the context there is no P95 to exceed, so even a very long
// stay in a zone after hours gives a normal event and no anomaly.
func TestU2_12_01_NoBaselineGivesNoAnomaly(t *testing.T) {
	writer := &mockWriter{}
	reader := inZones([]repository.TrackDuration{afterHoursTrack("loiterer", "Human", 5*3600, afterHoursEnd)}, testZoneA)

	runAfterHours(t, reader, writer, afterHoursNow)

	if len(afterHoursAnomalies(writer)) != 0 {
		t.Errorf("anomalies = %+v; want none without a baseline", afterHoursAnomalies(writer))
	}
	if len(afterHoursEvents(writer)) != 1 {
		t.Errorf("events = %d; want the normal event", len(afterHoursEvents(writer)))
	}
}

// Requirement: U2-12-01
// The processor reruns the last hour every minute. A rerun over the same track adds
// no new event or anomaly.
func TestU2_12_01_RerunAddsNothing(t *testing.T) {
	writer := &mockWriter{}
	seedAfterHoursBaseline(t, writer, afterHoursEnd, testZoneAVersion, "human", 600)
	reader := inZones([]repository.TrackDuration{afterHoursTrack("loiterer", "Human", 1800, afterHoursEnd)}, testZoneA)

	runAfterHours(t, reader, writer, afterHoursNow)
	runAfterHours(t, reader, writer, afterHoursNow.Add(time.Minute))

	if len(afterHoursEvents(writer)) != 1 || len(afterHoursAnomalies(writer)) != 1 {
		t.Errorf("after rerun: events = %d, anomalies = %d; want 1 and 1", len(afterHoursEvents(writer)), len(afterHoursAnomalies(writer)))
	}
}
