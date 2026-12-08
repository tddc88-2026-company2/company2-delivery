package repository

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// postureChangeCSV holds three posture_change rows: one complete fall, one without
// aspect_ratio_before and one without a track ID.
const postureChangeCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string,double,double,double,double,double,double,double,double,double,double,double,double,double\n" +
	"#group,false,false,false,true,true,true,true,true,true,false,false,false,false,false,false,false,false,false,false,false,false,false\n" +
	"#default,_result,,,,,,,,,,,,,,,,,,,,,\n" +
	",result,table,_time,camera_id,channel_id,event_type,object_type,track_id,event_id,class_score,aspect_ratio,aspect_ratio_before," +
	"bounding_box_top,bounding_box_bottom,bounding_box_left,bounding_box_right," +
	"bounding_box_before_top,bounding_box_before_bottom,bounding_box_before_left,bounding_box_before_right,position_1_x,position_1_y\n" +
	",,0,2026-10-13T10:30:00Z," + testCamera + ",1,posture_change,Human,track-1,pc-1,0.91,0.67,6.0,0.6,0.8,0.35,0.65,0.2,0.8,0.45,0.55,0.5,0.7\n" +
	",,1,2026-10-13T10:31:00Z," + testCamera + ",1,posture_change,Human,track-2,pc-2,0.9,0.67,,0.6,0.8,0.35,0.65,0.2,0.8,0.45,0.55,0.5,0.7\n" +
	",,2,2026-10-13T10:32:00Z," + testCamera + ",1,posture_change,Human,,pc-3,0.9,0.67,6.0,0.6,0.8,0.35,0.65,0.2,0.8,0.45,0.55,0.5,0.7\n"

// Requirement: U2-07-01
// The possible fall rule reads Part 1's posture_change events. This test proves the query
// asks for posture_change with every one of the 14 fields the rule uses (the fake InfluxDB
// returns every column whatever the query asks for, so each name is checked in the query),
// and that a row without aspect_ratio_before or without a track ID is skipped, since
// neither can be evaluated.
func TestU2_07_01_QueryPostureChanges(t *testing.T) {
	reader, query, _ := eventServer(t, postureChangeCSV)

	changes, err := reader.QueryPostureChanges(context.Background(), eventStop.Add(-time.Hour), eventStop)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(*query, `r.event_type == "posture_change"`) {
		t.Errorf("query does not select posture_change: %s", *query)
	}
	for _, field := range []string{"event_id", "class_score", "aspect_ratio", "aspect_ratio_before",
		"bounding_box_top", "bounding_box_bottom", "bounding_box_left", "bounding_box_right",
		"bounding_box_before_top", "bounding_box_before_bottom", "bounding_box_before_left", "bounding_box_before_right",
		"position_1_x", "position_1_y"} {
		if !strings.Contains(*query, `r._field == "`+field+`"`) {
			t.Errorf("query does not read the field %s: %s", field, *query)
		}
	}
	score := 0.91
	want := []TrackPostureChange{{
		CameraID:          testCamera,
		ChannelID:         "1",
		ObjectType:        "Human",
		TrackID:           "track-1",
		EventID:           "pc-1",
		ClassScore:        &score,
		AspectRatio:       0.67,
		AspectRatioBefore: 6.0,
		BoundingBox:       &BoundingBox{Top: 0.6, Bottom: 0.8, Left: 0.35, Right: 0.65},
		BoundingBoxBefore: &BoundingBox{Top: 0.2, Bottom: 0.8, Left: 0.45, Right: 0.55},
		Position:          &Position{X: 0.5, Y: 0.7},
		Time:              time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC),
	}}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %+v; want only the complete row %+v", changes, want)
	}
}
