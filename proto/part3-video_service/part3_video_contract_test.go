package part3_video_service

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestStreamVideoClipRequest_WireFormatStable(t *testing.T) {
	req := &StreamVideoClipRequest{
		CameraId:    "cam-1",
		StartTimeMs: 1_700_000_000_000,
		EndTimeMs:   1_700_000_010_000,
		OffsetBytes: 1024,
		AnomalyId:   "anomaly-123",
	}

	data, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("failed to marshal request: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		0x0a, 0x05, 0x63, 0x61, 0x6d, 0x2d, 0x31,
		0x10, 0x80, 0xd0, 0x95, 0xff, 0xbc, 0x31,
		0x18, 0x90, 0x9e, 0x96, 0xff, 0xbc, 0x31,
		0x20, 0x80, 0x08,
		0x2a, 0x0b, 0x61, 0x6e, 0x6f, 0x6d, 0x61, 0x6c, 0x79, 0x2d, 0x31, 0x32, 0x33,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestVideoClipChunk_WireFormatStable(t *testing.T) {
	chunk := &VideoClipChunk{
		CameraId:  "cam-1",
		Offset:    1024,
		Data:      []byte{0x00, 0x01, 0x02},
		IsLast:    true,
		AnomalyId: "anomaly-123",
	}

	data, err := proto.Marshal(chunk)
	if err != nil {
		t.Fatalf("failed to marshal chunk: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		0x0a, 0x05, 0x63, 0x61, 0x6d, 0x2d, 0x31,
		0x10, 0x80, 0x08,
		0x1a, 0x03, 0x00, 0x01, 0x02,
		0x20, 0x01,
		0x2a, 0x0b, 0x61, 0x6e, 0x6f, 0x6d, 0x61, 0x6c, 0x79, 0x2d, 0x31, 0x32, 0x33,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}

func TestVideoClipInfoResponse_WireFormatStable(t *testing.T) {
	res := &VideoClipInfoResponse{
		CameraId:    "cam-1",
		Available:   true,
		FileSize:    2048,
		DurationMs:  10000,
		ContentType: "video/mp4",
		Message:     "clip ready",
		AnomalyId:   "anomaly-123",
	}

	data, err := proto.Marshal(res)
	if err != nil {
		t.Fatalf("failed to marshal response: %v", err)
	}

	// Update only when .proto field numbers change intentionally
	golden := []byte{
		0x0a, 0x05, 0x63, 0x61, 0x6d, 0x2d, 0x31,
		0x10, 0x01,
		0x18, 0x80, 0x10,
		0x20, 0x90, 0x4e,
		0x2a, 0x09, 0x76, 0x69, 0x64, 0x65, 0x6f, 0x2f, 0x6d, 0x70, 0x34,
		0x32, 0x0a, 0x63, 0x6c, 0x69, 0x70, 0x20, 0x72, 0x65, 0x61, 0x64, 0x79,
		0x3a, 0x0b, 0x61, 0x6e, 0x6f, 0x6d, 0x61, 0x6c, 0x79, 0x2d, 0x31, 0x32, 0x33,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}
