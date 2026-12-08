package config

import (
	"os"
	"testing"
	"time"
)

func TestConfigLoadDefaults(t *testing.T) {
	os.Clearenv()
	cfg := Load()

	if cfg.GRPCPort != 50053 {
		t.Errorf("expected GRPCPort 50053, got %d", cfg.GRPCPort)
	}
	if cfg.Part1GRPCAddr != "localhost:50051" {
		t.Errorf("expected Part1GRPCAddr localhost:50051, got %s", cfg.Part1GRPCAddr)
	}
	if cfg.RawRetentionDuration != 24*time.Hour {
		t.Errorf("expected RawRetentionDuration 24h, got %v", cfg.RawRetentionDuration)
	}
	if cfg.SegmentDuration != 30*time.Second {
		t.Errorf("expected SegmentDuration 30s, got %v", cfg.SegmentDuration)
	}
	if cfg.ClipCacheTTL != 10*time.Minute {
		t.Errorf("expected ClipCacheTTL 10m, got %v", cfg.ClipCacheTTL)
	}
	if cfg.ClipCacheDir == "" {
		t.Errorf("expected non-empty ClipCacheDir")
	}
	if cfg.FFmpegPath != "ffmpeg" {
		t.Errorf("expected FFmpegPath ffmpeg, got %s", cfg.FFmpegPath)
	}
}

func TestConfigLoadCustom(t *testing.T) {
	t.Setenv("GRPC_PORT", "9090")
	t.Setenv("PART1_GRPC_ADDR", "part1:50051")
	t.Setenv("RAW_RETENTION_MINUTES", "15")
	t.Setenv("CAMERAS", "cam1, cam2,cam3")

	cfg := Load()
	if cfg.GRPCPort != 9090 {
		t.Errorf("expected GRPCPort 9090, got %d", cfg.GRPCPort)
	}
	if cfg.Part1GRPCAddr != "part1:50051" {
		t.Errorf("expected Part1GRPCAddr part1:50051, got %s", cfg.Part1GRPCAddr)
	}
	if cfg.RawRetentionDuration != 15*time.Minute {
		t.Errorf("expected RawRetentionDuration 15m, got %v", cfg.RawRetentionDuration)
	}
	if len(cfg.Cameras) != 3 || cfg.Cameras[0] != "cam1" || cfg.Cameras[1] != "cam2" || cfg.Cameras[2] != "cam3" {
		t.Errorf("expected cameras [cam1 cam2 cam3], got %v", cfg.Cameras)
	}
}

func TestConfigNonPositiveIntervalsFallBackToDefaults(t *testing.T) {
	t.Setenv("CLEANUP_INTERVAL_SECONDS", "0")
	t.Setenv("SEGMENT_DURATION_SECONDS", "-5")
	t.Setenv("RAW_RETENTION_MINUTES", "0")
	t.Setenv("CLIP_CACHE_TTL_MINUTES", "-1")

	cfg := Load()
	if cfg.CleanupInterval != 60*time.Second {
		t.Errorf("expected CleanupInterval fallback 60s, got %v", cfg.CleanupInterval)
	}
	if cfg.SegmentDuration != 30*time.Second {
		t.Errorf("expected SegmentDuration fallback 30s, got %v", cfg.SegmentDuration)
	}
	if cfg.RawRetentionDuration != 24*time.Hour {
		t.Errorf("expected RawRetentionDuration fallback 24h, got %v", cfg.RawRetentionDuration)
	}
	if cfg.ClipCacheTTL != 10*time.Minute {
		t.Errorf("expected ClipCacheTTL fallback 10m, got %v", cfg.ClipCacheTTL)
	}
}
