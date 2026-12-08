package subscriber

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	part1pb "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/buffer"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type mockStreamClient struct {
	chunks []*part1pb.VideoChunk
	err    error
	index  int
	mu     sync.Mutex
}

func (m *mockStreamClient) Recv() (*part1pb.VideoChunk, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.index >= len(m.chunks) {
		if m.err != nil {
			return nil, m.err
		}
		return nil, io.EOF
	}
	c := m.chunks[m.index]
	m.index++
	return c, nil
}

func (m *mockStreamClient) Header() (metadata.MD, error) { return nil, nil }
func (m *mockStreamClient) Trailer() metadata.MD         { return nil }
func (m *mockStreamClient) CloseSend() error             { return nil }
func (m *mockStreamClient) Context() context.Context     { return context.Background() }
func (m *mockStreamClient) SendMsg(m_ any) error         { return nil }
func (m *mockStreamClient) RecvMsg(m_ any) error         { return nil }

type mockPart1Client struct {
	stream      *mockStreamClient
	subscribeFn func() (part1pb.Part1VideoService_SubscribeVideoStreamClient, error)
}

func (m *mockPart1Client) SubscribeVideoStream(ctx context.Context, in *part1pb.VideoStreamRequest, opts ...grpc.CallOption) (part1pb.Part1VideoService_SubscribeVideoStreamClient, error) {
	if m.subscribeFn != nil {
		return m.subscribeFn()
	}
	return m.stream, nil
}

type nopRecorder struct {
	file *os.File
}

func (n *nopRecorder) Write(p []byte) (int, error) {
	return n.file.Write(p)
}

func (n *nopRecorder) Close() error {
	return n.file.Close()
}

func TestSubscriberStreamsToBuffer(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "subscriber_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	factory := func(camDir string, sessionBaseMs int64, _ time.Duration, _ func(buffer.SegmentEvent)) (buffer.SegmentRecorder, error) {
		path := filepath.Join(camDir, fmt.Sprintf("seg_%d_000000.ts", sessionBaseMs))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return nil, err
		}
		return &nopRecorder{file: f}, nil
	}

	buf, err := buffer.New(tempDir, time.Second, time.Minute, zap.NewNop(), buffer.WithRecorderFactory(factory))
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	defer func() { _ = buf.Close() }()

	mockClient := &mockPart1Client{
		stream: &mockStreamClient{
			chunks: []*part1pb.VideoChunk{
				{
					CameraId:    "cam-1",
					TimestampMs: 1000,
					Payload:     []byte("test-payload-1"),
				},
				{
					CameraId:    "cam-1",
					TimestampMs: 2000,
					Payload:     []byte("test-payload-2"),
				},
			},
		},
	}

	sub := New("dummy:50051", buf, zap.NewNop())
	sub.WithClient(mockClient)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := sub.Start(ctx, []string{"cam-1"}); err != nil {
		t.Fatalf("failed to start subscriber: %v", err)
	}

	// Give a moment for chunks to be processed
	time.Sleep(50 * time.Millisecond)
	_ = sub.Close()

	// Check buffer has recorded segments
	segs := buf.GetSegmentsForRange("cam-1", 500, 2500)
	if len(segs) == 0 {
		t.Errorf("expected segments in buffer after streaming, got none")
	}
}

func TestSubscriberBacksOffOnImmediateRecvFailureAndResetsAfterChunk(t *testing.T) {
	tempDir := t.TempDir()
	factory := func(camDir string, sessionBaseMs int64, _ time.Duration, _ func(buffer.SegmentEvent)) (buffer.SegmentRecorder, error) {
		path := filepath.Join(camDir, fmt.Sprintf("seg_%d_000000.ts", sessionBaseMs))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return nil, err
		}
		return &nopRecorder{file: f}, nil
	}

	buf, err := buffer.New(tempDir, time.Second, time.Minute, zap.NewNop(), buffer.WithRecorderFactory(factory))
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	defer func() { _ = buf.Close() }()

	var mu sync.Mutex
	var callTimes []time.Time
	doneCh := make(chan struct{})

	mockClient := &mockPart1Client{
		subscribeFn: func() (part1pb.Part1VideoService_SubscribeVideoStreamClient, error) {
			mu.Lock()
			callNum := len(callTimes) + 1
			callTimes = append(callTimes, time.Now())
			mu.Unlock()

			switch {
			case callNum <= 3:
				// Immediate Recv error without any chunk should trigger exponential backoff: 15ms, 30ms, 60ms.
				return &mockStreamClient{err: errors.New("stream rejected")}, nil
			case callNum == 4:
				// Receiving a chunk before EOF must reset backoff back to 15ms.
				return &mockStreamClient{
					chunks: []*part1pb.VideoChunk{
						{CameraId: "cam-1", TimestampMs: 1000, Payload: []byte("ok")},
					},
				}, nil
			default:
				if callNum == 5 {
					close(doneCh)
				}
				return &mockStreamClient{err: errors.New("done")}, nil
			}
		},
	}

	sub := New("dummy:50051", buf, zap.NewNop())
	sub.initialBackoff = 15 * time.Millisecond
	sub.maxBackoff = 120 * time.Millisecond
	sub.WithClient(mockClient)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := sub.Start(ctx, []string{"cam-1"}); err != nil {
		t.Fatalf("failed to start subscriber: %v", err)
	}

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for 5th subscribe attempt")
	}
	_ = sub.Close()

	mu.Lock()
	times := append([]time.Time(nil), callTimes...)
	mu.Unlock()
	if len(times) < 5 {
		t.Fatalf("expected at least 5 subscribe calls, got %d", len(times))
	}

	// Gap 2->3 had 30ms backoff; Gap 3->4 had 60ms backoff; Gap 4->5 reset to 15ms (< 80ms, well under unreset 120ms).
	gap23 := times[2].Sub(times[1])
	gap34 := times[3].Sub(times[2])
	gap45 := times[4].Sub(times[3])
	if gap23 < 20*time.Millisecond {
		t.Errorf("expected exponential backoff before 3rd call (>= 20ms), got %v", gap23)
	}
	if gap34 < 45*time.Millisecond {
		t.Errorf("expected exponential backoff before 4th call (>= 45ms), got %v", gap34)
	}
	if gap45 >= 80*time.Millisecond {
		t.Errorf("expected backoff reset after receiving chunk (< 80ms, unreset would be 120ms), got %v", gap45)
	}
}
