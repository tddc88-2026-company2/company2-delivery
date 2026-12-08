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

// A redraw ends the old version at the instant the new one starts, so an
// event at that instant belongs to the new version and one an instant earlier
// to the old one, in whatever order the versions come.
func TestVersionAtARedraw(t *testing.T) {
	redraw := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	start := redraw.Add(-24 * time.Hour)
	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{"at the redraw", redraw, "new"},
		{"just before the redraw", redraw.Add(-time.Nanosecond), "old"},
		{"before the first version", start.Add(-time.Nanosecond), ""},
	}

	oldZone := domain.ZoneVersion{ZoneVersionID: "old", ZoneID: "z", ValidFrom: start, ValidTo: &redraw}
	newZone := domain.ZoneVersion{ZoneVersionID: "new", ZoneID: "z", ValidFrom: redraw}
	otherZone := domain.ZoneVersion{ZoneVersionID: "other", ZoneID: "y", ValidFrom: start}
	for order, zones := range map[string][]domain.ZoneVersion{
		"newest first, as ZoneVersionsInWindow returns them": {otherZone, newZone, oldZone},
		"oldest first": {oldZone, newZone, otherZone},
	} {
		id := func(zv *domain.ZoneVersion) string {
			if zv == nil {
				return ""
			}
			return zv.ZoneVersionID
		}
		proc := New(&mockReader{}, &mockWriter{zoneVersions: zones}, "", "UTC", 60, 4, false, zap.NewNop())
		for _, c := range cases {
			if got := id(zoneVersionAt(zones, "z", c.at)); got != c.want {
				t.Errorf("zoneVersionAt, %s, %s: got version %q; want %q", order, c.name, got, c.want)
			}
			zv, err := proc.zoneVersionByID(context.Background(), "1", start.Add(-time.Hour), redraw.Add(time.Hour), c.at, "z", map[string][]domain.ZoneVersion{})
			if err != nil {
				t.Fatal(err)
			}
			if got := id(zv); got != c.want {
				t.Errorf("zoneVersionByID, %s, %s: got version %q; want %q", order, c.name, got, c.want)
			}
		}
	}

	oldLine := domain.LineVersion{LineVersionID: "old", LineID: "l", ValidFrom: start, ValidTo: &redraw}
	newLine := domain.LineVersion{LineVersionID: "new", LineID: "l", ValidFrom: redraw}
	otherLine := domain.LineVersion{LineVersionID: "other", LineID: "m", ValidFrom: start}
	for order, lines := range map[string][]domain.LineVersion{
		"newest first": {otherLine, newLine, oldLine},
		"oldest first": {oldLine, newLine, otherLine},
	} {
		for _, c := range cases {
			got := ""
			if lv := lineVersionAt(lines, "l", c.at); lv != nil {
				got = lv.LineVersionID
			}
			if got != c.want {
				t.Errorf("lineVersionAt, %s, %s: got version %q; want %q", order, c.name, got, c.want)
			}
		}
	}
}

const redrawnVersionID = "22222222-2222-2222-2222-2222222222f3"

// redrawnZone is the test zone redrawn at redraw: version zoneTestVersionID
// until then and redrawnVersionID from then on, newest first, as
// ZoneVersionsInWindow returns them.
func redrawnZone(redraw time.Time) []domain.ZoneVersion {
	return []domain.ZoneVersion{
		{ZoneVersionID: redrawnVersionID, ZoneID: zoneTestZoneID, VersionNumber: 2, ValidFrom: redraw},
		{ZoneVersionID: zoneTestVersionID, ZoneID: zoneTestZoneID, VersionNumber: 1, ValidFrom: redraw.AddDate(0, -1, 0), ValidTo: &redraw},
	}
}

// The zone count rules record a change just before a redraw in the old zone
// version and a change at the redraw in the new one.
func TestZoneCountRulesUseTheVersionActiveAtARedraw(t *testing.T) {
	redraw := zoneNow.Add(-30 * time.Minute)
	for _, c := range []struct {
		name string
		at   time.Time
		want string
	}{
		{"just before the redraw", redraw.Add(-time.Second), zoneTestVersionID},
		{"at the redraw", redraw, redrawnVersionID},
	} {
		t.Run("unusual zone occupancy, "+c.name, func(t *testing.T) {
			s := newZoneScenario(zoneCount(c.at, "Car", 3))
			s.writer.zoneVersions = redrawnZone(redraw)
			for _, version := range []string{zoneTestVersionID, redrawnVersionID} {
				s.baseline(version, "car", ISOWeekday(c.at), TimeSlot(c.at), 1)
			}
			s.run(t)
			if events, _ := s.occupancy(); len(events) != 1 || events[0].ZoneVersionID == nil || *events[0].ZoneVersionID != c.want {
				t.Errorf("occupancy events = %+v; want one in version %s", events, c.want)
			}
		})
		t.Run("sudden crowd disappearance, "+c.name, func(t *testing.T) {
			writer := &mockWriter{zoneVersions: redrawnZone(redraw)}
			for _, version := range []string{zoneTestVersionID, redrawnVersionID} {
				seedCrowdBaseline(t, writer, c.at, version, "human", 1)
			}
			reader := &mockReader{zoneCounts: []repository.ZoneObjectCount{
				{EventID: "before", ChannelID: "1", ZoneID: zoneTestZoneID, ObjectType: "human", Count: 5, Time: c.at.Add(-10 * time.Second)},
				{EventID: "drop", ChannelID: "1", ZoneID: zoneTestZoneID, ObjectType: "human", Count: 2, Time: c.at},
			}}
			proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
			proc.now = func() time.Time { return zoneNow }
			if err := proc.runSuddenCrowdDisappearance(context.Background(), zoneNow.Add(-time.Hour), zoneNow); err != nil {
				t.Fatal(err)
			}
			if len(writer.events) != 1 || writer.events[0].ZoneVersionID == nil || *writer.events[0].ZoneVersionID != c.want {
				t.Errorf("crowd events = %+v; want one in version %s", writer.events, c.want)
			}
		})
	}
}

// The baseline training of the zone count rules samples the intervals before
// a redraw for the old zone version and those from it for the new one.
func TestZoneCountTrainingUsesTheVersionActiveAtARedraw(t *testing.T) {
	// want checks that every sample of each version is the value it should
	// have, and that each version has samples.
	want := func(t *testing.T, samples map[string][]float64, old, redrawn float64) {
		t.Helper()
		for version, value := range map[string]float64{zoneTestVersionID: old, redrawnVersionID: redrawn} {
			if len(samples[version]) == 0 || slices.ContainsFunc(samples[version], func(v float64) bool { return v != value }) {
				t.Errorf("version %s samples = %v; want only %v", version, samples[version], value)
			}
		}
	}

	t.Run("zone occupancy", func(t *testing.T) {
		trainingStart := zoneNow.Add(-24 * time.Hour)
		redraw := zoneNow.Add(-12 * time.Hour)
		// 2 cars until the redraw, 5 from it.
		s := newZoneScenario(zoneCount(trainingStart.Add(time.Hour), "Car", 2), zoneCount(redraw, "Car", 5))
		s.writer.zoneVersions = redrawnZone(redraw)
		buckets := make(map[baselineKey][]float64)
		if err := s.proc.addZoneOccupancySamples(context.Background(), buckets, make(map[baselineKey]string), trainingStart, zoneNow, false); err != nil {
			t.Fatal(err)
		}
		samples := make(map[string][]float64)
		for k, v := range buckets {
			if k.objectType == "car" {
				samples[k.zoneVersionID] = append(samples[k.zoneVersionID], v...)
			}
		}
		want(t, samples, 2, 5)
	})

	t.Run("sudden crowd disappearance", func(t *testing.T) {
		trainingStart := zoneNow.AddDate(0, 0, -14)
		redraw := trainingStart.AddDate(0, 0, 7)
		// A drop of 4 a day before the redraw, and one of 8 a week later.
		first, second := redraw.Add(-24*time.Hour), redraw.AddDate(0, 0, 6)
		count := func(at time.Time, n int) repository.ZoneObjectCount {
			return repository.ZoneObjectCount{ChannelID: "1", ZoneID: zoneTestZoneID, ObjectType: "human", Count: n, Time: at}
		}
		reader := &mockReader{zoneCounts: []repository.ZoneObjectCount{
			count(first.Add(-10*time.Second), 10), count(first, 6),
			count(second.Add(-10*time.Second), 12), count(second, 4),
		}}
		proc := New(reader, &mockWriter{zoneVersions: redrawnZone(redraw)}, "camera", "UTC", 60, 4, false, zap.NewNop())
		var recs []domain.BaselineRecord
		if err := proc.appendSuddenCrowdDisappearanceBaselines(context.Background(), zoneNow, trainingStart, zoneNow, false, &recs); err != nil {
			t.Fatal(err)
		}
		samples := make(map[string][]float64)
		for _, r := range recs {
			if r.ZoneVersionID != nil {
				samples[*r.ZoneVersionID] = append(samples[*r.ZoneVersionID], r.Statistics.P99)
			}
		}
		want(t, samples, 4, 8)
	})
}
