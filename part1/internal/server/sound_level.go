package server

import (
	"context"
	"errors"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/processor"
	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
)

// SendSoundLevel implements IngestionService: ingestion sends one finished
// sound of a camera, which becomes an unusual_sound_level event.
func (s *GRPCServer) SendSoundLevel(
	ctx context.Context,
	req *ingestionv1.SoundLevel,
) (*ingestionv1.SoundLevelResponse, error) {
	sound := domain.SoundLevel{
		CameraID:         req.GetCameraId(),
		AudioSource:      req.GetAudioSource(),
		StartedAt:        req.GetStartedAt(),
		DurationSeconds:  req.GetDurationSeconds(),
		ReachedMaxLength: req.GetReachedMaxLength(),
	}
	if req.MaxLevelDba != nil {
		level := req.GetMaxLevelDba()
		sound.MaxLevelDBA = &level
	}
	err := s.processor.HandleSoundLevel(ctx, sound)
	if errors.Is(err, processor.ErrInvalidSoundLevel) {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err != nil {
		s.logger.Error("sound level error", zap.Error(err))
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &ingestionv1.SoundLevelResponse{Success: true, Message: "ok"}, nil
}
