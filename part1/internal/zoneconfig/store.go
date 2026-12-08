// Package zoneconfig keeps the zones and lines that Part 3 sends to Part 1.
// Part 1 does not read PostgreSQL (AD-08), so Part 3 sends all zones and lines
// when it starts and every time one changes, and Part 1 holds them in memory.
package zoneconfig

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// ErrInvalidConfig is wrapped by every error Replace returns for a Config
// with an invalid zone or line.
var ErrInvalidConfig = errors.New("invalid zone config")

// Zone is a zone and the camera channel it belongs to.
type Zone struct {
	CameraID  string
	ChannelID string
	domain.Zone
}

// Line is a line in the image of one camera channel. Its direction is from
// Start to End.
type Line struct {
	LineID    string
	CameraID  string
	ChannelID string
	Start     domain.Position
	End       domain.Position
}

// Config holds all zones and lines, not only the changed ones. Version grows
// with every change in Part 3.
type Config struct {
	Zones   []Zone
	Lines   []Line
	Version int64
}

// scope is the camera and channel a zone or line belongs to.
type scope struct {
	cameraID, channelID string
}

// Store holds the zones and lines Part 1 has received. It is safe for
// concurrent use. Replace never changes a slice it has handed out, so the
// slices Zones and Lines return need no copy.
type Store struct {
	mu       sync.RWMutex
	received bool
	version  int64
	zones    map[scope][]domain.Zone
	lines    map[scope][]domain.Line
}

// New returns a Store that has received no Config, so it gives no zones.
func New() *Store {
	return &Store{}
}

// Replace replaces all zones and lines with those of cfg and returns the
// version the Store holds afterwards. The first Config is accepted whatever
// its version, since Part 3 sends 0 when nothing has ever been drawn. After
// that, a Config with a lower version than the one held is ignored without
// an error. A Config with an invalid zone or line returns an error wrapping
// ErrInvalidConfig, and the Store keeps what it had.
func (s *Store) Replace(cfg Config) (int64, error) {
	if err := validate(cfg); err != nil {
		return 0, err
	}

	zones := make(map[scope][]domain.Zone)
	for _, z := range cfg.Zones {
		key := scope{cameraID: z.CameraID, channelID: z.ChannelID}
		zones[key] = append(zones[key], z.Zone)
	}
	lines := make(map[scope][]domain.Line)
	for _, l := range cfg.Lines {
		key := scope{cameraID: l.CameraID, channelID: l.ChannelID}
		lines[key] = append(lines[key], domain.Line{LineID: l.LineID, Start: l.Start, End: l.End})
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.received && cfg.Version < s.version {
		return s.version, nil
	}
	s.received = true
	s.version = cfg.Version
	s.zones = zones
	s.lines = lines
	return s.version, nil
}

// Received reports whether the Store has accepted any Config.
func (s *Store) Received() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.received
}

// Zones returns the zones of the camera's channel, whatever the time. It
// implements processor.ZoneSource.
func (s *Store) Zones(cameraID, channelID string, _ time.Time) []domain.Zone {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.zones[scope{cameraID: cameraID, channelID: channelID}]
}

// Lines returns the lines of the camera's channel, whatever the time. It
// implements processor.LineSource.
func (s *Store) Lines(cameraID, channelID string, _ time.Time) []domain.Line {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lines[scope{cameraID: cameraID, channelID: channelID}]
}

// validate returns an error wrapping ErrInvalidConfig for the first invalid
// zone or line in cfg, or nil when all are valid.
func validate(cfg Config) error {
	zoneIDs := make(map[string]bool)
	for i, z := range cfg.Zones {
		if err := checkID("zone", i, z.ZoneID, zoneIDs); err != nil {
			return err
		}
		if err := validateZone(z); err != nil {
			return err
		}
	}
	lineIDs := make(map[string]bool)
	for i, l := range cfg.Lines {
		if err := checkID("line", i, l.LineID, lineIDs); err != nil {
			return err
		}
		if err := validateLine(l); err != nil {
			return err
		}
	}
	return nil
}

// checkID returns an error when the zone or line at index i has no ID or
// its ID is already in seen. Otherwise it adds the ID to seen.
func checkID(kind string, i int, id string, seen map[string]bool) error {
	if id == "" {
		return fmt.Errorf("%s %d has no %s_id: %w", kind, i, kind, ErrInvalidConfig)
	}
	if seen[id] {
		return fmt.Errorf("%s %q is sent twice: %w", kind, id, ErrInvalidConfig)
	}
	seen[id] = true
	return nil
}

// validateZone returns an error when z has no camera or channel, fewer than
// three points, or a point outside the image.
func validateZone(z Zone) error {
	if err := checkScope("zone", z.ZoneID, z.CameraID, z.ChannelID); err != nil {
		return err
	}
	if len(z.Polygon) < 3 {
		return fmt.Errorf("zone %q has %d points, needs at least 3: %w",
			z.ZoneID, len(z.Polygon), ErrInvalidConfig)
	}
	return checkPoints("zone", z.ZoneID, z.Polygon)
}

// validateLine returns an error when l has no camera or channel, a point
// outside the image, or starts and ends at the same point.
func validateLine(l Line) error {
	if err := checkScope("line", l.LineID, l.CameraID, l.ChannelID); err != nil {
		return err
	}
	if err := checkPoints("line", l.LineID, []domain.Position{l.Start, l.End}); err != nil {
		return err
	}
	if l.Start == l.End {
		return fmt.Errorf("line %q starts and ends at the same point: %w", l.LineID, ErrInvalidConfig)
	}
	return nil
}

// checkScope returns an error when a zone or line has no camera or channel.
func checkScope(kind, id, cameraID, channelID string) error {
	if cameraID == "" || channelID == "" {
		return fmt.Errorf("%s %q has no camera_id or channel_id: %w", kind, id, ErrInvalidConfig)
	}
	return nil
}

// checkPoints returns an error for the first point outside the image.
func checkPoints(kind, id string, points []domain.Position) error {
	for _, p := range points {
		if !inImage(p) {
			return fmt.Errorf("%s %q has point (%v, %v) outside 0 to 1: %w",
				kind, id, p.X, p.Y, ErrInvalidConfig)
		}
	}
	return nil
}

// inImage reports whether p is inside the image, from 0 to 1 on both axes.
// NaN fails every comparison, so a point that is not a number is outside.
func inImage(p domain.Position) bool {
	return p.X >= 0 && p.X <= 1 && p.Y >= 0 && p.Y <= 1
}
