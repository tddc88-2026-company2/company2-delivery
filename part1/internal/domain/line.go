package domain

// Line is a configured virtual line in the image of one camera channel.
type Line struct {
	LineID string
	// Start and End are the ends of the line in normalised image coordinates
	// where (0, 0) is the top-left corner and (1, 1) the bottom-right one.
	// The vector from Start to End gives the line its direction: side A is
	// to the left of it as seen in the image, side B to the right.
	Start Position
	End   Position
}

// Line crossing directions, from the side of the line the track came from
// to the side it went to.
const (
	DirectionAToB = "a_to_b"
	DirectionBToA = "b_to_a"
)

// LineSide is the side of a line a track's ground point was last on, not
// counting frames on the line itself.
type LineSide struct {
	// Line is the line as it was configured then, so that a redrawn line
	// is not mistaken for the track crossing it.
	Line Line
	// SideB is true on side B and false on side A.
	SideB bool
	// Point is the ground point in that frame, where the path to the next
	// side starts.
	Point Position
}
