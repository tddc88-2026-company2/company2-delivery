package server

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

const opticsCamera = "00000000-0000-0000-0000-0000000000c2"

func ptr(v float64) *float64 { return &v }

func TestU1_21_01_Part3ZoomReachesIngestionAndTheReportReachesPart3(t *testing.T) {
	// Arrange: ingestion follows its camera, Part 3 follows the optics
	conn, _ := startHealthServer(t)
	ingestion := ingestionv1.NewIngestionServiceClient(conn)
	part3 := part1_part3.NewCameraOpticsServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	watch, err := ingestion.WatchCameraOptics(ctx, &ingestionv1.WatchCameraOpticsRequest{CameraIds: []string{opticsCamera}})
	if err != nil {
		t.Fatalf("WatchCameraOptics: %v", err)
	}
	if _, err := watch.Header(); err != nil {
		t.Fatalf("watch header: %v", err)
	}
	actual, err := part3.SubscribeCameraOptics(ctx, &part1_part3.CameraOpticsRequest{})
	if err != nil {
		t.Fatalf("SubscribeCameraOptics: %v", err)
	}
	if _, err := actual.Header(); err != nil {
		t.Fatalf("subscribe header: %v", err)
	}

	// Act: Part 3 zooms; ingestion applies it and reports
	resp, err := part3.ReplaceCameraOptics(ctx, &part1_part3.CameraOpticsConfig{
		Cameras: []*part1_part3.DesiredCameraOptics{{
			CameraId:       opticsCamera,
			Magnification:  ptr(1.5),
			FocusRequestId: 3,
			FocusRequest:   part1_part3.FocusRequest_FOCUS_REQUEST_AUTOFOCUS,
		}},
		Version: 1795512000000,
	})
	if err != nil {
		t.Fatalf("ReplaceCameraOptics: %v", err)
	}
	desired, err := watch.Recv()
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	if _, err := ingestion.SendCameraOptics(ctx, &ingestionv1.CameraOptics{
		CameraId: opticsCamera, Available: true, ZoomSupported: true,
		Magnification: ptr(1.5), MaxMagnification: ptr(2.4133), FocusPosition: ptr(0.6),
		AppliedVersion: desired.GetVersion(), DoneFocusRequestId: 3, ObservedAt: "2026-11-24T10:30:00Z",
	}); err != nil {
		t.Fatalf("SendCameraOptics: %v", err)
	}
	report, err := actual.Recv()
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	// Assert
	if resp.GetAppliedVersion() != 1795512000000 {
		t.Errorf("applied_version %d, want 1795512000000", resp.GetAppliedVersion())
	}
	if desired.GetCameraId() != opticsCamera || desired.GetMagnification() != 1.5 ||
		desired.GetFocusRequest() != ingestionv1.FocusRequest_FOCUS_REQUEST_AUTOFOCUS ||
		desired.GetFocusRequestId() != 3 || desired.GetVersion() != 1795512000000 || desired.FocusPosition != nil {
		t.Errorf("ingestion got %v, want 1.5x with autofocus 3 and version 1795512000000", desired)
	}
	if report.GetMagnification() != 1.5 || report.GetMaxMagnification() != 2.4133 ||
		report.GetAppliedVersion() != 1795512000000 || report.GetDoneFocusRequestId() != 3 || !report.GetAvailable() {
		t.Errorf("Part 3 got %v, want the camera at 1.5x with the version and autofocus done", report)
	}
}

func TestU1_21_06_IngestionGetsTheDesiredOpticsWhenItConnects(t *testing.T) {
	// Arrange: Part 3 set the zoom before ingestion connected, as after an
	// ingestion restart
	conn, _ := startHealthServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := part1_part3.NewCameraOpticsServiceClient(conn).ReplaceCameraOptics(ctx, &part1_part3.CameraOpticsConfig{
		Cameras: []*part1_part3.DesiredCameraOptics{
			{CameraId: opticsCamera, Magnification: ptr(2), FocusPosition: ptr(0.4)},
			{CameraId: healthCamera, Magnification: ptr(1.2)},
		},
		Version: 7,
	}); err != nil {
		t.Fatalf("ReplaceCameraOptics: %v", err)
	}

	// Act
	watch, err := ingestionv1.NewIngestionServiceClient(conn).WatchCameraOptics(ctx,
		&ingestionv1.WatchCameraOpticsRequest{CameraIds: []string{opticsCamera}})
	if err != nil {
		t.Fatalf("WatchCameraOptics: %v", err)
	}
	first, err := watch.Recv()

	// Assert: only its own camera, with zoom and manual focus
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	if first.GetCameraId() != opticsCamera || first.GetMagnification() != 2 || first.GetFocusPosition() != 0.4 || first.GetVersion() != 7 {
		t.Errorf("got %v, want the c2 camera at 2x with focus 0.4", first)
	}
}

func TestU1_21_11_TheSameZoomSetAgainReachesIngestion(t *testing.T) {
	// Arrange: ingestion has the 1.5x zoom that then failed at the camera
	conn, _ := startHealthServer(t)
	part3 := part1_part3.NewCameraOpticsServiceClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	zoom := func(version int64) {
		t.Helper()
		if _, err := part3.ReplaceCameraOptics(ctx, &part1_part3.CameraOpticsConfig{
			Cameras: []*part1_part3.DesiredCameraOptics{{CameraId: opticsCamera, Magnification: ptr(1.5), Version: version}},
			Version: version,
		}); err != nil {
			t.Fatalf("ReplaceCameraOptics: %v", err)
		}
	}
	zoom(1795512000000)
	watch, err := ingestionv1.NewIngestionServiceClient(conn).WatchCameraOptics(ctx,
		&ingestionv1.WatchCameraOpticsRequest{CameraIds: []string{opticsCamera}})
	if err != nil {
		t.Fatalf("WatchCameraOptics: %v", err)
	}
	if _, err := watch.Recv(); err != nil {
		t.Fatalf("watch: %v", err)
	}

	// Act: the operator sets 1.5x again
	zoom(1795512060000)
	again, err := watch.Recv()

	// Assert
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	if again.GetMagnification() != 1.5 || again.GetVersion() != 1795512060000 {
		t.Errorf("got %v, want 1.5x again with version 1795512060000", again)
	}
}

func TestU1_21_01_InvalidDesiredOpticsAreRejected(t *testing.T) {
	conn, _ := startHealthServer(t)
	_, err := part1_part3.NewCameraOpticsServiceClient(conn).ReplaceCameraOptics(context.Background(),
		&part1_part3.CameraOpticsConfig{Cameras: []*part1_part3.DesiredCameraOptics{{CameraId: opticsCamera, Magnification: ptr(0.2)}}})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("code %v, want InvalidArgument", status.Code(err))
	}
}

func TestU1_21_05_ActualOpticsWithoutCameraAreRejected(t *testing.T) {
	conn, _ := startHealthServer(t)
	_, err := ingestionv1.NewIngestionServiceClient(conn).SendCameraOptics(context.Background(), &ingestionv1.CameraOptics{Available: true})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("code %v, want InvalidArgument", status.Code(err))
	}
}

func TestU1_21_05_StoppingEndsOpticsStreams(t *testing.T) {
	// Arrange: Part 3 and ingestion are both following
	conn, srv := startHealthServer(t)
	actual, err := part1_part3.NewCameraOpticsServiceClient(conn).SubscribeCameraOptics(context.Background(), &part1_part3.CameraOpticsRequest{})
	if err != nil {
		t.Fatalf("SubscribeCameraOptics: %v", err)
	}
	watch, err := ingestionv1.NewIngestionServiceClient(conn).WatchCameraOptics(context.Background(), &ingestionv1.WatchCameraOpticsRequest{})
	if err != nil {
		t.Fatalf("WatchCameraOptics: %v", err)
	}

	// Act
	start := time.Now()
	srv.StopWithTimeout(3 * time.Second)
	_, actualErr := actual.Recv()
	_, watchErr := watch.Recv()

	// Assert
	if actualErr == nil || watchErr == nil {
		t.Errorf("streams still open after the stop: %v, %v", actualErr, watchErr)
	}
	if waited := time.Since(start); waited > 2*time.Second {
		t.Errorf("stop took %v, want the streams to end at once", waited)
	}
}
