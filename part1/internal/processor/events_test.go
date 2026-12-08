package processor

import (
	"context"
	"errors"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// failingEventRepo fails every event write.
type failingEventRepo struct{ fakeRepo }

func (failingEventRepo) WriteEvent(context.Context, domain.EventRecord) error {
	return errors.New("influxdb unavailable")
}

func TestNewEventFillsTheFieldsEveryTrackEventHas(t *testing.T) {
	// Arrange
	det := human("t1")
	k := trackKey{camera: "cam", channel: "1", track: "t1"}

	// Act
	event := newEvent(k, "motion_start", "2026-12-01T12:00:00Z", det)

	// Assert
	if event.EventID == "" {
		t.Error("EventID is empty")
	}
	if event.CameraID != "cam" || event.ChannelID != "1" || event.TrackID != "t1" {
		t.Errorf("camera, channel, track = %q, %q, %q; want cam, 1, t1", event.CameraID, event.ChannelID, event.TrackID)
	}
	if event.ObjectType != "Human" || event.EventType != "motion_start" || event.Timestamp != "2026-12-01T12:00:00Z" {
		t.Errorf("class, type, time = %q, %q, %q", event.ObjectType, event.EventType, event.Timestamp)
	}
	if event.Detection == nil || *event.Detection != det {
		t.Errorf("Detection = %v, want %v", event.Detection, det)
	}
	if other := newEvent(k, "motion_start", "", det); other.EventID == event.EventID {
		t.Error("two events share an EventID")
	}
}

func TestWriteEventLogsAFailedWriteWithItsType(t *testing.T) {
	// The message for track_started is the one scripts/staging-deploy.sh
	// looks for in the logs.
	for _, eventType := range []string{"motion_start", "bag_left", "track_started"} {
		t.Run(eventType, func(t *testing.T) {
			// Arrange
			core, logs := observer.New(zapcore.ErrorLevel)
			p := New(&failingEventRepo{}, zap.New(core), testMotion)
			k := trackKey{camera: "cam", channel: "1", track: "t1"}

			// Act
			p.writeEvent(context.Background(), newEvent(k, eventType, "2026-12-01T12:00:00Z", human("t1")))

			// Assert
			entries := logs.All()
			if len(entries) != 1 {
				t.Fatalf("logged %d entries, want 1", len(entries))
			}
			if want := "failed to write " + eventType + " event"; entries[0].Message != want {
				t.Errorf("message %q, want %q", entries[0].Message, want)
			}
			if got := entries[0].ContextMap()["event_type"]; got != eventType {
				t.Errorf("event_type = %v, want %s", got, eventType)
			}
		})
	}
}
