// Package server implements the gRPC IngestionService for Part 1.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/camerahealth"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/cameraoptics"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/processor"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/videohub"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/zoneconfig"

	// Generated proto stubs
	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
	part1videoservice "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
)

// GRPCServer wraps a grpc.Server and the IngestionService implementation.
type GRPCServer struct {
	server    *grpc.Server
	processor *processor.Processor
	videoHub  *videohub.Hub
	health    *camerahealth.Store
	// optics holds the zoom and focus Part 3 wants and the cameras report
	// (T1-21, AD-18).
	optics *cameraoptics.Store
	logger *zap.Logger
	port   string
	// stopping is closed when the server stops, which ends the camera
	// health and optics streams so that the graceful stop does not wait for
	// them.
	stopping chan struct{}
	stopOnce sync.Once

	ingestionv1.UnimplementedIngestionServiceServer
}

// part1VideoServer implements part1videoservice.Part1VideoServiceServer for Video Service.
type part1VideoServer struct {
	hub    *videohub.Hub
	logger *zap.Logger

	part1videoservice.UnimplementedPart1VideoServiceServer
}

// part3LiveVideoServer implements part1_part3.VideoServiceServer for Part 3 live stream.
type part3LiveVideoServer struct {
	hub    *videohub.Hub
	logger *zap.Logger

	part1_part3.UnimplementedVideoServiceServer
}

// New creates and registers a GRPCServer. zones receives the zones and
// lines Part 3 sends through ZoneConfigService, and health the camera image
// health ingestion sends, which Part 3 subscribes to.
func New(
	port string,
	proc *processor.Processor,
	hub *videohub.Hub,
	zones *zoneconfig.Store,
	health *camerahealth.Store,
	logger *zap.Logger,
) *GRPCServer {
	if hub == nil {
		hub = videohub.New(0)
	}
	if health == nil {
		health = camerahealth.New(camerahealth.DefaultStaleAfter)
	}
	grpcServer := grpc.NewServer()
	s := &GRPCServer{
		server:    grpcServer,
		processor: proc,
		videoHub:  hub,
		health:    health,
		optics:    cameraoptics.New(cameraoptics.DefaultStaleAfter),
		logger:    logger,
		port:      port,
		stopping:  make(chan struct{}),
	}
	ingestionv1.RegisterIngestionServiceServer(grpcServer, s)
	part1_part3.RegisterVideoServiceServer(grpcServer, &part3LiveVideoServer{hub: hub, logger: logger})
	part1_part3.RegisterZoneConfigServiceServer(grpcServer, &zoneConfigServer{store: zones, logger: logger})
	part1_part3.RegisterCameraHealthServiceServer(grpcServer, &cameraHealthServer{
		store: health, stopping: s.stopping, logger: logger,
	})
	part1_part3.RegisterCameraOpticsServiceServer(grpcServer, &cameraOpticsServer{
		store: s.optics, stopping: s.stopping, logger: logger,
	})
	part1videoservice.RegisterPart1VideoServiceServer(grpcServer, &part1VideoServer{hub: hub, logger: logger})
	reflection.Register(grpcServer)
	return s
}

// Hub returns the underlying videohub.Hub instance.
func (s *GRPCServer) Hub() *videohub.Hub {
	return s.videoHub
}

// Start begins listening and serving. Blocks until the server stops.
func (s *GRPCServer) Start() error {
	addr := fmt.Sprintf(":%s", s.port)
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", addr, err)
	}
	return s.Serve(lis)
}

// Serve begins serving gRPC on the given listener. Blocks until the server stops.
func (s *GRPCServer) Serve(lis net.Listener) error {
	s.logger.Info("gRPC server listening", zap.String("addr", lis.Addr().String()))
	return s.server.Serve(lis)
}

// Stop performs a graceful shutdown with a default timeout of 5 seconds.
func (s *GRPCServer) Stop() {
	s.StopWithTimeout(5 * time.Second)
}

// StopWithTimeout terminates active streaming subscriptions via videoHub.Close(),
// gracefully drains remaining RPCs, and falls back to a forced Stop if graceful drain exceeds timeout.
func (s *GRPCServer) StopWithTimeout(timeout time.Duration) {
	s.logger.Info("stopping gRPC server gracefully")
	if s.videoHub != nil {
		s.videoHub.Close()
	}
	if s.stopping != nil {
		s.stopOnce.Do(func() { close(s.stopping) })
	}

	stopped := make(chan struct{})
	go func() {
		s.server.GracefulStop()
		close(stopped)
	}()

	select {
	case <-stopped:
		s.logger.Info("gRPC server stopped gracefully")
	case <-time.After(timeout):
		s.logger.Warn("graceful shutdown timed out, forcing stop")
		s.server.Stop()
		<-stopped
	}
}

// SendTrackObservation implements IngestionService.
func (s *GRPCServer) SendTrackObservation(
	ctx context.Context,
	req *ingestionv1.TrackObservation,
) (*ingestionv1.TrackObservationResponse, error) {
	obs := protoToDomain(req)
	if err := s.processor.Handle(ctx, obs); err != nil {
		s.logger.Error("processor error", zap.Error(err))
		return &ingestionv1.TrackObservationResponse{
			Success: false,
			Message: err.Error(),
		}, nil
	}
	return &ingestionv1.TrackObservationResponse{Success: true, Message: "ok"}, nil
}

// StreamVideo handles client streaming of video chunks from edge ingestion.
func (s *GRPCServer) StreamVideo(stream ingestionv1.IngestionService_StreamVideoServer) error {
	var count int64
	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return stream.SendAndClose(&ingestionv1.StreamVideoResponse{
				Success:        true,
				Message:        "stream completed",
				ChunksReceived: count,
			})
		}
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return ctx.Err()
			}
			s.logger.Warn("error receiving video chunk", zap.Error(err))
			return err
		}

		s.videoHub.Publish(&part1videoservice.VideoChunk{
			CameraId:       chunk.CameraId,
			TimestampMs:    chunk.TimestampMs,
			Payload:        chunk.Payload,
			SequenceNumber: chunk.SequenceNumber,
			Codec:          chunk.Codec,
		})
		count++
	}
}

// SubscribeVideoStream implements part1videoservice.Part1VideoServiceServer for Video Service.
func (vs *part1VideoServer) SubscribeVideoStream(
	req *part1videoservice.VideoStreamRequest,
	stream part1videoservice.Part1VideoService_SubscribeVideoStreamServer,
) error {
	if req.CameraId == "" {
		return status.Error(codes.InvalidArgument, "camera_id is required")
	}

	ch, unsub := vs.hub.Subscribe(req.CameraId)
	defer unsub()

	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case chunk, ok := <-ch:
			if !ok {
				return nil
			}
			if err := stream.Send(chunk); err != nil {
				vs.logger.Debug("error sending video chunk to video-service subscriber", zap.Error(err))
				return err
			}
		}
	}
}

// SubscribeVideoStream implements part1_part3.VideoServiceServer for Part 3 live stream.
func (vs *part3LiveVideoServer) SubscribeVideoStream(
	req *part1_part3.VideoStreamRequest,
	stream part1_part3.VideoService_SubscribeVideoStreamServer,
) error {
	if req.CameraId == "" {
		return status.Error(codes.InvalidArgument, "camera_id is required")
	}

	ch, unsub := vs.hub.Subscribe(req.CameraId)
	defer unsub()

	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case chunk, ok := <-ch:
			if !ok {
				return nil
			}
			out := &part1_part3.VideoChunk{
				CameraId:       chunk.CameraId,
				TimestampMs:    chunk.TimestampMs,
				Payload:        chunk.Payload,
				SequenceNumber: chunk.SequenceNumber,
				Codec:          chunk.Codec,
			}
			if err := stream.Send(out); err != nil {
				vs.logger.Debug("error sending video chunk to part3 live subscriber", zap.Error(err))
				return err
			}
		}
	}
}

func protoToDomain(req *ingestionv1.TrackObservation) domain.TrackObservation {
	dets := make([]domain.Detection, 0, len(req.Detections))
	for _, d := range req.Detections {
		dets = append(dets, domain.Detection{
			ObjectTrackID:     d.ObjectTrackId,
			ClassType:         d.ClassType,
			ClassScore:        d.ClassScore,
			BoundingBoxTop:    d.BoundingBoxTop,
			BoundingBoxBottom: d.BoundingBoxBottom,
			BoundingBoxLeft:   d.BoundingBoxLeft,
			BoundingBoxRight:  d.BoundingBoxRight,
			CarriesBag:        d.CarriesBag,
		})
	}

	events := make([]domain.TrackEvent, 0, len(req.TrackEvents))
	for _, e := range req.TrackEvents {
		events = append(events, domain.TrackEvent{
			ObjectTrackID: e.ObjectTrackId,
			EventType:     e.EventType,
		})
	}

	return domain.TrackObservation{
		CameraID:    req.CameraId,
		ChannelID:   req.ChannelId,
		Timestamp:   req.Timestamp,
		Detections:  dets,
		TrackEvents: events,
	}
}
