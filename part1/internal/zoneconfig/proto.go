package zoneconfig

import (
	"fmt"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

// FromProto converts a ZoneConfig from Part 3 to a Config. A line without a
// start or an end returns an error wrapping ErrInvalidConfig, since a missing
// point would otherwise read as (0, 0). Replace checks everything else.
func FromProto(pb *part1_part3.ZoneConfig) (Config, error) {
	cfg := Config{Version: pb.GetVersion()}
	for _, z := range pb.GetZones() {
		polygon := make([]domain.Position, 0, len(z.GetPolygon()))
		for _, p := range z.GetPolygon() {
			polygon = append(polygon, domain.Position{X: p.GetX(), Y: p.GetY()})
		}
		cfg.Zones = append(cfg.Zones, Zone{
			CameraID:  z.GetCameraId(),
			ChannelID: z.GetChannelId(),
			Zone:      domain.Zone{ZoneID: z.GetZoneId(), Polygon: polygon},
		})
	}
	for _, l := range pb.GetLines() {
		if l.GetStart() == nil || l.GetEnd() == nil {
			return Config{}, fmt.Errorf("line %q has no start or end: %w", l.GetLineId(), ErrInvalidConfig)
		}
		cfg.Lines = append(cfg.Lines, Line{
			LineID:    l.GetLineId(),
			CameraID:  l.GetCameraId(),
			ChannelID: l.GetChannelId(),
			Start:     domain.Position{X: l.GetStart().GetX(), Y: l.GetStart().GetY()},
			End:       domain.Position{X: l.GetEnd().GetX(), Y: l.GetEnd().GetY()},
		})
	}
	return cfg, nil
}
