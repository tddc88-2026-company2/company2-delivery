package domain

// Zone is a configured area in the image of one camera channel.
type Zone struct {
	ZoneID string
	// Polygon is the zone's corners, in order, in normalised image
	// coordinates where (0, 0) is the top-left corner and (1, 1) the
	// bottom-right one. A polygon with fewer than three corners has no inside.
	Polygon []Position
}
