// Package domain defines the core business entities for Part 2.
package domain

import (
	"encoding/json"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
)

// Zone represents a named spatial region defined for a camera and channel.
type Zone struct {
	ZoneID    string    `json:"zone_id"`
	CameraID  string    `json:"camera_id"`
	ChannelID string    `json:"channel_id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// ZoneVersion represents a versioned polygonal boundary of a zone.
type ZoneVersion struct {
	ZoneVersionID string              `json:"zone_version_id"`
	ZoneID        string              `json:"zone_id"`
	VersionNumber int                 `json:"version_number"`
	Polygon       []geometry.Position `json:"polygon"`
	Origin        string              `json:"origin"`
	CreatedAt     time.Time           `json:"created_at"`
	ConfirmedAt   *time.Time          `json:"confirmed_at,omitempty"`
	ValidFrom     time.Time           `json:"valid_from"`
	ValidTo       *time.Time          `json:"valid_to,omitempty"`
}

// Line represents a named spatial tripwire/boundary defined for a camera and channel.
type Line struct {
	LineID    string    `json:"line_id"`
	CameraID  string    `json:"camera_id"`
	ChannelID string    `json:"channel_id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// LineVersion represents a versioned linear boundary of a line (two distinct endpoints).
type LineVersion struct {
	LineVersionID string              `json:"line_version_id"`
	LineID        string              `json:"line_id"`
	VersionNumber int                 `json:"version_number"`
	Points        []geometry.Position `json:"points"`
	Origin        string              `json:"origin"`
	CreatedAt     time.Time           `json:"created_at"`
	ConfirmedAt   *time.Time          `json:"confirmed_at,omitempty"`
	ValidFrom     time.Time           `json:"valid_from"`
	ValidTo       *time.Time          `json:"valid_to,omitempty"`
	// TailgatingEnabled is the line's own setting, lines.tailgating_enabled,
	// the same for all its versions (U2-09-01).
	TailgatingEnabled bool `json:"tailgating_enabled"`
}

// ActiveAt reports whether the version was the zone's polygon at t.
func (z ZoneVersion) ActiveAt(t time.Time) bool { return activeAt(z.ValidFrom, z.ValidTo, t) }

// ActiveAt reports whether the version was the line's position at t.
func (l LineVersion) ActiveAt(t time.Time) bool { return activeAt(l.ValidFrom, l.ValidTo, t) }

// activeAt is the validity rule of zone and line versions: the half-open
// interval [validFrom, validTo), open when validTo is nil, as the
// tstzrange(valid_from, valid_to) of the exclusion constraints on
// zone_versions and line_versions (migration 000013). Those allow one active
// version per zone or line at a time, so a redraw ends the old version at the
// instant the new one starts. Time comparisons are of instants, so the time
// zone of t does not matter.
func activeAt(validFrom time.Time, validTo *time.Time, t time.Time) bool {
	return !validFrom.After(t) && (validTo == nil || validTo.After(t))
}

// BaselineStatistics holds statistical quantiles and metrics serialized as JSONB.
type BaselineStatistics struct {
	Avg float64 `json:"avg"`
	P50 float64 `json:"p50"`
	// P90 is the 90th percentile stored for group movement count baselines (U2-08-02).
	P90 *float64 `json:"p90,omitempty"`
	P95 float64  `json:"p95"`
	P99 float64  `json:"p99"`
	Min float64  `json:"min"`
	Max float64  `json:"max"`
	// MeanDirection is the circular mean direction in degrees [0, 360). Only
	// direction baselines set it; their quantiles then describe the angular
	// deviations from this direction (U2-10-02, U2-10-03).
	MeanDirection *float64 `json:"mean_direction,omitempty"`
	// ResultantLength is the mean resultant length of the historical
	// directions, from 0 (they cancel each other out) to 1 (all the same).
	// Only direction baselines set it. A low value means that MeanDirection is
	// not a usual direction (U2-10-02).
	ResultantLength *float64 `json:"resultant_length,omitempty"`
	// EventCount and ValidHalfHours are set only for the occurrence-rate
	// baseline of a boolean event (T2-18): the events counted and the half
	// hours they were counted in. Avg is then E[X], the events per half hour,
	// and the percentiles do not apply, so they are not stored.
	EventCount     *int64 `json:"event_count,omitempty"`
	ValidHalfHours *int64 `json:"valid_half_hours,omitempty"`
}

// rateStatistics is how a rate baseline's statistics are stored: E[X] as avg
// and its counts, without percentiles (as agreed for T2-18).
type rateStatistics struct {
	Avg            float64 `json:"avg"`
	EventCount     *int64  `json:"event_count"`
	ValidHalfHours *int64  `json:"valid_half_hours"`
}

// MarshalJSON stores a rate baseline without percentiles and every other
// baseline as it always was.
func (s BaselineStatistics) MarshalJSON() ([]byte, error) {
	if s.ValidHalfHours != nil {
		return json.Marshal(rateStatistics{Avg: s.Avg, EventCount: s.EventCount, ValidHalfHours: s.ValidHalfHours})
	}
	type plain BaselineStatistics
	return json.Marshal(plain(s))
}

// BaselineRecord represents the computed statistical baseline for object durations
// partitioned by camera, channel, zone, class, event type, weekday and time slot.
type BaselineRecord struct {
	BaselineID         string             `json:"baseline_id"`
	CameraID           string             `json:"camera_id"`
	ChannelID          string             `json:"channel_id"`
	ZoneVersionID      *string            `json:"zone_version_id,omitempty"`
	ObjectType         string             `json:"object_type"`
	EventTypeID        int16              `json:"event_type_id"`
	MetricName         string             `json:"metric_name"`
	Unit               string             `json:"unit"`
	Weekday            int16              `json:"weekday"`   // 1 = Monday, 7 = Sunday (ISO 8601 weekday)
	TimeSlot           int16              `json:"time_slot"` // 0..47 (30-minute intervals)
	Timezone           string             `json:"timezone"`
	BufferMinutes      int16              `json:"buffer_minutes"`
	TrainingStart      time.Time          `json:"training_start"`
	TrainingEnd        time.Time          `json:"training_end"`
	SampleCount        int64              `json:"sample_count"`
	ValidIntervalCount *int64             `json:"valid_interval_count"`
	Statistics         BaselineStatistics `json:"statistics"`
	// DefaultThreshold is the threshold the rule itself uses for this
	// baseline, such as its P99, so the dashboard can show the threshold
	// that applies without a user's rule. Nil when the rule does not
	// evaluate the baseline (T3-24).
	DefaultThreshold   *float64   `json:"default_threshold,omitempty"`
	CalculationVersion string     `json:"calculation_version"`
	ComputedAt         time.Time  `json:"computed_at"`
	ValidFrom          time.Time  `json:"valid_from"`
	ValidTo            *time.Time `json:"valid_to"`
}

// Modes of a user's threshold rule (threshold_overrides, migration 000023).
const (
	// OverrideDefault uses the rule's own threshold, as without a rule.
	OverrideDefault = "default"
	// OverrideP95 and OverrideP99 use the baseline's percentile.
	OverrideP95 = "p95"
	OverrideP99 = "p99"
	// OverrideValue uses the rule's value, in the baseline's unit.
	OverrideValue = "value"
	// OverrideFlag flags a boolean event, which is also the default.
	OverrideFlag = "flag"
	// OverrideIgnore flags nothing: the events are stored as normal events.
	OverrideIgnore = "ignore"
)

// ThresholdOverride is the user's threshold rule that applies to one context
// (T3-24, design decision AD-16). Part 3 writes the rules; Part 2 only reads
// them, and never changes a baseline because of one.
type ThresholdOverride struct {
	OverrideID string
	Mode       string
	// Value is set for OverrideValue only.
	Value *float64
	// Severity is the severity an OverrideFlag rule gives the boolean
	// events it flags: "low", "medium" or "high". Empty when the
	// rule sets none: the event type's default severity then applies.
	Severity string
}

// TrackAssociation links an event with a track and an explicit role (subject, giver, receiver).
type TrackAssociation struct {
	SourceTrackID string
	ObjectType    string
	Role          string // 'subject', 'giver', 'receiver'
}

// EventRecord represents an event in the events table (associated with anomalies).
type EventRecord struct {
	EventID          string
	EventTypeID      int16
	CameraID         string
	ChannelID        string
	ZoneVersionID    *string
	LineVersionID    *string
	ObjectType       string             // Actual detected object class (e.g. human, vehicle)
	TrackID          string             // Axis source track ID (for event_tracks mapping)
	AssociatedTracks []TrackAssociation // Explicit track mappings (e.g. giver, receiver)
	StartTime        time.Time
	EndTime          *time.Time
	Attributes       map[string]any
	Metrics          []EventMetric
	CreatedAt        time.Time
	IsAnomaly        bool     // U2-19-01, U2-19-02, U2-19-03: whether event was identified as anomaly
	BaselineIDs      []string // U2-19-04: evaluated baseline IDs linked in event_baselines
}

// EventMetric is one measured value of an event, stored in event_metrics.
type EventMetric struct {
	Name  string
	Value float64
	Unit  string
}

// AnomalyRecord represents a detected duration or frequency anomaly.
type AnomalyRecord struct {
	AnomalyID      string
	EventID        string
	BaselineID     string
	ObjectType     string // Actual detected object class (e.g. human, car)
	AnomalyType    string // Anomaly category (e.g. significant_dwell_time)
	ObservedValue  float64
	ThresholdValue *float64 // Threshold the value was compared with: the rule's own (DefaultThreshold) or the user's rule that replaced it (see ThresholdSource)
	BaselineP95    float64  // Baseline P95 quantile
	Score          float64
	ScoreMethod    string
	// ThresholdSource says where ThresholdValue came from:
	// OverrideDefault for the rule's own threshold, or the mode of the user's
	// rule that replaced it (OverrideP95, OverrideP99, OverrideValue). Empty
	// lets the repository decide: default for a percentile anomaly with a
	// threshold, none otherwise.
	ThresholdSource string
	// DefaultThreshold is the rule's own threshold for the baseline when the
	// event was flagged; nil when no baseline had been learned.
	DefaultThreshold *float64
	// Severity is the severity of the user's Flag rule that flagged a
	// boolean event. Empty when no rule set one: the dashboard
	// then shows the event type's default severity.
	Severity    string
	RuleVersion string
	Explanation string
	DetectedAt  time.Time
}
