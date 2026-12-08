package processor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// rateWriter is a mockWriter that also returns a camera's boolean events.
type rateWriter struct {
	*mockWriter
	history repository.BooleanEventHistory
	asked   [2]time.Time
}

func (w *rateWriter) BooleanEventHistory(_ context.Context, _ string, start, end time.Time) (repository.BooleanEventHistory, error) {
	w.asked = [2]time.Time{start, end}
	var h repository.BooleanEventHistory
	h.FirstEvent = w.history.FirstEvent
	for _, e := range w.history.Events {
		if !e.Time.Before(start) && e.Time.Before(end) {
			h.Events = append(h.Events, e)
		}
	}
	return h, nil
}

var rateLoc = func() *time.Location {
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		panic(err)
	}
	return loc
}()

// rateNow is Thursday 2026-11-19 12:00 Stockholm time.
var rateNow = time.Date(2026, 11, 19, 12, 0, 0, 0, rateLoc)

// wednesdays returns an event at the clock time on each of the n Wednesdays
// before rateNow, newest first.
func wednesdays(n int, hour, minute int, e repository.BooleanEvent) []repository.BooleanEvent {
	var events []repository.BooleanEvent
	for i := 0; i < n; i++ {
		day := time.Date(2026, 11, 18, hour, minute, 0, 0, rateLoc).AddDate(0, 0, -7*i)
		e.Time = day.UTC()
		events = append(events, e)
	}
	return events
}

func rateProcessor(history repository.BooleanEventHistory, demo bool, zones ...domain.ZoneVersion) (*Processor, *rateWriter) {
	writer := &rateWriter{mockWriter: &mockWriter{zoneVersions: zones}, history: history}
	proc := New(&mockReader{}, writer, "00000000-0000-0000-0000-0000000000c1", "Europe/Stockholm", 60, 4, demo, zap.NewNop())
	return proc, writer
}

func rateBaselines(t *testing.T, proc *Processor) []domain.BaselineRecord {
	t.Helper()
	var recs []domain.BaselineRecord
	now := rateNow.UTC()
	if err := proc.appendBooleanRateBaselines(context.Background(), now, now.AddDate(0, -proc.trainingMonths, 0), &recs); err != nil {
		t.Fatal(err)
	}
	return recs
}

func findRate(t *testing.T, recs []domain.BaselineRecord, eventType int16, zoneVersion string, weekday, slot int16) domain.BaselineRecord {
	t.Helper()
	for _, r := range recs {
		zv := ""
		if r.ZoneVersionID != nil {
			zv = *r.ZoneVersionID
		}
		if r.EventTypeID == eventType && zv == zoneVersion && r.Weekday == weekday && r.TimeSlot == slot {
			return r
		}
	}
	t.Fatalf("no rate baseline for type %d zone %q weekday %d slot %d", eventType, zoneVersion, weekday, slot)
	return domain.BaselineRecord{}
}

var longHistory = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

// Requirement: U2-18-07, U2-18-03
// A bag is left at 10:05 on each of the last 20 Wednesdays. The Wednesday 10:00
// baseline uses only the 16 newest of them, so E[X] = 16 events / 80 half hours.
func TestU2_18_07_RateIsEventsPerHalfHourObserved(t *testing.T) {
	bag := repository.BooleanEvent{ChannelID: "1", EventTypeID: leftBehindEventTypeID}
	proc, _ := rateProcessor(repository.BooleanEventHistory{FirstEvent: longHistory, Events: wednesdays(20, 10, 5, bag)}, false)

	rec := findRate(t, rateBaselines(t, proc), leftBehindEventTypeID, "", 3, 20)

	if rec.Statistics.Avg != 0.2 {
		t.Errorf("E[X] = %v; want 16/80 = 0.2", rec.Statistics.Avg)
	}
	if *rec.Statistics.EventCount != 16 || *rec.Statistics.ValidHalfHours != 80 || rec.SampleCount != 16 {
		t.Errorf("counted %d events in %d half hours; want 16 in 80", *rec.Statistics.EventCount, *rec.Statistics.ValidHalfHours)
	}
	if rec.MetricName != booleanRateMetric || rec.Unit != booleanRateUnit || rec.ObjectType != "bag" ||
		rec.CalculationVersion != rateCalculationVersion || rec.DefaultThreshold != nil {
		t.Errorf("baseline = %+v; want a bag occurrence rate without a default threshold", rec)
	}
	// Thursday has no bags.
	if thursday := findRate(t, rateBaselines(t, proc), leftBehindEventTypeID, "", 4, 20); thursday.Statistics.Avg != 0 {
		t.Errorf("Thursday E[X] = %v; want 0", thursday.Statistics.Avg)
	}
}

// Requirement: U2-18-04
// The window runs from one hour before the slot to one hour after it: the start
// is included, the end is not.
func TestU2_18_04_WindowIsTheSlotPlusAnHourOnEachSide(t *testing.T) {
	bag := repository.BooleanEvent{ChannelID: "1", EventTypeID: leftBehindEventTypeID}
	var events []repository.BooleanEvent
	events = append(events, wednesdays(1, 9, 0, bag)...)   // window start: counted
	events = append(events, wednesdays(1, 11, 29, bag)...) // last minute: counted
	events = append(events, wednesdays(1, 11, 30, bag)...) // window end: not counted
	events = append(events, wednesdays(1, 8, 59, bag)...)  // before the window
	proc, _ := rateProcessor(repository.BooleanEventHistory{FirstEvent: longHistory, Events: events}, false)

	rec := findRate(t, rateBaselines(t, proc), leftBehindEventTypeID, "", 3, 20)

	if *rec.Statistics.EventCount != 2 {
		t.Errorf("counted %d events in Wednesday 09:00-11:30; want 2", *rec.Statistics.EventCount)
	}
}

// Requirement: U2-18-03
// With one training month, only the Wednesdays within it count: from
// Thursday 19 November, those of 21 October to 18 November.
func TestU2_18_03_OnlyTheTrainingMonthsCount(t *testing.T) {
	bag := repository.BooleanEvent{ChannelID: "1", EventTypeID: leftBehindEventTypeID}
	proc, writer := rateProcessor(repository.BooleanEventHistory{FirstEvent: longHistory, Events: wednesdays(10, 10, 5, bag)}, false)
	proc.trainingMonths = 1

	rec := findRate(t, rateBaselines(t, proc), leftBehindEventTypeID, "", 3, 20)

	if *rec.Statistics.ValidHalfHours != 25 || *rec.Statistics.EventCount != 5 {
		t.Errorf("counted %d events in %d half hours; want the 5 Wednesdays of the last month: 5 in 25",
			*rec.Statistics.EventCount, *rec.Statistics.ValidHalfHours)
	}
	if !writer.asked[1].Equal(rateNow.UTC()) {
		t.Errorf("history asked up to %v; want up to the recalculation", writer.asked[1])
	}
}

// Requirement: U2-18-02
// Without a month of history no rate baseline is written, unless demo stubs
// are on, and then it is marked as a demo.
func TestU2_18_02_ARateNeedsAMonthOfHistory(t *testing.T) {
	bag := repository.BooleanEvent{ChannelID: "1", EventTypeID: leftBehindEventTypeID}
	recent := repository.BooleanEventHistory{
		FirstEvent: rateNow.AddDate(0, 0, -20).UTC(),
		Events:     wednesdays(2, 10, 5, bag),
	}

	proc, _ := rateProcessor(recent, false)
	if recs := rateBaselines(t, proc); len(recs) != 0 {
		t.Errorf("wrote %d rate baselines with 20 days of history; want none", len(recs))
	}

	demo, _ := rateProcessor(recent, true)
	rec := findRate(t, rateBaselines(t, demo), leftBehindEventTypeID, "", 3, 20)
	// The history starts on 30 October, so 4, 11 and 18 November count.
	if rec.CalculationVersion != rateDemoCalculationVersion || *rec.Statistics.ValidHalfHours != 15 {
		t.Errorf("demo baseline = %s with %d half hours; want %s from the 3 Wednesdays since the history started",
			rec.CalculationVersion, *rec.Statistics.ValidHalfHours, rateDemoCalculationVersion)
	}
}

// Requirement: U2-18-01, U2-18-05
// Every boolean event type that happened gets its own baselines for each zone
// active now and outside zones, for every weekday and slot. A zone counts its
// events in all its versions; outside zones counts only those outside.
func TestU2_18_01_ABaselinePerEventTypeZoneWeekdayAndSlot(t *testing.T) {
	zone := domain.ZoneVersion{ZoneVersionID: "zv-2", ZoneID: "zone-1", ValidFrom: longHistory}
	var events []repository.BooleanEvent
	events = append(events, wednesdays(4, 10, 5, repository.BooleanEvent{ChannelID: "1", EventTypeID: leftBehindEventTypeID, ZoneID: "zone-1"})...)
	events = append(events, wednesdays(2, 10, 10, repository.BooleanEvent{ChannelID: "1", EventTypeID: leftBehindEventTypeID})...)
	events = append(events, wednesdays(1, 10, 15, repository.BooleanEvent{ChannelID: "1", EventTypeID: bagPickedUpEventTypeID})...)
	proc, _ := rateProcessor(repository.BooleanEventHistory{FirstEvent: longHistory, Events: events}, false, zone)

	recs := rateBaselines(t, proc)

	// 2 event types x (outside + 1 zone) x 7 weekdays x 48 slots.
	if len(recs) != 2*2*7*48 {
		t.Errorf("wrote %d rate baselines; want %d", len(recs), 2*2*7*48)
	}
	inZone := findRate(t, recs, leftBehindEventTypeID, "zv-2", 3, 20)
	outside := findRate(t, recs, leftBehindEventTypeID, "", 3, 20)
	pickups := findRate(t, recs, bagPickedUpEventTypeID, "", 3, 20)
	if *inZone.Statistics.EventCount != 4 || *outside.Statistics.EventCount != 2 || *pickups.Statistics.EventCount != 1 {
		t.Errorf("counts in zone %d, outside %d, pickups %d; want 4, 2 and 1",
			*inZone.Statistics.EventCount, *outside.Statistics.EventCount, *pickups.Statistics.EventCount)
	}
	if inZone.ZoneVersionID == nil || *inZone.ZoneVersionID != "zv-2" {
		t.Errorf("zone baseline names %v; want the zone's active version zv-2", inZone.ZoneVersionID)
	}
}

// Requirement: U2-18-12
// The rate baselines are written with the other baselines in the 14-day
// recalculation.
func TestU2_18_12_RatesAreRecalculatedWithTheOtherBaselines(t *testing.T) {
	bag := repository.BooleanEvent{ChannelID: "1", EventTypeID: leftBehindEventTypeID}
	proc, writer := rateProcessor(repository.BooleanEventHistory{FirstEvent: longHistory, Events: wednesdays(3, 10, 5, bag)}, false)

	if err := proc.recalculateBaselinesAt(context.Background(), rateNow); err != nil {
		t.Fatal(err)
	}

	rates := 0
	for _, b := range writer.baselines {
		if b.MetricName == booleanRateMetric && b.ValidTo == nil {
			rates++
		}
	}
	if rates != 7*48 {
		t.Errorf("open rate baselines after recalculation = %d; want %d", rates, 7*48)
	}
}

// A writer without boolean events, such as an older fake, gets no rates.
func TestRateBaselinesNeedABooleanEventReader(t *testing.T) {
	proc := New(&mockReader{}, &mockWriter{}, "camera", "UTC", 60, 4, false, zap.NewNop())
	var recs []domain.BaselineRecord
	if err := proc.appendBooleanRateBaselines(context.Background(), rateNow, rateNow.AddDate(0, -4, 0), &recs); err != nil || len(recs) != 0 {
		t.Errorf("got %d baselines, %v; want none", len(recs), err)
	}
}

// Requirement: U2-18-07
// A rate baseline stores E[X] as avg and its counts, without percentiles
// (as agreed for T2-18); other baselines are stored as before.
func TestU2_18_07_RateStatisticsAreStoredWithoutPercentiles(t *testing.T) {
	count, halfHours := int64(16), int64(80)
	rate, err := json.Marshal(domain.BaselineStatistics{Avg: 0.2, EventCount: &count, ValidHalfHours: &halfHours})
	if err != nil {
		t.Fatal(err)
	}
	if string(rate) != `{"avg":0.2,"event_count":16,"valid_half_hours":80}` {
		t.Errorf("rate statistics = %s", rate)
	}
	other, err := json.Marshal(domain.BaselineStatistics{Avg: 7.5, P95: 20, P99: 35})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"p95":20`, `"p99":35`, `"p50":0`} {
		if !strings.Contains(string(other), want) {
			t.Errorf("duration statistics %s lack %s", other, want)
		}
	}
	var back domain.BaselineStatistics
	if err := json.Unmarshal(rate, &back); err != nil || back.Avg != 0.2 || *back.ValidHalfHours != 80 {
		t.Errorf("read back %+v, %v", back, err)
	}
}

// On the night the clocks go back, local midnight plus 20 half hours is 09:00,
// not 10:00. The window still follows the clock: Sunday 25 October 2026, 10:00.
func TestU2_18_04_WindowFollowsTheClockWhenTheClocksChange(t *testing.T) {
	now := time.Date(2026, 10, 26, 12, 0, 0, 0, rateLoc)
	windows := rateWindows(now.UTC(), longHistory, rateLoc, 7, 20)
	if len(windows) == 0 {
		t.Fatal("no windows")
	}
	want := time.Date(2026, 10, 25, 9, 0, 0, 0, rateLoc)
	if !windows[0].start.Equal(want) {
		t.Errorf("window start = %v; want 09:00, an hour before 10:00 local time", windows[0].start.In(rateLoc))
	}
}

// A rate baseline of posture change names the class its anomalies name, so a
// user's rule made from it matches Part 2's lookup.
func TestBooleanObjectTypeFollowsTheAnomalies(t *testing.T) {
	cases := map[string]string{"left_behind": "bag", "posture_change": "human", "zone_cross": "unknown"}
	ids := map[string]int16{"left_behind": leftBehindEventTypeID, "posture_change": 17, "zone_cross": 5}
	for code, want := range cases {
		if got := booleanObjectType(ids[code], code, "Human"); got != want {
			t.Errorf("%s: %q; want %q", code, got, want)
		}
	}
}

// Requirement: U2-29-02
// Line crossings stored for Head tracks before T2-29 give no occurrence-rate
// baseline; the Human ones still do.
func TestU2_29_02_RateBaselinesSkipHead(t *testing.T) {
	human := repository.BooleanEvent{ChannelID: "1", EventTypeID: lineCrossedEventTypeID, Code: "line_crossed", ObjectType: "human"}
	head := human
	head.ObjectType = "head"
	events := append(wednesdays(20, 10, 5, human), wednesdays(20, 10, 5, head)...)
	proc, _ := rateProcessor(repository.BooleanEventHistory{FirstEvent: longHistory, Events: events}, false)

	classes := map[string]bool{}
	for _, r := range rateBaselines(t, proc) {
		classes[r.ObjectType] = true
	}

	if !classes["human"] || classes["head"] {
		t.Errorf("rate baseline classes = %v; want human and no head", classes)
	}
}
