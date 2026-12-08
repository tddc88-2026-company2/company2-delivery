package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	part1pb "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
	part3pb "gitlab.liu.se/tddc88-2026/company2/proto/part3-video_service"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/buffer"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/clipper"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

type stubRecorder struct {
	camDir    string
	baseMs    int64
	segDur    time.Duration
	onSegment func(buffer.SegmentEvent)
	idx       int
	file      *os.File
	path      string
}

func (s *stubRecorder) Write(p []byte) (int, error) {
	if s.file == nil {
		s.path = filepath.Join(s.camDir, fmt.Sprintf("seg_%d_%06d.ts", s.baseMs, s.idx))
		f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return 0, err
		}
		s.file = f
	}
	n, err := s.file.Write(p)
	if err != nil {
		return n, err
	}
	// Finalize after each write so tests produce multiple sequential .ts segments easily.
	_ = s.file.Close()
	s.file = nil
	segSec := s.segDur.Seconds()
	s.onSegment(buffer.SegmentEvent{
		Index:    s.idx,
		FilePath: s.path,
		StartSec: float64(s.idx) * segSec,
		EndSec:   float64(s.idx+1) * segSec,
	})
	s.idx++
	return n, nil
}

func (s *stubRecorder) Close() error {
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
	return nil
}

type testHarness struct {
	client      part3pb.Part3VideoServiceClient
	buf         *buffer.Buffer
	clip        *clipper.Clipper
	ffmpegCalls atomic.Int32
}

func setupTestServer(t *testing.T, clipPayload []byte, allowedCameras ...string) *testHarness {
	return setupTestServerWithClipperOptions(t, clipPayload, nil, allowedCameras...)
}

func setupTestServerWithClipperOptions(t *testing.T, clipPayload []byte, extraClipperOpts []clipper.Option, allowedCameras ...string) *testHarness {
	t.Helper()
	tmpDir := t.TempDir()
	logger := zap.NewNop()

	recFactory := func(camDir string, baseMs int64, segDur time.Duration, onSeg func(buffer.SegmentEvent)) (buffer.SegmentRecorder, error) {
		return &stubRecorder{camDir: camDir, baseMs: baseMs, segDur: segDur, onSegment: onSeg}, nil
	}

	buf, err := buffer.New(filepath.Join(tmpDir, "raw"), time.Second, 24*time.Hour, logger,
		buffer.WithRecorderFactory(recFactory))
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	t.Cleanup(func() { _ = buf.Close() })

	h := &testHarness{buf: buf}

	runner := func(_ context.Context, args []string) error {
		h.ffmpegCalls.Add(1)
		return os.WriteFile(args[len(args)-1], clipPayload, 0644)
	}

	clipOpts := append([]clipper.Option{clipper.WithFFmpegRunner(runner)}, extraClipperOpts...)
	clip, err := clipper.New(filepath.Join(tmpDir, "cache"), time.Minute, "ffmpeg", logger, clipOpts...)
	if err != nil {
		t.Fatalf("failed to create clipper: %v", err)
	}
	t.Cleanup(func() { _ = clip.Close() })
	h.clip = clip

	srv := NewServer(buf, clip, logger).WithAllowedCameras(allowedCameras)

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	grpcServer := grpc.NewServer()
	srv.Register(grpcServer)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.GracefulStop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	h.client = part3pb.NewPart3VideoServiceClient(conn)
	return h
}

func TestIsSafeCameraID(t *testing.T) {
	valid := []string{"cam1", "cam-1", "Camera_01", "axis_front_door"}
	for _, id := range valid {
		if !buffer.IsSafeCameraID(id) {
			t.Errorf("expected %q to be valid", id)
		}
	}

	invalid := []string{"", "../etc", "cam/1", "cam\\1", "cam 1", "cam$1", ".."}
	for _, id := range invalid {
		if buffer.IsSafeCameraID(id) {
			t.Errorf("expected %q to be invalid", id)
		}
	}
}

func TestGetVideoClipInfoValidationAndUnavailable(t *testing.T) {
	h := setupTestServer(t, []byte("mp4"), "cam1")
	ctx := context.Background()

	// Invalid time range
	_, err := h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 5000,
		EndTimeMs:   4000,
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("expected InvalidArgument, got %v", err)
	}

	// Disallowed camera
	_, err = h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam2",
		StartTimeMs: 1000,
		EndTimeMs:   2000,
	})
	if status.Code(err) != codes.NotFound {
		t.Errorf("expected NotFound for unconfigured camera, got %v", err)
	}

	// start_time_ms == end_time_ms -> InvalidArgument
	_, err = h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 1000,
		EndTimeMs:   1000,
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("expected InvalidArgument when start == end, got %v", err)
	}

	// Configured camera with no buffered segments -> Available=false
	resp, err := h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 1000,
		EndTimeMs:   2000,
		AnomalyId:   "anom-1",
	})
	if err != nil {
		t.Fatalf("unexpected RPC error: %v", err)
	}
	if resp.Available {
		t.Errorf("expected Available=false, got %+v", resp)
	}
	if resp.AnomalyId != "anom-1" {
		t.Errorf("expected AnomalyId anom-1 echoed, got %q", resp.AnomalyId)
	}
}

func TestGetVideoClipInfoAndStreamWithRangeOffsetAcrossSegments(t *testing.T) {
	// Larger than 64 KB to exercise multi-chunk streaming & offset seeking
	payload := bytes.Repeat([]byte("ABCDEFGH"), 10*1024) // 80 KB
	h := setupTestServer(t, payload, "cam1")
	ctx := context.Background()

	// Write 3 sequential .ts segments
	for _, ts := range []int64{1000, 2000, 3000} {
		if err := h.buf.WriteChunk(&part1pb.VideoChunk{
			CameraId:    "cam1",
			TimestampMs: ts,
			Payload:     []byte("ts-data"),
		}); err != nil {
			t.Fatalf("WriteChunk failed: %v", err)
		}
	}

	// 1. Metadata lookup spanning segments 1..3
	info, err := h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 1200,
		EndTimeMs:   2800,
		AnomalyId:   "anom-42",
	})
	if err != nil {
		t.Fatalf("GetVideoClipInfo failed: %v", err)
	}
	if !info.Available || info.FileSize != int64(len(payload)) || info.DurationMs != 1600 || info.ContentType != "video/mp4" {
		t.Fatalf("unexpected VideoClipInfoResponse: %+v", info)
	}

	// 2. Full stream (should reuse cached MP4 without invoking FFmpeg again)
	stream, err := h.client.StreamVideoClip(ctx, &part3pb.StreamVideoClipRequest{
		CameraId:    "cam1",
		StartTimeMs: 1200,
		EndTimeMs:   2800,
		OffsetBytes: 0,
		AnomalyId:   "anom-42",
	})
	if err != nil {
		t.Fatalf("StreamVideoClip failed: %v", err)
	}

	var received bytes.Buffer
	var sawLast bool
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("stream.Recv failed: %v", err)
		}
		received.Write(chunk.Data)
		if chunk.IsLast {
			sawLast = true
		}
	}
	if !sawLast {
		t.Error("expected IsLast=true on final chunk")
	}
	if !bytes.Equal(received.Bytes(), payload) {
		t.Errorf("streamed bytes mismatch: got len=%d want len=%d", received.Len(), len(payload))
	}

	// 3. Byte-range stream from offset
	const rangeOffset = 70000
	rangeStream, err := h.client.StreamVideoClip(ctx, &part3pb.StreamVideoClipRequest{
		CameraId:    "cam1",
		StartTimeMs: 1200,
		EndTimeMs:   2800,
		OffsetBytes: rangeOffset,
	})
	if err != nil {
		t.Fatalf("range StreamVideoClip failed: %v", err)
	}

	var ranged bytes.Buffer
	firstChunk := true
	for {
		chunk, err := rangeStream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("range Recv failed: %v", err)
		}
		if firstChunk {
			if chunk.Offset != rangeOffset {
				t.Errorf("expected first chunk offset %d, got %d", rangeOffset, chunk.Offset)
			}
			firstChunk = false
		}
		ranged.Write(chunk.Data)
	}
	if !bytes.Equal(ranged.Bytes(), payload[rangeOffset:]) {
		t.Errorf("ranged bytes mismatch: got len=%d want len=%d", ranged.Len(), len(payload[rangeOffset:]))
	}

	if calls := h.ffmpegCalls.Load(); calls != 1 {
		t.Errorf("expected cache reuse across info + full + range calls (1 ffmpeg run), got %d", calls)
	}
}

func TestRecordingGapFindsOnlySpansLongerThanTheTolerance(t *testing.T) {
	seg := func(startMs, endMs int64) buffer.Segment {
		return buffer.Segment{StartTimeMs: startMs, EndTimeMs: endMs}
	}
	cases := []struct {
		name               string
		segs               []buffer.Segment
		wantFound          bool
		wantStart, wantEnd int64
	}{
		{"touching segments", []buffer.Segment{seg(0, 30000), seg(30000, 60000)}, false, 0, 0},
		{"gap within the tolerance", []buffer.Segment{seg(0, 30000), seg(31000, 60000)}, false, 0, 0},
		{"gap longer than the tolerance", []buffer.Segment{seg(0, 30000), seg(60000, 90000)}, true, 30000, 60000},
		{"overlapping segments", []buffer.Segment{seg(0, 40000), seg(30000, 35000), seg(40000, 60000)}, false, 0, 0},
		{"single segment", []buffer.Segment{seg(0, 30000)}, false, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, found := recordingGap(tc.segs)
			if found != tc.wantFound || start != tc.wantStart || end != tc.wantEnd {
				t.Errorf("recordingGap = (%d, %d, %v), want (%d, %d, %v)",
					start, end, found, tc.wantStart, tc.wantEnd, tc.wantFound)
			}
		})
	}
}

func TestClipAcrossAGapInTheRecordingIsUnavailableAndNotFound(t *testing.T) {
	h := setupTestServer(t, []byte("mp4"), "cam1")
	ctx := context.Background()

	// Two recording sessions: ingestion stopped between 3 s and 20 s.
	for _, ts := range []int64{1000, 2000, 3000, 20000, 21000, 22000} {
		if err := h.buf.WriteChunk(&part1pb.VideoChunk{
			CameraId:    "cam1",
			TimestampMs: ts,
			Payload:     []byte("ts-data"),
		}); err != nil {
			t.Fatalf("WriteChunk failed: %v", err)
		}
	}

	info, err := h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 1500,
		EndTimeMs:   20500,
		AnomalyId:   "anom-gap",
	})
	if err != nil {
		t.Fatalf("GetVideoClipInfo failed: %v", err)
	}
	if info.Available {
		t.Fatalf("expected Available=false for a clip across a gap, got %+v", info)
	}
	if !strings.HasPrefix(info.Message, "recording has a gap from 1970-01-01T00:00:0") {
		t.Errorf("expected a message naming the gap, got %q", info.Message)
	}

	stream, err := h.client.StreamVideoClip(ctx, &part3pb.StreamVideoClipRequest{
		CameraId:    "cam1",
		StartTimeMs: 1500,
		EndTimeMs:   20500,
	})
	if err == nil {
		_, err = stream.Recv()
	}
	if status.Code(err) != codes.NotFound || status.Convert(err).Message() != info.Message {
		t.Errorf("expected NotFound with %q, got %v", info.Message, err)
	}

	// A range on one side of the gap is still served.
	after, err := h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 1200,
		EndTimeMs:   2800,
	})
	if err != nil || !after.Available {
		t.Errorf("expected the range before the gap to be available, got %+v, %v", after, err)
	}
	if calls := h.ffmpegCalls.Load(); calls != 1 {
		t.Errorf("expected FFmpeg only for the range without a gap, got %d runs", calls)
	}
}

func TestNoVideoStreamReturnsUnavailableAndNotFound(t *testing.T) {
	verifier := func(context.Context, string) error {
		return clipper.ErrNoVideoStream
	}
	h := setupTestServerWithClipperOptions(
		t,
		[]byte("container-only"),
		[]clipper.Option{clipper.WithVideoVerifier(verifier)},
		"cam1",
	)

	if err := h.buf.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: 1000,
		Payload:     []byte("ts-bytes"),
	}); err != nil {
		t.Fatalf("failed to write chunk: %v", err)
	}

	ctx := context.Background()
	info, err := h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 1200,
		EndTimeMs:   1800,
	})
	if err != nil {
		t.Fatalf("expected GetVideoClipInfo to return Available=false without RPC error, got %v", err)
	}
	if info.Available {
		t.Error("expected Available=false when prepared clip has no video stream")
	}

	stream, err := h.client.StreamVideoClip(ctx, &part3pb.StreamVideoClipRequest{
		CameraId:    "cam1",
		StartTimeMs: 1200,
		EndTimeMs:   1800,
	})
	if err != nil {
		t.Fatalf("unexpected immediate error opening stream: %v", err)
	}
	_, recvErr := stream.Recv()
	if status.Code(recvErr) != codes.NotFound {
		t.Errorf("expected codes.NotFound from StreamVideoClip, got %v", recvErr)
	}
}

func TestRejectsClipDurationExceedingMaximum(t *testing.T) {
	h := setupTestServer(t, []byte("mp4"), "cam1")
	ctx := context.Background()

	maxMs := MaxClipDuration.Milliseconds()

	// Exactly MaxClipDuration is allowed (returns Available=false when unbuffered).
	resp, err := h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 1000,
		EndTimeMs:   1000 + maxMs,
	})
	if err != nil {
		t.Fatalf("expected exact max duration to pass validation, got %v", err)
	}
	if resp.Available {
		t.Error("expected Available=false when no segments exist")
	}

	// Exceeding MaxClipDuration must fail with InvalidArgument on both RPCs.
	_, err = h.client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId:    "cam1",
		StartTimeMs: 1000,
		EndTimeMs:   1000 + maxMs + 1,
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetVideoClipInfo expected InvalidArgument, got %v", err)
	}

	stream, err := h.client.StreamVideoClip(ctx, &part3pb.StreamVideoClipRequest{
		CameraId:    "cam1",
		StartTimeMs: 1000,
		EndTimeMs:   1000 + maxMs + 1,
	})
	if err != nil {
		t.Fatalf("unexpected immediate error opening stream: %v", err)
	}
	_, recvErr := stream.Recv()
	if status.Code(recvErr) != codes.InvalidArgument {
		t.Errorf("StreamVideoClip expected InvalidArgument, got %v", recvErr)
	}
}

// activeStubRecorder appends to a single open .ts segment without finalizing it on each write,
// simulating a live segment whose EndTimeMs grows as additional video chunks arrive.
type activeStubRecorder struct {
	file *os.File
}

func (a *activeStubRecorder) Write(p []byte) (int, error) {
	return a.file.Write(p)
}

func (a *activeStubRecorder) Close() error {
	return a.file.Close()
}

func TestStreamVideoClipServesInfoArtifactWhenActiveSegmentGrows(t *testing.T) {
	tmpDir := t.TempDir()
	logger := zap.NewNop()

	buf, err := buffer.New(filepath.Join(tmpDir, "raw"), 30*time.Second, 24*time.Hour, logger,
		buffer.WithRecorderFactory(func(camDir string, baseMs int64, _ time.Duration, _ func(buffer.SegmentEvent)) (buffer.SegmentRecorder, error) {
			path := filepath.Join(camDir, fmt.Sprintf("seg_%d_%06d.ts", baseMs, 0))
			f, openErr := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
			if openErr != nil {
				return nil, openErr
			}
			return &activeStubRecorder{file: f}, nil
		}),
	)
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	t.Cleanup(func() { _ = buf.Close() })

	var ffmpegCalls atomic.Int32
	var nextPayloadSize atomic.Int32
	nextPayloadSize.Store(1001)

	runner := func(_ context.Context, args []string) error {
		ffmpegCalls.Add(1)
		payload := bytes.Repeat([]byte("V"), int(nextPayloadSize.Load()))
		return os.WriteFile(args[len(args)-1], payload, 0644)
	}
	clip, err := clipper.New(filepath.Join(tmpDir, "cache"), time.Minute, "ffmpeg", logger, clipper.WithFFmpegRunner(runner))
	if err != nil {
		t.Fatalf("failed to create clipper: %v", err)
	}
	t.Cleanup(func() { _ = clip.Close() })

	srv := NewServer(buf, clip, logger).WithAllowedCameras([]string{"cam1"})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	grpcServer := grpc.NewServer()
	srv.Register(grpcServer)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.GracefulStop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := part3pb.NewPart3VideoServiceClient(conn)
	ctx := context.Background()

	// 1. Write initial chunk (1000ms) -> [1000, 5000] is not yet covered, so Available=false.
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 1000, SequenceNumber: 1, Payload: []byte("chunk1"),
	}); err != nil {
		t.Fatalf("WriteChunk 1 failed: %v", err)
	}

	partialInfo, err := client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId: "cam1", StartTimeMs: 1000, EndTimeMs: 5000,
	})
	if err != nil {
		t.Fatalf("GetVideoClipInfo partial failed: %v", err)
	}
	if partialInfo.Available {
		t.Fatalf("expected Available=false before end_ms is covered, got %+v", partialInfo)
	}

	// 2. Write chunk reaching 5000ms -> [1000, 5000] is now fully covered.
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 5000, SequenceNumber: 2, Payload: []byte("chunk2"),
	}); err != nil {
		t.Fatalf("WriteChunk 2 failed: %v", err)
	}

	info1, err := client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId: "cam1", StartTimeMs: 1000, EndTimeMs: 5000,
	})
	if err != nil {
		t.Fatalf("GetVideoClipInfo 1 failed: %v", err)
	}
	if !info1.Available || info1.FileSize != 1001 {
		t.Fatalf("expected 1001-byte clip from info1, got %+v", info1)
	}

	// 3. Grow the active segment beyond end_ms between GetVideoClipInfo and StreamVideoClip.
	nextPayloadSize.Store(1002)
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 6000, SequenceNumber: 3, Payload: []byte("chunk3"),
	}); err != nil {
		t.Fatalf("WriteChunk 3 failed: %v", err)
	}

	stream, err := client.StreamVideoClip(ctx, &part3pb.StreamVideoClipRequest{
		CameraId: "cam1", StartTimeMs: 1000, EndTimeMs: 5000, OffsetBytes: 500,
	})
	if err != nil {
		t.Fatalf("StreamVideoClip failed: %v", err)
	}
	var streamed bytes.Buffer
	for {
		chunk, recvErr := stream.Recv()
		if recvErr == io.EOF {
			break
		}
		if recvErr != nil {
			t.Fatalf("stream.Recv failed: %v", recvErr)
		}
		streamed.Write(chunk.Data)
	}

	if got := ffmpegCalls.Load(); got != 1 {
		t.Errorf("expected StreamVideoClip to serve cached 1001-byte artifact without rebuild, got %d ffmpeg calls", got)
	}
	if streamed.Len() != 1001-500 {
		t.Errorf("expected 501 remaining bytes matching info1 FileSize=1001, got %d", streamed.Len())
	}

	// 4. Calling GetVideoClipInfo again does not rebuild because [1000, 5000] is already covered.
	info2, err := client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId: "cam1", StartTimeMs: 1000, EndTimeMs: 5000,
	})
	if err != nil {
		t.Fatalf("GetVideoClipInfo 2 failed: %v", err)
	}
	if !info2.Available || info2.FileSize != 1001 || ffmpegCalls.Load() != 1 {
		t.Errorf("expected cached 1001-byte clip without rebuild (calls=%d), got %+v", ffmpegCalls.Load(), info2)
	}

	// 5. Requesting a range whose start_ms precedes retained segments -> Available=false.
	missingStart, err := client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId: "cam1", StartTimeMs: 500, EndTimeMs: 5000,
	})
	if err != nil {
		t.Fatalf("GetVideoClipInfo missingStart failed: %v", err)
	}
	if missingStart.Available {
		t.Errorf("expected Available=false when start_ms precedes retained segments, got %+v", missingStart)
	}
}

func TestGetVideoClipInfoDoesNotRebuildOnceActiveSegmentCoversEndMs(t *testing.T) {
	tmpDir := t.TempDir()
	logger := zap.NewNop()

	buf, err := buffer.New(filepath.Join(tmpDir, "raw"), 30*time.Second, 24*time.Hour, logger,
		buffer.WithRecorderFactory(func(camDir string, baseMs int64, _ time.Duration, _ func(buffer.SegmentEvent)) (buffer.SegmentRecorder, error) {
			path := filepath.Join(camDir, fmt.Sprintf("seg_%d_%06d.ts", baseMs, 0))
			f, openErr := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
			if openErr != nil {
				return nil, openErr
			}
			return &activeStubRecorder{file: f}, nil
		}),
	)
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	t.Cleanup(func() { _ = buf.Close() })

	var ffmpegCalls atomic.Int32
	var nextPayloadSize atomic.Int32
	nextPayloadSize.Store(1001)

	runner := func(_ context.Context, args []string) error {
		ffmpegCalls.Add(1)
		payload := bytes.Repeat([]byte("V"), int(nextPayloadSize.Load()))
		return os.WriteFile(args[len(args)-1], payload, 0644)
	}
	clip, err := clipper.New(filepath.Join(tmpDir, "cache"), time.Minute, "ffmpeg", logger, clipper.WithFFmpegRunner(runner))
	if err != nil {
		t.Fatalf("failed to create clipper: %v", err)
	}
	t.Cleanup(func() { _ = clip.Close() })

	srv := NewServer(buf, clip, logger).WithAllowedCameras([]string{"cam1"})
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	grpcServer := grpc.NewServer()
	srv.Register(grpcServer)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.GracefulStop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := part3pb.NewPart3VideoServiceClient(conn)
	ctx := context.Background()

	// Record chunks through 6000ms so active segment already covers [1000, 5000].
	for seq, ts := range []int64{1000, 6000} {
		if err := buf.WriteChunk(&part1pb.VideoChunk{
			CameraId: "cam1", TimestampMs: ts, SequenceNumber: int64(seq + 1), Payload: []byte("ts"),
		}); err != nil {
			t.Fatalf("WriteChunk failed: %v", err)
		}
	}

	info1, err := client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId: "cam1", StartTimeMs: 1000, EndTimeMs: 5000,
	})
	if err != nil || !info1.Available || info1.FileSize != 1001 {
		t.Fatalf("expected 1001-byte clip on first call, got %+v (err=%v)", info1, err)
	}

	// Active segment keeps growing past end_ms (6000 -> 8000, within reconnectGap).
	nextPayloadSize.Store(1002)
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 8000, SequenceNumber: 3, Payload: []byte("ts"),
	}); err != nil {
		t.Fatalf("WriteChunk 3 failed: %v", err)
	}

	info2, err := client.GetVideoClipInfo(ctx, &part3pb.GetVideoClipInfoRequest{
		CameraId: "cam1", StartTimeMs: 1000, EndTimeMs: 5000,
	})
	if err != nil {
		t.Fatalf("GetVideoClipInfo 2 failed: %v", err)
	}
	if ffmpegCalls.Load() != 1 || info2.FileSize != 1001 {
		t.Errorf("expected cached 1001-byte clip without rebuild once end_ms covered (calls=%d), got %+v", ffmpegCalls.Load(), info2)
	}
}
