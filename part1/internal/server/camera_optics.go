package server

import (
	"context"
	"errors"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/cameraoptics"
	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

// cameraOpticsServer implements part1_part3.CameraOpticsServiceServer
// (T1-21, AD-18).
type cameraOpticsServer struct {
	store *cameraoptics.Store
	// stopping is closed when the server stops.
	stopping <-chan struct{}
	logger   *zap.Logger

	part1_part3.UnimplementedCameraOpticsServiceServer
}

// Optics returns the store of desired and actual camera optics, so that the
// caller can run its expiry.
func (s *GRPCServer) Optics() *cameraoptics.Store {
	return s.optics
}

// ReplaceCameraOptics replaces the desired optics of every camera, following
// the version rule on CameraOpticsConfig.version.
func (h *cameraOpticsServer) ReplaceCameraOptics(
	_ context.Context,
	req *part1_part3.CameraOpticsConfig,
) (*part1_part3.ReplaceCameraOpticsResponse, error) {
	cameras := make([]cameraoptics.Desired, 0, len(req.GetCameras()))
	for _, c := range req.GetCameras() {
		cameras = append(cameras, cameraoptics.Desired{
			CameraID:       c.GetCameraId(),
			Magnification:  c.Magnification,
			FocusPosition:  c.FocusPosition,
			FocusRequestID: c.GetFocusRequestId(),
			FocusRequest:   int32(c.GetFocusRequest()),
			CameraVersion:  c.GetVersion(),
		})
	}
	applied, err := h.store.ReplaceDesired(cameras, req.GetVersion())
	if errors.Is(err, cameraoptics.ErrInvalid) {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &part1_part3.ReplaceCameraOpticsResponse{AppliedVersion: applied}, nil
}

// SubscribeCameraOptics sends the actual optics of every known camera, then
// each change until the client leaves or the server stops.
func (h *cameraOpticsServer) SubscribeCameraOptics(
	_ *part1_part3.CameraOpticsRequest,
	stream part1_part3.CameraOpticsService_SubscribeCameraOpticsServer,
) error {
	// Subscribe before the snapshot, so a change between them is not lost.
	changes, unsubscribe := h.store.SubscribeActual()
	defer unsubscribe()

	// Send the headers at once, so Part 3 knows the stream is open also when
	// Part 1 knows no camera yet.
	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}
	for _, a := range h.store.ActualSnapshot() {
		if err := stream.Send(actualToPart3(a)); err != nil {
			return err
		}
	}
	return forward(stream.Context(), h.stopping, changes, func(a cameraoptics.Actual) error {
		return stream.Send(actualToPart3(a))
	})
}

// WatchCameraOptics implements IngestionService: the desired optics of the
// requested cameras first, then each change, until ingestion leaves or the
// server stops.
func (s *GRPCServer) WatchCameraOptics(
	req *ingestionv1.WatchCameraOpticsRequest,
	stream ingestionv1.IngestionService_WatchCameraOpticsServer,
) error {
	wanted := map[string]bool{}
	for _, id := range req.GetCameraIds() {
		wanted[id] = true
	}
	changes, unsubscribe := s.optics.SubscribeDesired()
	defer unsubscribe()

	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}
	for _, d := range s.optics.DesiredFor(req.GetCameraIds()) {
		if err := stream.Send(desiredToIngestion(d)); err != nil {
			return err
		}
	}
	return forward(stream.Context(), s.stopping, changes, func(d cameraoptics.Desired) error {
		if !wanted[d.CameraID] {
			return nil
		}
		return stream.Send(desiredToIngestion(d))
	})
}

// SendCameraOptics implements IngestionService: ingestion reports the actual
// optics of one camera.
func (s *GRPCServer) SendCameraOptics(
	_ context.Context,
	req *ingestionv1.CameraOptics,
) (*ingestionv1.CameraOpticsResponse, error) {
	err := s.optics.UpdateActual(cameraoptics.Actual{
		CameraID:         req.GetCameraId(),
		Available:        req.GetAvailable(),
		ZoomSupported:    req.GetZoomSupported(),
		Magnification:    req.Magnification,
		MaxMagnification: req.MaxMagnification,
		FocusPosition:    req.FocusPosition,
		ZoomMoving:       req.GetZoomMoving(),
		FocusMoving:      req.GetFocusMoving(),
		AppliedVersion:   req.GetAppliedVersion(),
		DoneFocusRequest: req.GetDoneFocusRequestId(),
		Error:            req.GetError(),
		ObservedAt:       req.GetObservedAt(),
	})
	if errors.Is(err, cameraoptics.ErrInvalid) {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &ingestionv1.CameraOpticsResponse{Success: true, Message: "ok"}, nil
}

// forward sends each value from changes with send until ctx is done, the
// server stops or the subscriber falls behind.
func forward[T any](ctx context.Context, stopping <-chan struct{}, changes <-chan T, send func(T) error) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stopping:
			return status.Error(codes.Unavailable, "Part 1 is stopping")
		case v, ok := <-changes:
			if !ok {
				// The subscriber fell behind and missed a value; it
				// subscribes again and gets a fresh snapshot.
				return status.Error(codes.Unavailable, "subscriber fell behind; subscribe again")
			}
			if err := send(v); err != nil {
				return err
			}
		}
	}
}

func desiredToIngestion(d cameraoptics.Desired) *ingestionv1.DesiredCameraOptics {
	return &ingestionv1.DesiredCameraOptics{
		CameraId:       d.CameraID,
		Magnification:  d.Magnification,
		FocusPosition:  d.FocusPosition,
		FocusRequestId: d.FocusRequestID,
		FocusRequest:   ingestionv1.FocusRequest(d.FocusRequest),
		Version:        d.Version,
	}
}

func actualToPart3(a cameraoptics.Actual) *part1_part3.CameraOptics {
	return &part1_part3.CameraOptics{
		CameraId:           a.CameraID,
		Available:          a.Available,
		ZoomSupported:      a.ZoomSupported,
		Magnification:      a.Magnification,
		MaxMagnification:   a.MaxMagnification,
		FocusPosition:      a.FocusPosition,
		ZoomMoving:         a.ZoomMoving,
		FocusMoving:        a.FocusMoving,
		AppliedVersion:     a.AppliedVersion,
		DoneFocusRequestId: a.DoneFocusRequest,
		Error:              a.Error,
		ObservedAt:         a.ObservedAt,
	}
}
