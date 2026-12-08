package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/videohub"
	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
	part1videoservice "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
)

func setupTestGRPCServer(t *testing.T) (
	ingestionv1.IngestionServiceClient,
	part1videoservice.Part1VideoServiceClient,
	part1_part3.VideoServiceClient,
	func(),
) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	logger := zap.NewNop()
	hub := videohub.New(5)
	srv := New("0", nil, hub, nil, nil, logger)

	go func() {
		_ = srv.Serve(lis)
	}()

	conn, err := grpc.NewClient(
		lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		srv.Stop()
		t.Fatalf("failed to dial: %v", err)
	}

	ingestionClient := ingestionv1.NewIngestionServiceClient(conn)
	videoClient := part1videoservice.NewPart1VideoServiceClient(conn)
	part3LiveClient := part1_part3.NewVideoServiceClient(conn)

	cleanup := func() {
		_ = conn.Close()
		srv.Stop()
		_ = lis.Close()
	}

	return ingestionClient, videoClient, part3LiveClient, cleanup
}

func TestStreamVideoAndSubscribe(t *testing.T) {
	ingestionClient, videoClient, part3LiveClient, cleanup := setupTestGRPCServer(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Video Service subscribes to camera-test using Part1VideoService
	subStreamVideoService, err := videoClient.SubscribeVideoStream(ctx, &part1videoservice.VideoStreamRequest{
		CameraId: "camera-test",
	})
	if err != nil {
		t.Fatalf("failed to subscribe video-service: %v", err)
	}

	// 2. Part 3 subscribes to live stream using VideoService (proto/part1-part3)
	subStreamPart3, err := part3LiveClient.SubscribeVideoStream(ctx, &part1_part3.VideoStreamRequest{
		CameraId: "camera-test",
	})
	if err != nil {
		t.Fatalf("failed to subscribe part3: %v", err)
	}

	// 3. Edge ingestion starts streaming video to Part 1 using IngestionService
	stream, err := ingestionClient.StreamVideo(ctx)
	if err != nil {
		t.Fatalf("failed to start stream: %v", err)
	}

	testChunk := &ingestionv1.VideoChunk{
		CameraId:       "camera-test",
		TimestampMs:    1700000000000,
		Payload:        []byte("h264-stream-bytes"),
		SequenceNumber: 1,
		Codec:          "h264",
	}

	if err := stream.Send(testChunk); err != nil {
		t.Fatalf("failed to send chunk: %v", err)
	}

	// 4. Verify Video Service receives the chunk
	recvVS, err := subStreamVideoService.Recv()
	if err != nil {
		t.Fatalf("failed to receive chunk on video-service subscriber: %v", err)
	}
	if recvVS.CameraId != "camera-test" || string(recvVS.Payload) != "h264-stream-bytes" {
		t.Errorf("unexpected chunk on video-service: %+v", recvVS)
	}

	// 5. Verify Part 3 receives the live chunk
	recvPart3, err := subStreamPart3.Recv()
	if err != nil {
		t.Fatalf("failed to receive chunk on part3 subscriber: %v", err)
	}
	if recvPart3.CameraId != "camera-test" || string(recvPart3.Payload) != "h264-stream-bytes" {
		t.Errorf("unexpected chunk on part3: %+v", recvPart3)
	}

	// 6. Close stream from edge and verify response
	res, err := stream.CloseAndRecv()
	if err != nil {
		t.Fatalf("CloseAndRecv failed: %v", err)
	}
	if !res.Success || res.ChunksReceived != 1 {
		t.Errorf("unexpected response: %+v", res)
	}
}

func TestSubscribeVideoStream_MissingCameraID(t *testing.T) {
	_, videoClient, part3LiveClient, cleanup := setupTestGRPCServer(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Video Service call
	subStream, err := videoClient.SubscribeVideoStream(ctx, &part1videoservice.VideoStreamRequest{
		CameraId: "",
	})
	if err != nil {
		t.Fatalf("unexpected error initiating call: %v", err)
	}
	_, err = subStream.Recv()
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v", err)
	}

	// Part 3 call
	subStreamPart3, err := part3LiveClient.SubscribeVideoStream(ctx, &part1_part3.VideoStreamRequest{
		CameraId: "",
	})
	if err != nil {
		t.Fatalf("unexpected error initiating call: %v", err)
	}
	_, err = subStreamPart3.Recv()
	st, ok = status.FromError(err)
	if !ok || st.Code() != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument, got %v", err)
	}
}

func TestStreamVideo_MultipleChunks(t *testing.T) {
	ingestionClient, _, _, cleanup := setupTestGRPCServer(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stream, err := ingestionClient.StreamVideo(ctx)
	if err != nil {
		t.Fatalf("failed to start stream: %v", err)
	}

	const chunkCount = 5
	for i := 1; i <= chunkCount; i++ {
		err := stream.Send(&ingestionv1.VideoChunk{
			CameraId:       "cam-multi",
			SequenceNumber: int64(i),
			Payload:        []byte(fmt.Sprintf("chunk-%d", i)),
		})
		if err != nil {
			t.Fatalf("failed to send chunk %d: %v", i, err)
		}
	}

	res, err := stream.CloseAndRecv()
	if err != nil {
		t.Fatalf("failed to close and recv: %v", err)
	}
	if res.ChunksReceived != chunkCount {
		t.Fatalf("expected %d chunks received, got %d", chunkCount, res.ChunksReceived)
	}
}

func TestStreamVideo_ContextCancellation(t *testing.T) {
	ingestionClient, _, _, cleanup := setupTestGRPCServer(t)
	defer cleanup()

	ctx, cancel := context.WithCancel(context.Background())

	stream, err := ingestionClient.StreamVideo(ctx)
	if err != nil {
		t.Fatalf("failed to start stream: %v", err)
	}

	// Cancel context while stream is open
	cancel()

	// Wait briefly so cancellation propagates
	time.Sleep(50 * time.Millisecond)

	// Sending after cancel should either fail on Send or stream.Recv
	_ = stream.Send(&ingestionv1.VideoChunk{
		CameraId:       "cam-cancel",
		SequenceNumber: 1,
		Payload:        []byte("cancel-test"),
	})

	_, err = stream.CloseAndRecv()
	if err == nil {
		t.Fatal("expected error on cancelled stream, got nil")
	}
	st, ok := status.FromError(err)
	if ok && st.Code() != codes.Canceled && st.Code() != codes.Unknown {
		t.Fatalf("expected Canceled or Unknown code, got %v", st.Code())
	}
}

func TestGracefulShutdown_ActiveSubscriberTerminatesCleanly(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	logger := zap.NewNop()
	hub := videohub.New(5)
	grpcSrv := grpc.NewServer()
	srv := &GRPCServer{
		server:    grpcSrv,
		processor: nil,
		videoHub:  hub,
		logger:    logger,
		port:      fmt.Sprintf("%d", lis.Addr().(*net.TCPAddr).Port),
	}
	part1_part3.RegisterVideoServiceServer(grpcSrv, &part3LiveVideoServer{hub: hub, logger: logger})

	go func() {
		_ = grpcSrv.Serve(lis)
	}()

	conn, err := grpc.NewClient(
		lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		srv.Stop()
		t.Fatalf("failed to dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	videoClient := part1_part3.NewVideoServiceClient(conn)
	stream, err := videoClient.SubscribeVideoStream(context.Background(), &part1_part3.VideoStreamRequest{CameraId: "cam-shutdown"})
	if err != nil {
		t.Fatalf("failed to subscribe: %v", err)
	}

	// Active subscription is waiting for chunks.
	// Stop the server: GracefulStop must NOT deadlock; videoHub.Close() terminates the subscriber stream.
	stopDone := make(chan struct{})
	go func() {
		srv.StopWithTimeout(2 * time.Second)
		close(stopDone)
	}()

	select {
	case <-stopDone:
		// Succeeded gracefully
	case <-time.After(3 * time.Second):
		t.Fatal("srv.Stop() hung with an active subscriber!")
	}

	// The subscriber stream should receive EOF or unavailable/canceled
	_, recvErr := stream.Recv()
	if recvErr != io.EOF && status.Code(recvErr) != codes.Unavailable && status.Code(recvErr) != codes.Canceled {
		t.Logf("stream ended with: %v", recvErr)
	}
}

func TestGracefulShutdown_ActivePublisherBounded(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	logger := zap.NewNop()
	hub := videohub.New(5)
	grpcSrv := grpc.NewServer()
	srv := &GRPCServer{
		server:    grpcSrv,
		processor: nil,
		videoHub:  hub,
		logger:    logger,
		port:      fmt.Sprintf("%d", lis.Addr().(*net.TCPAddr).Port),
	}
	ingestionv1.RegisterIngestionServiceServer(grpcSrv, srv)

	go func() {
		_ = grpcSrv.Serve(lis)
	}()

	conn, err := grpc.NewClient(
		lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		srv.Stop()
		t.Fatalf("failed to dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	ingestionClient := ingestionv1.NewIngestionServiceClient(conn)
	stream, err := ingestionClient.StreamVideo(context.Background())
	if err != nil {
		t.Fatalf("failed to start stream: %v", err)
	}

	_ = stream.Send(&ingestionv1.VideoChunk{CameraId: "cam-pub", SequenceNumber: 1, Payload: []byte("chunk")})

	// Keep stream open and call StopWithTimeout
	stopDone := make(chan struct{})
	go func() {
		srv.StopWithTimeout(1 * time.Second)
		close(stopDone)
	}()

	select {
	case <-stopDone:
		// Successfully stopped within bounded timeout
	case <-time.After(2 * time.Second):
		t.Fatal("srv.Stop() hung with active publisher!")
	}
}

func TestGracefulShutdown_ActiveSubscriberTerminatesPromptly(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	logger := zap.NewNop()
	hub := videohub.New(5)
	grpcSrv := grpc.NewServer()
	srv := &GRPCServer{
		server:    grpcSrv,
		processor: nil,
		videoHub:  hub,
		logger:    logger,
		port:      fmt.Sprintf("%d", lis.Addr().(*net.TCPAddr).Port),
	}
	ingestionv1.RegisterIngestionServiceServer(grpcSrv, srv)
	part1_part3.RegisterVideoServiceServer(grpcSrv, &part3LiveVideoServer{hub: hub, logger: logger})

	go func() {
		_ = grpcSrv.Serve(lis)
	}()

	conn, err := grpc.NewClient(
		lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		srv.Stop()
		t.Fatalf("failed to dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	videoClient := part1_part3.NewVideoServiceClient(conn)
	stream, err := videoClient.SubscribeVideoStream(context.Background(), &part1_part3.VideoStreamRequest{
		CameraId: "cam-shutdown-test",
	})
	if err != nil {
		srv.Stop()
		t.Fatalf("failed to subscribe: %v", err)
	}

	subDone := make(chan error, 1)
	go func() {
		for {
			_, err := stream.Recv()
			if err != nil {
				subDone <- err
				return
			}
		}
	}()

	shutdownDone := make(chan struct{})
	go func() {
		srv.Stop()
		close(shutdownDone)
	}()

	select {
	case <-shutdownDone:
		// Stopped cleanly
	case <-time.After(2 * time.Second):
		t.Fatal("srv.Stop() hung with an active subscriber")
	}

	select {
	case err := <-subDone:
		if err == nil {
			t.Fatal("expected non-nil error / EOF on subscriber stream termination")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("subscriber Recv() did not unblock on server stop")
	}
}
