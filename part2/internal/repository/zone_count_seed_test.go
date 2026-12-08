package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

// sequenceServer answers the n-th query with the n-th CSV and records the
// queries.
func sequenceServer(t *testing.T, csvs ...string) (*InfluxDBReader, *[]string) {
	t.Helper()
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
		if n := len(queries); n <= len(csvs) {
			_, _ = fmt.Fprint(w, csvs[n-1])
		}
	}))
	t.Cleanup(server.Close)
	reader := NewInfluxDBReader(server.URL, "fixture", "company2", "axis_data", zap.NewNop())
	t.Cleanup(reader.Close)
	return reader, &queries
}

const lastCountHeader = "#group,false,false,true,true,false,false,true,true,true,true,true,true,true\n" +
	"#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,long,string,string,string,string,string,string,string\n" +
	"#default,_result,,,,,,,,,,,,\n" +
	",result,table,_start,_stop,_time,_value,_field,_measurement,camera_id,channel_id,event_type,object_type,zone_id\n"

const lastReasonHeader = "#group,false,false,true,true,false,false,true,true,true,true,true,true,true\n" +
	"#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,string,string,string,string,string,string,string,string\n" +
	"#default,_result,,,,,,,,,,,,\n" +
	",result,table,_start,_stop,_time,_value,_field,_measurement,camera_id,channel_id,event_type,object_type,zone_id\n"

// A series that ends in a count marked stream_lost gives that count, with its
// reason, after the last count before it, so the zone count rules see the
// outage as in the raw read. A series whose last reason is older than
// its last count gives only the count, without a further query.
func TestQueryLatestZoneObjectCountsGivesTheCountBeforeAStreamOutage(t *testing.T) {
	// Arrange: Human ends in a marked 0 at 09:00, after 5 at 08:00; Car's last
	// count, 3 at 09:30, is after an older outage
	const span = "2026-10-12T09:35:00Z,2026-10-13T09:34:20Z"
	first := lastCountHeader +
		",,0," + span + ",2026-10-13T09:00:00Z,0,object_count,track_events," + testCamera + ",1,zone_object_count,Human,zone-1\n" +
		",,1," + span + ",2026-10-13T09:30:00Z,3,object_count,track_events," + testCamera + ",1,zone_object_count,Car,zone-1\n" +
		"\n" + lastReasonHeader +
		",,2," + span + ",2026-10-13T09:00:00Z,stream_lost,reason,track_events," + testCamera + ",1,zone_object_count,Human,zone-1\n" +
		",,3," + span + ",2026-10-13T07:00:00Z,stream_lost,reason,track_events," + testCamera + ",1,zone_object_count,Car,zone-1\n"
	before := lastCountHeader +
		",,0,2026-10-12T09:35:00Z,2026-10-13T09:00:00Z,2026-10-13T08:00:00Z,5,object_count,track_events," + testCamera + ",1,zone_object_count,Human,zone-1\n"
	reader, queries := sequenceServer(t, first, before)
	from, stop := eventStop.Add(-25*time.Hour), eventStop.Add(-time.Hour-40*time.Second)

	// Act
	got, err := reader.QueryLatestZoneObjectCounts(context.Background(), from, stop)

	// Assert
	if err != nil {
		t.Fatal(err)
	}
	human := ZoneObjectCount{CameraID: testCamera, ChannelID: "1", ZoneID: "zone-1", ObjectType: "Human"}
	prior, marked, car := human, human, human
	prior.Count, prior.Time = 5, time.Date(2026, 10, 13, 8, 0, 0, 0, time.UTC)
	marked.Count, marked.Time, marked.Reason = 0, time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC), ZoneCountReasonStreamLost
	car.ObjectType, car.Count, car.Time = "Car", 3, time.Date(2026, 10, 13, 9, 30, 0, 0, time.UTC)
	if want := []ZoneObjectCount{prior, marked, car}; !reflect.DeepEqual(got, want) {
		t.Errorf("got = %+v;\nwant %+v", got, want)
	}
	if len(*queries) != 2 {
		t.Fatalf("queries = %d; want 2: one for every series, one for the series that ends in an outage", len(*queries))
	}
	second := (*queries)[1]
	for _, part := range []string{
		`stop: time(v: "2026-10-13T09:00:00Z")`,
		`r.channel_id == "1" and r.zone_id == "zone-1" and r.object_type == "Human"`,
		`r.camera_id == "` + testCamera + `"`,
		`r._field == "object_count")`, "|> last()",
	} {
		if !strings.Contains(second, part) {
			t.Errorf("second query lacks %s:\n%s", part, second)
		}
	}
	for _, q := range *queries {
		if strings.Contains(q, "pivot") {
			t.Errorf("query is not pushed down to storage:\n%s", q)
		}
	}
}

// An outage of several cameras costs one more query, not one per series: the
// counts before every marked count are read together.
func TestQueryLatestZoneObjectCountsReadsTheCountsBeforeAnOutageInOneQuery(t *testing.T) {
	// Arrange: three series end in a marked 0 at 09:00, on two cameras
	const other = "00000000-0000-0000-0000-0000000000c3"
	const span = "2026-10-12T09:35:00Z,2026-10-13T09:34:20Z"
	series := []struct{ camera, class string }{{testCamera, "Human"}, {testCamera, "Car"}, {other, "Human"}}
	first, reasons, before := lastCountHeader, lastReasonHeader, ""
	for i, s := range series {
		first += fmt.Sprintf(",,%d,%s,2026-10-13T09:00:00Z,0,object_count,track_events,%s,1,zone_object_count,%s,zone-1\n", i, span, s.camera, s.class)
		reasons += fmt.Sprintf(",,%d,%s,2026-10-13T09:00:00Z,stream_lost,reason,track_events,%s,1,zone_object_count,%s,zone-1\n", i+3, span, s.camera, s.class)
		// One result per yield, as InfluxDB answers.
		before += strings.Replace(lastCountHeader, "#default,_result,", fmt.Sprintf("#default,prior%d,", i), 1) +
			fmt.Sprintf(",,0,2026-10-12T09:35:00Z,2026-10-13T09:00:00Z,2026-10-13T08:00:00Z,%d,object_count,track_events,%s,1,zone_object_count,%s,zone-1\n\n",
				i+2, s.camera, s.class)
	}
	reader, queries := sequenceServer(t, first+"\n"+reasons, before)

	// Act
	got, err := reader.QueryLatestZoneObjectCounts(context.Background(), eventStop.Add(-25*time.Hour), eventStop.Add(-time.Hour))

	// Assert: two queries, and every series gives its prior count and its
	// marked 0
	if err != nil {
		t.Fatal(err)
	}
	if len(*queries) != 2 {
		t.Fatalf("queries = %d; want 2 for three series in an outage", len(*queries))
	}
	if n := strings.Count((*queries)[1], "|> yield("); n != 3 {
		t.Errorf("second query has %d yields; want 3:\n%s", n, (*queries)[1])
	}
	if len(got) != 6 {
		t.Fatalf("got %d rows; want 6: %+v", len(got), got)
	}
	for i, s := range series {
		prior, marked := got[2*i], got[2*i+1]
		if prior.CameraID != s.camera || prior.ObjectType != s.class || prior.Count != i+2 || prior.Reason != "" {
			t.Errorf("prior count of %v = %+v; want %d without a reason", s, prior, i+2)
		}
		if marked.CameraID != s.camera || marked.ObjectType != s.class || marked.Count != 0 || marked.Reason != ZoneCountReasonStreamLost {
			t.Errorf("last count of %v = %+v; want the marked 0", s, marked)
		}
	}
}
