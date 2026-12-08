package repository

import (
	"context"
	"strings"
	"testing"
	"time"
)

// nearOtherTrackCSV has one complete meeting, and one without a second track that
// is skipped.
const nearOtherTrackCSV = "#datatype,string,long,dateTime:RFC3339,string,string,string,string,string,string,string,double,double,double,double,double\n" +
	"#group,false,false,false,true,true,true,true,true,true,false,false,false,false,false,false\n" +
	"#default,_result,,,,,,,,,,,,,,\n" +
	",result,table,_time,channel_id,event_type,object_type,track_id,object_type_2,track_id_2,event_id,distance,position_1_x,position_1_y,position_2_x,position_2_y\n" +
	",,0,2026-10-13T10:30:00Z,1,near_other_track,Car,c1,Human,h1,n1,0.04,0.40,0.50,0.43,0.52\n" +
	",,1,2026-10-13T10:31:00Z,1,near_other_track,Car,c2,,,n2,0.03,0.10,0.10,0.12,0.11\n"

// Requirement: U2-04-06, U2-04-08
// WHEN two tracked objects interact, THE system SHALL know both tracks, their
// classes, both positions and the distance. The test proves that the second
// track's ID and class, which Part 1 writes as tags, are read with the event, and
// that an event without a second track is skipped.
func TestU2_04_06_QueryNearOtherTracksReturnsBothTracks(t *testing.T) {
	server, query, _ := eventServer(t, nearOtherTrackCSV)
	var reader InfluxReader = server

	got, err := reader.QueryNearOtherTracks(context.Background(), eventStop.Add(-time.Hour), eventStop)

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got = %+v; want the one meeting with both tracks", got)
	}
	n := got[0]
	if n.ChannelID != "1" || n.EventID != "n1" || n.ObjectType != "Car" || n.TrackID != "c1" ||
		n.ObjectType2 != "Human" || n.TrackID2 != "h1" || n.Distance == nil || *n.Distance != 0.04 ||
		n.Position == nil || *n.Position != (Position{X: 0.40, Y: 0.50}) ||
		n.Position2 == nil || *n.Position2 != (Position{X: 0.43, Y: 0.52}) ||
		!n.Time.Equal(time.Date(2026, 10, 13, 10, 30, 0, 0, time.UTC)) {
		t.Errorf("got = %+v; want c1 (Car) near h1 (Human) at 0.04 with both positions", n)
	}
	if !strings.Contains(*query, `r.event_type == "near_other_track"`) {
		t.Errorf("Flux query lacks the near_other_track filter: %s", *query)
	}
}
