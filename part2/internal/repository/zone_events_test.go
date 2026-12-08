package repository

import (
	"context"
	"strings"
	"testing"
	"time"
)

const zoneEventsHeader = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string\n" +
	"#group,false,false,false,true,true,true,true,true,false\n" +
	"#default,_result,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,track_id,zone_id,event_id\n"

// Requirement: U2-05-02
// Part 1 writes entered_zone and exited_zone to track_events with the zone as a tag
// (docs/system/influxdb-schema.md 4.13). This test proves that QueryZoneEvents reads
// both event types in one query, sets Entered from each row's event type, keeps the
// zone ID, orders the events by time, and skips events without a zone or track ID.
func TestU2_05_02_QueryZoneEventsReadsEnteredAndExitedZone(t *testing.T) {
	reader, query, calls := eventServer(t, zoneEventsHeader+
		",,0,2026-10-13T10:10:00Z,1,entered_zone,Human,track-1,zone-a,e1\n"+
		",,1,2026-10-13T10:12:00Z,1,entered_zone,Human,track-1,,e2\n"+
		",,2,2026-10-13T10:13:00Z,1,entered_zone,Human,,zone-a,e3\n"+
		",,3,2026-10-13T10:05:00Z,1,exited_zone,Human,track-1,zone-b,e4\n")

	got, err := reader.QueryZoneEvents(context.Background(), eventStop.Add(-time.Hour), eventStop)

	if err != nil {
		t.Fatal(err)
	}
	if *calls != 1 {
		t.Fatalf("queries = %d; want one for both event types", *calls)
	}
	if want := `r.event_type == "entered_zone" or r.event_type == "exited_zone"`; !strings.Contains(*query, want) {
		t.Errorf("Flux query lacks %s: %s", want, *query)
	}
	if len(got) != 2 {
		t.Fatalf("events = %+v; want the two events with zone and track IDs", got)
	}
	if got[0].ZoneID != "zone-b" || got[0].Entered || got[0].TrackID != "track-1" {
		t.Errorf("first event = %+v; want the 10:05 exit from zone-b", got[0])
	}
	if got[1].ZoneID != "zone-a" || !got[1].Entered || got[1].ChannelID != "1" || got[1].ObjectType != "Human" {
		t.Errorf("second event = %+v; want the 10:10 entry into zone-a", got[1])
	}
}

// Events at the same time come out entered before exited, then by channel, track
// and zone, whatever order InfluxDB returns its tables in.
func TestQueryZoneEventsOrdersEventsAtSameTime(t *testing.T) {
	reader, _, _ := eventServer(t, zoneEventsHeader+
		",,0,2026-10-13T10:10:00Z,2,exited_zone,Human,track-1,zone-a,e1\n"+
		",,1,2026-10-13T10:10:00Z,1,exited_zone,Human,track-2,zone-b,e2\n"+
		",,2,2026-10-13T10:10:00Z,1,exited_zone,Human,track-2,zone-a,e3\n"+
		",,3,2026-10-13T10:10:00Z,1,entered_zone,Human,track-1,zone-c,e4\n")

	got, err := reader.QueryZoneEvents(context.Background(), eventStop.Add(-time.Hour), eventStop)

	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		entered                bool
		channel, track, zoneID string
	}{
		{true, "1", "track-1", "zone-c"},
		{false, "1", "track-2", "zone-a"},
		{false, "1", "track-2", "zone-b"},
		{false, "2", "track-1", "zone-a"},
	}
	if len(got) != len(want) {
		t.Fatalf("events = %+v; want %d", got, len(want))
	}
	for i, w := range want {
		if got[i].Entered != w.entered || got[i].ChannelID != w.channel || got[i].TrackID != w.track || got[i].ZoneID != w.zoneID {
			t.Errorf("event %d = %+v; want %+v", i, got[i], w)
		}
	}
}
