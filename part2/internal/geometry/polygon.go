// Package geometry provides 2D spatial primitives and point-in-polygon classification.
package geometry

import "math"

// Position represents normalized coordinates within image space [0.0, 1.0].
type Position struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

const eps = 1e-9

// PointInPolygon tests whether a 2D point falls strictly inside or on the boundary
// of a polygon using ray casting and segment collinearity checks.
// Requirement: U2-14-09
func PointInPolygon(pt Position, vertices []Position) bool {
	n := len(vertices)
	if n < 3 {
		return false
	}

	// First check if the point lies directly on any boundary edge or vertex
	for i := 0; i < n; i++ {
		j := (i + 1) % n
		if isPointOnSegment(pt, vertices[i], vertices[j]) {
			return true
		}
	}

	// Standard ray casting algorithm (even-odd crossing rule)
	inside := false
	j := n - 1
	for i := 0; i < n; i++ {
		xi, yi := vertices[i].X, vertices[i].Y
		xj, yj := vertices[j].X, vertices[j].Y

		// Does edge cross horizontal ray from pt?
		crosses := (yi > pt.Y) != (yj > pt.Y)
		if crosses {
			intersectX := (xj-xi)*(pt.Y-yi)/(yj-yi) + xi
			if pt.X < intersectX {
				inside = !inside
			}
		}
		j = i
	}

	return inside
}

// isPointOnSegment checks whether p lies on the line segment between a and b.
func isPointOnSegment(p, a, b Position) bool {
	// Check bounding box
	minX, maxX := math.Min(a.X, b.X), math.Max(a.X, b.X)
	minY, maxY := math.Min(a.Y, b.Y), math.Max(a.Y, b.Y)

	if p.X < minX-eps || p.X > maxX+eps || p.Y < minY-eps || p.Y > maxY+eps {
		return false
	}

	// Cross product to check collinearity: (b.X - a.X)*(p.Y - a.Y) - (b.Y - a.Y)*(p.X - a.X)
	cross := (b.X-a.X)*(p.Y-a.Y) - (b.Y-a.Y)*(p.X-a.X)
	return math.Abs(cross) <= eps
}

// PolygonArea returns the unsigned area of a simple polygon using the shoelace formula.
// Returns 0 when vertices has fewer than 3 points.
func PolygonArea(vertices []Position) float64 {
	n := len(vertices)
	if n < 3 {
		return 0
	}
	var sum float64
	j := n - 1
	for i := 0; i < n; i++ {
		sum += (vertices[j].X + vertices[i].X) * (vertices[j].Y - vertices[i].Y)
		j = i
	}
	return math.Abs(sum) * 0.5
}
