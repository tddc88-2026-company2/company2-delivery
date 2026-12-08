// Package config loads Part 1 configuration from environment variables.
package config

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all runtime configuration for Part 1.
type Config struct {
	GRPCPort string
	// Part3GRPCAddr is where Part 1 calls GetZoneConfig on Part 3 when it
	// starts.
	Part3GRPCAddr  string
	InfluxDBURL    string
	InfluxDBToken  string
	InfluxDBOrg    string
	InfluxDBBucket string

	// MotionStartMinSpeed is v_min: the image speed, in normalised units
	// per second, above which a track counts as moving.
	MotionStartMinSpeed float64
	// MotionStartDuration is how long the speed must stay above
	// MotionStartMinSpeed before motion_start is emitted.
	MotionStartDuration time.Duration
	// MotionStopMaxSpeed is the speed below which a moving track counts as
	// stopped (v_near_zero in T1-08), in normalised image units per
	// second. It defaults to MotionStartMinSpeed and is never above it.
	MotionStopMaxSpeed float64
	// MotionStopDuration is how long the speed must stay below
	// MotionStopMaxSpeed before motion_stop is emitted.
	MotionStopDuration time.Duration
	// SpeedUpThreshold is the Δspeed/Δt of the feet point, in
	// normalised image units per second squared, above which speeding up
	// emits acceleration_of_object.
	SpeedUpThreshold float64
	// BrakingThreshold is the |Δspeed|/Δt of the box centre, in the same
	// units, above which braking emits acceleration_of_object.
	BrakingThreshold float64
	// AccelerationWindow is the length of each of the two windows that
	// speeding up is measured over.
	AccelerationWindow time.Duration
	// DirectionThresholdDeg is the angle between two consecutive velocity
	// vectors above which sharp_turn is emitted.
	DirectionThresholdDeg float64
	// MinDirectionSpeed is the speed both velocity vectors must reach
	// before a direction change is measured.
	MinDirectionSpeed float64
	// MotionWindow is the length of each of the two sliding velocity windows.
	MotionWindow time.Duration
	// VelocityThreshold is the speed over the latest MotionWindow, in
	// normalised image units per second, at or above which a velocity episode
	// starts. velocity_of_object reports the episode's top speed.
	VelocityThreshold float64
	// VelocityEndDuration is how long the speed must stay below
	// VelocityThreshold before the episode ends.
	VelocityEndDuration time.Duration
	// MicroEventClasses lists the object classes, in lower case, that may
	// emit micro events such as acceleration_of_object.
	MicroEventClasses map[string]bool
	// ProximityDistance is D_prox: the distance between two tracks' centres
	// below which they are near each other, in normalised image units.
	ProximityDistance float64
	// ProximityClasses lists the object classes, in lower case, that are
	// compared for near_other_track.
	ProximityClasses map[string]bool
	// PostureRatioThreshold is the change in a human's bounding-box aspect
	// ratio, height divided by width in normalised image units, above which
	// posture_change is emitted.
	PostureRatioThreshold float64
	// PostureWindow is the time within which the aspect ratio must change
	// by more than PostureRatioThreshold.
	PostureWindow time.Duration
	// PositionSampleHz is how many bounding boxes per second per track are
	// stored as track_positions, for the markings in an anomaly's video. 0
	// stores none.
	PositionSampleHz float64
	// Warnings are settings that are set but no longer read, for the caller
	// to log at startup.
	Warnings []string
	// LostTrackTimeout is how long a track can go without a detection, in
	// camera time, before it is lost and ends.
	LostTrackTimeout time.Duration
}

// Load reads configuration from environment variables.
// Returns an error if any required variable is missing.
func Load() (*Config, error) {
	cfg := &Config{
		GRPCPort:       getEnvOrDefault("GRPC_PORT", "50051"),
		Part3GRPCAddr:  getEnvOrDefault("PART3_GRPC_ADDR", "part3:50052"),
		InfluxDBURL:    os.Getenv("INFLUXDB_URL"),
		InfluxDBToken:  os.Getenv("INFLUXDB_TOKEN"),
		InfluxDBOrg:    os.Getenv("INFLUXDB_ORG"),
		InfluxDBBucket: os.Getenv("INFLUXDB_BUCKET"),
	}

	if cfg.InfluxDBURL == "" {
		return nil, fmt.Errorf("INFLUXDB_URL is required")
	}
	if cfg.InfluxDBToken == "" {
		return nil, fmt.Errorf("INFLUXDB_TOKEN is required")
	}
	if cfg.InfluxDBOrg == "" {
		return nil, fmt.Errorf("INFLUXDB_ORG is required")
	}
	if cfg.InfluxDBBucket == "" {
		return nil, fmt.Errorf("INFLUXDB_BUCKET is required")
	}

	if err := loadMotion(cfg); err != nil {
		return nil, err
	}
	if err := loadProximity(cfg); err != nil {
		return nil, err
	}
	if err := loadPosture(cfg); err != nil {
		return nil, err
	}
	hz, err := parseNonNegativeFloat("POSITION_SAMPLE_HZ", "5")
	if err != nil {
		return nil, err
	}
	cfg.PositionSampleHz = hz

	lostMs, err := parseNonNegativeInt("LOST_TRACK_TIMEOUT_MS", "5000")
	if err != nil {
		return nil, err
	}
	// At 0 every track would end at its next frame. A lost track must end
	// before bag_left takes it as gone, after 10 s (bagLeftExitTimeout).
	if lostMs == 0 || lostMs >= 10000 {
		return nil, fmt.Errorf("LOST_TRACK_TIMEOUT_MS must be above 0 and below 10000, got %d", lostMs)
	}
	cfg.LostTrackTimeout = time.Duration(lostMs) * time.Millisecond

	return cfg, nil
}

// loadMotion reads the thresholds for the motion micro events into cfg.
func loadMotion(cfg *Config) error {
	if err := loadMotionStartStop(cfg); err != nil {
		return err
	}
	if err := loadMotionWindow(cfg); err != nil {
		return err
	}
	if err := loadAcceleration(cfg); err != nil {
		return err
	}
	if err := loadVelocity(cfg); err != nil {
		return err
	}
	classes, err := parseClassList(
		"MICRO_EVENT_CLASSES",
		getEnvOrDefault("MICRO_EVENT_CLASSES", "Human,Car,Bus,Truck,Bike,VehicleOther"),
	)
	if err != nil {
		return err
	}
	cfg.MicroEventClasses = classes
	return nil
}

// loadMotionStartStop reads the speeds and durations of motion_start and
// motion_stop into cfg.
func loadMotionStartStop(cfg *Config) error {
	startSpeed, err := parseNonNegativeFloat("MOTION_START_MIN_SPEED", "0.05")
	if err != nil {
		return err
	}
	startMs, err := parseNonNegativeInt("MOTION_START_DURATION_MS", "500")
	if err != nil {
		return err
	}
	// The stop speed follows the start speed unless it is set, so that
	// changing only the start speed keeps the configuration valid
	stopSpeed := startSpeed
	if os.Getenv("MOTION_STOP_MAX_SPEED") != "" {
		stopSpeed, err = parseNonNegativeFloat("MOTION_STOP_MAX_SPEED", "")
		if err != nil {
			return err
		}
	}
	if stopSpeed > startSpeed {
		return fmt.Errorf("MOTION_STOP_MAX_SPEED (%v) must not be above MOTION_START_MIN_SPEED (%v)", stopSpeed, startSpeed)
	}
	// A speed is never below 0, so a stop speed of 0 would mean that no
	// track ever stops or is ever seen still
	if stopSpeed <= 0 {
		return fmt.Errorf("MOTION_STOP_MAX_SPEED must be above 0, got %v (it follows MOTION_START_MIN_SPEED when not set)", stopSpeed)
	}
	stopMs, err := parseNonNegativeInt("MOTION_STOP_DURATION_MS", "500")
	if err != nil {
		return err
	}

	cfg.MotionStartMinSpeed = startSpeed
	cfg.MotionStartDuration = time.Duration(startMs) * time.Millisecond
	cfg.MotionStopMaxSpeed = stopSpeed
	cfg.MotionStopDuration = time.Duration(stopMs) * time.Millisecond
	return nil
}

// loadAcceleration reads the thresholds of speeding up and braking and the
// speeding-up window of acceleration_of_object into cfg.
func loadAcceleration(cfg *Config) error {
	// ACCELERATION_THRESHOLD once limited both signs on the old scale;
	// read as the new speed-up limit, 0.21 would block real dashes.
	if os.Getenv("ACCELERATION_THRESHOLD") != "" {
		cfg.Warnings = append(cfg.Warnings, "ACCELERATION_THRESHOLD is no longer read and is ignored: "+
			"set SPEED_UP_THRESHOLD for speeding up and BRAKING_THRESHOLD for braking")
	}
	accel, err := parseNonNegativeFloat("SPEED_UP_THRESHOLD", "0.131")
	if err != nil {
		return err
	}
	if accel <= 0 {
		return fmt.Errorf("SPEED_UP_THRESHOLD must be above 0, got %v", accel)
	}
	braking, err := parseNonNegativeFloat("BRAKING_THRESHOLD", "0.21")
	if err != nil {
		return err
	}
	if braking <= 0 {
		return fmt.Errorf("BRAKING_THRESHOLD must be above 0, got %v", braking)
	}
	windowMs, err := parseNonNegativeInt("ACCELERATION_WINDOW_MS", "1500")
	if err != nil {
		return err
	}
	if windowMs == 0 {
		return fmt.Errorf("ACCELERATION_WINDOW_MS must be positive")
	}
	cfg.SpeedUpThreshold = accel
	cfg.BrakingThreshold = braking
	cfg.AccelerationWindow = time.Duration(windowMs) * time.Millisecond
	return nil
}

// loadMotionWindow reads the sliding window and the threshold of sharp_turn
// into cfg.
func loadMotionWindow(cfg *Config) error {
	angle, err := parseNonNegativeFloat("DIRECTION_THRESHOLD_DEG", "15")
	if err != nil {
		return err
	}
	if angle <= 0 || angle > 180 {
		return fmt.Errorf("DIRECTION_THRESHOLD_DEG must be above 0 and at most 180, got %v", angle)
	}
	minSpeed, err := parseNonNegativeFloat("MIN_DIRECTION_SPEED", "0.05")
	if err != nil {
		return err
	}
	// Every speed is at least 0, so 0 would measure the direction of a
	// standing track and its position jitter would give sharp_turn
	if minSpeed <= 0 {
		return fmt.Errorf("MIN_DIRECTION_SPEED must be above 0, got %v", minSpeed)
	}

	windowMs, err := parseNonNegativeInt(
		"MOTION_WINDOW_MS", "500",
	)
	if err != nil {
		return err
	}
	if windowMs == 0 {
		return fmt.Errorf("MOTION_WINDOW_MS must be positive")
	}

	cfg.DirectionThresholdDeg = angle
	cfg.MinDirectionSpeed = minSpeed
	cfg.MotionWindow = time.Duration(windowMs) * time.Millisecond
	return nil
}

// loadVelocity reads the threshold and end duration of velocity episodes
// into cfg
func loadVelocity(cfg *Config) error {
	velocity, err := parseNonNegativeFloat("VELOCITY_THRESHOLD", "0.2")
	if err != nil {
		return err
	}
	// A speed is never below 0, so 0 would put every moving track in an
	// episode that never ends
	if velocity <= 0 {
		return fmt.Errorf("VELOCITY_THRESHOLD must be above 0, got %v", velocity)
	}
	endMs, err := parseNonNegativeInt("VELOCITY_END_DURATION_MS", "500")
	if err != nil {
		return err
	}
	cfg.VelocityThreshold = velocity
	cfg.VelocityEndDuration = time.Duration(endMs) * time.Millisecond
	return nil
}

// loadProximity reads D_prox for near_other_track into cfg
func loadProximity(cfg *Config) error {
	distance, err := parseNonNegativeFloat("PROXIMITY_DISTANCE", "0.05")
	if err != nil {
		return err
	}
	// A distance is never below 0, so 0 would mean that no pair is ever near
	if distance <= 0 {
		return fmt.Errorf("PROXIMITY_DISTANCE must be above 0, got %v", distance)
	}
	classes, err := parseClassList("PROXIMITY_CLASSES",
		getEnvOrDefault("PROXIMITY_CLASSES", "Human,Car,Bus,Truck,Bike,Vehicle,VehicleOther"))
	if err != nil {
		return err
	}
	cfg.ProximityClasses = classes
	cfg.ProximityDistance = distance
	return nil
}

// loadPosture reads the aspect-ratio threshold and time window of
// posture_change into cfg
func loadPosture(cfg *Config) error {
	threshold, err := parseNonNegativeFloat("POSTURE_RATIO_THRESHOLD", "1.0")
	if err != nil {
		return err
	}
	// At 0 every frame-to-frame jitter in the box would be a posture change
	if threshold <= 0 {
		return fmt.Errorf("POSTURE_RATIO_THRESHOLD must be above 0, got %v", threshold)
	}
	windowMs, err := parseNonNegativeInt("POSTURE_WINDOW_MS", "1000")
	if err != nil {
		return err
	}
	// No two frames are within a window of 0, so no change would ever count
	if windowMs == 0 {
		return fmt.Errorf("POSTURE_WINDOW_MS must be positive")
	}
	cfg.PostureRatioThreshold = threshold
	cfg.PostureWindow = time.Duration(windowMs) * time.Millisecond
	return nil
}

func getEnvOrDefault(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

func parseNonNegativeFloat(key, defaultVal string) (float64, error) {
	raw := getEnvOrDefault(key, defaultVal)
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%s must be a non-negative number, got %q", key, raw)
	}
	return v, nil
}

func parseNonNegativeInt(key, defaultVal string) (int, error) {
	raw := getEnvOrDefault(key, defaultVal)
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer, got %q", key, raw)
	}
	return v, nil
}

// parseClassList turns "Human, Car" into {"human": true, "car": true}.
func parseClassList(key, raw string) (map[string]bool, error) {
	classes := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(part))
		if name != "" {
			classes[name] = true
		}
	}
	if len(classes) == 0 {
		return nil, fmt.Errorf("%s must list at least one class, got %q", key, raw)
	}
	return classes, nil
}
