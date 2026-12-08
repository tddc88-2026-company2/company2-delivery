package server

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
)

func TestU1_20_01_SendSoundLevelWritesTheEvent(t *testing.T) {
	// Arrange
	s := setupZoneTestServer(t)
	msg := &ingestionv1.SoundLevel{
		CameraId:        zoneCamera,
		AudioSource:     "AudioDevice0Input0",
		StartedAt:       "2026-11-23T13:40:32.890Z",
		DurationSeconds: 27.541,
		MaxLevelDba:     proto.Float64(68.354507),
	}

	// Act
	resp, err := s.ingestion.SendSoundLevel(context.Background(), msg)

	// Assert
	if err != nil || !resp.GetSuccess() {
		t.Fatalf("SendSoundLevel = %v, %v; want success", resp, err)
	}
	s.repo.mu.Lock()
	defer s.repo.mu.Unlock()
	if len(s.repo.events) != 1 {
		t.Fatalf("events = %v, want one", s.repo.events)
	}
	e := s.repo.events[0]
	if e.EventType != "unusual_sound_level" || e.CameraID != zoneCamera {
		t.Errorf("event = %s for %s", e.EventType, e.CameraID)
	}
	if e.SoundLevelDBA == nil || *e.SoundLevelDBA != 68.354507 {
		t.Errorf("level = %v, want 68.354507", e.SoundLevelDBA)
	}
}

func TestU1_20_02_SendSoundLevelWithoutLevelKeepsItMissing(t *testing.T) {
	// Arrange
	s := setupZoneTestServer(t)
	msg := &ingestionv1.SoundLevel{
		CameraId:         zoneCamera,
		StartedAt:        "2026-11-23T13:40:32.890Z",
		DurationSeconds:  30,
		ReachedMaxLength: true,
	}

	// Act
	if _, err := s.ingestion.SendSoundLevel(context.Background(), msg); err != nil {
		t.Fatalf("SendSoundLevel: %v", err)
	}

	// Assert: unset is not 0 dBA
	s.repo.mu.Lock()
	defer s.repo.mu.Unlock()
	if l := s.repo.events[0].SoundLevelDBA; l != nil {
		t.Errorf("level = %v, want nil", *l)
	}
}

func TestSendSoundLevelInvalidIsRejected(t *testing.T) {
	// Arrange: no start time
	s := setupZoneTestServer(t)
	msg := &ingestionv1.SoundLevel{CameraId: zoneCamera, DurationSeconds: 1}

	// Act
	_, err := s.ingestion.SendSoundLevel(context.Background(), msg)

	// Assert
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("code = %v, want InvalidArgument", status.Code(err))
	}
	s.repo.mu.Lock()
	defer s.repo.mu.Unlock()
	if len(s.repo.events) != 0 {
		t.Errorf("events = %v, want none", s.repo.events)
	}
}
