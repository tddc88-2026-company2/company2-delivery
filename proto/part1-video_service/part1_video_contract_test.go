package part1_video_service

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

func TestVideoStreamRequest_WireFormatStable(t *testing.T) {
	req := &VideoStreamRequest{
		CameraId: "cam-1",
	}

	data, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("failed to marshal req: %v", err)
	}

	golden := []byte{
		0x0a, 0x05, 0x63, 0x61, 0x6d, 0x2d, 0x31,
	}

	if !bytes.Equal(data, golden) {
		t.Errorf("wire format changed — update golden file if intentional.\ngot:      %#v\nexpected: %#v", data, golden)
	}
}
