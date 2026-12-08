package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	part3pb "gitlab.liu.se/tddc88-2026/company2/proto/part3-video_service"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/buffer"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/clipper"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const streamChunkSize = 64 * 1024

// Server implements Part3VideoService for metadata lookup and byte-range streaming of on-demand MP4 clips.
type Server struct {
	part3pb.UnimplementedPart3VideoServiceServer

	buffer         *buffer.Buffer
	clipper        *clipper.Clipper
	logger         *zap.Logger
	allowedCameras map[string]struct{}
}

// NewServer creates a new gRPC service Server.
func NewServer(
	buf *buffer.Buffer,
	clip *clipper.Clipper,
	logger *zap.Logger,
) *Server {
	return &Server{
		buffer:  buf,
		clipper: clip,
		logger:  logger,
	}
}

// WithAllowedCameras restricts accepted camera IDs to the configured set.
// An empty slice leaves all valid camera IDs permitted.
func (s *Server) WithAllowedCameras(cameras []string) *Server {
	if len(cameras) == 0 {
		s.allowedCameras = nil
		return s
	}
	allowed := make(map[string]struct{}, len(cameras))
	for _, cam := range cameras {
		if cam != "" {
			allowed[cam] = struct{}{}
		}
	}
	s.allowedCameras = allowed
	return s
}

// Register attaches the Part3VideoService implementation to the gRPC server.
func (s *Server) Register(srv *grpc.Server) {
	part3pb.RegisterPart3VideoServiceServer(srv, s)
}

// MaxClipDuration caps the maximum requested clip span to protect disk cache capacity.
const MaxClipDuration = 10 * time.Minute

// maxSegmentGap is the largest space between two retained segments that
// still counts as continuous video. Segments of one recording session
// touch, and a new session starts only after the buffer's reconnect gap
// (5 s by default), so a real gap is several seconds long.
const maxSegmentGap = time.Second

const rangeNotRetainedMessage = "requested clip range is not fully available in retained segments"

func segmentsCoverRange(segs []buffer.Segment, startMs, endMs int64) bool {
	if len(segs) == 0 {
		return false
	}
	return segs[0].StartTimeMs <= startMs && segs[len(segs)-1].EndTimeMs >= endMs
}

// recordingGap returns the first span between segs, sorted by start, that
// has no retained video and is longer than maxSegmentGap. FFmpeg joins the
// segments back to back, so a clip across it would leave that time out.
func recordingGap(segs []buffer.Segment) (gapStartMs, gapEndMs int64, found bool) {
	if len(segs) == 0 {
		return 0, 0, false
	}
	coveredUntil := segs[0].EndTimeMs
	for _, seg := range segs[1:] {
		if seg.StartTimeMs-coveredUntil > maxSegmentGap.Milliseconds() {
			return coveredUntil, seg.StartTimeMs, true
		}
		if seg.EndTimeMs > coveredUntil {
			coveredUntil = seg.EndTimeMs
		}
	}
	return 0, 0, false
}

// clipUnavailableReason returns why segs cannot give a complete clip of
// [startMs, endMs], or "" when they can. GetVideoClipInfo and
// StreamVideoClip both use it, so they always decide the same way.
func (s *Server) clipUnavailableReason(cameraID string, segs []buffer.Segment, startMs, endMs int64) string {
	if !segmentsCoverRange(segs, startMs, endMs) {
		return rangeNotRetainedMessage
	}
	gapStartMs, gapEndMs, found := recordingGap(segs)
	if !found {
		return ""
	}
	if s.logger != nil {
		s.logger.Info("Refused a video clip across a gap in the recording",
			zap.String("camera_id", cameraID),
			zap.Int64("start_ms", startMs),
			zap.Int64("end_ms", endMs),
			zap.Int64("gap_start_ms", gapStartMs),
			zap.Int64("gap_end_ms", gapEndMs))
	}
	return fmt.Sprintf("recording has a gap from %s to %s", formatClipTime(gapStartMs), formatClipTime(gapEndMs))
}

func formatClipTime(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

func (s *Server) validateClipRequest(cameraID string, startMs, endMs int64) error {
	if !buffer.IsSafeCameraID(cameraID) {
		return status.Error(codes.InvalidArgument, "invalid camera_id")
	}
	if len(s.allowedCameras) > 0 {
		if _, ok := s.allowedCameras[cameraID]; !ok {
			return status.Errorf(codes.NotFound, "camera %q is not configured", cameraID)
		}
	}
	if startMs <= 0 || endMs <= startMs {
		return status.Error(codes.InvalidArgument, "invalid time range: start_time_ms must be > 0 and < end_time_ms")
	}
	if endMs-startMs > MaxClipDuration.Milliseconds() {
		return status.Errorf(codes.InvalidArgument, "requested clip duration exceeds maximum of %s", MaxClipDuration)
	}
	return nil
}

// GetVideoClipInfo validates availability and prepares an on-demand MP4 clip for [start_time_ms, end_time_ms],
// returning exact file size and duration metadata for subsequent streaming or Range requests.
func (s *Server) GetVideoClipInfo(
	ctx context.Context,
	req *part3pb.GetVideoClipInfoRequest,
) (*part3pb.VideoClipInfoResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request cannot be nil")
	}
	if err := s.validateClipRequest(req.CameraId, req.StartTimeMs, req.EndTimeMs); err != nil {
		return nil, err
	}

	segs := s.buffer.GetSegmentsForRange(req.CameraId, req.StartTimeMs, req.EndTimeMs)
	if reason := s.clipUnavailableReason(req.CameraId, segs, req.StartTimeMs, req.EndTimeMs); reason != "" {
		return &part3pb.VideoClipInfoResponse{
			CameraId:  req.CameraId,
			Available: false,
			AnomalyId: req.AnomalyId,
			Message:   reason,
		}, nil
	}

	res, err := s.clipper.PrepareClip(ctx, req.CameraId, req.StartTimeMs, req.EndTimeMs, segs)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, status.FromContextError(err).Err()
		}
		if errors.Is(err, clipper.ErrNoVideoStream) {
			return &part3pb.VideoClipInfoResponse{
				CameraId:  req.CameraId,
				Available: false,
				AnomalyId: req.AnomalyId,
				Message:   "no video frames available for requested time range",
			}, nil
		}
		if s.logger != nil {
			s.logger.Warn("Failed to prepare requested video clip",
				zap.String("camera_id", req.CameraId),
				zap.Int64("start_ms", req.StartTimeMs),
				zap.Int64("end_ms", req.EndTimeMs),
				zap.Error(err))
		}
		return nil, status.Errorf(codes.Internal, "failed to prepare video clip: %v", err)
	}

	return &part3pb.VideoClipInfoResponse{
		CameraId:    req.CameraId,
		Available:   true,
		FileSize:    res.FileSize,
		DurationMs:  res.DurationMs,
		ContentType: "video/mp4",
		AnomalyId:   req.AnomalyId,
	}, nil
}

// StreamVideoClip streams the requested MP4 clip starting at OffsetBytes in 64 KB chunks.
func (s *Server) StreamVideoClip(
	req *part3pb.StreamVideoClipRequest,
	stream part3pb.Part3VideoService_StreamVideoClipServer,
) error {
	if req == nil {
		return status.Error(codes.InvalidArgument, "request cannot be nil")
	}
	if err := s.validateClipRequest(req.CameraId, req.StartTimeMs, req.EndTimeMs); err != nil {
		return err
	}
	if req.OffsetBytes < 0 {
		return status.Error(codes.InvalidArgument, "offset_bytes must be non-negative")
	}

	segs := s.buffer.GetSegmentsForRange(req.CameraId, req.StartTimeMs, req.EndTimeMs)
	if reason := s.clipUnavailableReason(req.CameraId, segs, req.StartTimeMs, req.EndTimeMs); reason != "" {
		return status.Error(codes.NotFound, reason)
	}

	ctx := stream.Context()
	res, err := s.clipper.PrepareClip(ctx, req.CameraId, req.StartTimeMs, req.EndTimeMs, segs)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return status.FromContextError(err).Err()
		}
		if errors.Is(err, clipper.ErrNoVideoStream) {
			return status.Error(codes.NotFound, "no video frames available for requested time range")
		}
		return status.Errorf(codes.Internal, "failed to prepare video clip: %v", err)
	}

	f, err := os.Open(res.FilePath)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to open prepared clip: %v", err)
	}
	defer func() { _ = f.Close() }()

	if req.OffsetBytes > res.FileSize {
		return status.Errorf(codes.OutOfRange, "offset_bytes %d exceeds clip file size %d", req.OffsetBytes, res.FileSize)
	}

	offset := req.OffsetBytes
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return status.Errorf(codes.Internal, "failed to seek clip: %v", err)
		}
	}

	if offset == res.FileSize {
		return stream.Send(&part3pb.VideoClipChunk{
			CameraId:  req.CameraId,
			Offset:    offset,
			IsLast:    true,
			AnomalyId: req.AnomalyId,
		})
	}

	chunkBuf := make([]byte, streamChunkSize)
	for {
		if err := ctx.Err(); err != nil {
			return status.FromContextError(err).Err()
		}

		n, readErr := f.Read(chunkBuf)
		if readErr != nil && readErr != io.EOF {
			return status.Errorf(codes.Internal, "failed to read clip: %v", readErr)
		}
		if n == 0 && readErr == io.EOF {
			return nil
		}

		isLast := readErr == io.EOF || offset+int64(n) >= res.FileSize
		payload := make([]byte, n)
		copy(payload, chunkBuf[:n])

		if err := stream.Send(&part3pb.VideoClipChunk{
			CameraId:  req.CameraId,
			Offset:    offset,
			Data:      payload,
			IsLast:    isLast,
			AnomalyId: req.AnomalyId,
		}); err != nil {
			return err
		}

		offset += int64(n)
		if isLast {
			return nil
		}
	}
}
