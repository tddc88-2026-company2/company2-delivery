package part1_part3

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestVideoChunk_WireFormatStable(t *testing.T) {
	chunk := &VideoChunk{
		CameraId:       "cam-1",
		TimestampMs:    1_700_000_000_000,
		Payload:        []byte{0x00, 0x01},
		SequenceNumber: 1,
		Codec:          "H264",
	}
	data, err := proto.Marshal(chunk)
	if err != nil {
		t.Fatalf("failed to marshal chunk: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		0x0a, 0x05, 0x63, 0x61, 0x6d, 0x2d, 0x31,
		0x10, 0x80, 0xd0, 0x95, 0xff, 0xbc, 0x31,
		0x1a, 0x02, 0x00, 0x01,
		0x20, 0x01,
		0x2a, 0x04, 0x48, 0x32, 0x36, 0x34,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestZoneConfig_WireFormatStable(t *testing.T) {
	cfg := &ZoneConfig{
		Zones: []*Zone{{
			ZoneId:    "z1",
			CameraId:  "c1",
			ChannelId: "1",
			Polygon:   []*Point{{X: 0.5, Y: 0.25}, {X: 1, Y: 1}, {X: 0.25, Y: 1}},
		}},
		Lines: []*Line{{
			LineId:    "l1",
			CameraId:  "c1",
			ChannelId: "1",
			Start:     &Point{X: 0.25, Y: 0.5},
			End:       &Point{X: 1, Y: 0.5},
		}},
		Version: 1_700_000_000_000,
	}
	data, err := proto.Marshal(cfg)
	if err != nil {
		t.Fatalf("failed to marshal zone config: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// zones: zone_id, camera_id, channel_id
		0x0a, 0x47, 0x0a, 0x02, 0x7a, 0x31, 0x12, 0x02, 0x63, 0x31, 0x1a, 0x01, 0x31,
		// polygon: (0.5, 0.25), (1, 1), (0.25, 1)
		0x22, 0x12, 0x09, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xe0, 0x3f,
		0x11, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xd0, 0x3f,
		0x22, 0x12, 0x09, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf0, 0x3f,
		0x11, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf0, 0x3f,
		0x22, 0x12, 0x09, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xd0, 0x3f,
		0x11, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf0, 0x3f,
		// lines: line_id, camera_id, channel_id
		0x12, 0x33, 0x0a, 0x02, 0x6c, 0x31, 0x12, 0x02, 0x63, 0x31, 0x1a, 0x01, 0x31,
		// start (0.25, 0.5), end (1, 0.5)
		0x22, 0x12, 0x09, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xd0, 0x3f,
		0x11, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xe0, 0x3f,
		0x2a, 0x12, 0x09, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf0, 0x3f,
		0x11, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xe0, 0x3f,
		// version
		0x18, 0x80, 0xd0, 0x95, 0xff, 0xbc, 0x31,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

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

func TestCameraOpticsConfig_WireFormatStable(t *testing.T) {
	magnification, focus := 1.5, 0.625
	config := &CameraOpticsConfig{
		Cameras: []*DesiredCameraOptics{{
			CameraId:       "c1",
			Magnification:  &magnification,
			FocusPosition:  &focus,
			FocusRequestId: 7,
			FocusRequest:   FocusRequest_FOCUS_REQUEST_AUTOFOCUS,
		}},
		Version: 1795512000000,
	}
	data, err := proto.Marshal(config)
	if err != nil {
		t.Fatalf("failed to marshal camera optics config: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// cameras, 26 bytes
		0x0a, 0x1a,
		// camera_id "c1"
		0x0a, 0x02, 0x63, 0x31,
		// magnification 1.5
		0x11, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xf8, 0x3f,
		// focus_position 0.625
		0x19, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xe4, 0x3f,
		// focus_request_id 7
		0x20, 0x07,
		// focus_request FOCUS_REQUEST_AUTOFOCUS (1)
		0x28, 0x01,
		// version 1795512000000
		0x10, 0x80, 0xbc, 0xeb, 0xe6, 0xa0, 0x34,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestReplaceCameraOpticsResponse_WireFormatStable(t *testing.T) {
	data, err := proto.Marshal(&ReplaceCameraOpticsResponse{AppliedVersion: 1795512000000})
	if err != nil {
		t.Fatalf("failed to marshal response: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// applied_version 1795512000000
		0x08, 0x80, 0xbc, 0xeb, 0xe6, 0xa0, 0x34,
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

	// Update only when .proto field numbers change intentionally. The same
	// numbers as ingestion's CameraOptics, so Part 1 passes values on as
	// they are.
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

func TestFocusRequest_NumbersStable(t *testing.T) {
	// The same numbers as ingestion's FocusRequest, so Part 1 passes them
	// on as they are.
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

func TestDesiredCameraOptics_VersionWireFormatStable(t *testing.T) {
	camera := &DesiredCameraOptics{CameraId: "c1", Version: 1795512000000}
	data, err := proto.Marshal(camera)
	if err != nil {
		t.Fatalf("failed to marshal desired camera optics: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		// camera_id "c1"
		0x0a, 0x02, 0x63, 0x31,
		// version 1795512000000
		0x30, 0x80, 0xbc, 0xeb, 0xe6, 0xa0, 0x34,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestDesiredCameraOptics_WithoutVersionDecodesAsZero(t *testing.T) {
	// Arrange: a camera as a Part 3 without the version field sends it
	data := []byte{0x0a, 0x02, 0x63, 0x31}

	// Act
	var got DesiredCameraOptics
	if err := proto.Unmarshal(data, &got); err != nil {
		t.Fatalf("failed to unmarshal desired camera optics: %v", err)
	}

	// Assert: 0 means not known, so Part 1 keeps the config's version
	if got.GetCameraId() != "c1" || got.GetVersion() != 0 {
		t.Errorf("got %v, want camera c1 with version 0", &got)
	}
}

func TestDesiredCameraOptics_UnsetZoomAndFocusAreNotZero(t *testing.T) {
	// Arrange: a camera whose zoom was never set from the dashboard and
	// whose focus is left to the autofocus
	config := &CameraOpticsConfig{Cameras: []*DesiredCameraOptics{{CameraId: "c1"}}, Version: 1}

	// Act
	data, err := proto.Marshal(config)
	if err != nil {
		t.Fatalf("failed to marshal camera optics config: %v", err)
	}
	var got CameraOpticsConfig
	if err := proto.Unmarshal(data, &got); err != nil {
		t.Fatalf("failed to unmarshal camera optics config: %v", err)
	}

	// Assert: Part 1 can tell "leave as it is" from 0
	camera := got.GetCameras()[0]
	if camera.Magnification != nil || camera.FocusPosition != nil {
		t.Errorf("got %v, want magnification and focus unset", camera)
	}
}

func TestCameraOptics_UnavailableHasNoValues(t *testing.T) {
	// Arrange: a camera Part 1 has not heard from
	optics := &CameraOptics{CameraId: "c1"}

	// Act
	data, err := proto.Marshal(optics)
	if err != nil {
		t.Fatalf("failed to marshal camera optics: %v", err)
	}
	var got CameraOptics
	if err := proto.Unmarshal(data, &got); err != nil {
		t.Fatalf("failed to unmarshal camera optics: %v", err)
	}

	// Assert: Part 3 can tell missing values from a magnification or focus of 0
	if got.Available || got.Magnification != nil || got.MaxMagnification != nil || got.FocusPosition != nil {
		t.Errorf("got %v, want unavailable without values", &got)
	}
}
