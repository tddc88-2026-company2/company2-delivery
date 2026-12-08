package processor

import (
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// Requirement: U2-22-01, U2-22-05
// When a zone is redrawn, the new version has its own baselines. A zero baseline stored
// for the old version does not decide a rise inside the new version: with no baseline
// for the new version, nothing is assessed. Before the change, the old version's zero
// baseline still records the anomaly.
func TestU2_22_05_RedrawnZoneUsesOnlyItsOwnBaseline(t *testing.T) {
	const newVersionID = "22222222-2222-2222-2222-2222222222f2"
	changeAt := zoneNow.Add(-30 * time.Minute)
	twoVersions := func(s *zoneScenario) {
		s.writer.zoneVersions = []domain.ZoneVersion{
			{ZoneVersionID: zoneTestVersionID, ZoneID: zoneTestZoneID, VersionNumber: 1,
				ValidFrom: zoneNow.AddDate(0, -1, 0), ValidTo: &changeAt},
			{ZoneVersionID: newVersionID, ZoneID: zoneTestZoneID, VersionNumber: 2, ValidFrom: changeAt},
		}
	}

	t.Run("rise after the redraw, only the old version has a zero baseline", func(t *testing.T) {
		rise := zoneNow.Add(-10 * time.Minute)
		s := newZoneScenario(zoneCount(rise, "Car", 1))
		twoVersions(s)
		s.baseline(zoneTestVersionID, "car", ISOWeekday(rise), TimeSlot(rise), 0)
		s.run(t)
		if got := s.unexpected(); len(got) != 0 {
			t.Errorf("anomalies = %+v; want none without a baseline for the new zone version", got)
		}
	})
	t.Run("control: rise before the redraw uses the old version's zero baseline", func(t *testing.T) {
		rise := zoneNow.Add(-40 * time.Minute)
		s := newZoneScenario(zoneCount(rise, "Car", 1))
		twoVersions(s)
		s.baseline(zoneTestVersionID, "car", ISOWeekday(rise), TimeSlot(rise), 0)
		s.run(t)
		if got := s.unexpected(); len(got) != 1 {
			t.Errorf("anomalies = %d; want 1 in the old zone version", len(got))
		}
	})
}
