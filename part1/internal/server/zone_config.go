package server

import (
	"context"
	"errors"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/zoneconfig"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

// zoneConfigServer implements part1_part3.ZoneConfigServiceServer, which
// Part 3 calls when it starts and every time a zone or line changes.
type zoneConfigServer struct {
	store  *zoneconfig.Store
	logger *zap.Logger

	part1_part3.UnimplementedZoneConfigServiceServer
}

// ReplaceZoneConfig replaces all zones and lines Part 1 holds. An invalid
// zone or line gives INVALID_ARGUMENT, naming it, and Part 1 keeps the zones
// it had. Frames processed after the call returns use the new zones.
func (zs *zoneConfigServer) ReplaceZoneConfig(
	_ context.Context,
	req *part1_part3.ZoneConfig,
) (*part1_part3.ReplaceZoneConfigResponse, error) {
	cfg, version, err := zs.replace(req)
	if errors.Is(err, zoneconfig.ErrInvalidConfig) {
		zs.logger.Warn("rejected invalid zone config",
			zap.Int64("version", req.GetVersion()), zap.Error(err))
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	zs.logReplaced(cfg, version)
	return &part1_part3.ReplaceZoneConfigResponse{AppliedVersion: version}, nil
}

// replace converts req and hands it to the store, returning the converted
// Config and the version the store holds afterwards.
func (zs *zoneConfigServer) replace(req *part1_part3.ZoneConfig) (zoneconfig.Config, int64, error) {
	cfg, err := zoneconfig.FromProto(req)
	if err != nil {
		return cfg, 0, err
	}
	version, err := zs.store.Replace(cfg)
	return cfg, version, err
}

func (zs *zoneConfigServer) logReplaced(cfg zoneconfig.Config, held int64) {
	if held != cfg.Version {
		zs.logger.Info("ignored zone config older than the one held",
			zap.Int64("version", cfg.Version), zap.Int64("held_version", held))
		return
	}
	zs.logger.Info("zone config replaced",
		zap.Int64("version", held),
		zap.Int("zones", len(cfg.Zones)),
		zap.Int("lines", len(cfg.Lines)))
}
