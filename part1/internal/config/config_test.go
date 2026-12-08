package config

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// setRequiredEnv sets the variables Load requires and clears the optional
// motion ones, so that a test only has to set what it is about and does not
// depend on the shell it runs in.
func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("INFLUXDB_URL", "http://influxdb:8086")
	t.Setenv("INFLUXDB_TOKEN", "token")
	t.Setenv("INFLUXDB_ORG", "org")
	t.Setenv("INFLUXDB_BUCKET", "bucket")
	for _, key := range []string{
		"MOTION_START_MIN_SPEED",
		"MOTION_START_DURATION_MS",
		"MOTION_STOP_MAX_SPEED",
		"MOTION_STOP_DURATION_MS",
		"SPEED_UP_THRESHOLD",
		"ACCELERATION_THRESHOLD",
		"BRAKING_THRESHOLD",
		"ACCELERATION_WINDOW_MS",
		"DIRECTION_THRESHOLD_DEG",
		"MIN_DIRECTION_SPEED",
		"MOTION_WINDOW_MS",
		"MICRO_EVENT_CLASSES",
		"PROXIMITY_DISTANCE",
		"PROXIMITY_CLASSES",
		"VELOCITY_THRESHOLD",
		"VELOCITY_END_DURATION_MS",
	} {
		t.Setenv(key, "")
	}
}

func TestU1_10_03_MotionConfigDefaults(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("MOTION_START_MIN_SPEED", "")
	t.Setenv("MOTION_START_DURATION_MS", "")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.MotionStartMinSpeed != 0.05 {
		t.Errorf("MotionStartMinSpeed = %v; want 0.05", cfg.MotionStartMinSpeed)
	}
	if cfg.MotionStartDuration != 500*time.Millisecond {
		t.Errorf("MotionStartDuration = %v; want 500ms", cfg.MotionStartDuration)
	}
}

func TestU1_10_03_MotionConfigFromEnv(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("MOTION_START_MIN_SPEED", "0.2")
	t.Setenv("MOTION_START_DURATION_MS", "750")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.MotionStartMinSpeed != 0.2 {
		t.Errorf("MotionStartMinSpeed = %v; want 0.2", cfg.MotionStartMinSpeed)
	}
	if cfg.MotionStartDuration != 750*time.Millisecond {
		t.Errorf("MotionStartDuration = %v; want 750ms", cfg.MotionStartDuration)
	}
}

func TestU1_10_03_MotionConfigInvalidValueReturnsError(t *testing.T) {
	cases := []struct {
		name, key, value string
	}{
		{"speed not a number", "MOTION_START_MIN_SPEED", "fast"},
		{"speed negative", "MOTION_START_MIN_SPEED", "-0.1"},
		{"speed NaN", "MOTION_START_MIN_SPEED", "NaN"},
		{"duration not a number", "MOTION_START_DURATION_MS", "abc"},
		{"duration negative", "MOTION_START_DURATION_MS", "-1"},
		{"duration not an integer", "MOTION_START_DURATION_MS", "1.5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv(tc.key, tc.value)

			// Act
			_, err := Load()

			// Assert
			if err == nil {
				t.Errorf("Load with %s=%q returned no error", tc.key, tc.value)
			}
		})
	}
}

func TestU1_08_01_MotionStopConfigDefaults(t *testing.T) {
	// Arrange
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.MotionStopMaxSpeed != 0.05 {
		t.Errorf("MotionStopMaxSpeed = %v; want 0.05, the default start speed", cfg.MotionStopMaxSpeed)
	}
	if cfg.MotionStopDuration != 500*time.Millisecond {
		t.Errorf("MotionStopDuration = %v; want 500ms", cfg.MotionStopDuration)
	}
}

func TestU1_08_01_MotionStopSpeedFollowsStartSpeed(t *testing.T) {
	// Arrange: only the start speed is set, lower than the default
	setRequiredEnv(t)
	t.Setenv("MOTION_START_MIN_SPEED", "0.03")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.MotionStopMaxSpeed != 0.03 {
		t.Errorf("MotionStopMaxSpeed = %v; want 0.03, the start speed", cfg.MotionStopMaxSpeed)
	}
}

func TestU1_08_01_MotionStopConfigFromEnv(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("MOTION_START_MIN_SPEED", "0.2")
	t.Setenv("MOTION_STOP_MAX_SPEED", "0.1")
	t.Setenv("MOTION_STOP_DURATION_MS", "750")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.MotionStopMaxSpeed != 0.1 {
		t.Errorf("MotionStopMaxSpeed = %v; want 0.1", cfg.MotionStopMaxSpeed)
	}
	if cfg.MotionStopDuration != 750*time.Millisecond {
		t.Errorf("MotionStopDuration = %v; want 750ms", cfg.MotionStopDuration)
	}
}

func TestU1_08_01_MotionStopSpeedMayEqualStartSpeed(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("MOTION_START_MIN_SPEED", "0.08")
	t.Setenv("MOTION_STOP_MAX_SPEED", "0.08")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.MotionStopMaxSpeed != 0.08 {
		t.Errorf("MotionStopMaxSpeed = %v; want 0.08", cfg.MotionStopMaxSpeed)
	}
}

func TestU1_08_01_MotionStopConfigInvalidValueReturnsError(t *testing.T) {
	cases := []struct {
		name, key, value string
	}{
		{"speed not a number", "MOTION_STOP_MAX_SPEED", "slow"},
		{"speed negative", "MOTION_STOP_MAX_SPEED", "-0.1"},
		{"speed NaN", "MOTION_STOP_MAX_SPEED", "NaN"},
		{"speed above the start speed", "MOTION_STOP_MAX_SPEED", "0.06"},
		// No speed is below 0, so no track would ever stop or be seen still
		{"speed zero", "MOTION_STOP_MAX_SPEED", "0"},
		{"speed zero with decimals", "MOTION_STOP_MAX_SPEED", "0.0"},
		{"duration not a number", "MOTION_STOP_DURATION_MS", "abc"},
		{"duration negative", "MOTION_STOP_DURATION_MS", "-1"},
		{"duration not an integer", "MOTION_STOP_DURATION_MS", "1.5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv(tc.key, tc.value)

			// Act
			_, err := Load()

			// Assert
			if err == nil {
				t.Errorf("Load with %s=%q returned no error", tc.key, tc.value)
			}
		})
	}
}

func TestU1_08_01_ZeroStartSpeedWithoutStopSpeedReturnsError(t *testing.T) {
	// Arrange: only the start speed is set, to 0, so the stop speed follows
	// it to 0
	setRequiredEnv(t)
	t.Setenv("MOTION_START_MIN_SPEED", "0")

	// Act
	_, err := Load()

	// Assert
	if err == nil {
		t.Fatal("Load with MOTION_START_MIN_SPEED=0 and no stop speed returned no error")
	}
	if !strings.Contains(err.Error(), "MOTION_STOP_MAX_SPEED") {
		t.Errorf("error %q does not name MOTION_STOP_MAX_SPEED", err)
	}
}

func TestLoad_DefaultGRPCPort(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("GRPC_PORT", "")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.GRPCPort != "50051" {
		t.Errorf("GRPCPort = %q; want 50051", cfg.GRPCPort)
	}
}

func TestLoad_MissingInfluxDBVariables(t *testing.T) {
	requiredVars := []string{
		"INFLUXDB_URL",
		"INFLUXDB_TOKEN",
		"INFLUXDB_ORG",
		"INFLUXDB_BUCKET",
	}

	for _, variable := range requiredVars {
		t.Run(variable, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv(variable, "")

			// Act
			_, err := Load()

			// Assert
			if err == nil {
				t.Fatalf("Expected error when %s is missing", variable)
			}

			if !strings.Contains(err.Error(), variable) {
				t.Errorf(
					"Error = %q; expected to mention %s",
					err.Error(),
					variable,
				)
			}
		})
	}
}

func TestLoad_CustomEnvironmentVariables(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("GRPC_PORT", "9090")
	t.Setenv("INFLUXDB_URL", "http://localhost:8086")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.GRPCPort != "9090" {
		t.Errorf("GRPCPort = %q; want 9090", cfg.GRPCPort)
	}

	if cfg.InfluxDBURL != "http://localhost:8086" {
		t.Errorf("InfluxDBURL = %q; want http://localhost:8086", cfg.InfluxDBURL)
	}
}

func TestU1_07_04_U1_16_04_MicroEventConfigDefaults(t *testing.T) {
	// Arrange
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SpeedUpThreshold != 0.131 {
		t.Errorf("SpeedUpThreshold = %v; want 0.131", cfg.SpeedUpThreshold)
	}
	if cfg.BrakingThreshold != 0.21 {
		t.Errorf("BrakingThreshold = %v; want 0.21", cfg.BrakingThreshold)
	}
	if cfg.AccelerationWindow != 1500*time.Millisecond {
		t.Errorf("AccelerationWindow = %v; want 1500ms", cfg.AccelerationWindow)
	}
	if cfg.DirectionThresholdDeg != 15 {
		t.Errorf("DirectionThresholdDeg = %v; want 15", cfg.DirectionThresholdDeg)
	}
	if cfg.MinDirectionSpeed != 0.05 {
		t.Errorf("MinDirectionSpeed = %v; want 0.05", cfg.MinDirectionSpeed)
	}
	if cfg.MotionWindow != 500*time.Millisecond {
		t.Errorf("MotionWindow = %v; want 500ms", cfg.MotionWindow)
	}
}

func TestU1_07_04_U1_16_04_MicroEventConfigFromEnv(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("SPEED_UP_THRESHOLD", "0.7")
	t.Setenv("BRAKING_THRESHOLD", "0.4")
	t.Setenv("ACCELERATION_WINDOW_MS", "1000")
	t.Setenv("DIRECTION_THRESHOLD_DEG", "45")
	t.Setenv("MIN_DIRECTION_SPEED", "0.2")
	t.Setenv("MOTION_WINDOW_MS", "300")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SpeedUpThreshold != 0.7 {
		t.Errorf("SpeedUpThreshold = %v; want 0.7", cfg.SpeedUpThreshold)
	}
	if cfg.BrakingThreshold != 0.4 {
		t.Errorf("BrakingThreshold = %v; want 0.4", cfg.BrakingThreshold)
	}
	if cfg.AccelerationWindow != time.Second {
		t.Errorf("AccelerationWindow = %v; want 1s", cfg.AccelerationWindow)
	}
	if cfg.DirectionThresholdDeg != 45 {
		t.Errorf("DirectionThresholdDeg = %v; want 45", cfg.DirectionThresholdDeg)
	}
	if cfg.MinDirectionSpeed != 0.2 {
		t.Errorf("MinDirectionSpeed = %v; want 0.2", cfg.MinDirectionSpeed)
	}
	if cfg.MotionWindow != 300*time.Millisecond {
		t.Errorf("MotionWindow = %v; want 300ms", cfg.MotionWindow)
	}
}

func TestU1_07_04_U1_16_04_MicroEventConfigInvalidValueReturnsError(t *testing.T) {
	cases := []struct {
		name, key, value string
	}{
		{"acceleration zero", "SPEED_UP_THRESHOLD", "0"},
		{"braking zero", "BRAKING_THRESHOLD", "0"},
		{"braking not a number", "BRAKING_THRESHOLD", "abc"},
		{"acceleration window zero", "ACCELERATION_WINDOW_MS", "0"},
		{"angle above 180", "DIRECTION_THRESHOLD_DEG", "181"},
		{"angle zero", "DIRECTION_THRESHOLD_DEG", "0"},
		{"window zero", "MOTION_WINDOW_MS", "0"},
		{"min speed not a number", "MIN_DIRECTION_SPEED", "abc"},
		{"min speed zero", "MIN_DIRECTION_SPEED", "0"},
		{"min speed negative", "MIN_DIRECTION_SPEED", "-0.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv(tc.key, tc.value)

			// Act
			_, err := Load()

			// Assert
			if err == nil {
				t.Errorf("Load with %s=%q returned no error", tc.key, tc.value)
			}
		})
	}
}

func TestMicroEventClassesDefault(t *testing.T) {
	// Arrange
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	want := map[string]bool{
		"human": true, "car": true, "bus": true, "truck": true, "bike": true, "vehicleother": true,
	}
	if !reflect.DeepEqual(cfg.MicroEventClasses, want) {
		t.Errorf("MicroEventClasses = %v; want %v", cfg.MicroEventClasses, want)
	}
}

func TestMicroEventClassesFromEnvTrimsAndLowercases(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("MICRO_EVENT_CLASSES", " Human , BIKE,,")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	want := map[string]bool{"human": true, "bike": true}
	if !reflect.DeepEqual(cfg.MicroEventClasses, want) {
		t.Errorf("MicroEventClasses = %v; want %v", cfg.MicroEventClasses, want)
	}
}

func TestMicroEventClassesOnlyCommasReturnsError(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("MICRO_EVENT_CLASSES", " , ,")

	// Act
	_, err := Load()

	// Assert
	if err == nil {
		t.Error("Load with no class names returned no error")
	}
}

func TestU1_06_04_ProximityDistanceDefault(t *testing.T) {
	// Arrange: PROXIMITY_DISTANCE is empty, which counts as not set
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.ProximityDistance != 0.05 {
		t.Errorf("ProximityDistance = %v; want 0.05", cfg.ProximityDistance)
	}
}

func TestU1_06_04_ProximityDistanceFromEnv(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  float64
	}{
		{"decimal value", "2.5", 2.5},
		{"very small value", "0.01", 0.01},
		{"very large value", "1000", 1000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv("PROXIMITY_DISTANCE", tt.value)

			// Act
			cfg, err := Load()

			// Assert
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.ProximityDistance != tt.want {
				t.Errorf("ProximityDistance = %v; want %v", cfg.ProximityDistance, tt.want)
			}
		})
	}
}

func TestU1_06_04_ProximityDistanceInvalidValueReturnsError(t *testing.T) {
	cases := []struct {
		name, value string
	}{
		// No distance is below 0, so no pair would ever be near
		{"zero", "0"},
		{"zero with decimals", "0.0"},
		{"negative", "-0.1"},
		{"not a number", "abc"},
		{"NaN", "NaN"},
		{"infinite", "Inf"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv("PROXIMITY_DISTANCE", tc.value)

			// Act
			_, err := Load()

			// Assert
			if err == nil {
				t.Fatalf("Load with PROXIMITY_DISTANCE=%q returned no error", tc.value)
			}
			if !strings.Contains(err.Error(), "PROXIMITY_DISTANCE") {
				t.Errorf("error %q does not name PROXIMITY_DISTANCE", err)
			}
		})
	}
}

func TestU1_06_01_ProximityClassesDefault(t *testing.T) {
	// Arrange: PROXIMITY_CLASSES is empty, which counts as not set
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	want := map[string]bool{"human": true, "car": true, "bus": true, "truck": true, "bike": true, "vehicle": true, "vehicleother": true}
	if !reflect.DeepEqual(cfg.ProximityClasses, want) {
		t.Errorf("ProximityClasses = %v, want %v", cfg.ProximityClasses, want)
	}
}

func TestU1_06_01_ProximityClassesFromEnv(t *testing.T) {
	// Arrange: mixed case and spaces, as someone might type them
	setRequiredEnv(t)
	t.Setenv("PROXIMITY_CLASSES", " Human , truck,BUS ")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	want := map[string]bool{"human": true, "truck": true, "bus": true}
	if !reflect.DeepEqual(cfg.ProximityClasses, want) {
		t.Errorf("ProximityClasses = %v, want %v", cfg.ProximityClasses, want)
	}
}

func TestU1_06_01_ProximityClassesWithoutAClassReturnsError(t *testing.T) {
	// Arrange: only separators, so no class would ever be compared
	setRequiredEnv(t)
	t.Setenv("PROXIMITY_CLASSES", " , ,")

	// Act
	_, err := Load()

	// Assert
	if err == nil {
		t.Fatal("Load with PROXIMITY_CLASSES=\" , ,\" returned no error")
	}
	if !strings.Contains(err.Error(), "PROXIMITY_CLASSES") {
		t.Errorf("error %q does not name PROXIMITY_CLASSES", err)
	}
}

func TestU1_17_03_VelocityConfigDefaults(t *testing.T) {
	// Arrange
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.VelocityThreshold != 0.2 {
		t.Errorf("VelocityThreshold = %v; want 0.2", cfg.VelocityThreshold)
	}
	if cfg.VelocityEndDuration != 500*time.Millisecond {
		t.Errorf("VelocityEndDuration = %v; want 500ms", cfg.VelocityEndDuration)
	}
}

func TestU1_17_03_VelocityConfigFromEnv(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("VELOCITY_THRESHOLD", "0.45")
	t.Setenv("VELOCITY_END_DURATION_MS", "800")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.VelocityThreshold != 0.45 {
		t.Errorf("VelocityThreshold = %v; want 0.45", cfg.VelocityThreshold)
	}
	if cfg.VelocityEndDuration != 800*time.Millisecond {
		t.Errorf("VelocityEndDuration = %v; want 800ms", cfg.VelocityEndDuration)
	}
}

func TestU1_17_03_VelocityConfigInvalidReturnsError(t *testing.T) {
	tests := []struct {
		key   string
		value string
	}{
		{"VELOCITY_THRESHOLD", "0"},
		{"VELOCITY_THRESHOLD", "-0.1"},
		{"VELOCITY_THRESHOLD", "fast"},
		{"VELOCITY_END_DURATION_MS", "-1"},
	}
	for _, tt := range tests {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv(tt.key, tt.value)

			// Act
			_, err := Load()

			// Assert
			if err == nil {
				t.Errorf("Load with %s=%s returned no error", tt.key, tt.value)
			}
		})
	}
}

func TestU1_12_04_PostureDefaults(t *testing.T) {
	// Arrange: POSTURE_RATIO_THRESHOLD and POSTURE_WINDOW_MS are not set
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.PostureRatioThreshold != 1.0 {
		t.Errorf("PostureRatioThreshold = %v; want 1.0", cfg.PostureRatioThreshold)
	}
	if cfg.PostureWindow != time.Second {
		t.Errorf("PostureWindow = %v; want 1s", cfg.PostureWindow)
	}
}

func TestU1_12_04_PostureFromEnv(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("POSTURE_RATIO_THRESHOLD", "0.7")
	t.Setenv("POSTURE_WINDOW_MS", "1500")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.PostureRatioThreshold != 0.7 {
		t.Errorf("PostureRatioThreshold = %v; want 0.7", cfg.PostureRatioThreshold)
	}
	if cfg.PostureWindow != 1500*time.Millisecond {
		t.Errorf("PostureWindow = %v; want 1.5s", cfg.PostureWindow)
	}
}

func TestU1_12_04_PostureInvalidReturnsError(t *testing.T) {
	tests := []struct {
		key   string
		value string
	}{
		// At 0 every jitter in a box would be a posture change
		{"POSTURE_RATIO_THRESHOLD", "0"},
		{"POSTURE_RATIO_THRESHOLD", "-0.5"},
		{"POSTURE_RATIO_THRESHOLD", "tall"},
		{"POSTURE_RATIO_THRESHOLD", "NaN"},
		{"POSTURE_RATIO_THRESHOLD", "Inf"},
		// No two frames are within a window of 0
		{"POSTURE_WINDOW_MS", "0"},
		{"POSTURE_WINDOW_MS", "-1"},
		{"POSTURE_WINDOW_MS", "1.5"},
	}
	for _, tt := range tests {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv(tt.key, tt.value)

			// Act
			_, err := Load()

			// Assert
			if err == nil {
				t.Fatalf("Load with %s=%s returned no error", tt.key, tt.value)
			}
			if !strings.Contains(err.Error(), tt.key) {
				t.Errorf("error %q does not name %s", err, tt.key)
			}
		})
	}
}

func TestU1_18_06_DefaultPart3GRPCAddr(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("PART3_GRPC_ADDR", "")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Part3GRPCAddr != "part3:50052" {
		t.Errorf("Part3GRPCAddr = %q; want part3:50052", cfg.Part3GRPCAddr)
	}
}

func TestU1_18_06_Part3GRPCAddrFromEnv(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("PART3_GRPC_ADDR", "localhost:6000")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Part3GRPCAddr != "localhost:6000" {
		t.Errorf("Part3GRPCAddr = %q; want localhost:6000", cfg.Part3GRPCAddr)
	}
}

func TestU3_34_01_PositionSampleRateDefault(t *testing.T) {
	// Arrange: POSITION_SAMPLE_HZ is not set
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.PositionSampleHz != 5 {
		t.Errorf("PositionSampleHz = %v; want 5", cfg.PositionSampleHz)
	}
}

func TestU3_34_01_PositionSampleRateFromEnv(t *testing.T) {
	tests := []struct {
		value   string
		want    float64
		wantErr bool
	}{
		{value: "2.5", want: 2.5},
		{value: "0", want: 0},
		{value: "-1", wantErr: true},
		{value: "fast", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv("POSITION_SAMPLE_HZ", tt.value)

			// Act
			cfg, err := Load()

			// Assert
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Load with POSITION_SAMPLE_HZ=%s returned no error", tt.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.PositionSampleHz != tt.want {
				t.Errorf("PositionSampleHz = %v; want %v", cfg.PositionSampleHz, tt.want)
			}
		})
	}
}

func TestU1_16_04_OldAccelerationThresholdIsIgnoredWithWarning(t *testing.T) {
	// Arrange
	setRequiredEnv(t)
	t.Setenv("ACCELERATION_THRESHOLD", "0.21")

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SpeedUpThreshold != 0.131 || cfg.BrakingThreshold != 0.21 {
		t.Errorf("limits = %v and %v; want the defaults 0.131 and 0.21", cfg.SpeedUpThreshold, cfg.BrakingThreshold)
	}
	if len(cfg.Warnings) != 1 ||
		!strings.Contains(cfg.Warnings[0], "SPEED_UP_THRESHOLD") ||
		!strings.Contains(cfg.Warnings[0], "BRAKING_THRESHOLD") {
		t.Errorf("Warnings = %q; want one naming SPEED_UP_THRESHOLD and BRAKING_THRESHOLD", cfg.Warnings)
	}
}

func TestU1_16_04_NoWarningWithoutOldAccelerationThreshold(t *testing.T) {
	// Arrange
	setRequiredEnv(t)

	// Act
	cfg, err := Load()

	// Assert
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("Warnings = %q; want none", cfg.Warnings)
	}
}

func TestU1_03_04_LostTrackTimeout(t *testing.T) {
	tests := []struct {
		value   string
		want    time.Duration
		wantErr bool
	}{
		{value: "", want: 5 * time.Second},
		{value: "2500", want: 2500 * time.Millisecond},
		{value: "9999", want: 9999 * time.Millisecond},
		// At 0 every track would end at its next frame
		{value: "0", wantErr: true},
		// A lost track must end before bag_left takes it as gone, at 10 s
		{value: "10000", wantErr: true},
		{value: "-1", wantErr: true},
		{value: "1.5", wantErr: true},
		{value: "soon", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			// Arrange
			setRequiredEnv(t)
			t.Setenv("LOST_TRACK_TIMEOUT_MS", tt.value)

			// Act
			cfg, err := Load()

			// Assert
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "LOST_TRACK_TIMEOUT_MS") {
					t.Fatalf("Load with LOST_TRACK_TIMEOUT_MS=%s returned %v, want an error naming it", tt.value, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.LostTrackTimeout != tt.want {
				t.Errorf("LostTrackTimeout = %v; want %v", cfg.LostTrackTimeout, tt.want)
			}
		})
	}
}
