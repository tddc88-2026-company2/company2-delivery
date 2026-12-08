package config

import (
	"testing"
	"time"
)

// Requirement: U2-12-01
// The normal operating hours are one shared setting, OPERATING_HOURS, in local
// "HH:MM-HH:MM"; a close before the open crosses midnight. Time outside them is after
// hours. This test proves the default 08:00-17:00 (the team's choice) applies when it is
// unset, that other hours can be configured, and that malformed hours stop startup.
func TestU2_12_01_OperatingHoursConfiguration(t *testing.T) {
	for _, key := range []string{"INFLUXDB_URL", "INFLUXDB_TOKEN", "INFLUXDB_ORG", "INFLUXDB_BUCKET", "DATABASE_URL"} {
		t.Setenv(key, "fixture")
	}
	t.Setenv("OPERATING_HOURS", "")
	cfg, err := Load()
	if err != nil || cfg.OperatingOpen != 8*time.Hour || cfg.OperatingClose != 17*time.Hour {
		t.Fatalf("default operating hours = %v-%v, err = %v; want 08:00-17:00", cfg.OperatingOpen, cfg.OperatingClose, err)
	}
	t.Setenv("OPERATING_HOURS", "18:30-02:00")
	if cfg, err = Load(); err != nil || cfg.OperatingOpen != 18*time.Hour+30*time.Minute || cfg.OperatingClose != 2*time.Hour {
		t.Fatalf("operating hours = %v-%v, err = %v; want 18:30-02:00", cfg.OperatingOpen, cfg.OperatingClose, err)
	}
	for _, bad := range []string{"08:00", "8-17", "08:00-24:00", "08:60-17:00", "08:00-08:00", "08:00 - 17:00", "open-close"} {
		t.Setenv("OPERATING_HOURS", bad)
		if _, err := Load(); err == nil {
			t.Errorf("OPERATING_HOURS %q accepted; want an error", bad)
		}
	}
}
