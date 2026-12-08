package server

import (
	"context"
	"net"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/camerahealth"
	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

const healthCamera = "00000000-0000-0000-0000-0000000000c1"

// startHealthServer serves Part 1 with an empty health store and returns a
// client connection and the server; both are closed when the test ends.
func startHealthServer(t *testing.T) (*grpc.ClientConn, *GRPCServer) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	srv := New("0", nil, nil, nil, camerahealth.New(camerahealth.DefaultStaleAfter), zap.NewNop())
	go func() { _ = srv.Serve(lis) }()

	conn, err := grpc.NewClient(lis.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		srv.Stop()
		t.Fatalf("failed to dial: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		srv.StopWithTimeout(time.Second)
	})
	return conn, srv
}

// healthMessage is a full state of healthCamera with block active or not.
func healthMessage(blockActive bool) *ingestionv1.CameraHealth {
	msg := &ingestionv1.CameraHealth{CameraId: healthCamera, Available: true}
	for _, t := range camerahealth.Types {
		msg.Conditions = append(msg.Conditions, &ingestionv1.HealthCondition{
			Type:      t,
			Active:    t == camerahealth.TypeBlock && blockActive,
			ChangedAt: "2026-11-18T14:49:11.114Z",
		})
	}
	return msg
}

func TestU1_19_01_Part3GetsSnapshotThenChanges(t *testing.T) {
	// Arrange: one camera is known before Part 3 subscribes
	conn, _ := startHealthServer(t)
	ingestion := ingestionv1.NewIngestionServiceClient(conn)
	part3 := part1_part3.NewCameraHealthServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := ingestion.SendCameraHealth(ctx, healthMessage(false)); err != nil {
		t.Fatalf("SendCameraHealth: %v", err)
	}

	// Act
	stream, err := part3.SubscribeCameraHealth(ctx, &part1_part3.CameraHealthRequest{})
	if err != nil {
		t.Fatalf("SubscribeCameraHealth: %v", err)
	}
	first, err := stream.Recv()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if _, err := ingestion.SendCameraHealth(ctx, healthMessage(true)); err != nil {
		t.Fatalf("SendCameraHealth: %v", err)
	}
	second, err := stream.Recv()
	if err != nil {
		t.Fatalf("change: %v", err)
	}

	// Assert
	if first.GetCameraId() != healthCamera || !first.GetAvailable() || first.GetConditions()[0].GetActive() {
		t.Errorf("snapshot %v, want %s available and not blocked", first, healthCamera)
	}
	if len(second.GetConditions()) != len(camerahealth.Types) || !second.GetConditions()[0].GetActive() {
		t.Errorf("change %v, want every type with block active", second)
	}
	if second.GetConditions()[0].GetChangedAt() != "2026-11-18T14:49:11.114Z" {
		t.Errorf("changed_at %q, want the camera's time", second.GetConditions()[0].GetChangedAt())
	}
}

func TestU1_19_01_InvalidHealthIsRejected(t *testing.T) {
	// Arrange
	conn, _ := startHealthServer(t)
	ingestion := ingestionv1.NewIngestionServiceClient(conn)
	msg := healthMessage(false)
	msg.CameraId = ""

	// Act
	_, err := ingestion.SendCameraHealth(context.Background(), msg)

	// Assert
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("code %v, want InvalidArgument", status.Code(err))
	}
}

func TestU1_19_01_StoppingEndsHealthStreams(t *testing.T) {
	// Arrange: Part 3 is subscribed
	conn, srv := startHealthServer(t)
	part3 := part1_part3.NewCameraHealthServiceClient(conn)
	stream, err := part3.SubscribeCameraHealth(context.Background(), &part1_part3.CameraHealthRequest{})
	if err != nil {
		t.Fatalf("SubscribeCameraHealth: %v", err)
	}

	// Act
	start := time.Now()
	srv.StopWithTimeout(3 * time.Second)
	_, recvErr := stream.Recv()

	// Assert: the stream ended without waiting for the stop timeout
	if recvErr == nil {
		t.Error("stream still open after the server stopped")
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Errorf("stop took %v, want the stream to end at once", waited)
	}
}

func TestU1_19_01_UnknownTypeIsSkipped(t *testing.T) {
	// Arrange: a state with a type Part 1 does not know, as from a newer
	// AXIS application
	conn, _ := startHealthServer(t)
	ingestion := ingestionv1.NewIngestionServiceClient(conn)
	part3 := part1_part3.NewCameraHealthServiceClient(conn)
	msg := healthMessage(true)
	msg.Conditions = append(msg.Conditions, &ingestionv1.HealthCondition{
		Type: "tilt", Active: true, ChangedAt: "2026-11-18T14:49:11.114Z",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Act
	_, err := ingestion.SendCameraHealth(ctx, msg)
	stream, subErr := part3.SubscribeCameraHealth(ctx, &part1_part3.CameraHealthRequest{})

	// Assert: accepted, with the five known types
	if err != nil {
		t.Fatalf("SendCameraHealth: %v", err)
	}
	if subErr != nil {
		t.Fatalf("SubscribeCameraHealth: %v", subErr)
	}
	got, err := stream.Recv()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(got.GetConditions()) != len(camerahealth.Types) || !got.GetConditions()[0].GetActive() {
		t.Errorf("state %v, want the five known types with block active", got)
	}
}

func TestU1_19_03_StreamOpensWithoutAnyCamera(t *testing.T) {
	// Arrange: Part 1 knows no camera yet, as right after it starts
	conn, _ := startHealthServer(t)
	part3 := part1_part3.NewCameraHealthServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Act
	stream, err := part3.SubscribeCameraHealth(ctx, &part1_part3.CameraHealthRequest{})
	if err != nil {
		t.Fatalf("SubscribeCameraHealth: %v", err)
	}
	start := time.Now()
	md, headerErr := stream.Header()
	waited := time.Since(start)

	// Assert: the headers arrive at once although there is no state to
	// send, so Part 3 can report the stream as connected. Without them,
	// Header blocks until the context ends and returns empty metadata.
	if headerErr != nil {
		t.Fatalf("Header: %v", headerErr)
	}
	if len(md.Get("content-type")) == 0 || waited > time.Second {
		t.Errorf("no headers from an empty Part 1 (waited %v, got %v)", waited, md)
	}
}
