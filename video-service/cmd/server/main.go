package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/buffer"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/clipper"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/config"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/service"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/subscriber"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

func main() {
	cfg := config.Load()

	logger, err := zap.NewProduction()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to initialize logger: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = logger.Sync() }()

	logger.Info("Starting video-service",
		zap.Int("grpc_port", cfg.GRPCPort),
		zap.String("part1_addr", cfg.Part1GRPCAddr),
		zap.String("raw_dir", cfg.RawVideoDir),
		zap.Duration("raw_retention", cfg.RawRetentionDuration),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 1. Buffer for rolling 24h MPEG-TS (.ts) video storage via stream copy
	buf, err := buffer.New(cfg.RawVideoDir, cfg.SegmentDuration, cfg.RawRetentionDuration, logger,
		buffer.WithFFmpegPath(cfg.FFmpegPath))
	if err != nil {
		logger.Fatal("Failed to initialize video buffer", zap.Error(err))
	}
	defer func() { _ = buf.Close() }()

	buf.StartCleaner(ctx, cfg.CleanupInterval)

	// 2. On-demand MP4 clipper for Part 3 metadata & streaming
	clip, err := clipper.New(cfg.ClipCacheDir, cfg.ClipCacheTTL, cfg.FFmpegPath, logger)
	if err != nil {
		logger.Fatal("Failed to initialize video clipper", zap.Error(err))
	}
	defer func() { _ = clip.Close() }()

	clip.StartCleaner(ctx, cfg.CleanupInterval)

	// 3. Subscriber to stream video from Part 1
	if len(cfg.Cameras) == 0 {
		logger.Warn("CAMERAS is empty; video-service will not subscribe to or record any camera streams")
	}
	sub := subscriber.New(cfg.Part1GRPCAddr, buf, logger)
	if err := sub.Start(ctx, cfg.Cameras); err != nil {
		logger.Warn("Failed to establish initial Part 1 connection, subscriber will retry in background",
			zap.Error(err))
	}
	defer func() { _ = sub.Close() }()

	// 4. gRPC Server
	lis, err := net.Listen("tcp", fmt.Sprintf(":%d", cfg.GRPCPort))
	if err != nil {
		logger.Fatal("Failed to listen for gRPC", zap.Int("port", cfg.GRPCPort), zap.Error(err))
	}

	grpcServer := grpc.NewServer()
	srv := service.NewServer(buf, clip, logger).WithAllowedCameras(cfg.Cameras)
	srv.Register(grpcServer)
	reflection.Register(grpcServer)

	// Handle graceful shutdown
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		sig := <-sigCh
		logger.Info("Received shutdown signal, terminating gracefully", zap.String("signal", sig.String()))
		grpcServer.GracefulStop()
		cancel()
	}()

	logger.Info("gRPC server listening", zap.String("address", lis.Addr().String()))
	if err := grpcServer.Serve(lis); err != nil && err != grpc.ErrServerStopped {
		logger.Fatal("gRPC server encountered fatal error", zap.Error(err))
	}

	logger.Info("video-service exited successfully")
}
