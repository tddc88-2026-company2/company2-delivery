// Part 2 — InfluxDB reader, baseline computation, PostgreSQL writer.
//
// Runs a processing loop on a configurable interval. Exposes HTTP endpoints for
// liveness (/health) and readiness (/ready, whether processing cycles succeed).
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/config"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/health"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/processor"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		os.Exit(1)
	}
	logConfig := zap.NewProductionConfig()
	if cfg.ProcessingReceipts {
		// Every evaluation group is evidence; sampling must not drop receipts.
		logConfig.Sampling = nil
	}
	logger, err := logConfig.Build()
	if err != nil {
		panic("failed to init logger: " + err.Error())
	}
	defer logger.Sync() //nolint:errcheck

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// --- Repositories ---
	influxReader := repository.NewInfluxDBReader(
		cfg.InfluxDBURL, cfg.InfluxDBToken, cfg.InfluxDBOrg, cfg.InfluxDBBucket, logger,
	)
	defer influxReader.Close()
	// One process reads every camera's data; rows keep their camera_id tag.
	// Untagged rows (replay, older senders) count as CAMERA_ID's when included.
	influxReader.SetUntaggedCamera(cfg.CameraID, cfg.IncludeUntagged)

	pgWriter, err := repository.NewPostgresRepository(ctx, cfg.DatabaseURL, logger)
	if err != nil {
		logger.Fatal("postgres init failed", zap.Error(err))
	}
	defer pgWriter.Close()
	pgWriter.SetBaselineMaxAge(cfg.BaselineMaxAge)
	// A camera Part 2 registers itself gets Part 2's timezone.
	pgWriter.SetCameraTimezone(cfg.Timezone)

	// --- Processor ---
	proc := processor.New(influxReader, pgWriter, cfg.CameraID, cfg.Timezone, cfg.BufferMinutes, cfg.TrainingMonths, cfg.DemoBaselineStubs, logger)
	proc.SetHandoverMatching(cfg.HandoverMaxDistance, cfg.HandoverWindow)
	proc.SetTailgating(cfg.TailgatingWindow, cfg.TailgatingProximityWindow)
	proc.SetOperatingHours(cfg.OperatingOpen, cfg.OperatingClose)
	proc.SetDirectionDominance(cfg.DirectionMinResultantLength)

	proc.SetProcessingReceipts(cfg.ProcessingReceipts)
	proc.SetEventLookback(cfg.EventLookback)
	logger.Info("events are evaluated only within the event lookback; an event that reaches InfluxDB later is skipped",
		zap.Duration("event_lookback", proc.EventLookback()), zap.String("setting", "EVENT_LOOKBACK"))
	proc.SetUntaggedObservations(cfg.IncludeUntagged)

	// --- Health server ---
	status := health.NewStatus(health.ReadyLimit(cfg.ProcessingInterval), time.Now)
	mux := http.NewServeMux()
	mux.Handle("/health", health.Handler())
	mux.Handle("/ready", health.ReadyHandler(status))
	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%s", cfg.HTTPPort),
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() {
		logger.Info("HTTP health server listening", zap.String("port", cfg.HTTPPort))
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("health server error", zap.Error(err))
		}
	}()

	// --- Processing loop ---
	ticker := time.NewTicker(cfg.ProcessingInterval)
	defer ticker.Stop()

	logger.Info("Part 2 started", zap.Duration("interval", cfg.ProcessingInterval))

	runCycle := func() error {
		started := time.Now()
		err := proc.Run(ctx)
		logCycleDuration(logger, time.Since(started), cfg.ProcessingInterval)
		status.Record(err)
		return err
	}

	// Run once immediately on startup
	if err := runCycle(); err != nil {
		logger.Warn("initial processing run failed", zap.Error(err))
	}

	for {
		select {
		case <-ticker.C:
			if err := runCycle(); err != nil {
				logger.Error("processing run failed", zap.Error(err))
			}
		case <-ctx.Done():
			logger.Info("shutdown signal received")
			shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = httpServer.Shutdown(shutCtx)
			return
		}
	}
}

// logCycleDuration logs how long a processing cycle took. A cycle longer than
// the interval also logs a warning: the ticker then starts the next cycle at
// once, so cycles run back to back and PROCESSING_INTERVAL should be raised.
func logCycleDuration(logger *zap.Logger, duration, interval time.Duration) {
	logger.Info("processor run finished", zap.Duration("duration", duration))
	if duration > interval {
		logger.Warn("processor run exceeded PROCESSING_INTERVAL",
			zap.Duration("duration", duration), zap.Duration("interval", interval))
	}
}
