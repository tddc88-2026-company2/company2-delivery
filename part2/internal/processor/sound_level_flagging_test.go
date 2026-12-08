package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// slotRuleWriter turns flagging off only for one weekday and 30-minute slot,
// as a user's Don't flag for one cell in the Baselines view.
type slotRuleWriter struct {
	*lineWriter
	weekday, slot int16
}

func (w *slotRuleWriter) ThresholdOverride(_ context.Context, q repository.OverrideLookup) (domain.ThresholdOverride, bool, error) {
	w.lookups = append(w.lookups, q)
	if q.Weekday == w.weekday && q.TimeSlot == w.slot {
		return domain.ThresholdOverride{OverrideID: "off", Mode: domain.OverrideIgnore}, true, nil
	}
	return domain.ThresholdOverride{}, false, nil
}

// soundCycle runs one processor cycle at now (Stockholm time) with the writer.
func soundCycle(t *testing.T, reader *mockReader, writer repository.PostgresWriter, now time.Time) {
	t.Helper()
	proc := New(reader, writer, zoneLineTestCamera, "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Requirement: U2-24-01
// Don't flag applies only to the weekday and time it is set for. With flagging off
// for Friday 12:00-12:30 (slot 24), a sound at 12:05 is a normal event and a sound
// at 11:20 the same day (slot 22) is still an anomaly.
func TestU2_24_01_FlaggingOffAppliesOnlyToItsWeekdayAndSlot(t *testing.T) {
	writer := &slotRuleWriter{lineWriter: &lineWriter{ruleWriter: newRuleWriter(nil)}, weekday: 5, slot: 24}
	early, late := fridayAt(t, 11, 20), fridayAt(t, 12, 5)
	reader := &mockReader{soundLevels: []repository.SoundLevel{sound(early, dBA(70), 3), sound(late, dBA(75), 4)}}

	soundCycle(t, reader, writer, fridayAt(t, 12, 15))

	if len(writer.events) != 2 || len(writer.anomalies) != 1 {
		t.Fatalf("%d events, %d anomalies; want 2 events and 1 anomaly", len(writer.events), len(writer.anomalies))
	}
	for _, e := range writer.events {
		wantAnomaly := e.StartTime.Equal(early)
		if e.IsAnomaly != wantAnomaly {
			t.Errorf("sound at %s: anomaly = %v; want %v", e.StartTime.Format("15:04"), e.IsAnomaly, wantAnomaly)
		}
	}
}

// Requirement: U2-24-01
// The weekday and time of a sound are the camera's local time. A sound at 00:10 on
// Saturday in Stockholm (23:10 UTC on Friday) is looked up as Saturday, slot 0.
func TestU2_24_01_WeekdayAndTimeAreLocal(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 21, 0, 10, 0, 0, loc)
	writer := &lineWriter{ruleWriter: newRuleWriter(nil)}
	soundCycle(t, &mockReader{soundLevels: []repository.SoundLevel{sound(at, dBA(70), 3)}}, writer, at.Add(10*time.Minute))

	var found bool
	for _, q := range writer.lookups {
		if q.EventTypeID == soundLevelEventTypeID {
			found = true
			if q.Weekday != 6 || q.TimeSlot != 0 {
				t.Errorf("lookup weekday %d, slot %d; want Saturday (6), slot 0", q.Weekday, q.TimeSlot)
			}
		}
	}
	if !found || len(writer.anomalies) != 1 {
		t.Fatalf("lookups = %+v, anomalies = %d; want one sound lookup and one anomaly", writer.lookups, len(writer.anomalies))
	}
}

// Requirement: U2-24-01
// Flag, the default choice in the Baselines view, records the sound as an anomaly.
func TestU2_24_01_FlagRecordsAnAnomaly(t *testing.T) {
	writer := zoneLineCycle(t, &mockReader{soundLevels: []repository.SoundLevel{
		sound(fridayAt(t, 12, 5), dBA(70), 3),
	}}, &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideFlag})

	if len(writer.anomalies) != 1 || len(writer.events) != 1 || !writer.events[0].IsAnomaly {
		t.Fatalf("%d anomalies, events %+v; want one anomaly", len(writer.anomalies), writer.events)
	}
}
