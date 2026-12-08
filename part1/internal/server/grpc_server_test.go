package server

import (
	"testing"

	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
)

// -- Test that the camera ID is mapped, since cameras share channel IDs --
func TestProtoToDomain_CameraID(t *testing.T) {
	// Arrange
	req := &ingestionv1.TrackObservation{
		CameraId:  "00000000-0000-0000-0000-0000000000c2",
		ChannelId: "1",
	}

	// Act
	result := protoToDomain(req)

	// Assert
	if result.CameraID != req.CameraId {
		t.Errorf("CameraID = %q, want %q", result.CameraID, req.CameraId)
	}
}

// -- Test that detections and track events are mapped correctly --
func TestProtoToDomain_Mapping(t *testing.T) {
	// Arrange
	req := &ingestionv1.TrackObservation{
		ChannelId: "camera-1",
		Timestamp: "2026-11-02T10:00:00Z",
		Detections: []*ingestionv1.Detection{
			{
				ObjectTrackId:     "track-1",
				ClassType:         "person",
				ClassScore:        0.95,
				BoundingBoxTop:    10,
				BoundingBoxBottom: 100,
				BoundingBoxLeft:   20,
				BoundingBoxRight:  80,
				CarriesBag:        true,
			},
		},
		TrackEvents: []*ingestionv1.TrackEvent{
			{
				ObjectTrackId: "track-1",
				EventType:     "TrackEnded",
			},
		},
	}

	// Act
	result := protoToDomain(req)

	// Assert
	if result.ChannelID != req.ChannelId ||
		result.Timestamp != req.Timestamp {
		t.Error("ChannelID or Timestamp was not mapped correctly")
	}

	if len(result.Detections) != 1 {
		t.Fatalf("Expected 1 detection, got %d", len(result.Detections))
	}

	if result.Detections[0].ObjectTrackID != "track-1" ||
		result.Detections[0].ClassType != "person" ||
		result.Detections[0].ClassScore != 0.95 ||
		result.Detections[0].BoundingBoxTop != 10 ||
		result.Detections[0].BoundingBoxBottom != 100 ||
		result.Detections[0].BoundingBoxLeft != 20 ||
		result.Detections[0].BoundingBoxRight != 80 ||
		!result.Detections[0].CarriesBag {
		t.Error("Detection was not mapped correctly")
	}

	if len(result.TrackEvents) != 1 {
		t.Fatalf("Expected 1 track event, got %d", len(result.TrackEvents))
	}

	if result.TrackEvents[0].ObjectTrackID != "track-1" ||
		result.TrackEvents[0].EventType != "TrackEnded" {
		t.Error("Track event was not mapped correctly")
	}
}

// -- Test that an empty request produces empty detections and events --
func TestProtoToDomain_EmptyRequest(t *testing.T) {
	// Arrange
	req := &ingestionv1.TrackObservation{}

	// Act
	result := protoToDomain(req)

	// Assert
	if result.ChannelID != "" || result.Timestamp != "" {
		t.Error("Expected empty ChannelID and Timestamp")
	}

	if len(result.Detections) != 0 {
		t.Errorf("Expected 0 detections, got %d", len(result.Detections))
	}

	if len(result.TrackEvents) != 0 {
		t.Errorf("Expected 0 track events, got %d", len(result.TrackEvents))
	}
}
