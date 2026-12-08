package repository

import (
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

var sampleStart = time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)

// boxAt returns a detection of track whose box is moved right by dx.
func boxAt(track string, dx float32) domain.Detection {
	return domain.Detection{
		ObjectTrackID:     track,
		ClassType:         "Human",
		BoundingBoxTop:    0.2,
		BoundingBoxBottom: 0.6,
		BoundingBoxLeft:   0.1 + dx,
		BoundingBoxRight:  0.2 + dx,
	}
}

func TestU3_34_01_StoresAtMostSampleRatePerTrack(t *testing.T) {
	// Arrange: 5 per second, and a track that moves in every 30 fps frame
	s := newPositionSampler(5)
	obs := domain.TrackObservation{CameraID: "cam", ChannelID: "1"}

	// Act: one second of frames
	stored := 0
	for frame := 0; frame < 30; frame++ {
		ts := sampleStart.Add(time.Duration(frame) * time.Second / 30)
		if s.shouldStore(obs, boxAt("t1", float32(frame)*0.01), ts) {
			stored++
		}
	}

	// Assert
	if stored != 5 {
		t.Errorf("stored %d boxes in one second; want 5", stored)
	}
}

func TestU3_34_01_SkipsABoxThatHasNotMoved(t *testing.T) {
	// Arrange
	s := newPositionSampler(5)
	obs := domain.TrackObservation{CameraID: "cam", ChannelID: "1"}
	s.shouldStore(obs, boxAt("t1", 0), sampleStart)

	// Act: the same box, and one that moved less than the jitter limit
	still := s.shouldStore(obs, boxAt("t1", 0), sampleStart.Add(400*time.Millisecond))
	jitter := s.shouldStore(obs, boxAt("t1", 0.001), sampleStart.Add(600*time.Millisecond))
	moved := s.shouldStore(obs, boxAt("t1", 0.01), sampleStart.Add(800*time.Millisecond))

	// Assert
	if still || jitter {
		t.Errorf("still = %v, jitter = %v; want both skipped", still, jitter)
	}
	if !moved {
		t.Error("a box that moved was skipped")
	}
}

func TestU3_34_01_StoresAStillBoxOncePerSecond(t *testing.T) {
	// Arrange
	s := newPositionSampler(5)
	obs := domain.TrackObservation{CameraID: "cam", ChannelID: "1"}
	s.shouldStore(obs, boxAt("t1", 0), sampleStart)

	// Act
	before := s.shouldStore(obs, boxAt("t1", 0), sampleStart.Add(900*time.Millisecond))
	after := s.shouldStore(obs, boxAt("t1", 0), sampleStart.Add(time.Second))

	// Assert
	if before || !after {
		t.Errorf("before = %v, after = %v; want skipped, then stored", before, after)
	}
}

func TestU3_34_01_SamplesEachTrackAndCameraOnItsOwn(t *testing.T) {
	// Arrange: cameras share channel IDs and number their own tracks
	s := newPositionSampler(5)
	cam1 := domain.TrackObservation{CameraID: "cam1", ChannelID: "1"}
	cam2 := domain.TrackObservation{CameraID: "cam2", ChannelID: "1"}

	// Act: all in the same frame
	first := s.shouldStore(cam1, boxAt("t1", 0), sampleStart)
	otherTrack := s.shouldStore(cam1, boxAt("t2", 0), sampleStart)
	otherCamera := s.shouldStore(cam2, boxAt("t1", 0), sampleStart)
	again := s.shouldStore(cam1, boxAt("t1", 0.05), sampleStart)

	// Assert
	if !first || !otherTrack || !otherCamera {
		t.Errorf("first = %v, otherTrack = %v, otherCamera = %v; want all stored",
			first, otherTrack, otherCamera)
	}
	if again {
		t.Error("the same track was stored twice in one frame")
	}
}

func TestU3_34_01_StoresAgainWhenTheCameraTimeStepsBack(t *testing.T) {
	// Arrange
	s := newPositionSampler(5)
	obs := domain.TrackObservation{CameraID: "cam", ChannelID: "1"}
	s.shouldStore(obs, boxAt("t1", 0), sampleStart)

	// Act: a replay, or the camera's clock was set back
	got := s.shouldStore(obs, boxAt("t1", 0), sampleStart.Add(-time.Hour))

	// Assert
	if !got {
		t.Error("a box after a step back in time was skipped")
	}
}

func TestU3_34_01_ForgetsTracksThatAreGone(t *testing.T) {
	// Arrange
	s := newPositionSampler(5)
	obs := domain.TrackObservation{CameraID: "cam", ChannelID: "1"}
	s.shouldStore(obs, boxAt("gone", 0), sampleStart)

	// Act: another track is seen after the idle timeout
	s.shouldStore(obs, boxAt("t2", 0), sampleStart.Add(positionIdleTimeout))

	// Assert
	if _, kept := s.last[positionKey{camera: "cam", channel: "1", track: "gone"}]; kept {
		t.Error("the sampler kept a track that had been gone for the idle timeout")
	}
}

func TestU3_34_01_StoresNothingWhenTurnedOff(t *testing.T) {
	// Arrange: POSITION_SAMPLE_HZ=0
	s := newPositionSampler(0)
	obs := domain.TrackObservation{CameraID: "cam", ChannelID: "1"}

	// Act
	got := s.shouldStore(obs, boxAt("t1", 0), sampleStart)

	// Assert
	if got {
		t.Error("a box was stored with the sampling turned off")
	}
}

func TestU3_34_01_PositionFields(t *testing.T) {
	// Distinct values so that swapped fields are caught.
	got := positionFields(domain.Detection{
		ClassType:         "Car",
		BoundingBoxTop:    0.1,
		BoundingBoxBottom: 0.9,
		BoundingBoxLeft:   0.2,
		BoundingBoxRight:  0.4,
	})

	want := map[string]interface{}{
		"top":    float32(0.1),
		"bottom": float32(0.9),
		"left":   float32(0.2),
		"right":  float32(0.4),
	}
	if len(got) != len(want) {
		t.Errorf("got %d fields, want %d: %v", len(got), len(want), got)
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s = %v (%T), want %v (%T)", name, got[name], got[name], w, w)
		}
	}
}
