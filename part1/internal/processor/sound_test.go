package processor

import (
	"context"
	"errors"
	"math"
	"testing"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

const soundCamera = "00000000-0000-0000-0000-0000000000c2"

func soundLevel() domain.SoundLevel {
	level := 68.354507
	return domain.SoundLevel{
		CameraID:        soundCamera,
		AudioSource:     "AudioDevice0Input0",
		StartedAt:       "2026-11-23T13:40:32.890Z",
		DurationSeconds: 27.541,
		MaxLevelDBA:     &level,
	}
}

func TestU1_20_01_SoundLevelWritesOneEvent(t *testing.T) {
	// Arrange
	p, repo := newTestProcessor()

	// Act
	err := p.HandleSoundLevel(context.Background(), soundLevel())

	// Assert
	if err != nil {
		t.Fatalf("HandleSoundLevel: %v", err)
	}
	if got := len(repo.eventsOfType(EventUnusualSoundLevel)); got != 1 || len(repo.events) != 1 {
		t.Fatalf("events = %v, want one %s", repo.events, EventUnusualSoundLevel)
	}
}

func TestU1_20_02_SoundLevelEventHasIDCameraSourceTimeLevelAndLength(t *testing.T) {
	// Arrange
	p, repo := newTestProcessor()

	// Act
	if err := p.HandleSoundLevel(context.Background(), soundLevel()); err != nil {
		t.Fatalf("HandleSoundLevel: %v", err)
	}

	// Assert
	e := repo.events[0]
	if e.EventID == "" {
		t.Error("event ID is empty")
	}
	if e.CameraID != soundCamera || e.AudioSource != "AudioDevice0Input0" {
		t.Errorf("camera/source = %q/%q", e.CameraID, e.AudioSource)
	}
	if e.Timestamp != "2026-11-23T13:40:32.890Z" {
		t.Errorf("timestamp = %q, want the start of the sound", e.Timestamp)
	}
	if e.SoundLevelDBA == nil || *e.SoundLevelDBA != 68.354507 {
		t.Errorf("level = %v, want 68.354507", e.SoundLevelDBA)
	}
	if e.SoundDuration == nil || *e.SoundDuration != 27.541 {
		t.Errorf("duration = %v, want 27.541", e.SoundDuration)
	}
	if e.ReachedMaxLength == nil || *e.ReachedMaxLength {
		t.Errorf("reached max length = %v, want false", e.ReachedMaxLength)
	}
	if e.ChannelID != "" || e.TrackID != "" || e.ObjectType != "" || e.Detection != nil {
		t.Errorf("sound event has track data: %+v", e)
	}
}

func TestU1_20_02_SoundLevelWithoutLevelKeepsItMissing(t *testing.T) {
	// Arrange
	p, repo := newTestProcessor()
	sound := soundLevel()
	sound.MaxLevelDBA = nil
	sound.ReachedMaxLength = true
	sound.DurationSeconds = 30

	// Act
	if err := p.HandleSoundLevel(context.Background(), sound); err != nil {
		t.Fatalf("HandleSoundLevel: %v", err)
	}

	// Assert
	e := repo.events[0]
	if e.SoundLevelDBA != nil {
		t.Errorf("level = %v, want nil", *e.SoundLevelDBA)
	}
	if e.ReachedMaxLength == nil || !*e.ReachedMaxLength {
		t.Error("reached max length not set")
	}
}

func TestU1_20_02_EachSoundGetsItsOwnEventID(t *testing.T) {
	// Arrange
	p, repo := newTestProcessor()

	// Act
	for i := 0; i < 2; i++ {
		if err := p.HandleSoundLevel(context.Background(), soundLevel()); err != nil {
			t.Fatalf("HandleSoundLevel: %v", err)
		}
	}

	// Assert
	if repo.events[0].EventID == repo.events[1].EventID {
		t.Error("two sounds got the same event ID")
	}
}

func TestSoundLevelInvalidIsRejected(t *testing.T) {
	nan := math.NaN()
	tests := []struct {
		name   string
		modify func(*domain.SoundLevel)
	}{
		{"no camera", func(s *domain.SoundLevel) { s.CameraID = " " }},
		{"no start time", func(s *domain.SoundLevel) { s.StartedAt = "" }},
		{"start time not RFC 3339", func(s *domain.SoundLevel) { s.StartedAt = "1795441232890" }},
		{"negative length", func(s *domain.SoundLevel) { s.DurationSeconds = -1 }},
		{"infinite length", func(s *domain.SoundLevel) { s.DurationSeconds = math.Inf(1) }},
		{"unknown level", func(s *domain.SoundLevel) { s.MaxLevelDBA = &nan }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			p, repo := newTestProcessor()
			sound := soundLevel()
			tc.modify(&sound)

			// Act
			err := p.HandleSoundLevel(context.Background(), sound)

			// Assert
			if !errors.Is(err, ErrInvalidSoundLevel) {
				t.Errorf("err = %v, want ErrInvalidSoundLevel", err)
			}
			if len(repo.events) != 0 {
				t.Errorf("events = %v, want none", repo.events)
			}
		})
	}
}

func TestSoundLevelOfLengthZeroIsAccepted(t *testing.T) {
	// Arrange: the boundary of a valid length
	p, repo := newTestProcessor()
	sound := soundLevel()
	sound.DurationSeconds = 0

	// Act
	err := p.HandleSoundLevel(context.Background(), sound)

	// Assert
	if err != nil || len(repo.events) != 1 {
		t.Errorf("err = %v, events = %d; want nil and 1", err, len(repo.events))
	}
}
