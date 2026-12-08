package config

import (
	"strings"
	"testing"
	"time"
)

func TestTrainingConfiguration(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	t.Setenv("BASELINE_TRAINING_MONTHS", "2")
	t.Setenv("DEMO_BASELINE_STUBS", "false")
	t.Setenv("TIMEZONE", "Europe/Stockholm")
	cfg, err := Load()
	if err != nil || cfg.TrainingMonths != 2 || cfg.DemoBaselineStubs || cfg.BaselineMaxAge != 14*24*time.Hour {
		t.Fatalf("configuration = %+v, error = %v", cfg, err)
	}
	t.Setenv("BASELINE_MAX_AGE_DAYS", "7")
	if cfg, err = Load(); err != nil || cfg.BaselineMaxAge != 7*24*time.Hour {
		t.Fatalf("configuration = %+v, error = %v", cfg, err)
	}
	for _, value := range []string{"0", "-1", "15", "28", "two"} {
		t.Setenv("BASELINE_MAX_AGE_DAYS", value)
		if _, err := Load(); err == nil {
			t.Fatalf("accepted max age days %q", value)
		}
	}
	t.Setenv("BASELINE_MAX_AGE_DAYS", "14")
	if cfg, err = Load(); err != nil || cfg.HandoverMaxDistance != 0.2 || cfg.HandoverWindow != 20*time.Second {
		t.Fatalf("handover defaults = %v, %v, error = %v", cfg.HandoverMaxDistance, cfg.HandoverWindow, err)
	}
	t.Setenv("BAG_HANDOVER_MAX_DISTANCE", "0.1")
	t.Setenv("BAG_HANDOVER_WINDOW_SECONDS", "10")
	if cfg, err = Load(); err != nil || cfg.HandoverMaxDistance != 0.1 || cfg.HandoverWindow != 10*time.Second {
		t.Fatalf("handover settings = %v, %v, error = %v", cfg.HandoverMaxDistance, cfg.HandoverWindow, err)
	}
	for _, value := range []string{"0", "-0.1", "1.5", "far", "NaN"} {
		t.Setenv("BAG_HANDOVER_MAX_DISTANCE", value)
		if _, err := Load(); err == nil {
			t.Fatalf("accepted handover distance %q", value)
		}
	}
	t.Setenv("BAG_HANDOVER_MAX_DISTANCE", "0.2")
	for _, value := range []string{"0", "61", "2.5", "five"} {
		t.Setenv("BAG_HANDOVER_WINDOW_SECONDS", value)
		if _, err := Load(); err == nil {
			t.Fatalf("accepted handover window %q", value)
		}
	}
	t.Setenv("BAG_HANDOVER_WINDOW_SECONDS", "20")
	for _, value := range []string{"0", "5", "four"} {
		t.Setenv("BASELINE_TRAINING_MONTHS", value)
		if _, err := Load(); err == nil {
			t.Fatalf("accepted history months %q", value)
		}
	}
	t.Setenv("BASELINE_TRAINING_MONTHS", "4")
	t.Setenv("TIMEZONE", "invalid/timezone")
	if _, err := Load(); err == nil {
		t.Fatal("accepted unknown timezone")
	}
}

func TestProcessingReceiptsConfiguration(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	for _, value := range []string{"", "false", "true", "invalid"} {
		t.Setenv("PROCESSING_RECEIPTS", value)
		cfg, err := Load()
		if value == "invalid" {
			if err == nil {
				t.Fatal("invalid boolean accepted")
			}
			continue
		}
		if err != nil || cfg.ProcessingReceipts != (value == "true") {
			t.Fatalf("configuration=%+v error=%v", cfg, err)
		}
	}
}

func TestProcessingIntervalConfiguration(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	for value, want := range map[string]time.Duration{"": time.Second, "1s": time.Second, "10s": 10 * time.Second, "1m": time.Minute, "1h": time.Hour} {
		t.Setenv("PROCESSING_INTERVAL", value)
		if cfg, err := Load(); err != nil || cfg.ProcessingInterval != want {
			t.Fatalf("PROCESSING_INTERVAL %q: configuration = %+v, error = %v", value, cfg, err)
		}
	}
	for _, value := range []string{"0", "0s", "-10s", "500ms", "999ms", "61m", "10", "often"} {
		t.Setenv("PROCESSING_INTERVAL", value)
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "PROCESSING_INTERVAL") {
			t.Fatalf("PROCESSING_INTERVAL %q: error = %v", value, err)
		}
	}
}

func TestIncludeUntaggedObservationsConfiguration(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	// Untagged data is read by default, so replay and older data still work.
	for value, want := range map[string]bool{"": true, "true": true, "false": false} {
		t.Setenv("INCLUDE_UNTAGGED_OBSERVATIONS", value)
		cfg, err := Load()
		if err != nil || cfg.IncludeUntagged != want {
			t.Fatalf("value %q: configuration=%+v error=%v", value, cfg, err)
		}
	}
	t.Setenv("INCLUDE_UNTAGGED_OBSERVATIONS", "invalid")
	if _, err := Load(); err == nil {
		t.Fatal("invalid boolean accepted")
	}
}

func TestCameraIDConfiguration(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	t.Setenv("CAMERA_ID", "00000000-0000-0000-0000-0000000000c2")
	if cfg, err := Load(); err != nil || cfg.CameraID != "00000000-0000-0000-0000-0000000000c2" {
		t.Fatalf("configuration=%+v error=%v", cfg, err)
	}
	// A quote would end the Flux string, so Part 2 refuses to start.
	t.Setenv("CAMERA_ID", `c1" or true or "`)
	if _, err := Load(); err == nil {
		t.Fatal("unsafe CAMERA_ID accepted")
	}
}

// Requirement: U2-10-08
// WHEN a historical direction baseline does not meet the configured minimum
// direction-dominance threshold (guard), THE system SHALL mark the baseline as
// unsuitable for anomaly assessment and SHALL NOT evaluate incoming directions against it.
// The test proves that the guard is read from DIRECTION_MIN_RESULTANT_LENGTH with
// 0.2 as the default, and that a value outside (0, 1] stops Part 2 at startup.
func TestU2_10_08_DirectionDominanceGuardIsConfigured(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	t.Setenv("DIRECTION_MIN_RESULTANT_LENGTH", "")
	if cfg, err := Load(); err != nil || cfg.DirectionMinResultantLength != 0.2 {
		t.Fatalf("default guard = %+v, error = %v; want 0.2", cfg, err)
	}
	for value, want := range map[string]float64{"0.5": 0.5, "1": 1} {
		t.Setenv("DIRECTION_MIN_RESULTANT_LENGTH", value)
		if cfg, err := Load(); err != nil || cfg.DirectionMinResultantLength != want {
			t.Fatalf("value %q: guard = %+v, error = %v; want %v", value, cfg, err, want)
		}
	}
	for _, value := range []string{"0", "-0.1", "1.5", "NaN", "half"} {
		t.Setenv("DIRECTION_MIN_RESULTANT_LENGTH", value)
		if _, err := Load(); err == nil {
			t.Fatalf("accepted direction guard %q", value)
		}
	}
}

// Requirement: U2-09-01
func TestTailgatingConfiguration(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	cfg, err := Load()
	if err != nil || cfg.TailgatingWindow != 3*time.Second || cfg.TailgatingProximityWindow != 5*time.Second {
		t.Fatalf("tailgating defaults = %v, %v, error = %v", cfg.TailgatingWindow, cfg.TailgatingProximityWindow, err)
	}
	t.Setenv("TAILGATING_WINDOW_SECONDS", "2")
	t.Setenv("TAILGATING_PROXIMITY_WINDOW_SECONDS", "10")
	if cfg, err = Load(); err != nil || cfg.TailgatingWindow != 2*time.Second || cfg.TailgatingProximityWindow != 10*time.Second {
		t.Fatalf("tailgating settings = %+v, error = %v", cfg, err)
	}
	for key, value := range map[string]string{
		"TAILGATING_WINDOW_SECONDS":           "0",
		"TAILGATING_PROXIMITY_WINDOW_SECONDS": "61",
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			if _, err := Load(); err == nil {
				t.Fatalf("accepted %s=%q", key, value)
			}
		})
	}
}

// An event older than the lookback when it reaches InfluxDB is never
// evaluated. The test proves that EVENT_LOOKBACK sets the lookback, from 1h to 6h
// with 1h as the default, and that other values stop Part 2 at startup.
func TestEventLookbackConfiguration(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	for value, want := range map[string]time.Duration{"": time.Hour, "1h": time.Hour, "6h": 6 * time.Hour, "90m": 90 * time.Minute} {
		t.Setenv("EVENT_LOOKBACK", value)
		if cfg, err := Load(); err != nil || cfg.EventLookback != want {
			t.Fatalf("EVENT_LOOKBACK %q: configuration = %+v, error = %v; want %v", value, cfg, err, want)
		}
	}
	for _, value := range []string{"0", "30m", "59m", "6h1m", "24h", "6", "long"} {
		t.Setenv("EVENT_LOOKBACK", value)
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "EVENT_LOOKBACK") {
			t.Fatalf("EVENT_LOOKBACK %q: error = %v; want it rejected", value, err)
		}
	}
}
