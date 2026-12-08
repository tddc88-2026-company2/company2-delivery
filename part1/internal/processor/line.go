package processor

import (
	"context"
	"math"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// LineSource gives the lines that are active for a camera's channel at a
// camera time. Cameras share channel IDs, so a line belongs to both.
type LineSource interface {
	Lines(cameraID, channelID string, at time.Time) []domain.Line
}

// StaticLines is a LineSource with a fixed list of lines per camera and
// channel.
type StaticLines map[ZoneScope][]domain.Line

// Lines returns the lines of the camera's channel, whatever the time.
func (l StaticLines) Lines(cameraID, channelID string, _ time.Time) []domain.Line {
	return l[ZoneScope{CameraID: cameraID, ChannelID: channelID}]
}

// SetLineSource sets where the processor gets its lines from. Without a
// source, no line_crossed events are written.
func (p *Processor) SetLineSource(source LineSource) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lines = source
}

// processLines emits line_crossed for each track in the active-track record
// that obs updated and whose ground point has crossed a line since it was
// last on one side of it.
func (p *Processor) processLines(ctx context.Context, obs domain.TrackObservation) {
	if p.lines == nil {
		return
	}
	now, err := time.Parse(time.RFC3339Nano, obs.Timestamp)
	if err != nil {
		return
	}
	lines := p.lines.Lines(obs.CameraID, obs.ChannelID, now)
	for _, state := range p.updatedMicroEventTracks(obs) {
		p.updateLines(ctx, obs, state, lines)
	}
}

// updateLines writes line_crossed for each line whose other side the
// track's ground point is on now, if the path from the last point on the
// first side to this one goes through the line rather than past its end.
// A point closer than sideMargin to the line keeps the side the track had,
// so jitter around the line is not a crossing. A line that is no
// longer configured is forgotten, and a redrawn line starts over from the
// side the track is on, both without an event.
func (p *Processor) updateLines(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	lines []domain.Line,
) {
	point, ok := groundPoint(state.LastDetection)
	if !ok {
		return
	}

	configured := make(map[string]bool)
	for _, line := range lines {
		configured[line.LineID] = true
		p.updateLine(ctx, obs, state, line, point)
	}
	forgetUnconfigured(state.LineSides, configured)
}

// updateLine writes line_crossed when point is on the other side of line
// than the track's last point on a side, and then remembers point's side.
// A point closer than sideMargin to the line changes nothing.
func (p *Processor) updateLine(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	line domain.Line,
	point domain.Position,
) {
	sideB, onSide := sideOf(line, point)
	if !onSide {
		return
	}
	before, known := state.LineSides[line.LineID]
	if known && before.Line == line && before.SideB != sideB {
		if crossing, direction, ok := lineCrossing(line, before, point); ok {
			p.emitLineCrossed(ctx, obs, state, line.LineID, direction, crossing)
		}
	}
	if state.LineSides == nil {
		state.LineSides = make(map[string]domain.LineSide)
	}
	state.LineSides[line.LineID] = domain.LineSide{Line: line, SideB: sideB, Point: point}
}

// lineCrossing returns where the path from before.Point to point crosses
// line, and the direction from before's side. It returns false when the
// path passes the end of the line.
func lineCrossing(
	line domain.Line,
	before domain.LineSide,
	point domain.Position,
) (domain.Position, string, bool) {
	crossing, ok := crossingPoint(line, before.Point, point)
	if !ok {
		return domain.Position{}, "", false
	}
	if before.SideB {
		return crossing, domain.DirectionBToA, true
	}
	return crossing, domain.DirectionAToB, true
}

// cross returns the cross product of the vectors a → b and a → point. In
// image coordinates, where y grows downwards, it is negative when point is
// to the left of a → b as seen in the image and positive when it is to the
// right.
func cross(a, b, point domain.Position) float64 {
	return (b.X-a.X)*(point.Y-a.Y) - (b.Y-a.Y)*(point.X-a.X)
}

// sideOf reports which side of line point is on: side B if sideB, otherwise
// side A. onSide is false when point is closer than sideMargin to the line
// or its extension, or when the line has no length and so no sides.
func sideOf(line domain.Line, point domain.Position) (sideB, onSide bool) {
	length := math.Hypot(line.End.X-line.Start.X, line.End.Y-line.Start.Y)
	if length == 0 {
		return false, false
	}
	// The cross product is the distance from the line times its length.
	distance := cross(line.Start, line.End, point) / length
	if distance >= sideMargin {
		return true, true
	}
	if distance <= -sideMargin {
		return false, true
	}
	return false, false
}

// crossingPoint returns where the path from one side of line to the other,
// from to to, crosses the line, or false when it passes beyond an end of
// the line. A path through an end of the line crosses it.
func crossingPoint(line domain.Line, from, to domain.Position) (domain.Position, bool) {
	// from and to are on opposite sides, so the path crosses the line's
	// extension where the distances to it, cross / length, are in balance.
	fromCross := cross(line.Start, line.End, from)
	toCross := cross(line.Start, line.End, to)
	t := fromCross / (fromCross - toCross)
	point := domain.Position{
		X: from.X + t*(to.X-from.X),
		Y: from.Y + t*(to.Y-from.Y),
	}
	if !onSegment(line.Start, line.End, point) {
		return domain.Position{}, false
	}
	return point, true
}

// emitLineCrossed writes line_crossed for the track and line at this frame,
// with the point where the ground point's path crossed the line.
func (p *Processor) emitLineCrossed(
	ctx context.Context,
	obs domain.TrackObservation,
	state *domain.TrackState,
	lineID, direction string,
	crossing domain.Position,
) {
	event := newEvent(keyOf(obs, state.TrackID), "line_crossed", obs.Timestamp, state.LastDetection)
	event.LineID = lineID
	event.Direction = direction
	event.Position = &crossing
	p.writeEvent(ctx, event)
}
