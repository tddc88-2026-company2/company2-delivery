package processor

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// squareZone is the zone the tests use: a square in the middle of the image.
// Its edges, like every position below, are multiples of 1/64, so that the
// ground points are exact in floating point. objectAt gives a box 1/8 high,
// so its ground point is 1/16 below the y it is placed at.
var squareZone = domain.Zone{
	ZoneID: "zone-a",
	Polygon: []domain.Position{
		{X: 0.25, Y: 0.25}, {X: 0.75, Y: 0.25}, {X: 0.75, Y: 0.75}, {X: 0.25, Y: 0.75},
	},
}

// Positions of a box whose ground point is outside and inside squareZone.
const (
	outsideX, outsideY float32 = 0.125, 0.5
	insideX, insideY   float32 = 0.5, 0.5
)

func newZoneProcessor(zones ...domain.Zone) (*Processor, *fakeRepo) {
	proc, repo := newTestProcessor()
	proc.SetZoneSource(StaticZones{{ChannelID: "1"}: zones})
	return proc, repo
}

func outside(trackID string) domain.Detection { return personAt(trackID, outsideX, outsideY) }
func inside(trackID string) domain.Detection  { return personAt(trackID, insideX, insideY) }

// zoneEventsOf returns the zone IDs of the events of eventType, in the order
// they were written.
func zoneEventsOf(repo *fakeRepo, eventType string) []string {
	var zones []string
	for _, e := range repo.eventsOfType(eventType) {
		zones = append(zones, e.ZoneID)
	}
	return zones
}

func TestU1_04_01_GroundPointEnteringZoneEmitsEnteredZone(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0, frame{outside("a")}, frame{outside("a")}, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 1 || got[0] != "zone-a" {
		t.Fatalf("entered_zone = %v, want one for zone-a", got)
	}
	if got := repo.eventsOfType("entered_zone")[0].Timestamp; got != frameTime(2) {
		t.Errorf("entered_zone at %s, want the first frame inside, %s", got, frameTime(2))
	}
}

func TestU1_04_01_TrackStartingInsideZoneEmitsEnteredZone(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: the person comes into view already inside the zone
	handleFrames(t, proc, 0, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 1 {
		t.Fatalf("entered_zone = %v, want one", got)
	}
}

func TestU1_04_01_ZoneIsCheckedAtGroundPoint(t *testing.T) {
	tests := []struct {
		name string
		det  domain.Detection
		want int
	}{
		// The box centre is above the zone's top edge, but the feet are in it
		{"feet inside, centre outside", personAt("a", 0.5, 14.0/64), 1},
		// The box centre is inside, but the feet are below the zone's bottom edge
		{"centre inside, feet outside", personAt("a", 0.5, 46.0/64), 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newZoneProcessor(squareZone)

			// Act
			handleFrames(t, proc, 0, frame{tt.det})

			// Assert
			if got := zoneEventsOf(repo, "entered_zone"); len(got) != tt.want {
				t.Errorf("entered_zone = %v, want %d", got, tt.want)
			}
		})
	}
}

func TestU1_04_01_OnlyMicroEventClassesEnterZones(t *testing.T) {
	// Arrange: Head is not in MicroEventClasses, so a person's head does not
	// enter the zone a second time
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0, frame{objectAt("head", "Head", insideX, insideY)})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 0 {
		t.Errorf("entered_zone = %v, want none for Head", got)
	}
}

func TestClassOutsideMicroEventClassesNeverEntersZone(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: a Head walks in and out, and a Human outside the zone is changed
	// to Head before it walks in
	handleFrames(t, proc, 0,
		frame{objectAt("head", "Head", outsideX, outsideY), outside("a")},
		frame{objectAt("head", "Head", insideX, insideY), objectAt("a", "Head", outsideX, outsideY)},
		frame{objectAt("head", "Head", outsideX, outsideY), objectAt("a", "Head", insideX, insideY)},
	)

	// Assert
	for _, eventType := range []string{"entered_zone", "exited_zone"} {
		if got := zoneEventsOf(repo, eventType); len(got) != 0 {
			t.Errorf("%s = %v, want none", eventType, got)
		}
	}
	assertZoneCounts(t, repo)
}

func TestReclassifiedTrackLeavingZoneEmitsExitedZoneAsItEntered(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: the track enters as Human, the camera changes it to Head, which is
	// not in MicroEventClasses, and it leaves as Head
	handleFrames(t, proc, 0,
		frame{inside("a")},
		frame{objectAt("a", "Head", insideX, insideY)},
		frame{objectAt("a", "Head", outsideX, outsideY)},
	)

	// Assert
	events := repo.eventsOfType("exited_zone")
	if len(events) != 1 {
		t.Fatalf("got %d exited_zone, want 1", len(events))
	}
	if events[0].ObjectType != "Human" || events[0].Timestamp != frameTime(2) {
		t.Errorf("exited_zone as %q at %s, want Human at %s",
			events[0].ObjectType, events[0].Timestamp, frameTime(2))
	}
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0")
}

func TestU1_04_01_StaleDetectionDoesNotEnterZone(t *testing.T) {
	// Arrange: the person is in the zone's area in frame 3, before the zone
	// is configured
	proc, repo := newTestProcessor()
	source := &switchableZones{}
	proc.SetZoneSource(source)
	handleFrames(t, proc, 3, frame{inside("a")})
	source.zones = []domain.Zone{squareZone}

	// Act: a detection older than the track's last one arrives late. It does
	// not update the active-track record, so it gives no zone event, which
	// would otherwise carry the late frame's time
	handleFrames(t, proc, 2, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 0 {
		t.Errorf("entered_zone = %v, want none", got)
	}

	// Act: the next frame enters the zone
	handleFrames(t, proc, 4, frame{inside("a")})

	// Assert
	if got := repo.eventsOfType("entered_zone"); len(got) != 1 || got[0].Timestamp != frameTime(4) {
		t.Errorf("entered_zone = %v, want one at frame 4", got)
	}
}

func TestU1_04_01_ZonesOfOtherChannelsAreNotUsed(t *testing.T) {
	// Arrange: the zone belongs to channel 2, and the track is on channel 1
	proc, repo := newTestProcessor()
	proc.SetZoneSource(StaticZones{{ChannelID: "2"}: {squareZone}})

	// Act
	handleFrames(t, proc, 0, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 0 {
		t.Errorf("entered_zone = %v, want none", got)
	}
}

func TestU1_04_01_ZonesOfOtherCamerasAreNotUsed(t *testing.T) {
	// Arrange: both cameras use channel 1, and only camera B has the zone
	proc, repo := newTestProcessor()
	proc.SetZoneSource(StaticZones{{CameraID: "cam-b", ChannelID: "1"}: {squareZone}})
	onCamera := func(cameraID string, n int) {
		obs := observation(frameTime(n), inside("a"))
		obs.CameraID = cameraID
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Act: the same track ID is inside the zone's area on both cameras
	onCamera("cam-a", 0)
	onCamera("cam-b", 0)

	// Assert
	events := repo.eventsOfType("entered_zone")
	if len(events) != 1 || events[0].CameraID != "cam-b" {
		t.Errorf("entered_zone = %v, want one on cam-b", events)
	}
}

func TestU1_04_01_NoZoneSourceGivesNoZoneEvents(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()

	// Act
	handleFrames(t, proc, 0, frame{outside("a")}, frame{inside("a")}, frame{outside("a")})

	// Assert
	if n := len(repo.eventsOfType("entered_zone")) + len(repo.eventsOfType("exited_zone")); n != 0 {
		t.Errorf("got %d zone events, want none", n)
	}
}

// assertZonePayload checks the fields that entered_zone and exited_zone share.
func assertZonePayload(t *testing.T, e domain.EventRecord, det domain.Detection, timestamp string) {
	t.Helper()
	if _, err := uuid.Parse(e.EventID); err != nil {
		t.Errorf("event_id = %q, want a UUID: %v", e.EventID, err)
	}
	if e.TrackID != det.ObjectTrackID {
		t.Errorf("track_id = %q, want %q", e.TrackID, det.ObjectTrackID)
	}
	if e.ZoneID != "zone-a" {
		t.Errorf("zone_id = %q, want zone-a", e.ZoneID)
	}
	if e.ChannelID != "1" || e.ObjectType != "Human" {
		t.Errorf("channel_id, object_type = %q, %q, want 1, Human", e.ChannelID, e.ObjectType)
	}
	if e.Timestamp != timestamp {
		t.Errorf("timestamp = %s, want the camera time %s", e.Timestamp, timestamp)
	}
	wantPosition := domain.Position{
		X: float64(det.BoundingBoxLeft+det.BoundingBoxRight) / 2,
		Y: float64(det.BoundingBoxBottom),
	}
	if e.Position == nil || *e.Position != wantPosition {
		t.Errorf("position = %v, want the ground point %v", e.Position, wantPosition)
	}
	if e.Detection == nil || *e.Detection != det {
		t.Errorf("detection = %v, want %v", e.Detection, det)
	}
}

func TestU1_04_02_EnteredZonePayload(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0, frame{outside("a")}, frame{inside("a")})

	// Assert
	events := repo.eventsOfType("entered_zone")
	if len(events) != 1 {
		t.Fatalf("got %d entered_zone, want 1", len(events))
	}
	assertZonePayload(t, events[0], inside("a"), frameTime(1))
}

func TestU1_04_03_NoFurtherEnteredZoneWhileInside(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: the person walks around inside the zone and is missed in one frame
	handleFrames(t, proc, 0,
		frame{inside("a")},
		frame{personAt("a", 0.5, 0.375)},
		frame{},
		frame{personAt("a", 0.625, 0.5)},
		frame{inside("a")},
	)

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 1 {
		t.Errorf("entered_zone = %v, want one", got)
	}
}

func TestU1_04_03_EnteringAgainAfterLeavingGivesNewEvent(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0, frame{inside("a")}, frame{outside("a")}, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 2 {
		t.Errorf("entered_zone = %v, want two", got)
	}
}

func TestU1_04_03_NewLifecycleOfTrackIDEntersAgain(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)
	handleFrames(t, proc, 0, frame{inside("a")})
	endTrackAt(t, proc, 1, "a")

	// Act: the camera uses the track ID again
	handleFrames(t, proc, 2, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 2 {
		t.Errorf("entered_zone = %v, want one per lifecycle", got)
	}
}

func TestU1_05_01_GroundPointLeavingZoneEmitsExitedZone(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0, frame{inside("a")}, frame{inside("a")}, frame{outside("a")}, frame{outside("a")})

	// Assert
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 1 || got[0] != "zone-a" {
		t.Fatalf("exited_zone = %v, want one for zone-a", got)
	}
	if got := repo.eventsOfType("exited_zone")[0].Timestamp; got != frameTime(2) {
		t.Errorf("exited_zone at %s, want the first frame outside, %s", got, frameTime(2))
	}
}

func TestU1_05_01_TrackOutsideAllTheTimeGivesNoExitedZone(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0, frame{outside("a")}, frame{outside("a")})

	// Assert
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 0 {
		t.Errorf("exited_zone = %v, want none", got)
	}
}

func TestU1_05_01_TrackEndingInsideZoneGivesNoExitedZone(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)
	handleFrames(t, proc, 0, frame{inside("a")})

	// Act: track_ended marks the end, so no exited_zone is written
	endTrackAt(t, proc, 1, "a")

	// Assert
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 0 {
		t.Errorf("exited_zone = %v, want none", got)
	}
	if got := len(repo.eventsOfType("track_ended")); got != 1 {
		t.Errorf("got %d track_ended, want 1", got)
	}
}

func TestU1_05_02_ExitedZonePayload(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0, frame{inside("a")}, frame{outside("a")})

	// Assert
	events := repo.eventsOfType("exited_zone")
	if len(events) != 1 {
		t.Fatalf("got %d exited_zone, want 1", len(events))
	}
	assertZonePayload(t, events[0], outside("a"), frameTime(1))
}

func TestOverlappingZonesGiveOneEventPerZone(t *testing.T) {
	// Arrange: zone-b covers the right half of zone-a
	zoneB := domain.Zone{ZoneID: "zone-b", Polygon: []domain.Position{
		{X: 0.5, Y: 0.25}, {X: 0.875, Y: 0.25}, {X: 0.875, Y: 0.75}, {X: 0.5, Y: 0.75},
	}}
	proc, repo := newZoneProcessor(squareZone, zoneB)

	// Act: into both zones, then out of zone-a but still in zone-b
	handleFrames(t, proc, 0, frame{outside("a")}, frame{personAt("a", 0.625, 0.5)}, frame{personAt("a", 0.8125, 0.5)})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 2 || got[0] != "zone-a" || got[1] != "zone-b" {
		t.Errorf("entered_zone = %v, want zone-a and zone-b", got)
	}
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 1 || got[0] != "zone-a" {
		t.Errorf("exited_zone = %v, want zone-a only", got)
	}
}

func TestSteppingIntoNextZoneExitsBeforeItEnters(t *testing.T) {
	// Arrange: zone-b lies right of zone-a without overlap
	zoneB := domain.Zone{ZoneID: "zone-b", Polygon: []domain.Position{
		{X: 0.8125, Y: 0.25}, {X: 0.9375, Y: 0.25}, {X: 0.9375, Y: 0.75}, {X: 0.8125, Y: 0.75},
	}}
	proc, repo := newZoneProcessor(squareZone, zoneB)

	// Act
	handleFrames(t, proc, 0, frame{inside("a")}, frame{personAt("a", 0.875, 0.5)})

	// Assert
	var order []string
	for _, e := range repo.events {
		if e.EventType == "entered_zone" || e.EventType == "exited_zone" {
			order = append(order, e.EventType+":"+e.ZoneID)
		}
	}
	want := []string{"entered_zone:zone-a", "exited_zone:zone-a", "entered_zone:zone-b"}
	if len(order) != len(want) {
		t.Fatalf("zone events = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Errorf("zone events = %v, want %v", order, want)
			break
		}
	}
}

// switchableZones is a ZoneSource whose zones the test can change.
type switchableZones struct{ zones []domain.Zone }

func (s *switchableZones) Zones(string, string, time.Time) []domain.Zone { return s.zones }

func TestRemovedZoneIsForgottenWithoutEvent(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()
	source := &switchableZones{zones: []domain.Zone{squareZone}}
	proc.SetZoneSource(source)
	handleFrames(t, proc, 0, frame{inside("a")})

	// Act: the zone is removed while the person is in it, and added again
	source.zones = nil
	handleFrames(t, proc, 1, frame{inside("a")})
	source.zones = []domain.Zone{squareZone}
	handleFrames(t, proc, 2, frame{inside("a")})

	// Assert: the person did not walk out, so there is no exited_zone, and
	// the zone that came back is entered anew
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 0 {
		t.Errorf("exited_zone = %v, want none", got)
	}
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 2 {
		t.Errorf("entered_zone = %v, want two", got)
	}
}

func TestNaNGroundPointKeepsZones(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)
	nan := inside("a")
	nan.BoundingBoxBottom = float32(math.NaN())

	// Act: a frame without a usable position neither leaves nor enters
	handleFrames(t, proc, 0, frame{inside("a")}, frame{nan}, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 0 {
		t.Errorf("exited_zone = %v, want none", got)
	}
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 1 {
		t.Errorf("entered_zone = %v, want one", got)
	}
}

func TestPolygonContains(t *testing.T) {
	// An L shape: the square from (0, 0) to (1, 1) without its top-right quarter
	lShape := []domain.Position{
		{X: 0, Y: 0}, {X: 0.5, Y: 0}, {X: 0.5, Y: 0.5}, {X: 1, Y: 0.5}, {X: 1, Y: 1}, {X: 0, Y: 1},
	}
	tests := []struct {
		name    string
		polygon []domain.Position
		point   domain.Position
		want    bool
	}{
		{"inside square", squareZone.Polygon, domain.Position{X: 0.5, Y: 0.5}, true},
		{"left of square", squareZone.Polygon, domain.Position{X: 0.125, Y: 0.5}, false},
		{"below square", squareZone.Polygon, domain.Position{X: 0.5, Y: 0.875}, false},
		{"on edge", squareZone.Polygon, domain.Position{X: 0.25, Y: 0.5}, true},
		{"on corner", squareZone.Polygon, domain.Position{X: 0.75, Y: 0.75}, true},
		{"level with corner, outside", squareZone.Polygon, domain.Position{X: 0.875, Y: 0.25}, false},
		{"in L shape", lShape, domain.Position{X: 0.25, Y: 0.25}, true},
		{"in L shape's notch", lShape, domain.Position{X: 0.75, Y: 0.25}, false},
		{"on L shape's inner corner", lShape, domain.Position{X: 0.5, Y: 0.5}, true},
		{"two corners", squareZone.Polygon[:2], domain.Position{X: 0.5, Y: 0.25}, false},
		{"no corners", nil, domain.Position{X: 0.5, Y: 0.5}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := polygonContains(tt.polygon, tt.point); got != tt.want {
				t.Errorf("polygonContains(%v) = %v, want %v", tt.point, got, tt.want)
			}
		})
	}
}

// atX gives a person whose ground point is at x, level with the middle of
// squareZone, whose left edge is at x = 0.25.
func atX(trackID string, x float32) domain.Detection {
	return personAt(trackID, x, insideY)
}

func TestJitterAroundTheEdgeGivesNoZoneEvents(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: a person stands on the left edge, inside and then outside, and
	// the box jitters 0.004 to both sides of it
	jitter := func(trackID string) []frame {
		var frames []frame
		for i := 0; i < 10; i++ {
			frames = append(frames, frame{atX(trackID, 0.246)}, frame{atX(trackID, 0.254)})
		}
		return frames
	}
	handleFrames(t, proc, 0, append([]frame{{inside("a")}}, jitter("a")...)...)
	handleFrames(t, proc, 0, append([]frame{{outside("b")}}, jitter("b")...)...)

	// Assert: a entered once, at the start, and b never
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 1 {
		t.Errorf("entered_zone = %v, want one, when a starts inside", got)
	}
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 0 {
		t.Errorf("exited_zone = %v, want none", got)
	}
}

func TestZoneEventsCountOnceClearOfTheEdge(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: the person jitters on the edge, steps 0.02 in, jitters on the
	// edge again and steps 0.02 out
	handleFrames(t, proc, 0,
		frame{outside("a")},
		frame{atX("a", 0.246)}, frame{atX("a", 0.254)},
		frame{atX("a", 0.27)},
		frame{atX("a", 0.254)}, frame{atX("a", 0.246)},
		frame{atX("a", 0.23)},
	)

	// Assert
	entered := repo.eventsOfType("entered_zone")
	exited := repo.eventsOfType("exited_zone")
	if len(entered) != 1 || entered[0].Timestamp != frameTime(3) {
		t.Errorf("entered_zone = %v, want one at %s", zoneEventsOf(repo, "entered_zone"), frameTime(3))
	}
	if len(exited) != 1 || exited[0].Timestamp != frameTime(6) {
		t.Errorf("exited_zone = %v, want one at %s", zoneEventsOf(repo, "exited_zone"), frameTime(6))
	}
}

func TestTrackStartingOnTheEdgeEntersWhenClearOfIt(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: the first frame is on the edge, so it is not yet known whether
	// the person is in the zone
	handleFrames(t, proc, 0, frame{atX("a", 0.254)}, frame{atX("a", 0.27)})

	// Assert
	entered := repo.eventsOfType("entered_zone")
	if len(entered) != 1 || entered[0].Timestamp != frameTime(1) {
		t.Errorf("entered_zone = %v, want one at %s", zoneEventsOf(repo, "entered_zone"), frameTime(1))
	}
}

func TestDistanceToSegment(t *testing.T) {
	a, b := domain.Position{X: 0.25, Y: 0.5}, domain.Position{X: 0.75, Y: 0.5}
	tests := []struct {
		name  string
		a, b  domain.Position
		point domain.Position
		want  float64
	}{
		{"beside the middle", a, b, domain.Position{X: 0.5, Y: 0.6}, 0.1},
		{"on the segment", a, b, domain.Position{X: 0.5, Y: 0.5}, 0},
		{"beyond the end", a, b, domain.Position{X: 0.85, Y: 0.5}, 0.1},
		{"diagonally off the start", a, b, domain.Position{X: 0.22, Y: 0.46}, 0.05},
		{"segment without length", a, a, domain.Position{X: 0.25, Y: 0.6}, 0.1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := distanceToSegment(tt.a, tt.b, tt.point); math.Abs(got-tt.want) > 1e-9 {
				t.Errorf("distanceToSegment = %v, want %v", got, tt.want)
			}
		})
	}
}
