package zoneconfig

import (
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

const (
	cameraA = "00000000-0000-0000-0000-0000000000a1"
	cameraB = "00000000-0000-0000-0000-0000000000b1"
)

var square = []domain.Position{{X: 0.25, Y: 0.25}, {X: 0.75, Y: 0.25}, {X: 0.75, Y: 0.75}, {X: 0.25, Y: 0.75}}

func zone(id, cameraID, channelID string) Zone {
	return Zone{
		CameraID:  cameraID,
		ChannelID: channelID,
		Zone:      domain.Zone{ZoneID: id, Polygon: square},
	}
}

func line(id, cameraID, channelID string) Line {
	return Line{
		LineID:    id,
		CameraID:  cameraID,
		ChannelID: channelID,
		Start:     domain.Position{X: 0.25, Y: 0.5},
		End:       domain.Position{X: 0.75, Y: 0.5},
	}
}

// zoneIDs returns the IDs of zones, in order.
func zoneIDs(zones []domain.Zone) []string {
	ids := make([]string, 0, len(zones))
	for _, z := range zones {
		ids = append(ids, z.ZoneID)
	}
	return ids
}

func mustReplace(t *testing.T, s *Store, cfg Config) int64 {
	t.Helper()
	version, err := s.Replace(cfg)
	if err != nil {
		t.Fatalf("Replace: %v", err)
	}
	return version
}

func TestU1_18_06_NewStoreHasNoZones(t *testing.T) {
	// Arrange
	s := New()

	// Act
	zones := s.Zones(cameraA, "1", time.Time{})

	// Assert
	if s.Received() {
		t.Error("Received() = true before any Config")
	}
	if len(zones) != 0 {
		t.Errorf("Zones = %v, want none", zoneIDs(zones))
	}
}

func TestU1_18_06_ZonesAreGivenPerCameraAndChannel(t *testing.T) {
	// Arrange
	s := New()

	// Act
	mustReplace(t, s, Config{Zones: []Zone{
		zone("a1-1", cameraA, "1"),
		zone("a1-2", cameraA, "1"),
		zone("a2", cameraA, "2"),
		zone("b1", cameraB, "1"),
	}})

	// Assert
	tests := []struct {
		cameraID, channelID string
		want                string
	}{
		{cameraA, "1", "a1-1,a1-2"},
		{cameraA, "2", "a2"},
		{cameraB, "1", "b1"},
		{cameraB, "2", ""},
	}
	for _, tt := range tests {
		got := strings.Join(zoneIDs(s.Zones(tt.cameraID, tt.channelID, time.Time{})), ",")
		if got != tt.want {
			t.Errorf("Zones(%s, %s) = %q, want %q", tt.cameraID, tt.channelID, got, tt.want)
		}
	}
}

func TestU1_18_06_LinesAreGivenPerCameraAndChannel(t *testing.T) {
	// Arrange
	s := New()

	// Act
	mustReplace(t, s, Config{Lines: []Line{line("l1", cameraA, "1"), line("l2", cameraB, "1")}})

	// Assert
	got := s.Lines(cameraA, "1", time.Time{})
	want := domain.Line{LineID: "l1", Start: line("l1", cameraA, "1").Start, End: line("l1", cameraA, "1").End}
	if len(got) != 1 || got[0] != want {
		t.Errorf("Lines(cameraA, 1) = %v, want [%v]", got, want)
	}
	if got := s.Lines(cameraA, "2", time.Time{}); len(got) != 0 {
		t.Errorf("Lines(cameraA, 2) = %v, want none", got)
	}
}

func TestU1_04_04_ReplaceReplacesAllZonesAndLines(t *testing.T) {
	// Arrange
	s := New()
	mustReplace(t, s, Config{
		Zones:   []Zone{zone("old-a", cameraA, "1"), zone("old-b", cameraB, "1")},
		Lines:   []Line{line("old-line", cameraA, "1")},
		Version: 1,
	})

	// Act
	mustReplace(t, s, Config{Zones: []Zone{zone("new", cameraA, "1")}, Version: 2})

	// Assert
	if got := zoneIDs(s.Zones(cameraA, "1", time.Time{})); len(got) != 1 || got[0] != "new" {
		t.Errorf("Zones(cameraA) = %v, want [new]", got)
	}
	if got := s.Zones(cameraB, "1", time.Time{}); len(got) != 0 {
		t.Errorf("Zones(cameraB) = %v, want none: zones left out are removed", zoneIDs(got))
	}
	if got := s.Lines(cameraA, "1", time.Time{}); len(got) != 0 {
		t.Errorf("Lines = %v, want none: lines left out are removed", got)
	}
}

func TestU1_05_03_FirstConfigIsAcceptedAlsoWithVersionZero(t *testing.T) {
	// Arrange
	s := New()

	// Act
	version := mustReplace(t, s, Config{Version: 0})

	// Assert
	if !s.Received() {
		t.Error("Received() = false after a Config with version 0")
	}
	if version != 0 {
		t.Errorf("version = %d, want 0", version)
	}
}

func TestU1_05_03_LowerVersionIsIgnored(t *testing.T) {
	// Arrange
	s := New()
	mustReplace(t, s, Config{Zones: []Zone{zone("newer", cameraA, "1")}, Version: 200})

	// Act
	version, err := s.Replace(Config{Zones: []Zone{zone("older", cameraA, "1")}, Version: 100})

	// Assert
	if err != nil {
		t.Fatalf("Replace with a lower version: %v, want no error", err)
	}
	if version != 200 {
		t.Errorf("version = %d, want the held 200", version)
	}
	if got := zoneIDs(s.Zones(cameraA, "1", time.Time{})); len(got) != 1 || got[0] != "newer" {
		t.Errorf("Zones = %v, want [newer]", got)
	}
}

func TestU1_05_03_SameVersionIsAccepted(t *testing.T) {
	// Arrange
	s := New()
	mustReplace(t, s, Config{Zones: []Zone{zone("first", cameraA, "1")}, Version: 100})

	// Act
	mustReplace(t, s, Config{Zones: []Zone{zone("again", cameraA, "1")}, Version: 100})

	// Assert
	if got := zoneIDs(s.Zones(cameraA, "1", time.Time{})); len(got) != 1 || got[0] != "again" {
		t.Errorf("Zones = %v, want [again]", got)
	}
}

func TestU1_18_06_InvalidConfigIsRejectedAndOldZonesKept(t *testing.T) {
	valid := zone("valid", cameraA, "1")
	tests := []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{"zone with two points", Config{Zones: []Zone{withPolygon(valid, square[:2])}}, `zone "valid" has 2 points, needs at least 3`},
		{"zone point above 1", Config{Zones: []Zone{withPolygon(valid, []domain.Position{{X: 0, Y: 0}, {X: 1.5, Y: 0}, {X: 0, Y: 1}})}}, `zone "valid" has point (1.5, 0) outside 0 to 1`},
		{"zone point below 0", Config{Zones: []Zone{withPolygon(valid, []domain.Position{{X: 0, Y: -0.1}, {X: 1, Y: 0}, {X: 0, Y: 1}})}}, `zone "valid" has point (0, -0.1) outside 0 to 1`},
		{"zone point not a number", Config{Zones: []Zone{withPolygon(valid, []domain.Position{{X: math.NaN(), Y: 0}, {X: 1, Y: 0}, {X: 0, Y: 1}})}}, `zone "valid" has point (NaN, 0) outside 0 to 1`},
		{"zone without ID", Config{Zones: []Zone{zone("", cameraA, "1")}}, `zone 0 has no zone_id`},
		{"zone without camera", Config{Zones: []Zone{zone("z", "", "1")}}, `zone "z" has no camera_id or channel_id`},
		{"zone without channel", Config{Zones: []Zone{zone("z", cameraA, "")}}, `zone "z" has no camera_id or channel_id`},
		{"zone ID twice", Config{Zones: []Zone{zone("z", cameraA, "1"), zone("z", cameraB, "1")}}, `zone "z" is sent twice`},
		{"line without ID", Config{Lines: []Line{line("", cameraA, "1")}}, `line 0 has no line_id`},
		{"line without camera", Config{Lines: []Line{line("l", "", "1")}}, `line "l" has no camera_id or channel_id`},
		{"line without channel", Config{Lines: []Line{line("l", cameraA, "")}}, `line "l" has no camera_id or channel_id`},
		{"line ID twice", Config{Lines: []Line{line("l", cameraA, "1"), line("l", cameraA, "2")}}, `line "l" is sent twice`},
		{"line start equals end", Config{Lines: []Line{withEnd(line("l", cameraA, "1"), domain.Position{X: 0.25, Y: 0.5})}}, `line "l" starts and ends at the same point`},
		{"line point outside image", Config{Lines: []Line{withEnd(line("l", cameraA, "1"), domain.Position{X: 2, Y: 0.5})}}, `line "l" has point (2, 0.5) outside 0 to 1`},
		{"one invalid zone among valid ones", Config{Zones: []Zone{zone("ok", cameraA, "1"), zone("", cameraA, "1")}}, `zone 1 has no zone_id`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			s := New()
			mustReplace(t, s, Config{Zones: []Zone{zone("kept", cameraA, "1")}, Version: 1})
			tt.cfg.Version = 2

			// Act
			_, err := s.Replace(tt.cfg)

			// Assert
			if !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("Replace error = %v, want ErrInvalidConfig", err)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Replace error = %q, want it to contain %q", err, tt.wantErr)
			}
			if got := zoneIDs(s.Zones(cameraA, "1", time.Time{})); len(got) != 1 || got[0] != "kept" {
				t.Errorf("Zones = %v, want the old [kept]", got)
			}
		})
	}
}

func TestU1_18_06_InvalidFirstConfigLeavesStoreNotReceived(t *testing.T) {
	// Arrange
	s := New()

	// Act
	_, err := s.Replace(Config{Zones: []Zone{zone("", cameraA, "1")}})

	// Assert
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("Replace error = %v, want ErrInvalidConfig", err)
	}
	if s.Received() {
		t.Error("Received() = true after only an invalid Config")
	}
}

func TestU1_18_06_ErrorNamesTheInvalidZone(t *testing.T) {
	// Arrange
	s := New()

	// Act
	_, err := s.Replace(Config{Zones: []Zone{withPolygon(zone("entrance", cameraA, "1"), square[:2])}})

	// Assert
	if err == nil || !strings.Contains(err.Error(), `"entrance"`) {
		t.Errorf("error = %v, want it to name zone \"entrance\"", err)
	}
}

func TestStoreIsSafeForConcurrentUse(t *testing.T) {
	// Arrange
	s := New()
	var wg sync.WaitGroup

	// Act: run with -race, which fails on unsynchronised access
	for i := range 50 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = s.Replace(Config{Zones: []Zone{zone("z", cameraA, "1")}, Version: int64(i)})
		}()
		go func() {
			defer wg.Done()
			_ = s.Zones(cameraA, "1", time.Time{})
			_ = s.Received()
		}()
	}
	wg.Wait()

	// Assert
	if !s.Received() {
		t.Error("Received() = false after 50 valid Configs")
	}
}

func withPolygon(z Zone, polygon []domain.Position) Zone {
	z.Polygon = polygon
	return z
}

func withEnd(l Line, end domain.Position) Line {
	l.End = end
	return l
}
