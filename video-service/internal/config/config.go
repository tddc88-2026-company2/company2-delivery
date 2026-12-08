package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds the configuration for video-service.
type Config struct {
	GRPCPort             int
	Part1GRPCAddr        string
	RawVideoDir          string
	RawRetentionDuration time.Duration
	SegmentDuration      time.Duration
	CleanupInterval      time.Duration
	ClipCacheDir         string
	ClipCacheTTL         time.Duration
	Cameras              []string
	FFmpegPath           string
}

// Load reads configuration from environment variables with sensible defaults.
func Load() *Config {
	grpcPort := getEnvInt("GRPC_PORT", 50053)
	part1Addr := getEnvString("PART1_GRPC_ADDR", "localhost:50051")
	rawVideoDir := getEnvString("RAW_VIDEO_DIR", "./data/raw_video")
	retentionMinutes := getEnvPositiveInt("RAW_RETENTION_MINUTES", 1440)
	segmentSeconds := getEnvPositiveInt("SEGMENT_DURATION_SECONDS", 30)
	cleanupSeconds := getEnvPositiveInt("CLEANUP_INTERVAL_SECONDS", 60)
	clipCacheDir := getEnvString("CLIP_CACHE_DIR", filepath.Join(os.TempDir(), "video-service-cache"))
	clipCacheTTLMinutes := getEnvPositiveInt("CLIP_CACHE_TTL_MINUTES", 10)
	ffmpegPath := getEnvString("FFMPEG_PATH", "ffmpeg")

	var cameras []string
	if camStr := os.Getenv("CAMERAS"); camStr != "" {
		for _, c := range strings.Split(camStr, ",") {
			c = strings.TrimSpace(c)
			if c != "" {
				cameras = append(cameras, c)
			}
		}
	}

	return &Config{
		GRPCPort:             grpcPort,
		Part1GRPCAddr:        part1Addr,
		RawVideoDir:          rawVideoDir,
		RawRetentionDuration: time.Duration(retentionMinutes) * time.Minute,
		SegmentDuration:      time.Duration(segmentSeconds) * time.Second,
		CleanupInterval:      time.Duration(cleanupSeconds) * time.Second,
		ClipCacheDir:         clipCacheDir,
		ClipCacheTTL:         time.Duration(clipCacheTTLMinutes) * time.Minute,
		Cameras:              cameras,
		FFmpegPath:           ffmpegPath,
	}
}

func getEnvString(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if val := os.Getenv(key); val != "" {
		if i, err := strconv.Atoi(val); err == nil {
			return i
		}
	}
	return fallback
}

func getEnvPositiveInt(key string, fallback int) int {
	if val := getEnvInt(key, fallback); val > 0 {
		return val
	}
	return fallback
}
