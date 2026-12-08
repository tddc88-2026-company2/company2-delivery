package ingestion

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestCameraHealth_WireFormatStable(t *testing.T) {
	health := &CameraHealth{
		CameraId:  "c1",
		Available: true,
		Conditions: []*HealthCondition{{
			Type:      "block",
			Active:    true,
			ChangedAt: "2026-11-18T14:49:11.114Z",
		}},
	}
	data, err := proto.Marshal(health)
	if err != nil {
		t.Fatalf("failed to marshal camera health: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// camera_id, available
		0x0a, 0x02, 0x63, 0x31, 0x10, 0x01,
		// conditions: type "block", active
		0x1a, 0x23, 0x0a, 0x05, 0x62, 0x6c, 0x6f, 0x63, 0x6b, 0x10, 0x01,
		// changed_at "2026-11-18T14:49:11.114Z"
		0x1a, 0x18, 0x32, 0x30, 0x32, 0x36, 0x2d, 0x31, 0x31, 0x2d, 0x31, 0x38,
		0x54, 0x31, 0x34, 0x3a, 0x34, 0x39, 0x3a, 0x31, 0x31, 0x2e, 0x31, 0x31,
		0x34, 0x5a,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestSoundLevel_WireFormatStable(t *testing.T) {
	maxLevel := 64.5
	sound := &SoundLevel{
		CameraId:         "c1",
		AudioSource:      "AudioDevice0Input0",
		StartedAt:        "2026-11-23T13:40:06.714Z",
		DurationSeconds:  25.25,
		MaxLevelDba:      &maxLevel,
		ReachedMaxLength: true,
	}
	data, err := proto.Marshal(sound)
	if err != nil {
		t.Fatalf("failed to marshal sound level: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// camera_id "c1"
		0x0a, 0x02, 0x63, 0x31,
		// audio_source "AudioDevice0Input0"
		0x12, 0x12, 0x41, 0x75, 0x64, 0x69, 0x6f, 0x44, 0x65, 0x76, 0x69, 0x63,
		0x65, 0x30, 0x49, 0x6e, 0x70, 0x75, 0x74, 0x30,
		// started_at "2026-11-23T13:40:06.714Z"
		0x1a, 0x18, 0x32, 0x30, 0x32, 0x36, 0x2d, 0x31, 0x31, 0x2d, 0x32, 0x33,
		0x54, 0x31, 0x33, 0x3a, 0x34, 0x30, 0x3a, 0x30, 0x36, 0x2e, 0x37, 0x31,
		0x34, 0x5a,
		// duration_seconds 25.25
		0x21, 0x00, 0x00, 0x00, 0x00, 0x00, 0x40, 0x39, 0x40,
		// max_level_dba 64.5
		0x29, 0x00, 0x00, 0x00, 0x00, 0x00, 0x20, 0x50, 0x40,
		// reached_max_length
		0x30, 0x01,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestSoundLevel_MissingMaxLevelIsNotZero(t *testing.T) {
	// Arrange: a sound cut at the maximum length before the camera
	// reported its highest level
	sound := &SoundLevel{CameraId: "c1", ReachedMaxLength: true}

	// Act
	data, err := proto.Marshal(sound)
	if err != nil {
		t.Fatalf("failed to marshal sound level: %v", err)
	}
	var got SoundLevel
	if err := proto.Unmarshal(data, &got); err != nil {
		t.Fatalf("failed to unmarshal sound level: %v", err)
	}

	// Assert: the receiver can tell a missing level from 0 dBA
	if got.MaxLevelDba != nil {
		t.Errorf("MaxLevelDba = %v, want unset", *got.MaxLevelDba)
	}
}

func TestDesiredCameraOptics_WireFormatStable(t *testing.T) {
	magnification, focus := 1.5, 0.625
	desired := &DesiredCameraOptics{
		CameraId:       "c1",
		Magnification:  &magnification,
		FocusPosition:  &focus,
		FocusRequestId: 7,
		FocusRequest:   FocusRequest_FOCUS_REQUEST_RESET,
		Version:        1795512000000,
	}
	data, err := proto.Marshal(desired)
	if err != nil {
		t.Fatalf("failed to marshal desired camera optics: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// camera_id "c1"
		0x0a, 0x02, 0x63, 0x31,
		// magnification 1.5
		0x11, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf8, 0x3f,
		// focus_position 0.625
		0x19, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xe4, 0x3f,
		// focus_request_id 7
		0x20, 0x07,
		// focus_request FOCUS_REQUEST_RESET (2)
		0x28, 0x02,
		// version 1795512000000
		0x30, 0x80, 0xbc, 0xeb, 0xe6, 0xa0, 0x34,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestCameraOptics_WireFormatStable(t *testing.T) {
	magnification, maxMagnification, focus := 1.25, 2.5, 0.75
	optics := &CameraOptics{
		CameraId:           "c1",
		Available:          true,
		ZoomSupported:      true,
		Magnification:      &magnification,
		MaxMagnification:   &maxMagnification,
		FocusPosition:      &focus,
		ZoomMoving:         true,
		FocusMoving:        true,
		AppliedVersion:     1795512000000,
		DoneFocusRequestId: 7,
		Error:              "Focus not found",
		ObservedAt:         "2026-11-24T10:30:00Z",
	}
	data, err := proto.Marshal(optics)
	if err != nil {
		t.Fatalf("failed to marshal camera optics: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// camera_id "c1"
		0x0a, 0x02, 0x63, 0x31,
		// available
		0x10, 0x01,
		// zoom_supported
		0x18, 0x01,
		// magnification 1.25
		0x21, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf4, 0x3f,
		// max_magnification 2.5
		0x29, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 0x40,
		// focus_position 0.75
		0x31, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xe8, 0x3f,
		// zoom_moving
		0x38, 0x01,
		// focus_moving
		0x40, 0x01,
		// applied_version 1795512000000
		0x48, 0x80, 0xbc, 0xeb, 0xe6, 0xa0, 0x34,
		// done_focus_request_id 7
		0x50, 0x07,
		// error "Focus not found"
		0x5a, 0x0f, 0x46, 0x6f, 0x63, 0x75, 0x73, 0x20, 0x6e, 0x6f, 0x74, 0x20,
		0x66, 0x6f, 0x75, 0x6e, 0x64,
		// observed_at "2026-11-24T10:30:00Z"
		0x62, 0x14, 0x32, 0x30, 0x32, 0x36, 0x2d, 0x31, 0x31, 0x2d, 0x32, 0x34,
		0x54, 0x31, 0x30, 0x3a, 0x33, 0x30, 0x3a, 0x30, 0x30, 0x5a,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestWatchCameraOpticsRequest_WireFormatStable(t *testing.T) {
	data, err := proto.Marshal(&WatchCameraOpticsRequest{CameraIds: []string{"c1", "c2"}})
	if err != nil {
		t.Fatalf("failed to marshal watch request: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// camera_ids "c1"
		0x0a, 0x02, 0x63, 0x31,
		// camera_ids "c2"
		0x0a, 0x02, 0x63, 0x32,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestFocusRequest_NumbersStable(t *testing.T) {
	// Ingestion and Part 1 compare these numbers; they must not change.
	for request, number := range map[FocusRequest]int32{
		FocusRequest_FOCUS_REQUEST_UNSPECIFIED: 0,
		FocusRequest_FOCUS_REQUEST_AUTOFOCUS:   1,
		FocusRequest_FOCUS_REQUEST_RESET:       2,
	} {
		if int32(request) != number {
			t.Errorf("%v = %d, want %d", request, int32(request), number)
		}
	}
}

func TestDesiredCameraOptics_UnsetZoomAndFocusAreNotZero(t *testing.T) {
	// Arrange: a camera whose zoom was never set from the dashboard and
	// whose focus is left to the autofocus
	desired := &DesiredCameraOptics{CameraId: "c1", Version: 1}

	// Act
	data, err := proto.Marshal(desired)
	if err != nil {
		t.Fatalf("failed to marshal desired camera optics: %v", err)
	}
	var got DesiredCameraOptics
	if err := proto.Unmarshal(data, &got); err != nil {
		t.Fatalf("failed to unmarshal desired camera optics: %v", err)
	}

	// Assert: ingestion can tell "leave as it is" from 0
	if got.Magnification != nil {
		t.Errorf("Magnification = %v, want unset", *got.Magnification)
	}
	if got.FocusPosition != nil {
		t.Errorf("FocusPosition = %v, want unset", *got.FocusPosition)
	}
}

func TestCameraOptics_UnavailableHasNoValues(t *testing.T) {
	// Arrange: a camera ingestion cannot read
	optics := &CameraOptics{CameraId: "c1", ObservedAt: "2026-11-24T10:30:00Z"}

	// Act
	data, err := proto.Marshal(optics)
	if err != nil {
		t.Fatalf("failed to marshal camera optics: %v", err)
	}
	var got CameraOptics
	if err := proto.Unmarshal(data, &got); err != nil {
		t.Fatalf("failed to unmarshal camera optics: %v", err)
	}

	// Assert: Part 1 can tell missing values from a magnification or focus of 0
	if got.Available || got.Magnification != nil || got.MaxMagnification != nil || got.FocusPosition != nil {
		t.Errorf("got %v, want unavailable without values", &got)
	}
}
