package processor

import (
	"context"
	"math"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// ZoneSource gives the zones that are active for a camera's channel at a
// camera time. Cameras share channel IDs, so a zone belongs to both.
type ZoneSource interface {
	Zones(cameraID, channelID string, at time.Time) []domain.Zone
}

// ZoneScope is the camera and channel a list of static zones belongs to.
type ZoneScope struct {
	CameraID, ChannelID string
}

// StaticZones is a ZoneSource with a fixed list of zones per camera and
// channel.
type StaticZones map[ZoneScope][]domain.Zone

// Zones returns the zones of the camera's channel, whatever the time.
func (z StaticZones) Zones(cameraID, channelID string, _ time.Time) []domain.Zone {
	return z[ZoneScope{CameraID: cameraID, ChannelID: channelID}]
}

// SetZoneSource sets where the processor gets its zones from. Without a
// source, no zone events are written.
func (p *Processor) SetZoneSource(source ZoneSource) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.zones = source
}

// processZones emits entered_zone and exited_zone for each track in the
// active-track record that obs updated, by comparing the zones its ground
// point is in now with the zones it was in before. Only a track whose class
// is in MicroEventClasses enters a zone, so that a person's Head track does
// not enter the zone a second time. A track that is in a zone leaves it
// whatever its class, so that one the camera has changed to a class outside
// MicroEventClasses, such as Human to Head, still lowers its count.
func (p *Processor) processZones(ctx context.Context, obs domain.TrackObservation) {
	if p.zones == nil {
		return
	}
	now, err := time.Parse(time.RFC3339Nano, obs.Timestamp)
	if err != nil {
		return
	}
	zones := p.zones.Zones(obs.CameraID, obs.ChannelID, now)
	p.forgetRemovedZoneCounts(obs, zones)
	for _, state := range p.updatedTracks(obs) {
		mayEnter := p.motion.allowsMicroEvent(state.LastDetection.ClassType)
		if mayEnter || len(state.InsideZones) > 0 {
			p.updateZones(ctx, obs, state, zones, mayEnter)
		}
	}
}

// updatedMicroEventTracks returns the tracks in the active-track record that
// obs updated and whose class is in MicroEventClasses, once each, in the
// order of their first detection in obs.
func (p *Processor) updatedMicroEventTracks(obs domain.TrackObservation) []*domain.TrackState {
	var states []*domain.TrackState
	for _, state := range p.updatedTracks(obs) {
		if p.motion.allowsMicroEvent(state.LastDetection.ClassType) {
			states = append(states, state)
		}
	}
	return states
}

// updatedTracks returns the tracks in the active-track record that obs
// updated, once each, in the order of their first detection in obs.
func (p *Processor) updatedTracks(obs domain.TrackObservation) []*domain.TrackState {
	var states []*domain.TrackState
	done := make(map[string]bool)
	for _, det := range obs.Detections {
		if done[det.ObjectTrackID] {
			continue
		}
		done[det.ObjectTrackID] = true

		// The key holds obs's camera and channel, so a track of another
		// camera with the same ID is not found
		state, ok := p.tracks[keyOf(obs, det.ObjectTrackID)]
		// A track whose detection was older than its last one is not
		// updated by obs, so its position would be stale
		if !ok || state.LastSeen != obs.Timestamp {
			continue
		}
		states = append(states, state)
	}
	return states
}

// updateZones writes exited_zone for each zone the track has left and
// entered_zone for each zone it has entered, in that order, so that a track
// that steps from one zone into the next leaves the first before it enters
// the second. Each event also changes the zone's count of the track's class
// for zone_object_count. Both events and the count use the class the track
// entered as, also if the camera has changed its class since. Without
// mayEnter, the track only leaves zones. A ground point closer than
// sideMargin to a zone's edge keeps what the track had, so jitter around the
// edge gives no events. A zone that is no longer configured is forgotten
// without an event. A track whose ground point is not a number keeps its
// zones.
func (p *Processor) updateZones(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	zones []domain.Zone,
	mayEnter bool,
) {
	point, ok := groundPoint(state.LastDetection)
	if !ok {
		return
	}
	inside, configured := zonesAt(zones, state.InsideZones, point)
	p.exitZones(ctx, obs, state, zones, inside, point)
	// The counts of a removed zone are already forgotten.
	forgetUnconfigured(state.InsideZones, configured)
	if mayEnter {
		p.enterZones(ctx, obs, state, zones, inside, point)
	}
}

// zonesAt returns the IDs of the zones that point is inside and of all
// zones. A point closer than sideMargin to a zone's edge is inside only if
// was has the zone, so the track keeps what it had.
func zonesAt(
	zones []domain.Zone,
	was map[string]string,
	point domain.Position,
) (inside, configured map[string]bool) {
	inside = make(map[string]bool)
	configured = make(map[string]bool)
	for _, zone := range zones {
		configured[zone.ZoneID] = true
		switch {
		case nearEdge(zone.Polygon, point):
			// Too close to the edge to tell: keep what the track had.
			if _, ok := was[zone.ZoneID]; ok {
				inside[zone.ZoneID] = true
			}
		case polygonContains(zone.Polygon, point):
			inside[zone.ZoneID] = true
		}
	}
	return inside, configured
}

// exitZones writes exited_zone and lowers the count for each zone the
// track was inside and is not inside now.
func (p *Processor) exitZones(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	zones []domain.Zone,
	inside map[string]bool,
	point domain.Position,
) {
	for _, zone := range zones {
		class, was := state.InsideZones[zone.ZoneID]
		if was && !inside[zone.ZoneID] {
			p.emitZoneEvent(ctx, obs, state, "exited_zone", zone.ZoneID, class, point)
			delete(state.InsideZones, zone.ZoneID)
			p.countZone(state, zone.ZoneID, class, -1)
		}
	}
}

// enterZones writes entered_zone and raises the count for each zone the
// track is inside now and was not inside before, with the track's class.
func (p *Processor) enterZones(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	zones []domain.Zone,
	inside map[string]bool,
	point domain.Position,
) {
	for _, zone := range zones {
		if _, was := state.InsideZones[zone.ZoneID]; inside[zone.ZoneID] && !was {
			if state.InsideZones == nil {
				state.InsideZones = make(map[string]string)
			}
			class := state.LastDetection.ClassType
			state.InsideZones[zone.ZoneID] = class
			p.emitZoneEvent(ctx, obs, state, "entered_zone", zone.ZoneID, class, point)
			p.countZone(state, zone.ZoneID, class, +1)
		}
	}
}

// forgetUnconfigured deletes the entries of zones or lines that are no
// longer configured.
func forgetUnconfigured[V any](m map[string]V, configured map[string]bool) {
	for id := range m {
		if !configured[id] {
			delete(m, id)
		}
	}
}

// groundPoint returns the bottom centre of det's bounding box, where the
// object stands, or false when it is not a finite number.
func groundPoint(det domain.Detection) (domain.Position, bool) {
	point := domain.Position{
		X: float64(det.BoundingBoxLeft+det.BoundingBoxRight) / 2,
		Y: float64(det.BoundingBoxBottom),
	}
	if !isFinite(point.X) || !isFinite(point.Y) {
		return domain.Position{}, false
	}
	return point, true
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// polygonContains reports whether point is inside polygon or on its edge.
// It counts how many edges a ray from point to the right crosses: an odd
// number means inside. This also works for concave polygons.
func polygonContains(polygon []domain.Position, point domain.Position) bool {
	if len(polygon) < 3 {
		return false
	}
	inside := false
	for i, j := 0, len(polygon)-1; i < len(polygon); j, i = i, i+1 {
		a, b := polygon[i], polygon[j]
		if onSegment(a, b, point) {
			return true
		}
		if (a.Y > point.Y) != (b.Y > point.Y) {
			crossX := a.X + (point.Y-a.Y)*(b.X-a.X)/(b.Y-a.Y)
			if point.X < crossX {
				inside = !inside
			}
		}
	}
	return inside
}

// segmentTolerance is how far, in normalised image units, a point may be
// from an edge and still be on it, to allow for rounding.
const segmentTolerance = 1e-9

// sideMargin is how far, in normalised image units, a ground point must be
// from a zone's edge or a line before the side it is on counts. Closer than
// that, a track keeps the side it had, so a person standing on an edge or a
// line, whose box jitters a pixel or two, does not cross it back and forth.
const sideMargin = 0.01

// nearEdge reports whether point is closer than sideMargin to an edge of
// polygon.
func nearEdge(polygon []domain.Position, point domain.Position) bool {
	for i, j := 0, len(polygon)-1; i < len(polygon); j, i = i, i+1 {
		if distanceToSegment(polygon[j], polygon[i], point) < sideMargin {
			return true
		}
	}
	return false
}

// distanceToSegment returns the distance from point to the nearest point
// of the segment from a to b.
func distanceToSegment(a, b, point domain.Position) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	t := 0.0
	if lengthSq := dx*dx + dy*dy; lengthSq > 0 {
		t = ((point.X-a.X)*dx + (point.Y-a.Y)*dy) / lengthSq
		t = math.Max(0, math.Min(1, t))
	}
	return math.Hypot(point.X-(a.X+t*dx), point.Y-(a.Y+t*dy))
}

// onSegment reports whether point lies on the edge from a to b.
func onSegment(a, b, point domain.Position) bool {
	cross := (b.X-a.X)*(point.Y-a.Y) - (b.Y-a.Y)*(point.X-a.X)
	if math.Abs(cross) > segmentTolerance {
		return false
	}
	return point.X >= math.Min(a.X, b.X)-segmentTolerance &&
		point.X <= math.Max(a.X, b.X)+segmentTolerance &&
		point.Y >= math.Min(a.Y, b.Y)-segmentTolerance &&
		point.Y <= math.Max(a.Y, b.Y)+segmentTolerance
}

// emitZoneEvent writes entered_zone or exited_zone for the track and zone at
// this frame, as class, with the ground point where it happened.
func (p *Processor) emitZoneEvent(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	eventType, zoneID, class string,
	point domain.Position,
) {
	event := newEvent(keyOf(obs, state.TrackID), eventType, obs.Timestamp, state.LastDetection)
	// The class the track entered as, also if the camera has changed it since.
	event.ObjectType = class
	event.ZoneID = zoneID
	event.Position = &point
	p.writeEvent(ctx, event)
}
