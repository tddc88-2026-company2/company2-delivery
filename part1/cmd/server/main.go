// Part 1 — gRPC server main entry point.
//
// Reads configuration, wires up the dependency graph, starts the gRPC server,
// and handles graceful shutdown on SIGTERM/SIGINT.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/camerahealth"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/config"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/processor"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/repository"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/server"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/videohub"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/zoneconfig"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/zonesync"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

func main() {
	logger, err := zap.NewProduction()
	if err != nil {
		panic("failed to init logger: " + err.Error())
	}
	defer logger.Sync() //nolint:errcheck

	cfg, err := config.Load()
	if err != nil {
		logger.Fatal("invalid configuration", zap.Error(err))
	}
	for _, warning := range cfg.Warnings {
		logger.Warn(warning)
	}

	logger.Info("starting Part 1 gRPC server",
		zap.String("grpc_port", cfg.GRPCPort),
		zap.String("part3_grpc_addr", cfg.Part3GRPCAddr),
		zap.String("influxdb_url", cfg.InfluxDBURL),
		zap.String("influxdb_org", cfg.InfluxDBOrg),
		zap.String("influxdb_bucket", cfg.InfluxDBBucket),
	)

	repo := repository.NewInfluxDBRepository(
		cfg.InfluxDBURL,
		cfg.InfluxDBToken,
		cfg.InfluxDBOrg,
		cfg.InfluxDBBucket,
		cfg.PositionSampleHz,
		logger,
	)
	defer repo.Close()

	proc := processor.New(repo, logger, processor.MotionConfig{
		StartMinSpeed:         cfg.MotionStartMinSpeed,
		StartDuration:         cfg.MotionStartDuration,
		StopMaxSpeed:          cfg.MotionStopMaxSpeed,
		StopDuration:          cfg.MotionStopDuration,
		SpeedUpThreshold:      cfg.SpeedUpThreshold,
		BrakingThreshold:      cfg.BrakingThreshold,
		AccelerationWindow:    cfg.AccelerationWindow,
		DirectionThresholdDeg: cfg.DirectionThresholdDeg,
		MinDirectionSpeed:     cfg.MinDirectionSpeed,
		Window:                cfg.MotionWindow,
		VelocityThreshold:     cfg.VelocityThreshold,
		VelocityEndDuration:   cfg.VelocityEndDuration,
		MicroEventClasses:     cfg.MicroEventClasses,
		ProximityDistance:     cfg.ProximityDistance,
		ProximityClasses:      cfg.ProximityClasses,
		PostureRatioThreshold: cfg.PostureRatioThreshold,
		PostureWindow:         cfg.PostureWindow,
		LostTrackTimeout:      cfg.LostTrackTimeout,
	})
	// Part 3 fills the zones and lines over gRPC. Until it has, there are none.
	zones := zoneconfig.New()
	proc.SetZoneSource(zones)
	proc.SetLineSource(zones)
	videoHub := videohub.NewWithConfig(videohub.Config{
		Logger: logger,
	})
	// Image health per camera, from ingestion, passed on to Part 3.
	health := camerahealth.New(camerahealth.DefaultStaleAfter)
	grpcServer := server.New(cfg.GRPCPort, proc, videoHub, zones, health, logger)

	// Handle OS signals for graceful shutdown
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Checked every second, so a camera turns unavailable 30 to 31 seconds
	// after its last state.
	go health.Run(ctx, time.Second)
	// Actual camera optics not reported for 30 seconds are unavailable (T1-21).
	go grpcServer.Optics().Run(ctx, time.Second)
	// The tracks of a camera channel that has sent nothing for 30 seconds
	// are ended, and its zone counts lowered, without waiting for it.
	go proc.RunSilentChannels(ctx, processor.SilentChannelInterval)

	go func() {
		<-ctx.Done()
		logger.Info("shutdown signal received")
		grpcServer.Stop()
	}()

	// Ask Part 3 for the zones. The client connects on its first call, so
	// Part 1 starts also when Part 3 is down.
	part3Conn, err := grpc.NewClient(cfg.Part3GRPCAddr,
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		logger.Fatal("invalid PART3_GRPC_ADDR", zap.String("addr", cfg.Part3GRPCAddr), zap.Error(err))
	}
	defer part3Conn.Close() //nolint:errcheck
	go zonesync.Run(ctx, part1_part3.NewZoneConfigProviderClient(part3Conn),
		zones, zonesync.RetryInterval, logger)

	if err := grpcServer.Start(); err != nil {
		logger.Error("gRPC server stopped", zap.Error(err))
		os.Exit(1)
	}
}
