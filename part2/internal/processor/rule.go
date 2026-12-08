package processor

import (
	"context"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Observation is one measured value for a track, read from InfluxDB by a Rule.
// Start and Time bound the interval the value describes; for instantaneous
// metrics they are equal.
type Observation struct {
	ChannelID  string    `json:"channel_id"`
	ObjectType string    `json:"object_type"`
	TrackID    string    `json:"track_id"`
	Value      float64   `json:"value"`
	Start      time.Time `json:"start"`
	Time       time.Time `json:"time"`
	// Spatial coordinates in normalised image space [0, 1] (U2-14-09)
	Position *geometry.Position
	// Active spatial zone version ID if mapped to a zone (U2-14-09)
	ZoneVersionID *string
	// ZoneID is set by rules that measure time inside one zone (zones.zone_id from
	// Part 1's zone events). The processor maps it to the zone version active at
	// Time, and the observation trains and is compared with that zone's baseline only.
	ZoneID string
	// Metrics are stored in event_metrics when the observation triggers an event.
	Metrics []domain.EventMetric
	// Attributes are rule-specific details merged into EventAttributes.
	Attributes map[string]any
}

// Rule is one micro-event detector. The processor owns the batch loop: it
// groups observations by context (camera, channel, class, weekday, slot),
// trains a percentile baseline per rule and context, and writes anomalies.
// A rule contributes everything that is specific to its metric and event type.
// Adding a micro-event means implementing Rule and registering it; the batch
// loop is not edited.
type Rule interface {
	// Name identifies the rule in logs.
	Name() string
	// RuleVersion is stored on every anomaly and is part of its identity.
	RuleVersion() string
	// MetricName and Unit label the baseline rows the rule writes. Together with
	// EventTypeID they separate this rule's baselines from every other rule's.
	MetricName() string
	Unit() string
	// EventTypeID is the event_types row that the rule's baselines and events
	// belong to for the given object class.
	EventTypeID(objectType string) int16
	// Observations reads the rule's metric from InfluxDB for [start, stop).
	Observations(ctx context.Context, reader repository.InfluxReader, start, stop time.Time) ([]Observation, error)
	// ColdStart returns the demo-stub statistics for a class when no history
	// exists (DEMO_BASELINE_STUBS only).
	ColdStart(objectType string) domain.BaselineStatistics
	// ThresholdFor returns the decision threshold and anomaly category for a
	// class. ok=false means the rule does not evaluate that class.
	ThresholdFor(objectType string, stats domain.BaselineStatistics) (threshold float64, anomalyType string, ok bool)
	// Score is how far above normal a value is, 0.5 to 1.0. threshold is the
	// threshold that was applied, which a user's rule can have set, and baseline
	// is nil when none has been learned and the threshold is the user's own limit.
	Score(value, threshold float64, baseline *domain.BaselineStatistics) float64
	// Explain produces the operator-facing explanation stored with the anomaly.
	Explain(objectType string, value, threshold float64, stats domain.BaselineStatistics, slot int16) string
	// EventAttributes are stored as JSON on the event row.
	EventAttributes(obs Observation) map[string]any
}

// BaselineModel is an optional extension of Rule for a metric whose baseline is
// not a percentile of the raw values. A direction, for example, has no largest
// value: its baseline is a mean direction and the deviations from it. The
// processor uses Statistics instead of its own percentiles when it trains the
// baseline, and Measure before it compares an observation with the threshold.
type BaselineModel interface {
	// Statistics computes the stored statistics from the raw training values
	// of one baseline context. The processor never passes an empty slice.
	Statistics(vals []float64) domain.BaselineStatistics
	// Measure returns the observation as it is compared with the threshold and
	// stored: Value becomes the measure that ThresholdFor's threshold applies
	// to. It is only called when ThresholdFor accepted the statistics.
	Measure(obs Observation, stats domain.BaselineStatistics, threshold float64) Observation
}

// trainingOnlyRule is a Rule whose observations train baselines but are never
// evaluated on their own: the processor skips it in the evaluation loop, and
// another detector reads its baselines.
type trainingOnlyRule interface {
	trainOnly()
}

// DefaultRules returns the rules a production processor trains and evaluates.
// A trainingOnlyRule is trained only. Dwell is measured only inside configured
// zones (ZoneDwellRule): DwellRule's whole-camera track duration is left out, so
// an object outside all zones gets no dwell anomaly (U2-05-07).
func DefaultRules() []Rule {
	return []Rule{ZoneDwellRule{}, FastMovementRule{}, CollisionBrakingRule{}, SuddenMovementRule{}, DirectionChangeRule{}, UnusualDirectionRule{}}
}

// boundingBoxCenter returns the normalised centre point of b, or nil when b is nil.
func boundingBoxCenter(b *repository.BoundingBox) *geometry.Position {
	if b == nil {
		return nil
	}
	return &geometry.Position{
		X: (b.Left + b.Right) / 2,
		Y: (b.Top + b.Bottom) / 2,
	}
}

// boundingBoxGroundPoint returns the normalised ground point (bottom centre) of b,
// or nil when b is nil. Zone membership in both Part 1 and Part 2 uses the ground
// point so a standing object matches the zone under its feet.
func boundingBoxGroundPoint(b *repository.BoundingBox) *geometry.Position {
	if b == nil {
		return nil
	}
	return &geometry.Position{
		X: (b.Left + b.Right) / 2,
		Y: b.Bottom,
	}
}

// zonePoint returns the point that places an event at (x, y) in a zone: the
// ground point of b, the box of the frame (x, y) is from, or (x, y) itself when
// the event has no box.
func zonePoint(x, y float64, b *repository.BoundingBox) (float64, float64) {
	if gp := boundingBoxGroundPoint(b); gp != nil {
		return gp.X, gp.Y
	}
	return x, y
}

// addBoundingBoxAttributes records bounding_box edges and its derived centre position
// in attributes when b is present.
func addBoundingBoxAttributes(attributes map[string]any, b *repository.BoundingBox) {
	pos := boundingBoxCenter(b)
	if pos == nil {
		return
	}
	attributes["bounding_box"] = map[string]any{
		"top": b.Top, "bottom": b.Bottom, "left": b.Left, "right": b.Right,
	}
	attributes["position"] = map[string]any{
		"x": pos.X,
		"y": pos.Y,
	}
}

// isVehicleClass reports whether objectType belongs to one of the supported
// vehicle classes.
func isVehicleClass(objectType string) bool {
	switch normalizedClass(objectType) {
	case "car", "bus", "truck", "bike", "vehicle", "vehicleother":
		return true
	default:
		return false
	}
}
