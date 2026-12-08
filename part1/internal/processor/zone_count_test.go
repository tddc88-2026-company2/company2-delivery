package processor

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// zoneCountsOf returns the zone_object_count events as "zone/class=count",
// in the order they were written.
func zoneCountsOf(repo *fakeRepo) []string {
	var counts []string
	for _, e := range repo.eventsOfType("zone_object_count") {
		n := int64(-1)
		if e.ObjectCount != nil {
			n = *e.ObjectCount
		}
		counts = append(counts, fmt.Sprintf("%s/%s=%d", e.ZoneID, e.ObjectType, n))
	}
	return counts
}

func assertZoneCounts(t *testing.T, repo *fakeRepo, want ...string) {
	t.Helper()
	// Fatal, so that a test that goes on to read the events by index stops
	if got := zoneCountsOf(repo); !slices.Equal(got, want) {
		t.Fatalf("zone_object_count = %v, want %v", got, want)
	}
}

func carInside(trackID string) domain.Detection { return objectAt(trackID, "Car", insideX, insideY) }

func TestU1_18_01_EnteringZoneRaisesTheCount(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: one person walks in, and then a second one
	handleFrames(t, proc, 0,
		frame{outside("a"), outside("b")},
		frame{inside("a"), outside("b")},
		frame{inside("a"), inside("b")},
	)

	// Assert
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=2")
	if got := repo.eventsOfType("zone_object_count")[0].Timestamp; got != frameTime(1) {
		t.Errorf("first count at %s, want the frame the person entered, %s", got, frameTime(1))
	}
}

func TestU1_18_01_ClassesAreCountedSeparately(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: a person is in the zone when a car drives in
	handleFrames(t, proc, 0, frame{inside("a")}, frame{inside("a"), carInside("c")})

	// Assert: the car is the first Car, and the Human count does not change
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Car=1")
}

func TestU1_18_01_OnlyMicroEventClassesAreCounted(t *testing.T) {
	// Arrange: Head is not in MicroEventClasses
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0, frame{objectAt("h", "Head", insideX, insideY)})

	// Assert
	assertZoneCounts(t, repo)
}

func TestU1_18_01_EachZoneAndCameraIsCountedSeparately(t *testing.T) {
	// Arrange: two overlapping zones on two cameras that both use channel 1
	other := domain.Zone{ZoneID: "zone-b", Polygon: squareZone.Polygon}
	proc, repo := newTestProcessor()
	proc.SetZoneSource(StaticZones{
		{CameraID: "cam-a", ChannelID: "1"}: {squareZone, other},
		{CameraID: "cam-b", ChannelID: "1"}: {squareZone},
	})

	// Act: a person with the same track ID is in the zones on both cameras
	for _, cameraID := range []string{"cam-a", "cam-b"} {
		obs := observation(frameTime(0), inside("a"))
		obs.CameraID = cameraID
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Assert: each zone of each camera has its own count of 1
	var got []string
	for _, e := range repo.eventsOfType("zone_object_count") {
		got = append(got, fmt.Sprintf("%s/%s=%d", e.CameraID, e.ZoneID, *e.ObjectCount))
	}
	want := []string{"cam-a/zone-a=1", "cam-a/zone-b=1", "cam-b/zone-a=1"}
	if !slices.Equal(got, want) {
		t.Errorf("zone_object_count = %v, want %v", got, want)
	}
}

func TestU1_18_01_NoZoneSourceGivesNoCounts(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()

	// Act
	handleFrames(t, proc, 0, frame{inside("a")})
	endTrackAt(t, proc, 1, "a")

	// Assert
	assertZoneCounts(t, repo)
}

func TestU1_18_02_ZoneObjectCountPayload(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()
	proc.SetZoneSource(StaticZones{{CameraID: "cam-a", ChannelID: "1"}: {squareZone}})
	obs := observation(frameTime(3), inside("a"))
	obs.CameraID = "cam-a"

	// Act
	if err := proc.Handle(context.Background(), obs); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	// Assert
	events := repo.eventsOfType("zone_object_count")
	if len(events) != 1 {
		t.Fatalf("zone_object_count = %v, want one", zoneCountsOf(repo))
	}
	e := events[0]
	if e.EventID == "" {
		t.Error("event_id is empty")
	}
	if e.CameraID != "cam-a" || e.ChannelID != "1" || e.ZoneID != "zone-a" || e.ObjectType != "Human" {
		t.Errorf("camera %q channel %q zone %q class %q, want cam-a 1 zone-a Human",
			e.CameraID, e.ChannelID, e.ZoneID, e.ObjectType)
	}
	if e.ObjectCount == nil || *e.ObjectCount != 1 {
		t.Errorf("object_count = %v, want 1", e.ObjectCount)
	}
	if e.Timestamp != frameTime(3) {
		t.Errorf("timestamp = %s, want the frame's camera time, %s", e.Timestamp, frameTime(3))
	}
	// It describes the zone, not one track
	if e.TrackID != "" || e.Detection != nil || e.Position != nil {
		t.Errorf("track %q detection %v position %v, want none", e.TrackID, e.Detection, e.Position)
	}
}

func TestU1_18_03_LeavingZoneLowersTheCountToZero(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act
	handleFrames(t, proc, 0,
		frame{inside("a"), inside("b")},
		frame{outside("a"), inside("b")},
		frame{outside("a"), outside("b")},
	)

	// Assert: the last one out gives 0
	assertZoneCounts(t, repo, "zone-a/Human=2", "zone-a/Human=1", "zone-a/Human=0")
}

func TestU1_18_03_TrackEndingInsideLowersTheCount(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)
	handleFrames(t, proc, 0, frame{inside("a")})

	// Act: the camera ends the track while it is in the zone
	endTrackAt(t, proc, 1, "a")

	// Assert: no exited_zone, but the count drops in that frame
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 0 {
		t.Errorf("exited_zone = %v, want none", got)
	}
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0")
	if got := repo.eventsOfType("zone_object_count")[1].Timestamp; got != frameTime(1) {
		t.Errorf("count 0 at %s, want the frame the track ended, %s", got, frameTime(1))
	}
}

func TestU1_18_03_LostTrackInsideLowersTheCount(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)
	handleFrames(t, proc, 0, frame{inside("a")})

	// Act: a is not seen again, and another person is seen outside until a
	// has been gone for the lost-track timeout
	for n := 1; n <= 10; n++ {
		handleFrames(t, proc, n, frame{outside("b")})
	}

	// Assert: the count drops in the frame that found a lost, not at the
	// time a was last seen, so the counts stay in time order
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0")
	if got := repo.eventsOfType("zone_object_count")[1].Timestamp; got != frameTime(10) {
		t.Errorf("count 0 at %s, want the frame that ended the track, %s", got, frameTime(10))
	}
}

func TestU1_18_04_NoEventWhileTheCountIsUnchanged(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: the person moves around inside the zone, and then stands on its
	// left edge while the box jitters across it
	frames := []frame{{inside("a")}, {personAt("a", 0.375, 0.375)}, {personAt("a", 0.625, 0.5)}}
	for i := 0; i < 5; i++ {
		frames = append(frames, frame{atX("a", 0.246)}, frame{atX("a", 0.254)})
	}
	handleFrames(t, proc, 0, frames...)

	// Assert
	assertZoneCounts(t, repo, "zone-a/Human=1")
}

func TestU1_18_05_OneLeavingAndOneEnteringInAFrameGivesNoEvent(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: in frame 1, a walks out as b walks in
	handleFrames(t, proc, 0, frame{inside("a"), outside("b")}, frame{outside("a"), inside("b")})

	// Assert: the count is 1 at the end of both frames
	assertZoneCounts(t, repo, "zone-a/Human=1")
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 1 {
		t.Errorf("exited_zone = %v, want one: the zone events are still written", got)
	}
}

func TestU1_18_05_SeveralChangesInAFrameGiveOneEventWithTheFinalCount(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: three people come into view inside the zone in the same frame
	handleFrames(t, proc, 0, frame{inside("a"), inside("b"), inside("c")})

	// Assert
	assertZoneCounts(t, repo, "zone-a/Human=3")
}

func TestU1_18_07_RemovedZoneIsForgottenWithoutEvent(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()
	source := &switchableZones{zones: []domain.Zone{squareZone}}
	proc.SetZoneSource(source)
	handleFrames(t, proc, 0, frame{inside("a"), inside("b")})

	// Act: the zone is removed while both are in it, and then one track
	// ends and the other leaves the area
	source.zones = nil
	handleFrames(t, proc, 1, frame{inside("a"), inside("b")})
	endTrackAt(t, proc, 2, "a")
	handleFrames(t, proc, 3, frame{outside("b")})

	// Assert: only the count from before the removal
	assertZoneCounts(t, repo, "zone-a/Human=2")
}

func TestU1_18_07_TrackEndingBeforeItSeesTheRemovalDoesNotCount(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()
	source := &switchableZones{zones: []domain.Zone{squareZone}}
	proc.SetZoneSource(source)
	handleFrames(t, proc, 0, frame{inside("a")})

	// Act: the zone is removed and a's track ends in the same frame, before
	// a was checked against the zones again
	source.zones = nil
	endTrackAt(t, proc, 1, "a")

	// Assert: the count was forgotten, so ending a does not lower it
	assertZoneCounts(t, repo, "zone-a/Human=1")
}

func TestRedrawnZoneIsCountedAgainstItsNewPolygon(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()
	source := &switchableZones{zones: []domain.Zone{squareZone}}
	proc.SetZoneSource(source)
	handleFrames(t, proc, 0, frame{inside("a")})

	// Act: the zone is redrawn to the right half of the old one, which the
	// person standing in the middle is now outside of
	source.zones = []domain.Zone{{ZoneID: "zone-a", Polygon: []domain.Position{
		{X: 0.625, Y: 0.25}, {X: 0.75, Y: 0.25}, {X: 0.75, Y: 0.75}, {X: 0.625, Y: 0.75},
	}}}
	handleFrames(t, proc, 1, frame{inside("a")})

	// Assert
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0")
}

func TestCountIsLoweredForTheClassATrackEnteredAs(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)

	// Act: the camera enters a track as Human, then changes it to Car while
	// it is in the zone, and it leaves as Car
	handleFrames(t, proc, 0,
		frame{inside("a")},
		frame{carInside("a")},
		frame{objectAt("a", "Car", outsideX, outsideY)},
	)

	// Assert: Human goes back to 0, and Car never counted it
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0")
}

func TestNewLifecycleOfTrackIDIsCountedAgain(t *testing.T) {
	// Arrange
	proc, repo := newZoneProcessor(squareZone)
	handleFrames(t, proc, 0, frame{inside("a")})
	endTrackAt(t, proc, 1, "a")

	// Act: the camera uses the track ID again
	handleFrames(t, proc, 2, frame{inside("a")})

	// Assert
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0", "zone-a/Human=1")
}
