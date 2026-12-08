package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestQueryTrackDurationsChannelIdentity(t *testing.T) {
	for _, channel := range []string{"entrance", "gate-1", "01", "1", ""} {
		t.Run(channel, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/csv")
				_, _ = fmt.Fprintf(w, "#datatype,string,long,dateTime:RFC3339,double,string,string,string\n#group,false,false,false,false,true,true,true\n#default,_result,,,,,,\n,result,table,_time,_value,channel_id,object_type,track_id\n,,0,2026-10-13T10:30:00Z,10,%s,human,track\n", channel)
			}))
			defer server.Close()
			reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
			defer reader.Close()
			stop := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
			records, err := reader.QueryTrackDurations(context.Background(), stop.Add(-time.Hour), stop)
			if channel == "" {
				if err != nil || len(records) != 0 {
					t.Fatalf("expected empty channel row to be skipped, got records=%v err=%v", records, err)
				}
				return
			}
			if err != nil || len(records) != 1 || records[0].ChannelID != channel {
				t.Fatalf("records=%v err=%v", records, err)
			}
		})
	}
}

func TestQueryTrackDurationsSafeFlux(t *testing.T) {
	var query string
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		query = body.Query
		w.Header().Set("Content-Type", "text/csv")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()
	stop := time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)
	start := stop.AddDate(0, -4, 0)
	if _, err := reader.QueryTrackDurations(context.Background(), start, stop); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `from(bucket: "axis_data")`) || !strings.Contains(query, `start: time(v: "2026-06-13T10:35:00Z"), stop: time(v: "2026-10-13T10:35:00Z")`) {
		t.Fatalf("unexpected Flux query: %s", query)
	}
	before := calls
	for _, bucket := range []string{"", `axis_data") |> die(msg: "injected")`, "${malicious}", "axis\n_data", `axis\data`} {
		reader.bucket = bucket
		if _, err := reader.QueryTrackDurations(context.Background(), start, stop); err == nil {
			t.Errorf("accepted unsafe bucket %q", bucket)
		}
	}
	reader.bucket = "axis_data"
	for _, badStart := range []time.Time{{}, stop, stop.Add(time.Hour)} {
		if _, err := reader.QueryTrackDurations(context.Background(), badStart, stop); err == nil {
			t.Errorf("accepted invalid start %s", badStart)
		}
	}
	if calls != before {
		t.Fatal("invalid query reached the database")
	}
}

// The class score query asks for the exact median of the given tracks'
// raw_detections, leaves out IDs that could break the Flux string, and reads
// one median per track and class.
func TestQueryTrackClassScores(t *testing.T) {
	var query string
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		query = body.Query
		w.Header().Set("Content-Type", "text/csv")
		_, _ = fmt.Fprint(w, "#datatype,string,long,string,string,string,double\n#group,false,false,true,true,true,false\n#default,_result,,,,,\n"+
			",result,table,camera_id,class_type,object_track_id,_value\n"+
			",,0,00000000-0000-0000-0000-0000000000c1,Bike,6e2b1c1c-aaaa,0.71\n"+
			",,1,00000000-0000-0000-0000-0000000000c1,Bike,10d1c711-bbbb,0.13\n")
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()
	stop := time.Date(2026, 12, 5, 17, 0, 0, 0, time.UTC)
	got, err := reader.QueryTrackClassScores(context.Background(), stop.Add(-time.Hour), stop,
		[]string{"6e2b1c1c-aaaa", "10d1c711-bbbb", `x"]) |> drop()`})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`r._measurement == "raw_detections"`, `r._field == "class_score"`,
		`(r) => r.object_track_id == "6e2b1c1c-aaaa" or r.object_track_id == "10d1c711-bbbb")`, `median(method: "exact_mean")`} {
		if !strings.Contains(query, want) {
			t.Errorf("query lacks %s:\n%s", want, query)
		}
	}
	if strings.Contains(query, "drop()") {
		t.Errorf("an unsafe track ID reached the query:\n%s", query)
	}
	want := []TrackClassScore{
		{CameraID: "00000000-0000-0000-0000-0000000000c1", TrackID: "6e2b1c1c-aaaa", ObjectType: "Bike", Median: 0.71},
		{CameraID: "00000000-0000-0000-0000-0000000000c1", TrackID: "10d1c711-bbbb", ObjectType: "Bike", Median: 0.13},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scores = %+v; want %+v", got, want)
	}
	before := calls
	if rows, err := reader.QueryTrackClassScores(context.Background(), stop.Add(-time.Hour), stop, []string{`"; die()`}); err != nil || rows != nil || calls != before {
		t.Errorf("only unsafe IDs: rows %v, err %v, queries %d; want no query", rows, err, calls-before)
	}
}

const accelerationCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,double,string\n" +
	"#group,false,false,false,true,true,true,true,false,false\n" +
	"#default,_result,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,track_id,acceleration,event_id\n" +
	",,0,2026-10-13T10:30:00Z,1,acceleration_of_object,Car,track-1,-2.5,e1\n" +
	",,0,2026-10-13T10:31:00Z,1,acceleration_of_object,Car,track-1,3.5,e2\n"

const bagLeftCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,double,string\n" +
	"#group,false,false,false,true,true,true,true,false,false\n" +
	"#default,_result,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,track_id,detachment_position_x,detachment_time\n" +
	",,0,2026-10-13T10:30:00Z,2,bag_left,Human,track-2,0.4,2026-10-13T10:29:00Z\n"

const sharpTurnCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,double,double,double,double,double,double,double\n" +
	"#group,false,false,false,true,true,true,true,false,false,false,false,false,false,false,false\n" +
	"#default,_result,,,,,,,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,track_id,event_id,angular_change,total_angular_change,velocity,initial_velocity,turn_duration,lateral_acceleration,lateral_jerk\n" +
	",,0,2026-10-13T10:30:00Z,1,sharp_turn,Car,track-1,turn-1,35.0,40.0,0.6,0.5,0.5,1.2,2.4\n" +
	",,0,2026-10-13T10:31:00Z,1,sharp_turn,Car,track-1,turn-2,90.0,90.0,0.4,0.4,0.5,1.256,2.513\n"

const zoneObjectCountCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,long,string\n" +
	"#group,false,false,false,true,true,true,true,false,false\n" +
	"#default,_result,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,zone_id,object_count,event_id\n" +
	",,0,2026-10-13T10:30:00Z,1,zone_object_count,Human,zone-1,10,cnt-1\n" +
	",,0,2026-10-13T10:30:15Z,1,zone_object_count,Human,zone-1,2,cnt-2\n"

var eventStop = time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)

// eventServer returns a reader backed by a fake InfluxDB that answers with csv,
// plus pointers to the last query and the number of queries received.
func eventServer(t *testing.T, csv string) (*InfluxDBReader, *string, *int) {
	t.Helper()
	var query string
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		query = body.Query
		w.Header().Set("Content-Type", "text/csv")
		_, _ = fmt.Fprint(w, csv)
	}))
	t.Cleanup(server.Close)
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	t.Cleanup(reader.Close)
	return reader, &query, &calls
}

// Requirement: U2-13-01
// WHEN evaluating a tracked object for a suspected collision, THE system SHALL use the
// acceleration provided by Team 1 and historical acceleration observations associated
// with the baseline parameters.
// This test proves that a caller holding only InfluxReader gets the signed acceleration
// of each event, also over a historical window.
func TestU2_13_01_QueryAccelerationsReturnsAccelerationEvents(t *testing.T) {
	server, query, _ := eventServer(t, accelerationCSV)
	var reader InfluxReader = server

	got, err := reader.QueryAccelerations(context.Background(), eventStop.AddDate(0, -4, 0), eventStop)

	if err != nil {
		t.Fatal(err)
	}
	want := []TrackAcceleration{
		{ChannelID: "1", ObjectType: "Car", TrackID: "track-1", Acceleration: -2.5, EventID: "e1", Time: time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC)},
		{ChannelID: "1", ObjectType: "Car", TrackID: "track-1", Acceleration: 3.5, EventID: "e2", Time: time.Date(2026, 10, 13, 10, 31, 0, 0, time.UTC)},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got = %+v; want %+v", got, want)
	}
	for _, part := range []string{
		`start: time(v: "2026-06-13T10:35:00Z"), stop: time(v: "2026-10-13T10:35:00Z")`,
		`r.event_type == "acceleration_of_object"`,
		`r._field == "acceleration"`,
	} {
		if !strings.Contains(*query, part) {
			t.Errorf("Flux query lacks %s: %s", part, *query)
		}
	}
}

// The general search returns each event with its tags, time and field values, and
// asks InfluxDB only for the given event type in the given window.
func TestQueryEventsReturnsEventsInWindow(t *testing.T) {
	reader, query, _ := eventServer(t, accelerationCSV)

	events, err := reader.queryEvents(context.Background(), eventFilter{
		EventType: "acceleration_of_object",
		Start:     eventStop.Add(-time.Hour),
		Stop:      eventStop,
	})

	if err != nil || len(events) != 2 {
		t.Fatalf("got = %+v, err = %v; want two events", events, err)
	}
	event := events[0]
	wantTime := time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC)
	if event.ChannelID != "1" || event.ObjectType != "Car" || event.TrackID != "track-1" ||
		event.EventType != "acceleration_of_object" || !event.Time.Equal(wantTime) {
		t.Errorf("got = %+v; want channel 1, Car, track-1, acceleration_of_object at %s", event, wantTime)
	}
	if len(event.Fields) != 2 || event.Fields["acceleration"] != -2.5 || event.Fields["event_id"] != "e1" {
		t.Errorf("got fields = %+v; want only acceleration -2.5 and event_id e1", event.Fields)
	}
	for _, part := range []string{
		`from(bucket: "axis_data")`,
		`start: time(v: "2026-10-13T09:35:00Z"), stop: time(v: "2026-10-13T10:35:00Z")`,
		`r._measurement == "track_events"`,
		`r.event_type == "acceleration_of_object"`,
	} {
		if !strings.Contains(*query, part) {
			t.Errorf("Flux query lacks %s: %s", part, *query)
		}
	}
}

// An optional filter reaches the query when it is given and is absent when left out.
func TestQueryEventsOptionalFilters(t *testing.T) {
	reader, query, _ := eventServer(t, "")
	filter := eventFilter{EventType: "acceleration_of_object", Start: eventStop.Add(-time.Hour), Stop: eventStop}

	if _, err := reader.queryEvents(context.Background(), filter); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"r.channel_id", "r.object_type", "r.track_id", "r._field =="} {
		if strings.Contains(*query, part) {
			t.Errorf("Flux query without filters contains %s: %s", part, *query)
		}
	}

	filter.ChannelID, filter.ObjectType, filter.TrackID = "gate-1", "Car", "track-1"
	filter.Fields = []string{"acceleration", "event_id"}
	if _, err := reader.queryEvents(context.Background(), filter); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{
		`r.channel_id == "gate-1"`,
		`r.object_type == "Car"`,
		`r.track_id == "track-1"`,
		`r._field == "acceleration" or r._field == "event_id"`,
	} {
		if !strings.Contains(*query, part) {
			t.Errorf("Flux query lacks %s: %s", part, *query)
		}
	}
}

// Two event types with different fields go through the same general search.
func TestQueryEventsReadsTwoEventTypes(t *testing.T) {
	tests := []struct {
		eventType, csv, field string
		want                  any
	}{
		{"acceleration_of_object", accelerationCSV, "acceleration", -2.5},
		{"bag_left", bagLeftCSV, "detachment_position_x", 0.4},
		{"bag_left", bagLeftCSV, "detachment_time", "2026-10-13T10:29:00Z"},
	}
	for _, test := range tests {
		t.Run(test.eventType+"/"+test.field, func(t *testing.T) {
			reader, query, _ := eventServer(t, test.csv)

			events, err := reader.queryEvents(context.Background(), eventFilter{EventType: test.eventType, Start: eventStop.Add(-time.Hour), Stop: eventStop})

			if err != nil || len(events) == 0 {
				t.Fatalf("got = %+v, err = %v; want events", events, err)
			}
			if events[0].EventType != test.eventType || events[0].Fields[test.field] != test.want {
				t.Errorf("got = %+v; want %s with %s = %v", events[0], test.eventType, test.field, test.want)
			}
			if !strings.Contains(*query, fmt.Sprintf("r.event_type == %q", test.eventType)) {
				t.Errorf("Flux query lacks the event type: %s", *query)
			}
		})
	}
}

// Several event types are read in one query, and each event keeps the type of
// its own row.
func TestQueryEventsReadsSeveralEventTypesInOneQuery(t *testing.T) {
	csv := accelerationCSV + "\n" + bagLeftCSV
	reader, query, calls := eventServer(t, csv)

	events, err := reader.queryEvents(context.Background(), eventFilter{
		EventTypes: []string{"acceleration_of_object", "bag_left"},
		Start:      eventStop.Add(-time.Hour),
		Stop:       eventStop,
	})

	if err != nil {
		t.Fatal(err)
	}
	if *calls != 1 {
		t.Errorf("got = %d queries; want 1", *calls)
	}
	if want := `|> filter(fn: (r) => r.event_type == "acceleration_of_object" or r.event_type == "bag_left")`; !strings.Contains(*query, want) {
		t.Errorf("Flux query lacks %s: %s", want, *query)
	}
	types := map[string]int{}
	for _, event := range events {
		types[event.EventType]++
	}
	if types["acceleration_of_object"] != 2 || types["bag_left"] != 1 || len(types) != 2 {
		t.Errorf("got event types %v; want both types", types)
	}
}

// A single event type keeps the plain one-type filter.
func TestQueryEventsSingleTypeFilter(t *testing.T) {
	reader, query, _ := eventServer(t, "")

	if _, err := reader.queryEvents(context.Background(), eventFilter{EventType: "bag_left", Start: eventStop.Add(-time.Hour), Stop: eventStop}); err != nil {
		t.Fatal(err)
	}

	if want := "|> filter(fn: (r) => r.event_type == \"bag_left\")\n"; !strings.Contains(*query, want) {
		t.Errorf("Flux query lacks %s: %s", want, *query)
	}
}

// Bad input is rejected before anything is sent to InfluxDB.
func TestQueryEventsRejectsInvalidFilter(t *testing.T) {
	const injection = `x") |> die(msg: "injected")`
	tests := map[string]func(*eventFilter){
		"empty event type":  func(f *eventFilter) { f.EventType = "" },
		"unsafe event type": func(f *eventFilter) { f.EventType = injection },
		"zero start":        func(f *eventFilter) { f.Start = time.Time{} },
		"empty window":      func(f *eventFilter) { f.Start = f.Stop },
		"reversed window":   func(f *eventFilter) { f.Start = f.Stop.Add(time.Hour) },
		"unsafe channel":    func(f *eventFilter) { f.ChannelID = injection },
		"unsafe class":      func(f *eventFilter) { f.ObjectType = injection },
		"unsafe track":      func(f *eventFilter) { f.TrackID = injection },
		"unsafe field":      func(f *eventFilter) { f.Fields = []string{"acceleration", injection} },
		"empty field":       func(f *eventFilter) { f.Fields = []string{""} },
		"unsafe further event type": func(f *eventFilter) {
			f.EventTypes = []string{"bag_left", injection}
		},
		"empty further event type": func(f *eventFilter) {
			f.EventTypes = []string{""}
		},
		"unsafe event type in list only": func(f *eventFilter) {
			f.EventType, f.EventTypes = "", []string{"bag_left", injection}
		},
	}
	reader, _, calls := eventServer(t, "")
	valid := eventFilter{EventType: "acceleration_of_object", Start: eventStop.Add(-time.Hour), Stop: eventStop}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			filter := valid
			change(&filter)
			if _, err := reader.queryEvents(context.Background(), filter); err == nil {
				t.Errorf("accepted %+v", filter)
			}
		})
	}
	reader.bucket = injection
	if _, err := reader.queryEvents(context.Background(), valid); err == nil {
		t.Error("accepted unsafe bucket")
	}
	if *calls != 0 {
		t.Errorf("got = %d queries; want 0", *calls)
	}
}

// An event with missing or empty channel ID is skipped, allowing subsequent valid events to process.
func TestQueryEventsSkipsMissingChannel(t *testing.T) {
	tests := map[string]struct {
		csv       string
		wantCount int
	}{
		"empty": {
			csv:       strings.Replace(accelerationCSV, "Z,1,acceleration_of_object", "Z,,acceleration_of_object", 1),
			wantCount: 1,
		},
		"blank": {
			csv:       strings.Replace(accelerationCSV, "Z,1,acceleration_of_object", "Z, ,acceleration_of_object", 1),
			wantCount: 1,
		},
		"missing column": {
			csv: "#datatype,string,long,dateTime:RFC3339,string,double\n" +
				"#group,false,false,false,true,false\n" +
				"#default,_result,,,,\n" +
				",result,table,_time,event_type,acceleration\n" +
				",,0,2026-10-13T10:30:00Z,acceleration_of_object,-2.5\n",
			wantCount: 0,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			reader, _, _ := eventServer(t, tc.csv)

			events, err := reader.queryEvents(context.Background(), eventFilter{EventType: "acceleration_of_object", Start: eventStop.Add(-time.Hour), Stop: eventStop})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(events) != tc.wantCount {
				t.Errorf("got %d events (%+v); want %d", len(events), events, tc.wantCount)
			}
			if tc.wantCount == 1 && events[0].ChannelID != "1" {
				t.Errorf("got channel_id = %q; want 1", events[0].ChannelID)
			}
		})
	}
}

// A track duration row with missing or empty channel ID is skipped without halting the batch.
func TestQueryTrackDurationsSkipsMissingChannel(t *testing.T) {
	csv := "#datatype,string,long,dateTime:RFC3339,double,string,string,string\n" +
		"#group,false,false,false,false,true,true,true\n" +
		"#default,_result,,,,,,\n" +
		",result,table,_time,_value,channel_id,object_type,track_id\n" +
		",,0,2026-10-13T10:30:00Z,12.5,,human,t-bad\n" +
		",,0,2026-10-13T10:31:00Z,15.0,1,human,t-good\n"

	reader, _, _ := eventServer(t, csv)
	durations, err := reader.QueryTrackDurations(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(durations) != 1 || durations[0].TrackID != "t-good" || durations[0].ChannelID != "1" {
		t.Fatalf("got %+v; want 1 duration for t-good on channel 1", durations)
	}
}

// A field the event lacks is left out of Fields, not stored as an empty value.
func TestQueryEventsLeavesOutMissingFields(t *testing.T) {
	reader, _, _ := eventServer(t, strings.Replace(accelerationCSV, "track-1,-2.5,e1", "track-1,,e1", 1))

	events, err := reader.queryEvents(context.Background(), eventFilter{EventType: "acceleration_of_object", Start: eventStop.Add(-time.Hour), Stop: eventStop})

	if err != nil || len(events) != 2 {
		t.Fatalf("got = %+v, err = %v; want two events", events, err)
	}
	if _, ok := events[0].Fields["acceleration"]; ok {
		t.Errorf("got fields = %+v; want no acceleration", events[0].Fields)
	}
}

// A window with no events is a normal empty result, not an error.
func TestQueryEventsNoEvents(t *testing.T) {
	reader, _, _ := eventServer(t, "")

	events, err := reader.queryEvents(context.Background(), eventFilter{EventType: "acceleration_of_object", Start: eventStop.Add(-time.Hour), Stop: eventStop})

	if err != nil || len(events) != 0 {
		t.Errorf("got = %+v, err = %v; want no events and no error", events, err)
	}
}

// An event without a numeric acceleration gives no record, rather than a false 0.
func TestQueryAccelerationsSkipsNonNumericValue(t *testing.T) {
	reader, _, _ := eventServer(t, "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string\n"+
		"#group,false,false,false,true,true,true,true,false\n"+
		"#default,_result,,,,,,,\n"+
		",result,table,_time,channel_id,event_type,object_type,track_id,acceleration\n"+
		",,0,2026-10-13T10:30:00Z,1,acceleration_of_object,Car,track-1,fast\n")

	got, err := reader.QueryAccelerations(context.Background(), eventStop.Add(-time.Hour), eventStop)

	if err != nil || len(got) != 0 {
		t.Errorf("got = %+v, err = %v; want no records and no error", got, err)
	}
}

// A failed InfluxDB query reaches the caller instead of looking like "no events".
func TestQueryAccelerationsReturnsQueryError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()

	got, err := reader.QueryAccelerations(context.Background(), eventStop.Add(-time.Hour), eventStop)

	if err == nil {
		t.Errorf("got = %+v; want an error", got)
	}
}

// Requirement: U2-15-01
// Parses Part 1's bag_picked_up rows (pivoted track_events, part1/README.md) and
// rejects unsafe buckets before any query reaches InfluxDB.
func TestU2_15_01_QueryBagPickups(t *testing.T) {
	var query string
	calls := 0
	csv := "#datatype,string,long,dateTime:RFC3339,string,string,string,double,double\n" +
		"#group,false,false,false,true,true,true,false,false\n" +
		"#default,_result,,,,,,,\n" +
		",result,table,_time,channel_id,object_type,track_id,pickup_position_x,pickup_position_y\n" +
		",,0,2026-11-05T10:30:00Z,1,Human,person_999,0.52,0.38\n" +
		",,1,2026-11-05T10:31:00Z,1,Human,no_position,,\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		query = body.Query
		w.Header().Set("Content-Type", "text/csv")
		_, _ = fmt.Fprint(w, csv)
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()
	stop := time.Date(2026, 11, 5, 10, 35, 0, 0, time.UTC)

	pickups, err := reader.QueryBagPickups(context.Background(), stop.Add(-time.Hour), stop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `r.event_type == "bag_picked_up"`) ||
		!strings.Contains(query, `r._field == "pickup_position_x" or r._field == "pickup_position_y"`) {
		t.Errorf("query does not select the bag_picked_up position fields: %s", query)
	}
	want := BagPickup{ChannelID: "1", ObjectType: "Human", TrackID: "person_999", X: 0.52, Y: 0.38,
		Time: time.Date(2026, 11, 5, 10, 30, 0, 0, time.UTC)}
	if len(pickups) != 1 || pickups[0] != want {
		t.Fatalf("pickups = %+v; want only %+v (row without position skipped)", pickups, want)
	}

	before := calls
	reader.bucket = `axis_data") |> die(msg: "injected")`
	if _, err := reader.QueryBagPickups(context.Background(), stop.Add(-time.Hour), stop); err == nil {
		t.Error("accepted unsafe bucket")
	}
	if calls != before {
		t.Fatal("invalid query reached the database")
	}
}

// Requirement: U2-03-01
// Parses Part 1's bag_left rows with all their fields, keeps one without the
// person's position, and skips one without a detachment position.
func TestU2_03_01_QueryBagLefts(t *testing.T) {
	csv := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,double,double,double,double,string\n" +
		"#group,false,false,false,true,true,true,true,false,false,false,false,false,false\n" +
		"#default,_result,,,,,,,,,,,,\n" +
		",result,table,_time,channel_id,event_type,object_type,track_id,event_id,detachment_position_x,detachment_position_y,current_human_position_x,current_human_position_y,detachment_time\n" +
		",,0,2026-11-04T15:45:00Z,1,bag_left,Human,person_777,e-1,0.45,0.67,0.72,0.81,2026-11-04T15:44:50Z\n" +
		",,1,2026-11-04T15:46:00Z,1,bag_left,Human,no_human_pos,e-2,0.2,0.3,,,2026-11-04T15:45:55Z\n" +
		",,2,2026-11-04T15:47:00Z,1,bag_left,Human,no_position,e-3,,,0.5,0.5,2026-11-04T15:46:55Z\n"
	reader, query, _ := eventServer(t, csv)
	stop := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)

	lefts, err := reader.QueryBagLefts(context.Background(), stop.Add(-time.Hour), stop)

	if err != nil {
		t.Fatal(err)
	}
	want := []BagLeft{
		{ChannelID: "1", ObjectType: "Human", TrackID: "person_777", EventID: "e-1", X: 0.45, Y: 0.67,
			HumanX: 0.72, HumanY: 0.81, HasHumanPosition: true, DetachmentTime: "2026-11-04T15:44:50Z",
			Time: time.Date(2026, 11, 4, 15, 45, 0, 0, time.UTC)},
		{ChannelID: "1", ObjectType: "Human", TrackID: "no_human_pos", EventID: "e-2", X: 0.2, Y: 0.3,
			DetachmentTime: "2026-11-04T15:45:55Z", Time: time.Date(2026, 11, 4, 15, 46, 0, 0, time.UTC)},
	}
	if len(lefts) != len(want) || lefts[0] != want[0] || lefts[1] != want[1] {
		t.Fatalf("lefts = %+v; want %+v (row without detachment position skipped)", lefts, want)
	}
	for _, part := range []string{`r.event_type == "bag_left"`, `r._field == "detachment_position_x"`, `r._field == "detachment_time"`} {
		if !strings.Contains(*query, part) {
			t.Errorf("Flux query lacks %s: %s", part, *query)
		}
	}
}

// Requirement: U2-25-03
// Reads the box of bag_picked_up and the detachment box of bag_left, so that
// Part 2 can place them in zones by the ground point.
func TestU2_25_03_QueryBagEventsReadBoundingBoxes(t *testing.T) {
	stop := time.Date(2026, 11, 4, 16, 0, 0, 0, time.UTC)
	pickupCSV := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,double,double,double,double,double,double\n" +
		"#group,false,false,false,true,true,true,true,false,false,false,false,false,false\n" +
		"#default,_result,,,,,,,,,,,,\n" +
		",result,table,_time,channel_id,event_type,object_type,track_id,pickup_position_x,pickup_position_y,bounding_box_top,bounding_box_bottom,bounding_box_left,bounding_box_right\n" +
		",,0,2026-11-04T15:45:00Z,1,bag_picked_up,Human,person_1,0.5,0.5,0.3,0.7,0.45,0.55\n"
	reader, query, _ := eventServer(t, pickupCSV)

	pickups, err := reader.QueryBagPickups(context.Background(), stop.Add(-time.Hour), stop)

	if err != nil {
		t.Fatal(err)
	}
	want := BoundingBox{Top: 0.3, Bottom: 0.7, Left: 0.45, Right: 0.55}
	if len(pickups) != 1 || pickups[0].BoundingBox == nil || *pickups[0].BoundingBox != want {
		t.Fatalf("pickups = %+v; want one with box %+v", pickups, want)
	}
	if !strings.Contains(*query, `r._field == "bounding_box_bottom"`) {
		t.Errorf("Flux query lacks the bounding box: %s", *query)
	}

	leftCSV := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,double,double,double,double,double,double,double,double,double,double\n" +
		"#group,false,false,false,true,true,true,true,false,false,false,false,false,false,false,false,false,false\n" +
		"#default,_result,,,,,,,,,,,,,,,,\n" +
		",result,table,_time,channel_id,event_type,object_type,track_id,detachment_position_x,detachment_position_y,bounding_box_top,bounding_box_bottom,bounding_box_left,bounding_box_right,detachment_bounding_box_top,detachment_bounding_box_bottom,detachment_bounding_box_left,detachment_bounding_box_right\n" +
		",,0,2026-11-04T15:45:00Z,1,bag_left,Human,person_2,0.5,0.5,0.3,0.7,0.75,0.85,0.3,0.7,0.45,0.55\n"
	reader, query, _ = eventServer(t, leftCSV)

	lefts, err := reader.QueryBagLefts(context.Background(), stop.Add(-time.Hour), stop)

	if err != nil {
		t.Fatal(err)
	}
	if len(lefts) != 1 || lefts[0].DetachmentBoundingBox == nil || *lefts[0].DetachmentBoundingBox != want {
		t.Fatalf("lefts = %+v; want one with detachment box %+v, not the triggering box", lefts, want)
	}
	if !strings.Contains(*query, `r._field == "detachment_bounding_box_bottom"`) {
		t.Errorf("Flux query lacks the detachment box: %s", *query)
	}
}

const velocityCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,double,double,double,double,double,double,double,double,double,double\n" +
	"#group,false,false,false,true,true,true,true,false,false,false,false,false,false,false,false,false,false,false\n" +
	"#default,_result,,,,,,,,,,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,track_id,event_id,velocity,velocity_x,velocity_y,position_1_x,position_1_y,class_score,bounding_box_top,bounding_box_bottom,bounding_box_left,bounding_box_right\n" +
	",,0,2026-10-13T10:30:00Z,1,velocity_of_object,Human,track-1,e4b52c00,0.82,0.80,-0.18,0.50,0.50,0.93,0.30,0.70,0.45,0.55\n" +
	",,1,2026-10-13T10:31:00Z,gate-2,velocity_of_object,Car,track-2,,1.45,,,,,,,,,\n"

func floatPtr(v float64) *float64 { return &v }

// Requirement: U2-13-01
// WHEN a velocity_of_object event is received, THE system SHALL read its top speed
// and top-speed position (along with direction, bounding box, and metadata) from InfluxDB.
func TestU2_13_01_QueryVelocitiesReturnsVelocityEvents(t *testing.T) {
	reader, query, _ := eventServer(t, velocityCSV)
	var iface InfluxReader = reader

	got, err := iface.QueryVelocities(context.Background(), eventStop.AddDate(0, -4, 0), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	want := []TrackVelocity{
		{
			ChannelID:   "1",
			ObjectType:  "Human",
			TrackID:     "track-1",
			EventID:     "e4b52c00",
			Velocity:    0.82,
			VelocityX:   floatPtr(0.80),
			VelocityY:   floatPtr(-0.18),
			Position:    &Position{X: 0.50, Y: 0.50},
			ClassScore:  floatPtr(0.93),
			BoundingBox: &BoundingBox{Top: 0.30, Bottom: 0.70, Left: 0.45, Right: 0.55},
			Time:        time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC),
		},
		{
			ChannelID:  "gate-2",
			ObjectType: "Car",
			TrackID:    "track-2",
			Velocity:   1.45,
			Time:       time.Date(2026, 10, 13, 10, 31, 0, 0, time.UTC),
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got = %+v; want %+v", got, want)
	}

	for _, part := range []string{
		`start: time(v: "2026-06-13T10:35:00Z"), stop: time(v: "2026-10-13T10:35:00Z")`,
		`r.event_type == "velocity_of_object"`,
		`r._field == "event_id"`,
		`r._field == "velocity"`,
		`r._field == "velocity_x"`,
		`r._field == "velocity_y"`,
		`r._field == "position_1_x"`,
		`r._field == "position_1_y"`,
		`r._field == "bounding_box_top"`,
	} {
		if !strings.Contains(*query, part) {
			t.Errorf("Flux query lacks %s: %s", part, *query)
		}
	}
}

// Requirement: U2-17-01
// WHEN evaluating a sharp_turn micro-event for unusual direction changes, THE system SHALL use the
// angular_change provided by Team 1 and historical sharp_turn observations associated with the
// relevant baseline parameters.
// This test proves that a caller holding only InfluxReader gets all sharp_turn fields, including
// angular_change, velocities, turn duration, lateral acceleration and jerk.
func TestU2_17_01_QuerySharpTurnsReturnsSharpTurnEvents(t *testing.T) {
	server, query, _ := eventServer(t, sharpTurnCSV)
	var reader InfluxReader = server

	got, err := reader.QuerySharpTurns(context.Background(), eventStop.AddDate(0, -4, 0), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	total1, total2 := 40.0, 90.0
	accel1, accel2 := 1.2, 1.256
	want := []TrackSharpTurn{
		{
			EventID:             "turn-1",
			ChannelID:           "1",
			ObjectType:          "Car",
			TrackID:             "track-1",
			AngularChange:       35.0,
			TotalAngularChange:  &total1,
			LateralAcceleration: &accel1,
			LateralJerk:         2.4,
			Time:                time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC),
		},
		{
			EventID:             "turn-2",
			ChannelID:           "1",
			ObjectType:          "Car",
			TrackID:             "track-1",
			AngularChange:       90.0,
			TotalAngularChange:  &total2,
			LateralAcceleration: &accel2,
			LateralJerk:         2.513,
			Time:                time.Date(2026, 10, 13, 10, 31, 0, 0, time.UTC),
		},
	}
	if len(got) != len(want) || !reflect.DeepEqual(got, want) {
		t.Errorf("got = %+v; want %+v", got, want)
	}
	for _, part := range []string{
		`start: time(v: "2026-06-13T10:35:00Z"), stop: time(v: "2026-10-13T10:35:00Z")`,
		`r.event_type == "sharp_turn"`,
		`r._field == "angular_change"`,
		`r._field == "total_angular_change"`,
		`r._field == "lateral_acceleration"`,
		`r._field == "lateral_jerk"`,
		`r._field == "bounding_box_top"`,
		`r._field == "bounding_box_bottom"`,
		`r._field == "bounding_box_left"`,
		`r._field == "bounding_box_right"`,
	} {
		if !strings.Contains(*query, part) {
			t.Errorf("Flux query lacks %s: %s", part, *query)
		}
	}
}

// Requirement: U2-25-02
// QuerySharpTurns reads bounding_box_{top,bottom,left,right} when present on sharp_turn
// points and leaves BoundingBox nil when any bounding-box edge is missing.
func TestU2_25_02_QuerySharpTurnsReadsBoundingBox(t *testing.T) {
	csv := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,double,double,double,double,double,double\n" +
		"#group,false,false,false,true,true,true,true,false,false,false,false,false,false,false\n" +
		"#default,_result,,,,,,,,,,,,,\n" +
		",result,table,_time,channel_id,event_type,object_type,track_id,event_id,angular_change,lateral_jerk,bounding_box_top,bounding_box_bottom,bounding_box_left,bounding_box_right\n" +
		",,0,2026-10-13T10:30:00Z,1,sharp_turn,Car,track-1,turn-with-box,45.0,2.4,0.2,0.4,0.1,0.3\n" +
		",,0,2026-10-13T10:31:00Z,1,sharp_turn,Car,track-2,turn-partial,45.0,2.1,0.2,0.4,,0.3\n"
	reader, _, _ := eventServer(t, csv)

	got, err := reader.QuerySharpTurns(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d turns; want 2", len(got))
	}
	wantBox := &BoundingBox{Top: 0.2, Bottom: 0.4, Left: 0.1, Right: 0.3}
	if got[0].BoundingBox == nil || *got[0].BoundingBox != *wantBox {
		t.Errorf("turn[0].BoundingBox = %+v; want %+v", got[0].BoundingBox, wantBox)
	}
	if got[1].BoundingBox != nil {
		t.Errorf("turn[1].BoundingBox = %+v; want nil for partial box", got[1].BoundingBox)
	}
}

func TestQueryVelocitiesSkipsMissingOrPartialFields(t *testing.T) {
	// Row 0: non-numeric velocity (string) -> skipped
	// Row 1: missing velocity -> skipped
	csv := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,double,double,double,double\n" +
		"#group,false,false,false,true,true,true,true,false,false,false,false,false\n" +
		"#default,_result,,,,,,,,,,,\n" +
		",result,table,_time,channel_id,event_type,object_type,track_id,velocity,position_1_x,bounding_box_top,bounding_box_bottom,bounding_box_left\n" +
		",,0,2026-10-13T10:30:00Z,1,velocity_of_object,Human,bad-type,fast,,,,\n" +
		",,1,2026-10-13T10:31:00Z,1,velocity_of_object,Human,missing-vel,,,,,\n"

	reader, _, _ := eventServer(t, csv)
	got, err := reader.QueryVelocities(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil || len(got) != 0 {
		t.Fatalf("got = %+v, err = %v; want 0 records and no error", got, err)
	}

	partialCSV := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,double,double,double,double,double\n" +
		"#group,false,false,false,true,true,true,true,false,false,false,false,false\n" +
		"#default,_result,,,,,,,,,,,\n" +
		",result,table,_time,channel_id,event_type,object_type,track_id,velocity,position_1_x,bounding_box_top,bounding_box_bottom,bounding_box_left\n" +
		",,0,2026-10-13T10:32:00Z,1,velocity_of_object,Human,partial-opt,0.95,0.40,0.10,0.90,0.20\n"
	partialReader, _, _ := eventServer(t, partialCSV)
	partialGot, err := partialReader.QueryVelocities(context.Background(), eventStop.Add(-time.Hour), eventStop)
	want := []TrackVelocity{{
		ChannelID:  "1",
		ObjectType: "Human",
		TrackID:    "partial-opt",
		Velocity:   0.95,
		Time:       time.Date(2026, 10, 13, 10, 32, 0, 0, time.UTC),
	}}
	if err != nil || !reflect.DeepEqual(partialGot, want) {
		t.Fatalf("got = %+v, err = %v; want %+v", partialGot, err, want)
	}
}

// An event without a valid track_id is skipped with a warning (U2-13-04).
func TestGL252_QueryVelocitiesSkipsMissingOrEmptyTrackID(t *testing.T) {
	// Event 1 has empty track_id (replaced "Human,track-1" with "Human,"), Event 2 has track-2.
	noTrackCSV := strings.Replace(velocityCSV, "Human,track-1", "Human,", 1)
	reader, _, _ := eventServer(t, noTrackCSV)

	vels, err := reader.QueryVelocities(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(vels) != 1 {
		t.Fatalf("got %d velocities (%+v); want 1 (event without track-id should be skipped)", len(vels), vels)
	}
	if vels[0].TrackID != "track-2" {
		t.Errorf("got track_id = %q; want track-2", vels[0].TrackID)
	}
}

func TestQueryVelocitiesRejectsInvalidInputAndErrors(t *testing.T) {
	reader, _, calls := eventServer(t, "")
	reader.bucket = `axis_data") |> die(msg: "injected")`
	if _, err := reader.QueryVelocities(context.Background(), eventStop.Add(-time.Hour), eventStop); err == nil {
		t.Error("accepted unsafe bucket")
	}
	reader.bucket = "axis_data"
	if _, err := reader.QueryVelocities(context.Background(), eventStop, eventStop); err == nil {
		t.Error("accepted zero-width window")
	}
	if *calls != 0 {
		t.Errorf("got %d HTTP queries for invalid input; want 0", *calls)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	errReader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer errReader.Close()
	if _, err := errReader.QueryVelocities(context.Background(), eventStop.Add(-time.Hour), eventStop); err == nil {
		t.Error("expected InfluxDB HTTP error")
	}

	noChanCSV := strings.Replace(velocityCSV, "Z,1,velocity_of_object", "Z,,velocity_of_object", 1)
	noChanReader, _, _ := eventServer(t, noChanCSV)
	vels, err := noChanReader.QueryVelocities(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatalf("unexpected error on missing channel_id: %v", err)
	}
	if len(vels) != 1 || vels[0].ChannelID != "gate-2" {
		t.Errorf("got %d velocities (%+v); want 1 valid velocity with channel gate-2", len(vels), vels)
	}
}

const (
	testCamera     = "00000000-0000-0000-0000-0000000000c2"
	untaggedCamera = "00000000-0000-0000-0000-0000000000c1"
)

// One Part 2 process reads every camera in one query per window, and keeps
// the camera_id tag so the processor can tell cameras apart.
func TestQueriesReadAllCamerasAndKeepTheTag(t *testing.T) {
	// Arrange
	reader, query, _ := eventServer(t, "")
	reader.SetUntaggedCamera(untaggedCamera, true)

	// Act
	if _, err := reader.QueryTrackDurations(context.Background(), eventStop.Add(-time.Hour), eventStop); err != nil {
		t.Fatal(err)
	}

	// Assert
	if strings.Contains(*query, "r.camera_id ==") || strings.Contains(*query, "exists r.camera_id") {
		t.Errorf("query filters cameras:\n%s", *query)
	}
	if !strings.Contains(*query, `"camera_id", "channel_id"`) {
		t.Errorf("duration query drops the camera_id column:\n%s", *query)
	}
}

// Without untagged data, InfluxDB drops untagged rows before sending them.
func TestQueriesSkipUntaggedInInfluxDB(t *testing.T) {
	// Arrange
	reader, query, _ := eventServer(t, "")
	reader.SetUntaggedCamera(untaggedCamera, false)

	// Act and assert: both the duration and the event queries
	if _, err := reader.QueryTrackDurations(context.Background(), eventStop.Add(-time.Hour), eventStop); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*query, "filter(fn: (r) => exists r.camera_id)") {
		t.Errorf("duration query keeps untagged rows:\n%s", *query)
	}
	if _, err := reader.QueryBagLefts(context.Background(), eventStop.Add(-time.Hour), eventStop); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*query, "filter(fn: (r) => exists r.camera_id)") {
		t.Errorf("event query keeps untagged rows:\n%s", *query)
	}
}

// Each row keeps its own camera; an untagged row belongs to CAMERA_ID or is
// skipped, and a camera_id that is not a UUID is skipped.
func TestRowsKeepTheirCamera(t *testing.T) {
	csv := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,double\n" +
		"#group,false,false,false,true,true,true,true,true,false\n" +
		"#default,_result,,,,,,,,\n" +
		",result,table,_time,camera_id,channel_id,event_type,object_type,track_id,lateral_jerk\n" +
		",,0,2026-10-13T10:30:00Z,00000000-0000-0000-0000-0000000000C2,1,sharp_turn,human,shared,20\n" +
		",,1,2026-10-13T10:30:00Z,,1,sharp_turn,human,shared,30\n" +
		",,2,2026-10-13T10:30:00Z,not-a-uuid,1,sharp_turn,human,shared,40\n"
	tests := []struct {
		name    string
		include bool
		want    map[float64]string
	}{
		{"untagged as CAMERA_ID", true, map[float64]string{20: testCamera, 30: untaggedCamera}},
		{"untagged skipped", false, map[float64]string{20: testCamera}},
	}
	t.Run("untagged without an untagged camera", func(t *testing.T) {
		// Arrange: a reader that SetUntaggedCamera never configured
		reader, _, _ := eventServer(t, csv)

		// Act
		turns, err := reader.QuerySharpTurns(context.Background(), eventStop.Add(-time.Hour), eventStop)

		// Assert: kept without a camera, for the processor's fallback camera
		if err != nil {
			t.Fatal(err)
		}
		got := map[float64]string{}
		for _, turn := range turns {
			got[turn.LateralJerk] = turn.CameraID
		}
		if want := map[float64]string{20: testCamera, 30: ""}; !reflect.DeepEqual(got, want) {
			t.Errorf("cameras by value = %v; want %v", got, want)
		}
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			reader, _, _ := eventServer(t, csv)
			reader.SetUntaggedCamera(untaggedCamera, tt.include)

			// Act
			turns, err := reader.QuerySharpTurns(context.Background(), eventStop.Add(-time.Hour), eventStop)

			// Assert
			if err != nil {
				t.Fatal(err)
			}
			got := map[float64]string{}
			for _, turn := range turns {
				got[turn.LateralJerk] = turn.CameraID
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("cameras by value = %v; want %v", got, tt.want)
			}
		})
	}
}

// An event without a numeric lateral_jerk gives no record, rather than a false 0.
func TestQuerySharpTurnsSkipsNonNumericValue(t *testing.T) {
	reader, _, _ := eventServer(t, "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string\n"+
		"#group,false,false,false,true,true,true,true,false\n"+
		"#default,_result,,,,,,,\n"+
		",result,table,_time,channel_id,event_type,object_type,track_id,lateral_jerk\n"+
		",,0,2026-10-13T10:30:00Z,1,sharp_turn,Car,track-1,fast\n")

	got, err := reader.QuerySharpTurns(context.Background(), eventStop.Add(-time.Hour), eventStop)

	if err != nil || len(got) != 0 {
		t.Errorf("got = %+v, err = %v; want no records and no error", got, err)
	}
}

// A failed InfluxDB query reaches the caller instead of looking like "no events".
func TestQuerySharpTurnsReturnsQueryError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()

	got, err := reader.QuerySharpTurns(context.Background(), eventStop.Add(-time.Hour), eventStop)

	if err == nil {
		t.Errorf("got = %+v; want an error", got)
	}
}

func TestOptionalFloatRejectsNonFinite(t *testing.T) {
	fields := map[string]any{
		"nan":    math.NaN(),
		"posinf": math.Inf(1),
		"neginf": math.Inf(-1),
		"text":   "1.2",
		"valid":  1.5,
	}
	for _, key := range []string{"nan", "posinf", "neginf", "text", "missing"} {
		if got := optionalFloat(fields, key); got != nil {
			t.Errorf("optionalFloat(%q) = %v; want nil", key, *got)
		}
	}
	if got := optionalFloat(fields, "valid"); got == nil || *got != 1.5 {
		t.Errorf("optionalFloat(valid) = %v; want 1.5", got)
	}
}

// Requirement: U2-21-01
// WHEN a T1-18 object count is received for a camera, zone, and object class, THE system SHALL
// calculate the decrease in count within a rolling 20-second window.
// This test proves that QueryZoneObjectCounts returns zone_object_count events with zone ID, class, and count.
func TestU2_21_01_QueryZoneObjectCountsReturnsEvents(t *testing.T) {
	server, query, _ := eventServer(t, zoneObjectCountCSV)
	var reader InfluxReader = server

	got, err := reader.QueryZoneObjectCounts(context.Background(), eventStop.AddDate(0, -4, 0), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	want := []ZoneObjectCount{
		{
			EventID:    "cnt-1",
			ChannelID:  "1",
			ZoneID:     "zone-1",
			ObjectType: "Human",
			Count:      10,
			Time:       time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC),
		},
		{
			EventID:    "cnt-2",
			ChannelID:  "1",
			ZoneID:     "zone-1",
			ObjectType: "Human",
			Count:      2,
			Time:       time.Date(2026, 10, 13, 10, 30, 15, 0, time.UTC),
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got = %+v; want %+v", got, want)
	}
	if !strings.Contains(*query, `r.event_type == "zone_object_count"`) {
		t.Errorf("query %s did not filter on zone_object_count", *query)
	}
}

func TestQueryZoneObjectCountsReadsTheStreamLostReason(t *testing.T) {
	reader, query, _ := eventServer(t, "#datatype,string,long,dateTime:RFC3339,string,string,string,string,long,string,string\n"+
		"#group,false,false,false,true,true,true,true,false,false,false\n"+
		"#default,_result,,,,,,,,,\n"+
		",result,table,_time,channel_id,event_type,object_type,zone_id,object_count,event_id,reason\n"+
		",,0,2026-10-13T10:30:00Z,1,zone_object_count,Human,zone-1,3,cnt-1,\n"+
		",,0,2026-10-13T10:30:10.001Z,1,zone_object_count,Human,zone-1,0,cnt-2,stream_lost\n")

	got, err := reader.QueryZoneObjectCounts(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil || len(got) != 2 {
		t.Fatalf("got = %+v, err = %v; want 2 records", got, err)
	}
	if got[0].Reason != "" || got[1].Reason != ZoneCountReasonStreamLost {
		t.Errorf("reasons = %q, %q; want none, then %q", got[0].Reason, got[1].Reason, ZoneCountReasonStreamLost)
	}
	if !strings.Contains(*query, `r._field == "reason"`) {
		t.Errorf("query %s did not read the reason field", *query)
	}
}

func TestQueryZoneObjectCountsSkipsNonNumericOrNegativeCount(t *testing.T) {
	reader, _, _ := eventServer(t, "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string\n"+
		"#group,false,false,false,true,true,true,true,false,false\n"+
		"#default,_result,,,,,,,,\n"+
		",result,table,_time,channel_id,event_type,object_type,zone_id,object_count,event_id\n"+
		",,0,2026-10-13T10:30:00Z,1,zone_object_count,Human,zone-1,not-a-number,cnt-1\n"+
		",,0,2026-10-13T10:30:10Z,1,zone_object_count,Human,zone-1,-5,cnt-2\n")

	got, err := reader.QueryZoneObjectCounts(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil || len(got) != 0 {
		t.Errorf("got = %+v, err = %v; want no records and no error", got, err)
	}
}

func TestQueryZoneObjectCountsSkipsMissingZoneID(t *testing.T) {
	reader, _, _ := eventServer(t, "#datatype,string,long,dateTime:RFC3339,string,string,string,string,long,string\n"+
		"#group,false,false,false,true,true,true,true,false,false\n"+
		"#default,_result,,,,,,,,\n"+
		",result,table,_time,channel_id,event_type,object_type,zone_id,object_count,event_id\n"+
		",,0,2026-10-13T10:30:00Z,1,zone_object_count,Human,,5,cnt-1\n"+
		",,0,2026-10-13T10:30:05Z,1,zone_object_count,Human,   ,5,cnt-2\n")

	got, err := reader.QueryZoneObjectCounts(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil || len(got) != 0 {
		t.Errorf("got = %+v, err = %v; want no records and no error", got, err)
	}
}

func TestQueryZoneObjectCountsReturnsQueryError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()

	got, err := reader.QueryZoneObjectCounts(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err == nil {
		t.Errorf("got = %+v; want an error", got)
	}
}

// latestZoneCountCSV is the result of last() as InfluxDB 2.7 sends it: one
// table per series, with the tags as columns and the count as _value.
const latestZoneCountCSV = "#group,false,false,true,true,false,false,true,true,true,true,true,true,true\n" +
	"#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,long,string,string,string,string,string,string,string\n" +
	"#default,_result,,,,,,,,,,,,\n" +
	",result,table,_start,_stop,_time,_value,_field,_measurement,camera_id,channel_id,event_type,object_type,zone_id\n" +
	",,0,2026-10-12T09:35:00Z,2026-10-13T09:34:20Z,2026-10-13T08:00:00Z,3,object_count,track_events,00000000-0000-0000-0000-0000000000C2,1,zone_object_count,Human,zone-1\n" +
	",,1,2026-10-12T09:35:00Z,2026-10-13T09:34:20Z,2026-10-13T06:00:00Z,2,object_count,track_events,,1,zone_object_count,Human,zone-1\n" +
	",,2,2026-10-12T09:35:00Z,2026-10-13T09:34:20Z,2026-10-13T07:00:00Z,-1,object_count,track_events,00000000-0000-0000-0000-0000000000c2,1,zone_object_count,Car,zone-1\n" +
	",,3,2026-10-12T09:35:00Z,2026-10-13T09:34:20Z,2026-10-13T07:00:00Z,4,object_count,track_events,00000000-0000-0000-0000-0000000000c2,1,zone_object_count,Bike,\n" +
	",,4,2026-10-12T09:35:00Z,2026-10-13T09:34:20Z,2026-10-13T07:00:00Z,5,object_count,track_events,00000000-0000-0000-0000-0000000000c2,,zone_object_count,Bus,zone-1\n"

// The zone count rules read the count each zone and class had before their
// short raw read with one last() query. This test proves that the
// query reads only zone_object_count's object_count with last(), and that
// each row keeps its camera, channel, zone, class, count and time, while a
// negative count, a row without a zone or channel, and an untagged row
// that is not read are skipped, like in QueryZoneObjectCounts.
// Requirement: U2-20-01, U2-21-01, U2-22-01
func TestQueryLatestZoneObjectCountsReadsTheLastCountPerSeries(t *testing.T) {
	from, before := eventStop.Add(-25*time.Hour), eventStop.Add(-time.Hour-40*time.Second)
	tagged := ZoneObjectCount{CameraID: testCamera, ChannelID: "1", ZoneID: "zone-1", ObjectType: "Human", Count: 3,
		Time: time.Date(2026, 10, 13, 8, 0, 0, 0, time.UTC)}
	untagged := ZoneObjectCount{CameraID: untaggedCamera, ChannelID: "1", ZoneID: "zone-1", ObjectType: "Human", Count: 2,
		Time: time.Date(2026, 10, 13, 6, 0, 0, 0, time.UTC)}
	for _, tc := range []struct {
		name            string
		includeUntagged bool
		want            []ZoneObjectCount
	}{
		{"untagged as CAMERA_ID", true, []ZoneObjectCount{tagged, untagged}},
		{"untagged skipped", false, []ZoneObjectCount{tagged}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			reader, query, calls := eventServer(t, latestZoneCountCSV)
			reader.SetUntaggedCamera(untaggedCamera, tc.includeUntagged)

			// Act
			got, err := reader.QueryLatestZoneObjectCounts(context.Background(), from, before)

			// Assert
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got = %+v; want %+v", got, tc.want)
			}
			if *calls != 1 {
				t.Errorf("queries = %d; want 1", *calls)
			}
			for _, part := range []string{
				`range(start: time(v: "2026-10-12T09:35:00Z"), stop: time(v: "2026-10-13T09:34:20Z"))`,
				`r._measurement == "track_events"`, `r.event_type == "zone_object_count"`,
				`r._field == "object_count" or r._field == "reason"`, "|> last()",
			} {
				if !strings.Contains(*query, part) {
					t.Errorf("query lacks %s:\n%s", part, *query)
				}
			}
			if strings.Contains(*query, "pivot") || strings.Contains(*query, "event_id") {
				t.Errorf("query reads more than the count and its reason, or is not pushed down:\n%s", *query)
			}
			if got := strings.Contains(*query, "exists r.camera_id"); got == tc.includeUntagged {
				t.Errorf("query filters untagged rows = %v; want %v:\n%s", got, !tc.includeUntagged, *query)
			}
		})
	}
}

func TestQueryLatestZoneObjectCountsRejectsAnEmptyWindowAndReturnsQueryErrors(t *testing.T) {
	reader, _, calls := eventServer(t, latestZoneCountCSV)
	if got, err := reader.QueryLatestZoneObjectCounts(context.Background(), eventStop, eventStop); err == nil {
		t.Errorf("empty window: got = %+v; want an error", got)
	}
	if *calls != 0 {
		t.Errorf("queries for an empty window = %d; want 0", *calls)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	failing := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer failing.Close()
	if got, err := failing.QueryLatestZoneObjectCounts(context.Background(), eventStop.Add(-time.Hour), eventStop); err == nil {
		t.Errorf("failed query: got = %+v; want an error", got)
	}
}

const motionStopCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string,double,double,double,double,double,double\n" +
	"#group,false,false,false,true,true,true,true,true,true,false,false,false,false,false,false\n" +
	"#default,_result,,,,,,,,,,,,,,\n" +
	",result,table,_time,camera_id,channel_id,event_type,object_type,track_id,event_id,bounding_box_top,bounding_box_bottom,bounding_box_left,bounding_box_right,position_1_x,position_1_y\n" +
	",,0,2026-10-13T10:30:00Z," + testCamera + ",1,motion_stop,Human,track-1,ms-1,0.1,0.9,0.2,0.8,0.5,0.9\n" +
	",,1,2026-10-13T10:31:00Z," + testCamera + ",1,motion_stop,Human,track-2,ms-2,0.2,0.8,0.3,0.7,0,0\n" +
	",,2,2026-10-13T10:32:00Z," + testCamera + ",1,motion_stop,Human,track-3,ms-3,0,0,0,0,0,0\n"

const motionStartCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string\n" +
	"#group,false,false,false,true,true,true,true,true,false\n" +
	"#default,_result,,,,,,,,\n" +
	",result,table,_time,camera_id,channel_id,event_type,object_type,track_id,event_id\n" +
	",,0,2026-10-13T10:30:00Z," + testCamera + ",1,motion_start,Human,track-1,mstart-1\n" +
	",,1,2026-10-13T10:31:00Z," + testCamera + ",1,motion_start,Human,track-2,mstart-2\n" +
	",,2,2026-10-13T10:32:00Z," + testCamera + ",1,motion_start,Human,no_event_id,\n"

// Requirement: U2-07-01
// Parses Part 1's motion_stop rows with all fields, and skips rows missing track ID.
func TestU2_07_01_QueryMotionStops(t *testing.T) {
	reader, query, _ := eventServer(t, motionStopCSV)

	stops, err := reader.QueryMotionStops(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*query, `r.event_type == "motion_stop"`) ||
		!strings.Contains(*query, `r._field == "event_id"`) ||
		!strings.Contains(*query, `r._field == "bounding_box_top"`) {
		t.Errorf("query does not select motion_stop fields: %s", *query)
	}
	want := []TrackMotionStop{
		{
			CameraID:    testCamera,
			ChannelID:   "1",
			ObjectType:  "Human",
			TrackID:     "track-1",
			EventID:     "ms-1",
			Position:    &Position{X: 0.5, Y: 0.9},
			BoundingBox: &BoundingBox{Top: 0.1, Bottom: 0.9, Left: 0.2, Right: 0.8},
			Time:        time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC),
		},
		{
			CameraID:    testCamera,
			ChannelID:   "1",
			ObjectType:  "Human",
			TrackID:     "track-2",
			EventID:     "ms-2",
			Position:    &Position{X: 0, Y: 0},
			BoundingBox: &BoundingBox{Top: 0.2, Bottom: 0.8, Left: 0.3, Right: 0.7},
			Time:        time.Date(2026, 10, 13, 10, 31, 0, 0, time.UTC),
		},
		{
			CameraID:    testCamera,
			ChannelID:   "1",
			ObjectType:  "Human",
			TrackID:     "track-3",
			EventID:     "ms-3",
			Position:    &Position{X: 0, Y: 0},
			BoundingBox: &BoundingBox{Top: 0, Bottom: 0, Left: 0, Right: 0},
			Time:        time.Date(2026, 10, 13, 10, 32, 0, 0, time.UTC),
		},
	}
	if len(stops) != len(want) || !reflect.DeepEqual(stops, want) {
		t.Fatalf("stops = %+v; want %+v (row without track_id skipped)", stops, want)
	}
}

// Requirement: U2-07-01
// Parses Part 1's motion_start rows, keeps one without event_id.
func TestU2_07_01_QueryMotionStarts(t *testing.T) {
	reader, query, _ := eventServer(t, motionStartCSV)

	starts, err := reader.QueryMotionStarts(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*query, `r.event_type == "motion_start"`) ||
		!strings.Contains(*query, `r._field == "event_id"`) {
		t.Errorf("query does not select motion_start fields: %s", *query)
	}
	want := []TrackMotionStart{
		{
			CameraID:   testCamera,
			ChannelID:  "1",
			ObjectType: "Human",
			TrackID:    "track-1",
			EventID:    "mstart-1",
			Time:       time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC),
		},
		{
			CameraID:   testCamera,
			ChannelID:  "1",
			ObjectType: "Human",
			TrackID:    "track-2",
			EventID:    "mstart-2",
			Time:       time.Date(2026, 10, 13, 10, 31, 0, 0, time.UTC),
		},
		{
			CameraID:   testCamera,
			ChannelID:  "1",
			ObjectType: "Human",
			TrackID:    "no_event_id",
			EventID:    "",
			Time:       time.Date(2026, 10, 13, 10, 32, 0, 0, time.UTC),
		},
	}
	if len(starts) != len(want) || !reflect.DeepEqual(starts, want) {
		t.Fatalf("starts = %+v; want %+v", starts, want)
	}
}

// Requirement: U2-07-01
// Skips motion_stop rows with missing or empty track ID.
func TestQueryMotionStopsSkipsMissingTrackID(t *testing.T) {
	csv := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string,double,double,double,double,double,double\n" +
		"#group,false,false,false,true,true,true,true,true,true,false,false,false,false,false,false\n" +
		"#default,_result,,,,,,,,,,,,,,\n" +
		",result,table,_time,camera_id,channel_id,event_type,object_type,track_id,event_id,bounding_box_top,bounding_box_bottom,bounding_box_left,bounding_box_right,position_1_x,position_1_y\n" +
		",,0,2026-10-13T10:30:00Z," + testCamera + ",1,motion_stop,Human,,ms-1,0.1,0.9,0.2,0.8,0.5,0.9\n" +
		",,1,2026-10-13T10:31:00Z," + testCamera + ",1,motion_stop,Human,   ,ms-2,0.2,0.8,0.3,0.7,0.6,0.8\n" +
		",,2,2026-10-13T10:32:00Z," + testCamera + ",1,motion_stop,Human,track-3,ms-3,,,,,,\n"
	reader, _, _ := eventServer(t, csv)

	stops, err := reader.QueryMotionStops(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(stops) != 1 || stops[0].TrackID != "track-3" {
		t.Errorf("got %+v; want only track-3 (empty/blank track_id skipped)", stops)
	}
}

// Requirement: U2-07-01
// Skips motion_start rows with missing or empty track ID.
func TestQueryMotionStartsSkipsMissingTrackID(t *testing.T) {
	csv := "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string\n" +
		"#group,false,false,false,true,true,true,true,true,false\n" +
		"#default,_result,,,,,,,,\n" +
		",result,table,_time,camera_id,channel_id,event_type,object_type,track_id,event_id\n" +
		",,0,2026-10-13T10:30:00Z," + testCamera + ",1,motion_start,Human,,mstart-1\n" +
		",,1,2026-10-13T10:31:00Z," + testCamera + ",1,motion_start,Human,   ,mstart-2\n" +
		",,2,2026-10-13T10:32:00Z," + testCamera + ",1,motion_start,Human,track-3,mstart-3\n"
	reader, _, _ := eventServer(t, csv)

	starts, err := reader.QueryMotionStarts(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(starts) != 1 || starts[0].TrackID != "track-3" {
		t.Errorf("got %+v; want only track-3 (empty/blank track_id skipped)", starts)
	}
}

// Requirement: U2-07-01
// A failed InfluxDB query for motion_stop returns an error.
func TestQueryMotionStopsReturnsQueryError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()

	got, err := reader.QueryMotionStops(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err == nil {
		t.Errorf("got = %+v; want an error", got)
	}
}

// Requirement: U2-07-01
// A failed InfluxDB query for motion_start returns an error.
func TestQueryMotionStartsReturnsQueryError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	defer reader.Close()

	got, err := reader.QueryMotionStarts(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err == nil {
		t.Errorf("got = %+v; want an error", got)
	}
}

// The warning about a camera without data within the event lookback
// needs the cameras with data before it. The test proves that QueryCameraIDs asks
// InfluxDB only for the camera_id tag values of Part 1's measurements in the
// range, only for rows Part 2 evaluates, and returns them as canonical UUIDs without
// empty or invalid tags.
func TestQueryCameraIDsReadsTagValuesInTheRange(t *testing.T) {
	// Arrange
	csv := "#datatype,string,long,string\n#group,false,false,false\n#default,_result,,\n,result,table,_value\n" +
		",,0,00000000-0000-0000-0000-0000000000C2\n,,0,not-a-uuid\n,,0,\n"
	reader, query, _ := eventServer(t, csv)

	// Act
	cameras, err := reader.QueryCameraIDs(context.Background(), eventStop.Add(-25*time.Hour), eventStop.Add(-time.Hour))

	// Assert
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cameras, []string{testCamera}) {
		t.Errorf("cameras = %v; want [%s]", cameras, testCamera)
	}
	for _, part := range []string{`schema.tagValues(bucket: "axis_data", tag: "camera_id"`,
		`r._measurement == "track_features" or (r._measurement == "track_events" and (r.event_type == "acceleration_of_object" or`,
		`r.event_type == "unusual_sound_level")))`, `and r.object_type !~ /^(?i)head$/`,
		`start: time(v: "2026-10-12T09:35:00Z"), stop: time(v: "2026-10-13T09:35:00Z")`} {
		if !strings.Contains(*query, part) {
			t.Errorf("query lacks %s:\n%s", part, *query)
		}
	}
	if _, err := reader.QueryCameraIDs(context.Background(), eventStop, eventStop); err == nil {
		t.Error("empty range: want an error")
	}
}

// QueryCameraIDs counts only the event types Part 2 reads, so a camera
// whose first row is a track_started is not warned about. The test proves that
// evaluatedEventTypes is exactly the set of event types the reader's Query methods
// ask InfluxDB for, so a new query cannot be left out of the warning.
func TestEvaluatedEventTypesCoverEveryQuery(t *testing.T) {
	// Arrange: a fake InfluxDB that records every query
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		queries = append(queries, body.Query)
		w.Header().Set("Content-Type", "text/csv")
	}))
	t.Cleanup(server.Close)
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	t.Cleanup(reader.Close)
	args := []reflect.Value{reflect.ValueOf(context.Background()), reflect.ValueOf(eventStop.Add(-time.Hour)), reflect.ValueOf(eventStop)}

	// Act: call every Query method of InfluxReader
	readerType := reflect.TypeOf((*InfluxReader)(nil)).Elem()
	for i := range readerType.NumMethod() {
		if name := readerType.Method(i).Name; strings.HasPrefix(name, "Query") {
			reflect.ValueOf(reader).MethodByName(name).Call(args)
		}
	}

	// Assert
	queried := map[string]bool{}
	for _, query := range queries {
		for _, match := range regexp.MustCompile(`r\.event_type == "([a-z_]+)"`).FindAllStringSubmatch(query, -1) {
			queried[match[1]] = true
		}
	}
	listed := map[string]bool{}
	for _, eventType := range evaluatedEventTypes {
		listed[eventType] = true
	}
	if !reflect.DeepEqual(queried, listed) {
		t.Errorf("event types queried %v; evaluatedEventTypes %v", slices.Sorted(maps.Keys(queried)), evaluatedEventTypes)
	}
}
