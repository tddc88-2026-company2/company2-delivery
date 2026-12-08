package processor

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Occurrence-rate baselines of boolean events (T2-18).
//
// A boolean event, such as a bag left behind, has no value to compare with a
// threshold. Its baseline is how often it usually happens: E[X], the expected
// number of events per half hour, for each boolean event type, camera, channel,
// zone (or outside every zone), weekday and half-hour slot. The dashboard shows
// it beside the user's Flag or Don't flag choice (T3-24). Flagging rare events
// by this rate (U2-18-08 to U2-18-11) is not done here.

const (
	// rateHistoryDays is the most previous same weekdays a rate uses (U2-18-03).
	rateHistoryDays = 16
	// rateWindowPadding is counted on each side of the slot (U2-18-04), so one
	// day gives five half hours.
	rateWindowPadding = time.Hour
	// rateHalfHoursPerDay is the half hours one day's window covers.
	rateHalfHoursPerDay = 5
	// rateCalculationVersion marks a rate baseline; the demo version marks one
	// calculated with less than a month of history (DEMO_BASELINE_STUBS).
	rateCalculationVersion     = "boolean-rate-v1"
	rateDemoCalculationVersion = "boolean-rate-demo-v1"
)

// booleanEventReader reads a camera's stored boolean events. The PostgreSQL
// repository implements it; a writer without it gets no rate baselines.
type booleanEventReader interface {
	BooleanEventHistory(ctx context.Context, cameraID string, start, end time.Time) (repository.BooleanEventHistory, error)
}

// booleanObjectType is the object class a boolean event type's anomalies name,
// so a rate baseline and a user's rule for it name the same class. Bag events
// name the bag, posture change the person and a sound "sound"; zone entries,
// exits and line crossings name the class of the track that caused them
// (trackClass), so their rates and rules are per class. The event type's code covers types
// that have no constant here.
func booleanObjectType(eventType int16, code, trackClass string) string {
	switch {
	case eventType == leftBehindEventTypeID, eventType == handoverEventTypeID, eventType == bagPickedUpEventTypeID:
		return "bag"
	case code == "posture_change", code == "possible_fall":
		return "human"
	case code == soundLevelCode:
		return soundObjectType
	case perClassBooleanCodes[code]:
		return normalizedClass(trackClass)
	default:
		return "unknown"
	}
}

// rateWindow is one day's counting window for a slot.
type rateWindow struct{ start, end time.Time }

// rateWindows returns the windows for weekday and slot: from one hour before
// the slot to one hour after it, on up to the 16 most recent previous days with
// that weekday. A window counts only if it lies between historyStart and now
// (U2-18-03, U2-18-04).
func rateWindows(now, historyStart time.Time, loc *time.Location, weekday, slot int16) []rateWindow {
	local := now.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	var windows []rateWindow
	for len(windows) < rateHistoryDays {
		if ISOWeekday(day) == weekday {
			// The slot's clock time on that day, which is also right on the
			// two days a year the clocks change.
			slotStart := time.Date(day.Year(), day.Month(), day.Day(), int(slot/2), int(slot%2)*30, 0, 0, loc)
			w := rateWindow{
				start: slotStart.Add(-rateWindowPadding),
				end:   slotStart.Add(30*time.Minute + rateWindowPadding),
			}
			if w.start.Before(historyStart) {
				break
			}
			if !w.end.After(now) {
				windows = append(windows, w)
			}
		}
		day = day.AddDate(0, 0, -1)
		if day.Before(historyStart.AddDate(0, 0, -2)) {
			break
		}
	}
	return windows
}

// countIn counts the sorted times in [start, end).
func countIn(times []time.Time, start, end time.Time) int {
	from := sort.Search(len(times), func(i int) bool { return !times[i].Before(start) })
	to := sort.Search(len(times), func(i int) bool { return !times[i].Before(end) })
	return to - from
}

// ratePlace is a channel and a zone of it, or outside every zone (zoneID "").
type ratePlace struct {
	channel, zoneID, zoneVersionID string
}

// appendBooleanRateBaselines adds the occurrence-rate baselines of the
// camera's boolean event types to recs, during the 14-day recalculation
// (U2-18-12). Each event type that happened on a channel in the training window,
// and for zone and line events each object class, gets a baseline for every
// weekday and slot, outside zones and in each zone
// active now; a zone counts the events in all of its versions. E[X] is the
// events counted divided by the half hours observed (U2-18-07). Without a
// month of history nothing is added, unless demo stubs are on (U2-18-02).
// Camera downtime is not subtracted yet (U2-18-06).
// Requirement: U2-18-01, U2-18-02, U2-18-03, U2-18-04, U2-18-05, U2-18-07, U2-18-12
func (p *Processor) appendBooleanRateBaselines(ctx context.Context, recalcNow, trainingStart time.Time, recs *[]domain.BaselineRecord) error {
	reader, ok := p.writer.(booleanEventReader)
	if !ok {
		return nil
	}
	history, err := reader.BooleanEventHistory(ctx, p.cameraID, trainingStart.Add(-rateWindowPadding), recalcNow)
	if err != nil {
		return err
	}
	if len(history.Events) == 0 || history.FirstEvent.IsZero() {
		return nil
	}
	version := rateCalculationVersion
	if history.FirstEvent.After(recalcNow.AddDate(0, -1, 0)) {
		if !p.demoStubs {
			p.logger.Info("less than a month of history; no boolean rate baselines yet",
				zap.String("camera_id", p.cameraID), zap.Time("first_event", history.FirstEvent))
			return nil
		}
		version = rateDemoCalculationVersion
	}
	historyStart := history.FirstEvent
	if historyStart.Before(trainingStart) {
		historyStart = trainingStart
	}

	// The events of each channel, event type, object class and zone, in time
	// order.
	type kind struct {
		event int16
		class string
	}
	type series struct {
		channel string
		kind    kind
		zoneID  string
	}
	times := make(map[series][]time.Time)
	typesOnChannel := make(map[string][]kind)
	for _, e := range history.Events {
		// Events stored for Head tracks before T2-29 stay in the database
		// but are not counted (U2-29-02).
		if isHead(e.ObjectType) {
			continue
		}
		k := kind{e.EventTypeID, booleanObjectType(e.EventTypeID, e.Code, e.ObjectType)}
		s := series{e.ChannelID, k, e.ZoneID}
		times[s] = append(times[s], e.Time)
		if !slices.Contains(typesOnChannel[e.ChannelID], k) {
			typesOnChannel[e.ChannelID] = append(typesOnChannel[e.ChannelID], k)
		}
	}
	for _, ts := range times {
		slices.SortFunc(ts, func(a, b time.Time) int { return a.Compare(b) })
	}

	channels := make([]string, 0, len(typesOnChannel))
	for channel := range typesOnChannel {
		channels = append(channels, channel)
	}
	sort.Strings(channels)

	windows := make(map[[2]int16][]rateWindow, 7*48)
	for weekday := int16(1); weekday <= 7; weekday++ {
		for slot := int16(0); slot < 48; slot++ {
			windows[[2]int16{weekday, slot}] = rateWindows(recalcNow, historyStart, p.loc, weekday, slot)
		}
	}

	for _, channel := range channels {
		zones, err := p.writer.ActiveZoneVersions(ctx, p.cameraID, channel, recalcNow)
		if err != nil {
			return fmt.Errorf("read zones for rate baselines: %w", err)
		}
		places := []ratePlace{{channel: channel}}
		for _, zv := range zones {
			places = append(places, ratePlace{channel: channel, zoneID: zv.ZoneID, zoneVersionID: zv.ZoneVersionID})
		}
		kinds := slices.Clone(typesOnChannel[channel])
		slices.SortFunc(kinds, func(a, b kind) int {
			if a.event != b.event {
				return int(a.event) - int(b.event)
			}
			return strings.Compare(a.class, b.class)
		})
		for _, k := range kinds {
			for _, place := range places {
				events := times[series{channel, k, place.zoneID}]
				for weekday := int16(1); weekday <= 7; weekday++ {
					for slot := int16(0); slot < 48; slot++ {
						if rec, ok := p.rateBaseline(place, k.event, k.class, weekday, slot, events, windows[[2]int16{weekday, slot}], version, recalcNow); ok {
							*recs = append(*recs, rec)
						}
					}
				}
			}
		}
	}
	return nil
}

// rateBaseline is the rate baseline of one context, or false without any
// window to count in.
func (p *Processor) rateBaseline(place ratePlace, eventType int16, objectType string, weekday, slot int16, events []time.Time, windows []rateWindow, version string, now time.Time) (domain.BaselineRecord, bool) {
	if len(windows) == 0 {
		return domain.BaselineRecord{}, false
	}
	count := 0
	for _, w := range windows {
		count += countIn(events, w.start, w.end)
	}
	halfHours := int64(rateHalfHoursPerDay * len(windows))
	eventCount := int64(count)
	var zoneVersionID *string
	if place.zoneVersionID != "" {
		zvID := place.zoneVersionID
		zoneVersionID = &zvID
	}
	return domain.BaselineRecord{
		CameraID:           p.cameraID,
		ChannelID:          place.channel,
		ZoneVersionID:      zoneVersionID,
		ObjectType:         objectType,
		EventTypeID:        eventType,
		MetricName:         booleanRateMetric,
		Unit:               booleanRateUnit,
		Weekday:            weekday,
		TimeSlot:           slot,
		Timezone:           p.timezone,
		BufferMinutes:      int16(rateWindowPadding / time.Minute),
		TrainingStart:      windows[len(windows)-1].start.UTC(),
		TrainingEnd:        windows[0].end.UTC(),
		SampleCount:        eventCount,
		ValidIntervalCount: &halfHours,
		Statistics: domain.BaselineStatistics{
			Avg:            float64(count) / float64(halfHours),
			EventCount:     &eventCount,
			ValidHalfHours: &halfHours,
		},
		CalculationVersion: version,
		ComputedAt:         now,
		ValidFrom:          now,
	}, true
}
