package geometry

import (
	"math"
	"testing"
)

// Requirement: U2-14-09
// Tests spatial point-in-polygon classification against normalized coordinates [0, 1].
func TestU2_14_09_PointInPolygon(t *testing.T) {
	// Simple convex square [0.2, 0.2] to [0.8, 0.8]
	square := []Position{
		{X: 0.2, Y: 0.2},
		{X: 0.8, Y: 0.2},
		{X: 0.8, Y: 0.8},
		{X: 0.2, Y: 0.8},
	}

	tests := []struct {
		name     string
		pt       Position
		polygon  []Position
		expected bool
	}{
		{
			name:     "strictly inside square",
			pt:       Position{X: 0.5, Y: 0.5},
			polygon:  square,
			expected: true,
		},
		{
			name:     "strictly outside square left",
			pt:       Position{X: 0.1, Y: 0.5},
			polygon:  square,
			expected: false,
		},
		{
			name:     "strictly outside square right",
			pt:       Position{X: 0.9, Y: 0.5},
			polygon:  square,
			expected: false,
		},
		{
			name:     "strictly outside square top",
			pt:       Position{X: 0.5, Y: 0.1},
			polygon:  square,
			expected: false,
		},
		{
			name:     "strictly outside square bottom",
			pt:       Position{X: 0.5, Y: 0.9},
			polygon:  square,
			expected: false,
		},
		{
			name:     "on edge of square",
			pt:       Position{X: 0.5, Y: 0.2},
			polygon:  square,
			expected: true,
		},
		{
			name:     "on vertex of square",
			pt:       Position{X: 0.2, Y: 0.2},
			polygon:  square,
			expected: true,
		},
		{
			name:     "degenerate polygon with 2 vertices",
			pt:       Position{X: 0.5, Y: 0.5},
			polygon:  []Position{{X: 0.2, Y: 0.2}, {X: 0.8, Y: 0.8}},
			expected: false,
		},
		{
			name:     "empty polygon",
			pt:       Position{X: 0.5, Y: 0.5},
			polygon:  nil,
			expected: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := PointInPolygon(tc.pt, tc.polygon)
			if got != tc.expected {
				t.Errorf("PointInPolygon(%+v, polygon) = %v; want %v", tc.pt, got, tc.expected)
			}
		})
	}
}

// Requirement: U2-14-09
// Tests non-convex L-shaped polygon to verify non-trivial winding ray-casting.
func TestU2_14_09_PointInPolygon_NonConvex(t *testing.T) {
	// L-shaped polygon
	// (0,0) -> (4,0) -> (4,2) -> (2,2) -> (2,4) -> (0,4) -> (0,0) scaled to 0.1x
	lShape := []Position{
		{X: 0.0, Y: 0.0},
		{X: 0.4, Y: 0.0},
		{X: 0.4, Y: 0.2},
		{X: 0.2, Y: 0.2},
		{X: 0.2, Y: 0.4},
		{X: 0.0, Y: 0.4},
	}

	// (0.1, 0.1) is inside bottom-left
	if !PointInPolygon(Position{X: 0.1, Y: 0.1}, lShape) {
		t.Errorf("expected (0.1, 0.1) to be inside L-shape")
	}

	// (0.3, 0.1) is inside bottom-right leg
	if !PointInPolygon(Position{X: 0.3, Y: 0.1}, lShape) {
		t.Errorf("expected (0.3, 0.1) to be inside L-shape")
	}

	// (0.1, 0.3) is inside top-left leg
	if !PointInPolygon(Position{X: 0.1, Y: 0.3}, lShape) {
		t.Errorf("expected (0.1, 0.3) to be inside L-shape")
	}

	// (0.3, 0.3) is in the cut-out corner (outside!)
	if PointInPolygon(Position{X: 0.3, Y: 0.3}, lShape) {
		t.Errorf("expected (0.3, 0.3) in cut-out corner to be outside L-shape")
	}
}

func TestPolygonArea(t *testing.T) {
	if got := PolygonArea([]Position{{X: 0, Y: 0}, {X: 1, Y: 1}}); got != 0 {
		t.Errorf("2-vertex area = %v; want 0", got)
	}
	// Rectangle [0.2, 0.8] x [0.1, 0.5] => 0.6 * 0.4 = 0.24
	rect := []Position{{X: 0.2, Y: 0.1}, {X: 0.8, Y: 0.1}, {X: 0.8, Y: 0.5}, {X: 0.2, Y: 0.5}}
	if got := PolygonArea(rect); math.Abs(got-0.24) > 1e-9 {
		t.Errorf("rectangle area = %v; want 0.24", got)
	}
	// Non-convex L-shape: 0.4*0.4 - 0.2*0.2 = 0.12
	lShape := []Position{
		{X: 0.0, Y: 0.0}, {X: 0.4, Y: 0.0}, {X: 0.4, Y: 0.2},
		{X: 0.2, Y: 0.2}, {X: 0.2, Y: 0.4}, {X: 0.0, Y: 0.4},
	}
	if got := PolygonArea(lShape); math.Abs(got-0.12) > 1e-9 {
		t.Errorf("L-shape area = %v; want 0.12", got)
	}
}
