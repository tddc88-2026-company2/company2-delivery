package processor

import (
	"context"
	"testing"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/zoneconfig"
)

// storeCamera is the camera of the frames handleCameraFrames sends.
const storeCamera = "00000000-0000-0000-0000-0000000000c1"

// handleCameraFrames is handleFrames for frames from storeCamera, since a
// zoneconfig.Store holds no zones without a camera.
func handleCameraFrames(t *testing.T, proc *Processor, first int, frames ...frame) {
	t.Helper()
	for i, dets := range frames {
		obs := observation(frameTime(first+i), dets...)
		obs.CameraID = storeCamera
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle frame %d: %v", first+i, err)
		}
	}
}

// newStoreProcessor returns a processor that gets its zones from a
// zoneconfig.Store holding zone for storeCamera, channel 1.
func newStoreProcessor(t *testing.T, zone domain.Zone) (*Processor, *fakeRepo, *zoneconfig.Store) {
	t.Helper()
	proc, repo := newTestProcessor()
	store := zoneconfig.New()
	replaceZone(t, store, zone, 1)
	proc.SetZoneSource(store)
	return proc, repo, store
}

func replaceZone(t *testing.T, store *zoneconfig.Store, zone domain.Zone, version int64) {
	t.Helper()
	cfg := zoneconfig.Config{
		Zones:   []zoneconfig.Zone{{CameraID: storeCamera, ChannelID: "1", Zone: zone}},
		Version: version,
	}
	if _, err := store.Replace(cfg); err != nil {
		t.Fatalf("Replace: %v", err)
	}
}

func TestU1_04_04_RedrawnZoneWithTrackStillInsideGivesNoEvent(t *testing.T) {
	// Arrange
	proc, repo, store := newStoreProcessor(t, squareZone)
	handleCameraFrames(t, proc, 0, frame{inside("a")})

	// Act: the zone is redrawn larger, so the ground point is still inside
	larger := domain.Zone{ZoneID: squareZone.ZoneID, Polygon: []domain.Position{
		{X: 0.125, Y: 0.125}, {X: 0.875, Y: 0.125}, {X: 0.875, Y: 0.875}, {X: 0.125, Y: 0.875},
	}}
	replaceZone(t, store, larger, 2)
	handleCameraFrames(t, proc, 1, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "entered_zone"); len(got) != 1 {
		t.Errorf("entered_zone = %v, want only the first one", got)
	}
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 0 {
		t.Errorf("exited_zone = %v, want none", got)
	}
}

func TestU1_05_03_RedrawnZoneWithTrackNowOutsideGivesExitedZone(t *testing.T) {
	// Arrange
	proc, repo, store := newStoreProcessor(t, squareZone)
	handleCameraFrames(t, proc, 0, frame{inside("a")})

	// Act: the zone is redrawn to the top-left corner, away from the person
	corner := domain.Zone{ZoneID: squareZone.ZoneID, Polygon: []domain.Position{
		{X: 0, Y: 0}, {X: 0.25, Y: 0}, {X: 0.25, Y: 0.25}, {X: 0, Y: 0.25},
	}}
	replaceZone(t, store, corner, 2)
	handleCameraFrames(t, proc, 1, frame{inside("a")})

	// Assert
	if got := zoneEventsOf(repo, "exited_zone"); len(got) != 1 || got[0] != "zone-a" {
		t.Errorf("exited_zone = %v, want one for zone-a", got)
	}
}
