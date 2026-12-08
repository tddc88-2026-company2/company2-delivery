package server

import (
	"context"
	"errors"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/camerahealth"
	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

// cameraHealthServer implements part1_part3.CameraHealthServiceServer.
type cameraHealthServer struct {
	store *camerahealth.Store
	// stopping is closed when the server stops.
	stopping <-chan struct{}
	logger   *zap.Logger

	part1_part3.UnimplementedCameraHealthServiceServer
}

// SendCameraHealth implements IngestionService: ingestion sends the full
// image health state of one camera.
func (s *GRPCServer) SendCameraHealth(
	_ context.Context,
	req *ingestionv1.CameraHealth,
) (*ingestionv1.CameraHealthResponse, error) {
	conditions := make([]camerahealth.Condition, 0, len(req.GetConditions()))
	for _, c := range req.GetConditions() {
		// A type Part 1 does not know, for example from a newer AXIS
		// application, is left out instead of rejecting the whole state.
		if !camerahealth.KnownType(c.GetType()) {
			s.logger.Warn("ignoring unknown camera health type",
				zap.String("camera_id", req.GetCameraId()), zap.String("type", c.GetType()))
			continue
		}
		conditions = append(conditions, camerahealth.Condition{
			Type:      c.GetType(),
			Active:    c.GetActive(),
			ChangedAt: c.GetChangedAt(),
		})
	}
	err := s.health.Update(camerahealth.State{
		CameraID:   req.GetCameraId(),
		Available:  req.GetAvailable(),
		Conditions: conditions,
	})
	if errors.Is(err, camerahealth.ErrInvalidState) {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &ingestionv1.CameraHealthResponse{Success: true, Message: "ok"}, nil
}

// SubscribeCameraHealth sends the state of every known camera, then each
// changed state until the client leaves or the server stops.
func (h *cameraHealthServer) SubscribeCameraHealth(
	_ *part1_part3.CameraHealthRequest,
	stream part1_part3.CameraHealthService_SubscribeCameraHealthServer,
) error {
	// Subscribe before the snapshot, so a change between them is not lost.
	// A state can then arrive twice, which is harmless since each is complete.
	changes, unsubscribe := h.store.Subscribe()
	defer unsubscribe()

	// Send the headers at once, so Part 3 knows the stream is open also
	// when Part 1 knows no camera yet and the snapshot is empty.
	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}

	for _, state := range h.store.Snapshot() {
		if err := stream.Send(healthToProto(state)); err != nil {
			return err
		}
	}

	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.stopping:
			return status.Error(codes.Unavailable, "Part 1 is stopping")
		case state, ok := <-changes:
			if !ok {
				// Part 3 fell behind and missed a state; it subscribes again
				// and gets a fresh snapshot.
				return status.Error(codes.Unavailable, "subscriber fell behind; subscribe again")
			}
			if err := stream.Send(healthToProto(state)); err != nil {
				h.logger.Debug("error sending camera health to Part 3", zap.Error(err))
				return err
			}
		}
	}
}

func healthToProto(state camerahealth.State) *part1_part3.CameraHealth {
	conditions := make([]*part1_part3.HealthCondition, 0, len(state.Conditions))
	for _, c := range state.Conditions {
		conditions = append(conditions, &part1_part3.HealthCondition{
			Type:      c.Type,
			Active:    c.Active,
			ChangedAt: c.ChangedAt,
		})
	}
	return &part1_part3.CameraHealth{
		CameraId:   state.CameraID,
		Available:  state.Available,
		Conditions: conditions,
	}
}
