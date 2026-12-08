package domain

import "time"

// PostureSample is a human's bounding-box aspect ratio, height divided by
// width in normalised image units, at a given camera time.
type PostureSample struct {
	Time  time.Time
	Ratio float64
	// Detection is the detection the ratio was measured on, kept for the
	// bounding box before a posture change.
	Detection Detection
}

// PostureChange is the direction of a change in a human's aspect ratio.
type PostureChange int

const (
	// PostureNone is no posture change in progress. It is the zero value.
	PostureNone PostureChange = iota
	// PostureLower is a box going from tall to wide, as in a fall.
	PostureLower
	// PostureHigher is a box going from wide to tall, as in getting up.
	PostureHigher
)
