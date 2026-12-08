package processor

import (
	"context"
	"regexp"
	"strconv"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

const zoneLineTestCamera = "00000000-0000-0000-0000-0000000000c1"

// lineWriter is a ruleWriter that also has the camera's lines.
type lineWriter struct {
	*ruleWriter
	lines []domain.LineVersion
}

func (w *lineWriter) LineVersionsInWindow(_ context.Context, cameraID, channelID string, start, end time.Time) ([]domain.LineVersion, error) {
	return w.lines, nil
}

// zoneLineCycle runs one cycle on Friday 2026-11-20 at 12:15 Stockholm time,
// with zone "zone-a" (version "zv-a" from November) and line "line-1"
// (version "lv-1"), and returns the writer.
func zoneLineCycle(t *testing.T, reader *mockReader, rule *domain.ThresholdOverride) *lineWriter {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	writer := &lineWriter{ruleWriter: newRuleWriter(rule), lines: []domain.LineVersion{
		{LineVersionID: "lv-1", LineID: "line-1", ValidFrom: from},
	}}
	writer.zoneVersions = []domain.ZoneVersion{{
		ZoneVersionID: "zv-a", ZoneID: "zone-a", ValidFrom: from,
		Polygon: []geometry.Position{{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1}},
	}}
	proc := New(reader, writer, zoneLineTestCamera, "Europe/Stockholm", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return time.Date(2026, 11, 20, 12, 15, 0, 0, loc) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return writer
}

func fridayAt(t *testing.T, hour, minute int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	return time.Date(2026, 11, 20, hour, minute, 0, 0, loc)
}

func crossingZoneEvent(at time.Time, entered bool, zone string) repository.ZoneEvent {
	return repository.ZoneEvent{
		ChannelID: "1", ObjectType: "Human", TrackID: "t1", ZoneID: zone,
		Entered: entered, X: 0.4, Y: 0.6, HasPosition: true, Time: at,
	}
}

// Requirement: U2-26-01, U2-26-02, U2-27-01, U2-27-02
// Every zone entry and exit is an anomaly of its own event type, with the zone
// version, the track and its class, the ground point and the source event.
func TestU2_26_01_ZoneEntriesAndExitsAreAnomalies(t *testing.T) {
	enter, leave := fridayAt(t, 12, 5), fridayAt(t, 12, 8)
	writer := zoneLineCycle(t, &mockReader{zoneEvents: []repository.ZoneEvent{
		crossingZoneEvent(enter, true, "zone-a"), crossingZoneEvent(leave, false, "zone-a"),
	}}, nil)

	if len(writer.anomalies) != 2 || len(writer.events) != 2 {
		t.Fatalf("%d anomalies and %d events; want 2 of each", len(writer.anomalies), len(writer.events))
	}
	byType := map[int16]domain.EventRecord{}
	for _, e := range writer.events {
		byType[e.EventTypeID] = e
	}
	for eventType, anomalyType := range map[int16]string{enteredZoneEventTypeID: "entered_zone", exitedZoneEventTypeID: "exited_zone"} {
		e, ok := byType[eventType]
		if !ok {
			t.Fatalf("no event of type %d", eventType)
		}
		if !e.IsAnomaly || e.ZoneVersionID == nil || *e.ZoneVersionID != "zv-a" || e.ObjectType != "human" ||
			e.TrackID != "t1" || e.Attributes["zone_id"] != "zone-a" || e.LineVersionID != nil {
			t.Errorf("%s event = %+v; want an anomaly in zone version zv-a for human track t1", anomalyType, e)
		}
		if pos, _ := e.Attributes["position"].(map[string]any); pos["x"] != 0.4 || pos["y"] != 0.6 {
			t.Errorf("%s position = %v; want the ground point", anomalyType, e.Attributes["position"])
		}
		if len(e.AssociatedTracks) != 1 || e.AssociatedTracks[0].Role != "subject" || e.AssociatedTracks[0].ObjectType != "human" {
			t.Errorf("%s tracks = %+v; want the human as subject", anomalyType, e.AssociatedTracks)
		}
	}
	for _, a := range writer.anomalies {
		if a.Score != 1 || a.BaselineID != "" || a.ObjectType != "human" || (a.AnomalyType != "entered_zone" && a.AnomalyType != "exited_zone") {
			t.Errorf("anomaly = %+v; want a High boolean anomaly without baseline", a)
		}
		if a.EventID != byType[map[string]int16{"entered_zone": enteredZoneEventTypeID, "exited_zone": exitedZoneEventTypeID}[a.AnomalyType]].EventID {
			t.Errorf("anomaly %s is not linked to its source event", a.AnomalyType)
		}
	}
}

// Requirement: U2-27-02
// A zone exit stores the camera, its time, the track, the zone it left (its
// version and zone ID) and the source event the anomaly links to.
func TestU2_27_02_AZoneExitStoresCameraTimeTrackZoneAndEvent(t *testing.T) {
	leave := fridayAt(t, 12, 8)
	writer := zoneLineCycle(t, &mockReader{zoneEvents: []repository.ZoneEvent{
		crossingZoneEvent(leave, false, "zone-a"),
	}}, nil)

	if len(writer.events) != 1 || len(writer.anomalies) != 1 {
		t.Fatalf("%d events and %d anomalies; want 1 of each", len(writer.events), len(writer.anomalies))
	}
	e, a := writer.events[0], writer.anomalies[0]
	if e.EventTypeID != exitedZoneEventTypeID || e.CameraID != zoneLineTestCamera || !e.StartTime.Equal(leave) ||
		e.EndTime == nil || !e.EndTime.Equal(leave) {
		t.Errorf("event = %+v; want a zone exit on the camera at %v", e, leave)
	}
	if e.TrackID != "t1" || e.Attributes["track_id"] != "t1" || len(e.AssociatedTracks) != 1 || e.AssociatedTracks[0].SourceTrackID != "t1" {
		t.Errorf("track = %q, %v, %+v; want track t1", e.TrackID, e.Attributes["track_id"], e.AssociatedTracks)
	}
	if e.ZoneVersionID == nil || *e.ZoneVersionID != "zv-a" || e.Attributes["zone_id"] != "zone-a" || e.Attributes["zone_version_id"] != "zv-a" {
		t.Errorf("zone = %v, %v; want zone-a in version zv-a", e.ZoneVersionID, e.Attributes)
	}
	if a.AnomalyType != "exited_zone" || a.EventID != e.EventID || !a.DetectedAt.Equal(leave) || a.BaselineID != "" {
		t.Errorf("anomaly = %+v; want exited_zone at %v linked to the event", a, leave)
	}
}

// Requirement: U2-26-01
// A rerun over the same window writes the same IDs, and a track entering two
// overlapping zones at once gets one event for each.
func TestU2_26_01_ZoneEventIDsAreStablePerZone(t *testing.T) {
	at := fridayAt(t, 12, 5)
	reader := &mockReader{zoneEvents: []repository.ZoneEvent{crossingZoneEvent(at, true, "zone-a")}}
	first := zoneLineCycle(t, reader, nil)
	second := zoneLineCycle(t, reader, nil)
	if first.events[0].EventID != second.events[0].EventID || first.anomalies[0].AnomalyID != second.anomalies[0].AnomalyID {
		t.Error("a rerun gave the zone entry new IDs")
	}
	proc := New(&mockReader{}, &mockWriter{}, zoneLineTestCamera, "UTC", 60, 4, false, zap.NewNop())
	if proc.placeEventID("1", "t1", at, enteredZoneEventTypeID, "zone-a") == proc.placeEventID("1", "t1", at, enteredZoneEventTypeID, "zone-b") {
		t.Error("two zones entered in the same frame share an event")
	}
}

// Requirement: U2-26-02
// An event for a zone that no longer exists in PostgreSQL has no zone to store,
// so it is skipped.
func TestZoneEventForAnUnknownZoneIsSkipped(t *testing.T) {
	writer := zoneLineCycle(t, &mockReader{zoneEvents: []repository.ZoneEvent{
		crossingZoneEvent(fridayAt(t, 12, 5), true, "zone-gone"),
	}}, nil)
	if len(writer.events) != 0 {
		t.Errorf("events = %+v; want none", writer.events)
	}
}

// Requirement: U3-24-05, U2-27-01
// Don't flag in the Baselines view stores a zone exit as a normal event, and the
// lookup names its zone version, class, weekday and slot.
func TestU2_27_01_DontFlagStoresAZoneExitAsNormal(t *testing.T) {
	writer := zoneLineCycle(t, &mockReader{zoneEvents: []repository.ZoneEvent{
		crossingZoneEvent(fridayAt(t, 12, 8), false, "zone-a"),
	}}, &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore})

	if len(writer.anomalies) != 0 || len(writer.events) != 1 || writer.events[0].IsAnomaly {
		t.Fatalf("%d anomalies, events %+v; want one normal event", len(writer.anomalies), writer.events)
	}
	q := writer.lookups[0]
	if q.EventTypeID != exitedZoneEventTypeID || q.ObjectType != "human" || q.ZoneVersionID == nil ||
		*q.ZoneVersionID != "zv-a" || q.Weekday != 5 || q.TimeSlot != 24 || q.MetricName != booleanRateMetric {
		t.Errorf("lookup = %+v; want zone exit, human, zv-a, Friday slot 24", q)
	}
}

func crossingLine(at time.Time, direction string) repository.LineCrossing {
	return repository.LineCrossing{
		ChannelID: "1", ObjectType: "Car", TrackID: "c1", LineID: "line-1",
		Direction: direction, X: 0.3, Y: 0.7, HasPosition: true, Time: at,
	}
}

// Requirement: U2-28-01, U2-28-02
// Every line crossing is an anomaly with its line version, direction, position,
// the zone it happened in, the track and the source event.
func TestU2_28_01_LineCrossingsAreAnomalies(t *testing.T) {
	writer := zoneLineCycle(t, &mockReader{lineCrossings: []repository.LineCrossing{
		crossingLine(fridayAt(t, 12, 6), "b_to_a"),
	}}, nil)

	if len(writer.anomalies) != 1 || len(writer.events) != 1 {
		t.Fatalf("%d anomalies and %d events; want 1 of each", len(writer.anomalies), len(writer.events))
	}
	e, a := writer.events[0], writer.anomalies[0]
	if e.EventTypeID != lineCrossedEventTypeID || e.LineVersionID == nil || *e.LineVersionID != "lv-1" ||
		e.ZoneVersionID == nil || *e.ZoneVersionID != "zv-a" || e.ObjectType != "car" || e.TrackID != "c1" {
		t.Errorf("event = %+v; want a line crossing on lv-1 inside zv-a by car c1", e)
	}
	if e.Attributes["direction"] != "b_to_a" || e.Attributes["line_id"] != "line-1" {
		t.Errorf("attributes = %v; want the line and direction", e.Attributes)
	}
	if pos, _ := e.Attributes["position"].(map[string]any); pos["x"] != 0.3 || pos["y"] != 0.7 {
		t.Errorf("position = %v; want where the line was crossed", e.Attributes["position"])
	}
	if a.AnomalyType != "line_crossed" || a.Score != 1 || a.EventID != e.EventID || a.ObjectType != "car" {
		t.Errorf("anomaly = %+v; want a High line_crossed anomaly of the event", a)
	}
	if a.Explanation != "Car crossed the line from side B to A." {
		t.Errorf("explanation = %q", a.Explanation)
	}
}

// A crossing of a line that no longer exists, or with a writer that cannot read
// lines, is not stored.
func TestLineCrossingForAnUnknownLineIsSkipped(t *testing.T) {
	c := crossingLine(fridayAt(t, 12, 6), "a_to_b")
	c.LineID = "line-gone"
	writer := zoneLineCycle(t, &mockReader{lineCrossings: []repository.LineCrossing{c}}, nil)
	if len(writer.events) != 0 {
		t.Errorf("events = %+v; want none", writer.events)
	}
}

// Requirement: U2-26-01
// Migration 000024 seeds the three event types with the IDs Part 2 writes, and
// marks them boolean, so the user's Flag or Don't flag applies.
func TestU2_26_01_MigrationSeedsTheZoneAndLineTypes(t *testing.T) {
	up, err := migrations.FS.ReadFile("000024_add_zone_line_event_types_and_metrics.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for id, code := range map[int16]string{enteredZoneEventTypeID: "entered_zone", exitedZoneEventTypeID: "exited_zone", lineCrossedEventTypeID: "line_crossed"} {
		row := regexp.MustCompile(`\(` + strconv.Itoa(int(id)) + `, '` + code + `', '[^']+', '[^']+', 'micro_event', true\)`)
		if !row.Match(up) {
			t.Errorf("migration does not seed %s as boolean type %d", code, id)
		}
		if !perClassBooleanCodes[code] {
			t.Errorf("%s is not counted per object class", code)
		}
	}
}
