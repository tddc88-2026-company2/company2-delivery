// Package config loads Part 2 configuration from environment variables.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Config holds all runtime configuration for Part 2.
type Config struct {
	InfluxDBURL    string
	InfluxDBToken  string
	InfluxDBOrg    string
	InfluxDBBucket string
	DatabaseURL    string
	HTTPPort       string
	// CameraID is the camera of InfluxDB data without a camera_id tag. It is
	// processed every cycle; other cameras are found from their tagged data.
	CameraID string
	// IncludeUntagged also processes the Influx data without a camera_id
	// tag, from senders that predate it, as data of CameraID. With it off,
	// untagged data is ignored.
	IncludeUntagged   bool
	Timezone          string
	BufferMinutes     int16
	TrainingMonths    int
	DemoBaselineStubs bool
	BaselineMaxAge    time.Duration
	// HandoverMaxDistance and HandoverWindow decide when a bag_left and a
	// bag_picked_up by another person count as one bag handover (U2-11-01).
	HandoverMaxDistance float64
	HandoverWindow      time.Duration
	// Two crossings of a line with tailgating enabled less than
	// TailgatingWindow apart are tailgating when the tracks were reported near
	// each other within TailgatingProximityWindow of them (U2-09-01).
	TailgatingWindow          time.Duration
	TailgatingProximityWindow time.Duration
	ProcessingReceipts        bool
	// ProcessingInterval is the time between two processing cycles.
	ProcessingInterval time.Duration
	// EventLookback is how far before each cycle's time it evaluates events
	// (EVENT_LOOKBACK). An event that reaches InfluxDB later is never
	// evaluated.
	EventLookback time.Duration
	// OperatingOpen and OperatingClose are the normal operating hours in TIMEZONE, as
	// clock times after midnight (OPERATING_HOURS, default 08:00-17:00). A close
	// before the open crosses midnight. Time outside them is after hours, for the
	// whole camera and every zone alike (U2-12-01).
	OperatingOpen  time.Duration
	OperatingClose time.Duration
	// DirectionMinResultantLength is the direction-dominance guard of the
	// unusual direction rule (U2-10-08).
	DirectionMinResultantLength float64
}

// MinEventLookback and MaxEventLookback bound EVENT_LOOKBACK. A cycle
// reads, evaluates and writes every event of its lookback again, so a longer
// lookback costs InfluxDB reads, PostgreSQL writes and memory in every cycle.
// Each InfluxDB read must finish within the client's 20 s request timeout, or
// the whole cycle fails for every camera. At 10,000 events per hour from one
// camera, a local 24 h read took about 29 s and every cycle failed; 6 h took
// about 9 s. Read times also grow with the history in the bucket, so 6 h is
// not a guarantee.
const (
	MinEventLookback = time.Hour
	MaxEventLookback = 6 * time.Hour
)

// Load reads configuration from environment variables.
func Load() (*Config, error) {
	cfg := &Config{
		InfluxDBURL:    os.Getenv("INFLUXDB_URL"),
		InfluxDBToken:  os.Getenv("INFLUXDB_TOKEN"),
		InfluxDBOrg:    os.Getenv("INFLUXDB_ORG"),
		InfluxDBBucket: os.Getenv("INFLUXDB_BUCKET"),
		DatabaseURL:    os.Getenv("DATABASE_URL"),
		HTTPPort:       getEnvOrDefault("HTTP_PORT", "8001"),
		CameraID:       getEnvOrDefault("CAMERA_ID", "00000000-0000-0000-0000-0000000000c1"),
		Timezone:       getEnvOrDefault("TIMEZONE", "Europe/Stockholm"),
		BufferMinutes:  60,
	}
	months, err := strconv.Atoi(getEnvOrDefault("BASELINE_TRAINING_MONTHS", "4"))
	if err != nil || months < 1 || months > 4 {
		return nil, fmt.Errorf("BASELINE_TRAINING_MONTHS must be an integer from 1 to 4")
	}
	cfg.TrainingMonths = months
	stubs, err := strconv.ParseBool(getEnvOrDefault("DEMO_BASELINE_STUBS", "false"))
	if err != nil {
		return nil, fmt.Errorf("DEMO_BASELINE_STUBS must be a boolean")
	}
	cfg.DemoBaselineStubs = stubs
	receipts, err := strconv.ParseBool(getEnvOrDefault("PROCESSING_RECEIPTS", "false"))
	if err != nil {
		return nil, fmt.Errorf("PROCESSING_RECEIPTS must be a boolean")
	}
	cfg.ProcessingReceipts = receipts
	interval, err := time.ParseDuration(getEnvOrDefault("PROCESSING_INTERVAL", "1s"))
	// Each cycle reads at least the last hour (EVENT_LOOKBACK), so a longer
	// interval would leave data unread.
	if err != nil || interval < time.Second || interval > time.Hour {
		return nil, fmt.Errorf("PROCESSING_INTERVAL must be a duration from 1s to 1h, for example 1s")
	}
	cfg.ProcessingInterval = interval
	lookback, err := time.ParseDuration(getEnvOrDefault("EVENT_LOOKBACK", "1h"))
	if err != nil || lookback < MinEventLookback || lookback > MaxEventLookback {
		return nil, fmt.Errorf("EVENT_LOOKBACK must be a duration from %s to %s, for example 6h", MinEventLookback, MaxEventLookback)
	}
	cfg.EventLookback = lookback
	untagged, err := strconv.ParseBool(getEnvOrDefault("INCLUDE_UNTAGGED_OBSERVATIONS", "true"))
	if err != nil {
		return nil, fmt.Errorf("INCLUDE_UNTAGGED_OBSERVATIONS must be a boolean")
	}
	cfg.IncludeUntagged = untagged
	// PostgreSQL stores camera IDs as UUIDs, so a bad CAMERA_ID stops Part 2
	// at startup instead of failing every write later.
	camera, err := uuid.Parse(cfg.CameraID)
	if err != nil {
		return nil, fmt.Errorf("CAMERA_ID must be a UUID")
	}
	cfg.CameraID = camera.String()
	maxAgeDays, err := strconv.Atoi(getEnvOrDefault("BASELINE_MAX_AGE_DAYS", "14"))
	if err != nil || maxAgeDays < 1 || maxAgeDays > 14 {
		return nil, fmt.Errorf("BASELINE_MAX_AGE_DAYS must be an integer between 1 and 14")
	}
	cfg.BaselineMaxAge = time.Duration(maxAgeDays) * 24 * time.Hour
	distance, err := strconv.ParseFloat(getEnvOrDefault("BAG_HANDOVER_MAX_DISTANCE", "0.2"), 64)
	if err != nil || !(distance > 0 && distance <= 1) { // also rejects NaN, which every comparison fails
		return nil, fmt.Errorf("BAG_HANDOVER_MAX_DISTANCE must be a number above 0 and at most 1")
	}
	cfg.HandoverMaxDistance = distance
	windowSeconds, err := strconv.Atoi(getEnvOrDefault("BAG_HANDOVER_WINDOW_SECONDS", "20"))
	if err != nil || windowSeconds < 1 || windowSeconds > 60 {
		return nil, fmt.Errorf("BAG_HANDOVER_WINDOW_SECONDS must be an integer from 1 to 60")
	}
	cfg.HandoverWindow = time.Duration(windowSeconds) * time.Second
	tailgatingSeconds, err := strconv.Atoi(getEnvOrDefault("TAILGATING_WINDOW_SECONDS", "3"))
	if err != nil || tailgatingSeconds < 1 || tailgatingSeconds > 60 {
		return nil, fmt.Errorf("TAILGATING_WINDOW_SECONDS must be an integer from 1 to 60")
	}
	cfg.TailgatingWindow = time.Duration(tailgatingSeconds) * time.Second
	proximitySeconds, err := strconv.Atoi(getEnvOrDefault("TAILGATING_PROXIMITY_WINDOW_SECONDS", "5"))
	if err != nil || proximitySeconds < 1 || proximitySeconds > 60 {
		return nil, fmt.Errorf("TAILGATING_PROXIMITY_WINDOW_SECONDS must be an integer from 1 to 60")
	}
	cfg.TailgatingProximityWindow = time.Duration(proximitySeconds) * time.Second
	if cfg.OperatingOpen, cfg.OperatingClose, err = parseOperatingHours(getEnvOrDefault("OPERATING_HOURS", "08:00-17:00")); err != nil {
		return nil, err
	}
	dominance, err := strconv.ParseFloat(getEnvOrDefault("DIRECTION_MIN_RESULTANT_LENGTH", "0.2"), 64)
	if err != nil || !(dominance > 0 && dominance <= 1) { // also rejects NaN, which every comparison fails
		return nil, fmt.Errorf("DIRECTION_MIN_RESULTANT_LENGTH must be a number above 0 and at most 1")
	}
	cfg.DirectionMinResultantLength = dominance
	if _, err := time.LoadLocation(cfg.Timezone); err != nil {
		return nil, fmt.Errorf("invalid TIMEZONE: %w", err)
	}

	required := map[string]string{
		"INFLUXDB_URL":    cfg.InfluxDBURL,
		"INFLUXDB_TOKEN":  cfg.InfluxDBToken,
		"INFLUXDB_ORG":    cfg.InfluxDBOrg,
		"INFLUXDB_BUCKET": cfg.InfluxDBBucket,
		"DATABASE_URL":    cfg.DatabaseURL,
	}
	for k, v := range required {
		if v == "" {
			return nil, fmt.Errorf("%s is required", k)
		}
	}
	return cfg, nil
}

// parseOperatingHours reads OPERATING_HOURS, "HH:MM-HH:MM", into two clock times
// after midnight. Equal open and close times are rejected.
func parseOperatingHours(s string) (open, closeAt time.Duration, err error) {
	parts := strings.Split(s, "-")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("OPERATING_HOURS %q must be HH:MM-HH:MM", s)
	}
	var clocks [2]time.Duration
	for i, part := range parts {
		t, err := time.Parse("15:04", part)
		if err != nil || len(part) != 5 {
			return 0, 0, fmt.Errorf("OPERATING_HOURS %q must be HH:MM-HH:MM", s)
		}
		clocks[i] = time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute
	}
	if clocks[0] == clocks[1] {
		return 0, 0, fmt.Errorf("OPERATING_HOURS %q has the same open and close time", s)
	}
	return clocks[0], clocks[1], nil
}

func getEnvOrDefault(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}
