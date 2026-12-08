// Package synth generates deterministic synthetic track history for Part 2
// tests: weeks of normal tracks for every weekday and 30-minute slot, shaped
// after the replayed camera capture, plus a named scenario of scripted tracks
// that one processor run scores. Everything stays in memory; tests feed the
// fixture through the in-memory reader fakes. See part2/README.md for the
// evidence behind the parameters.
package synth

import (
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	// FrameRate is the camera's scene metadata rate in frames per second;
	// Part 1 counts one observation per frame and durations are multiples
	// of one frame.
	FrameRate = 10.0

	// AnomalyDurationMin and AnomalyDurationMax bound the night-dock human
	// track; the seed picks the value, around the customer's 40 s example.
	AnomalyDurationMin = 32.0
	AnomalyDurationMax = 48.0

	// historyCutoff ends the history two hours before Anchor, so it stays
	// outside the batch Part 2 evaluates with the default one-hour
	// EVENT_LOOKBACK. A test that sets a longer EVENT_LOOKBACK must raise the
	// cutoff to at least that lookback, or the history between the start of
	// the lookback and the cutoff is neither trained on nor evaluated.
	historyCutoff = 2 * time.Hour

	// bufferMinutes mirrors Part 2's +-1 hour context smoothing.
	bufferMinutes = 60

	// scenarioLead is how long before the anchor the scripted tracks end.
	scenarioLead = 90 * time.Second
)

// Config controls the generated fixture. Zero values take the defaults
// documented on each field; Anchor is required.
type Config struct {
	Seed          int64          // random seed; same seed and config give identical tracks
	Weeks         int            // weeks of history before Anchor (default 8)
	Channels      []string       // camera channel tags; scripted tracks use the first (default ["1"])
	TracksPerSlot int            // daytime Human tracks per 30-minute slot (default 6); other classes scale by their weight
	Classes       []string       // object classes to generate (default Human, Head, unknown); a scenario adds the class it needs
	Scenario      string         // scenario name (default night-dock)
	Anchor        time.Time      // "now": history ends two hours before it, scripted tracks end minutes before it
	Location      *time.Location // local timezone for slot-of-day profiles (default UTC)
}

// Track is one finished track with the field set Part 1 writes to track_features.
type Track struct {
	ChannelID         string
	TrackID           string
	ObjectType        string
	EndTime           time.Time
	Duration          float64
	ObservationCount  int
	StartX, StartY    float64
	EndX, EndY        float64
	AverageImageSpeed float64
	MaximumImageSpeed float64
}

// Stats are the percentiles Part 2 learns for one context, computed with the
// same context selection and interpolation as the processor.
type Stats struct {
	Count         int
	P50, P95, P99 float64
}

// Expected is a scripted track together with the outcome Part 2 must produce
// for it given the generated history.
type Expected struct {
	Track       Track
	AnomalyType string
	Threshold   float64
	Stats       Stats
}

// Scenario names a scripted set of tracks and the story it demonstrates.
type Scenario struct {
	Name    string
	Story   string
	Outcome string
}

// Fixture separates training history from the evaluation batch.
type Fixture struct {
	Scenario  Scenario
	History   []Track    // normal tracks older than Anchor minus two hours
	Normal    []Track    // normal tracks in the last minutes before Anchor; must not be flagged
	Anomalies []Expected // scripted tracks ending shortly before Anchor; must be flagged
}

// Batch returns the tracks of the evaluation batch: normal ones and scripted ones.
func (f Fixture) Batch() []Track {
	out := slices.Clone(f.Normal)
	for _, a := range f.Anomalies {
		out = append(out, a.Track)
	}
	return out
}

// All returns every track of the fixture in write order.
func (f Fixture) All() []Track {
	return append(slices.Clone(f.History), f.Batch()...)
}

var scenarios = []Scenario{
	{
		Name:    "night-dock",
		Story:   "a person stands about 40 s at the loading dock, the customer's 03:00 loitering example, scheduled in the anchor slot",
		Outcome: "one significant_dwell_time anomaly with score 1.0 against the Human P99 of the anchor context",
	},
	{
		Name:    "closing-time",
		Story:   "a person lingers at the entrance 25 % longer than the Human P99 while another stays between P95 and P99",
		Outcome: "exactly one significant_dwell_time anomaly; the elevated track is below the threshold and is not stored",
	},
	{
		Name:    "quiet",
		Story:   "only ordinary tracks end before the anchor",
		Outcome: "baselines are written for the batch contexts and no anomaly is stored",
	},
}

// Scenarios lists the selectable scenarios in display order.
func Scenarios() []Scenario { return slices.Clone(scenarios) }

// class holds the per-class generation parameters. Durations are seconds;
// positions and speeds are in normalised image coordinates (0..1 per axis).
type class struct {
	name        string  // spelling the camera reports in class.type
	weight      float64 // tracks per slot relative to Human
	dayMedian   float64 // median duration by day
	nightMedian float64 // median duration at night (22:00-06:00)
	sigma       float64 // log-normal spread of the duration
	minDuration float64
	maxDuration float64
	halfW       float64 // half bounding-box width: box centres stay this far from the frame edge
	halfH       float64 // half bounding-box height
	jitter      float64 // path length per second Part 1 accumulates from box jitter while the object barely moves
	maxRatio    float64 // median maximum/average speed ratio
	fragment    bool    // short stationary fragment that never crosses the frame
}

var classTable = []class{
	{name: "Human", weight: 1, dayMedian: 7, nightMedian: 2.4, sigma: 0.55, minDuration: 0.5, maxDuration: 35,
		halfW: 0.15, halfH: 0.42, jitter: 0.14, maxRatio: 6},
	{name: "Head", weight: 2, dayMedian: 4, nightMedian: 2, sigma: 0.6, minDuration: 0.3, maxDuration: 20,
		halfW: 0.07, halfH: 0.18, jitter: 0.12, maxRatio: 5},
	{name: "unknown", weight: 4, dayMedian: 0.4, nightMedian: 0.4, sigma: 0.9, minDuration: 0.1, maxDuration: 5,
		halfW: 0.02, halfH: 0.055, jitter: 0.012, maxRatio: 1.5, fragment: true},
}

// point is a position in normalised image coordinates.
type point struct{ x, y float64 }

// dockSpot is where the loading-dock loiterer stands.
var dockSpot = point{0.72, 0.55}

// Generate builds the fixture for cfg. It never reads the wall clock.
func Generate(cfg Config) (Fixture, error) {
	cfg = withDefaults(cfg)
	if cfg.Anchor.IsZero() {
		return Fixture{}, fmt.Errorf("synth: anchor time is required")
	}
	scenario, ok := findScenario(cfg.Scenario)
	if !ok {
		return Fixture{}, fmt.Errorf("synth: unknown scenario %q (%s)", cfg.Scenario, strings.Join(scenarioNames(), ", "))
	}
	classes, err := resolveClasses(cfg.Classes, scenario.Name)
	if err != nil {
		return Fixture{}, err
	}
	for i, ch := range cfg.Channels {
		if strings.TrimSpace(ch) == "" {
			return Fixture{}, fmt.Errorf("synth: channel %d is empty", i)
		}
	}
	g := &generator{cfg: cfg, classes: classes, rng: rand.New(rand.NewPCG(uint64(cfg.Seed), uint64(cfg.Seed)))}
	f := Fixture{Scenario: scenario, History: g.history()}
	f.Normal = g.normal(f.History)
	g.script(&f)
	return f, nil
}

// AsDurations converts tracks to the records Part 2 reads from InfluxDB.
func AsDurations(tracks []Track) []repository.TrackDuration {
	out := make([]repository.TrackDuration, 0, len(tracks))
	for _, t := range tracks {
		out = append(out, repository.TrackDuration{
			ChannelID: t.ChannelID, ObjectType: t.ObjectType, TrackID: t.TrackID,
			Duration: t.Duration, Time: t.EndTime,
		})
	}
	return out
}

func withDefaults(cfg Config) Config {
	if cfg.Weeks <= 0 {
		cfg.Weeks = 8
	}
	if len(cfg.Channels) == 0 {
		cfg.Channels = []string{"1"}
	}
	if cfg.TracksPerSlot <= 0 {
		cfg.TracksPerSlot = 6
	}
	if len(cfg.Classes) == 0 {
		cfg.Classes = []string{"Human", "Head", "unknown"}
	}
	if cfg.Scenario == "" {
		cfg.Scenario = scenarios[0].Name
	}
	if cfg.Location == nil {
		cfg.Location = time.UTC
	}
	return cfg
}

func findScenario(name string) (Scenario, bool) {
	for _, s := range scenarios {
		if s.Name == name {
			return s, true
		}
	}
	return Scenario{}, false
}

func scenarioNames() []string {
	names := make([]string, 0, len(scenarios))
	for _, s := range scenarios {
		names = append(names, s.Name)
	}
	return names
}

// scenarioClass is the object class each scenario scripts.
func scenarioClass(name string) string {
	switch name {
	case "quiet":
		return ""
	default:
		return "Human"
	}
}

// resolveClasses maps the requested names (any letter case) onto the class
// table in table order and adds the class the scenario scripts.
func resolveClasses(names []string, scenario string) ([]class, error) {
	wanted := map[string]bool{}
	for _, n := range names {
		wanted[strings.ToLower(strings.TrimSpace(n))] = true
	}
	if c := scenarioClass(scenario); c != "" {
		wanted[strings.ToLower(c)] = true
	}
	var out []class
	for _, c := range classTable {
		if wanted[strings.ToLower(c.name)] {
			out = append(out, c)
			delete(wanted, strings.ToLower(c.name))
		}
	}
	if len(wanted) > 0 {
		unknown := slices.Sorted(maps.Keys(wanted))
		return nil, fmt.Errorf("synth: unsupported class %q (%s)", unknown[0], strings.Join(classNames(), ", "))
	}
	return out, nil
}

func classNames() []string {
	names := make([]string, 0, len(classTable))
	for _, c := range classTable {
		names = append(names, c.name)
	}
	return names
}

func classByName(name string) class {
	for _, c := range classTable {
		if strings.EqualFold(c.name, name) {
			return c
		}
	}
	return classTable[0]
}

type generator struct {
	cfg     Config
	classes []class
	rng     *rand.Rand
}

// weekProfile is the small week-to-week variation of traffic and dwell.
type weekProfile struct{ activity, dwell float64 }

// history covers every 30-minute slot of every local day from Weeks weeks
// before Anchor up to the cutoff, so any context Part 2 evaluates has samples.
func (g *generator) history() []Track {
	cutoff := g.cfg.Anchor.Add(-historyCutoff)
	local := g.cfg.Anchor.In(g.cfg.Location)
	weeks := make([]weekProfile, g.cfg.Weeks+1)
	for i := range weeks {
		weeks[i] = weekProfile{activity: 0.85 + 0.3*g.rng.Float64(), dwell: 0.95 + 0.1*g.rng.Float64()}
	}
	var tracks []Track
	for dayOffset := -7 * g.cfg.Weeks; dayOffset <= 0; dayOffset++ {
		week := weeks[(dayOffset+7*g.cfg.Weeks)/7]
		for slot := 0; slot < 48; slot++ {
			slotStart := time.Date(local.Year(), local.Month(), local.Day()+dayOffset, slot/2, (slot%2)*30, 0, 0, g.cfg.Location)
			for _, channel := range g.cfg.Channels {
				for _, c := range g.classes {
					for i := 0; i < g.slotTracks(c, slotStart, week); i++ {
						end := slotStart.Add(time.Duration(g.rng.Int64N(int64(30 * time.Minute))))
						track := g.track(channel, c, end, g.duration(c, end, week, g.rng.NormFloat64()))
						if end.Before(cutoff) {
							tracks = append(tracks, track)
						}
					}
				}
			}
		}
	}
	return tracks
}

// normal draws the ordinary tracks of the batch: a handful per class and
// channel in the last minutes before Anchor. Each duration is drawn below
// the class median and then capped at the threshold Part 2 learns from history
// for that track's context, so a sparse context with a low percentile cannot
// turn an ordinary track into an anomaly.
func (g *generator) normal(history []Track) []Track {
	week := weekProfile{activity: 1, dwell: 1}
	var tracks []Track
	for _, channel := range g.cfg.Channels {
		for _, c := range g.classes {
			n := int(math.Max(2, math.Min(4, math.Round(2*c.weight))))
			for i := 1; i <= n; i++ {
				end := g.cfg.Anchor.Add(-time.Duration(i+1)*time.Minute - 20*time.Second)
				duration := g.duration(c, end, week, -math.Abs(g.rng.NormFloat64()))
				tracks = append(tracks, g.track(channel, c, end, belowThreshold(history, channel, c.name, end, duration, g.cfg.Location)))
			}
		}
	}
	return tracks
}

// belowThreshold caps duration at the learned threshold of its context, rounded
// down to a whole frame. Part 2 flags only observations strictly above the
// threshold, so a duration equal to it stays normal. A context without history
// has no threshold and the duration is returned unchanged.
func belowThreshold(history []Track, channel, class string, end time.Time, duration float64, loc *time.Location) float64 {
	stats := ContextStats(history, channel, class, end, loc)
	threshold, _ := Threshold(class, stats)
	if stats.Count == 0 || duration <= threshold {
		return duration
	}
	return math.Floor(threshold*FrameRate) / FrameRate
}

// script adds the scenario's tracks on the first channel and records the
// outcome Part 2 must produce for them.
func (g *generator) script(f *Fixture) {
	channel := g.cfg.Channels[0]
	end := g.cfg.Anchor.Add(-scenarioLead)
	switch f.Scenario.Name {
	case "night-dock":
		duration := quantise(AnomalyDurationMin + g.rng.Float64()*(AnomalyDurationMax-AnomalyDurationMin))
		f.Anomalies = append(f.Anomalies, g.expect(f.History, g.dwell(channel, classByName("Human"), end, duration, dockSpot)))
	case "closing-time":
		human := classByName("Human")
		stats := ContextStats(f.History, channel, human.name, end, g.cfg.Location)
		f.Anomalies = append(f.Anomalies, g.expect(f.History, g.dwell(channel, human, end, quantise(stats.P99*1.25), dockSpot)))
		elevatedEnd := end.Add(-time.Minute)
		elevatedDuration := belowThreshold(f.History, channel, human.name, elevatedEnd, quantise((stats.P95+stats.P99)/2), g.cfg.Location)
		f.Normal = append(f.Normal, g.dwell(channel, human, elevatedEnd, elevatedDuration, dockSpot))
	}
}

func (g *generator) expect(history []Track, t Track) Expected {
	stats := ContextStats(history, t.ChannelID, t.ObjectType, t.EndTime, g.cfg.Location)
	threshold, anomalyType := Threshold(t.ObjectType, stats)
	return Expected{Track: t, AnomalyType: anomalyType, Threshold: threshold, Stats: stats}
}

// slotTracks is the number of tracks of class c in the 30-minute slot
// starting at slotStart: the daytime weekday rate scaled by class weight,
// hour of day, weekday and week, rounded at random and never below one so
// every context has samples.
func (g *generator) slotTracks(c class, slotStart time.Time, week weekProfile) int {
	n := float64(g.cfg.TracksPerSlot) * c.weight * activity(slotStart.Hour()) * dayActivity(slotStart.Weekday()) * week.activity
	return int(math.Max(1, math.Floor(n+g.rng.Float64())))
}

// duration draws a right-skewed dwell time for class c ending at end: a
// log-normal around the hour's median with the class spread, clipped to the
// class range and quantised to whole frames. z is the standard normal draw.
func (g *generator) duration(c class, end time.Time, week weekProfile, z float64) float64 {
	local := end.In(g.cfg.Location)
	median := dwellMedian(c, local.Hour()) * dayDwell(local.Weekday()) * week.dwell
	d := median * math.Exp(c.sigma*z)
	return quantise(math.Min(c.maxDuration, math.Max(c.minDuration, d)))
}

// quantise rounds a duration to whole frames, as Part 1 measures it.
func quantise(seconds float64) float64 {
	return math.Round(seconds*FrameRate) / FrameRate
}

// track builds a normal track: fragments jitter around one spot, everything
// else enters at one edge and leaves at another or disappears mid-frame.
func (g *generator) track(channel string, c class, end time.Time, duration float64) Track {
	var start, stop point
	switch {
	case c.fragment:
		start = g.insidePoint(c)
		disp := math.Min(0.15, 0.007*math.Exp(g.rng.NormFloat64()))
		angle := g.rng.Float64() * 2 * math.Pi
		stop = clampPoint(c, point{start.x + disp*math.Cos(angle), start.y + disp*math.Sin(angle)})
	default:
		edge := g.rng.IntN(4)
		start = g.edgePoint(c, edge)
		if g.rng.Float64() < 0.2 {
			stop = g.insidePoint(c)
		} else {
			stop = g.edgePoint(c, (edge+1+g.rng.IntN(3))%4)
		}
	}
	return g.build(channel, c, end, duration, start, stop)
}

// dwell builds a track that enters at an edge and ends at spot after duration.
func (g *generator) dwell(channel string, c class, end time.Time, duration float64, spot point) Track {
	start := g.edgePoint(c, g.rng.IntN(4))
	return g.build(channel, c, end, duration, start, clampPoint(c, spot))
}

// build derives observation count and speeds the way Part 1 does: one
// observation per frame, average speed from the accumulated path (straight
// distance with some wander plus box jitter) over the duration, and a maximum
// a few times the average.
func (g *generator) build(channel string, c class, end time.Time, duration float64, start, stop point) Track {
	frames := int(math.Round(duration * FrameRate))
	path := math.Hypot(stop.x-start.x, stop.y-start.y)*(1+0.3*g.rng.Float64()) + c.jitter*duration
	avg, maxSpeed := 0.0, 0.0
	if duration > 0 {
		avg = path / duration
		maxSpeed = avg * math.Min(12, math.Max(1.2, c.maxRatio*math.Exp(0.6*g.rng.NormFloat64())))
	}
	return Track{
		ChannelID:         channel,
		TrackID:           g.trackID(),
		ObjectType:        c.name,
		EndTime:           end,
		Duration:          duration,
		ObservationCount:  frames + 1,
		StartX:            round4(start.x),
		StartY:            round4(start.y),
		EndX:              round4(stop.x),
		EndY:              round4(stop.y),
		AverageImageSpeed: avg,
		MaximumImageSpeed: maxSpeed,
	}
}

// trackID returns a random UUID version 4 string, as the camera assigns to
// object_track_id, drawn from the seeded generator.
func (g *generator) trackID() string {
	var b [16]byte
	for i := range b {
		b[i] = byte(g.rng.UintN(256))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// edgePoint is a box centre on one edge of the frame (0 left, 1 top, 2 right,
// 3 bottom), inset by the half box size so the box is inside the frame.
func (g *generator) edgePoint(c class, edge int) point {
	along := g.rng.Float64()
	switch edge {
	case 0:
		return point{c.halfW, c.halfH + along*(1-2*c.halfH)}
	case 1:
		return point{c.halfW + along*(1-2*c.halfW), c.halfH}
	case 2:
		return point{1 - c.halfW, c.halfH + along*(1-2*c.halfH)}
	default:
		return point{c.halfW + along*(1-2*c.halfW), 1 - c.halfH}
	}
}

func (g *generator) insidePoint(c class) point {
	return point{c.halfW + g.rng.Float64()*(1-2*c.halfW), c.halfH + g.rng.Float64()*(1-2*c.halfH)}
}

func clampPoint(c class, p point) point {
	return point{math.Max(c.halfW, math.Min(1-c.halfW, p.x)), math.Max(c.halfH, math.Min(1-c.halfH, p.y))}
}

func round4(v float64) float64 { return math.Round(v*1e4) / 1e4 }

// activity is the slot-of-day traffic profile: how busy an hour is relative to
// the daytime peak. Nights are quiet.
func activity(hour int) float64 {
	switch {
	case hour < 6:
		return 0.2
	case hour < 9, hour >= 18 && hour < 22:
		return 0.6
	case hour >= 22:
		return 0.3
	default:
		return 1.0
	}
}

// dayActivity scales traffic by weekday: weekends are quieter.
func dayActivity(day time.Weekday) float64 {
	switch day {
	case time.Saturday:
		return 0.6
	case time.Sunday:
		return 0.45
	default:
		return 1.0
	}
}

// dayDwell scales dwell by weekday: weekend visitors linger a little longer.
func dayDwell(day time.Weekday) float64 {
	if day == time.Saturday || day == time.Sunday {
		return 1.15
	}
	return 1.0
}

func isNight(hour int) bool { return hour < 6 || hour >= 22 }

// dwellMedian is the class median duration at the given hour: the night
// value at night, the day value in office hours and the geometric mean of
// both in the morning and evening shoulders.
func dwellMedian(c class, hour int) float64 {
	switch {
	case isNight(hour):
		return c.nightMedian
	case hour < 9, hour >= 18:
		return math.Sqrt(c.dayMedian * c.nightMedian)
	default:
		return c.dayMedian
	}
}

// ContextStats computes the percentiles Part 2 would learn for a track of
// class on channel ending at `at`: history on the same channel and class
// whose local time falls on the same ISO weekday within the track's 30-minute
// slot widened by one hour on each side.
func ContextStats(history []Track, channel, class string, at time.Time, loc *time.Location) Stats {
	local := at.In(loc)
	weekday, slot := local.Weekday(), (local.Hour()*60+local.Minute())/30
	var vals []float64
	for _, t := range history {
		if t.ChannelID == channel && strings.EqualFold(t.ObjectType, class) && inContext(t.EndTime.In(loc), weekday, slot) {
			vals = append(vals, t.Duration)
		}
	}
	sort.Float64s(vals)
	return Stats{Count: len(vals), P50: percentile(vals, 50), P95: percentile(vals, 95), P99: percentile(vals, 99)}
}

// inContext mirrors Part 2's historical context test, including the buffer
// wrapping across midnight into the neighbouring day.
func inContext(local time.Time, weekday time.Weekday, slot int) bool {
	minute := local.Hour()*60 + local.Minute()
	for _, dayOffset := range []int{-1, 0, 1} {
		relative := minute - dayOffset*24*60
		if local.AddDate(0, 0, dayOffset).Weekday() == weekday &&
			relative >= slot*30-bufferMinutes && relative < slot*30+30+bufferMinutes {
			return true
		}
	}
	return false
}

// percentile interpolates linearly between sorted values, as Part 2 does.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := p / 100 * float64(len(sorted)-1)
	lower := int(idx)
	if lower+1 >= len(sorted) {
		return sorted[lower]
	}
	w := idx - float64(lower)
	return sorted[lower]*(1-w) + sorted[lower+1]*w
}

// Threshold applies Part 2's decision rule to the classes the fixture
// generates: all classes are flagged above P99.
func Threshold(class string, s Stats) (float64, string) {
	if strings.EqualFold(class, "human") {
		return s.P99, "significant_dwell_time"
	}
	return s.P99, "unusually_long_duration"
}

// Describe summarises a fixture as text, for test failure messages and
// debugging. With summary it adds the percentiles of each channel and class
// context at the normal batch, so the thresholds the fixture produces can be
// checked.
func Describe(f Fixture, loc *time.Location, summary bool) string {
	var b strings.Builder
	counts := map[string]int{}
	for _, t := range f.History {
		counts[t.ObjectType]++
	}
	names := make([]string, 0, len(counts))
	for k := range counts {
		names = append(names, k)
	}
	slices.Sort(names)
	fmt.Fprintf(&b, "history: %d tracks", len(f.History))
	for _, k := range names {
		fmt.Fprintf(&b, " (%s=%d)", k, counts[k])
	}
	fmt.Fprintf(&b, "\nnormal batch: %d tracks\nscenario %s: %s\nexpected: %s\n", len(f.Normal), f.Scenario.Name, f.Scenario.Story, f.Scenario.Outcome)
	for _, a := range f.Anomalies {
		local := a.Track.EndTime.In(loc)
		fmt.Fprintf(&b, "  %s %s %.1fs ending %s (%s, slot %d) > %s threshold %.1fs (context n=%d p50=%.1f p95=%.1f p99=%.1f)\n",
			a.Track.ObjectType, a.Track.TrackID, a.Track.Duration, local.Format(time.RFC3339), local.Weekday(),
			(local.Hour()*60+local.Minute())/30, a.AnomalyType, a.Threshold, a.Stats.Count, a.Stats.P50, a.Stats.P95, a.Stats.P99)
	}
	if !summary {
		return b.String()
	}
	anchorContext := map[string]Stats{}
	for _, t := range f.Normal {
		key := t.ChannelID + "/" + t.ObjectType
		if _, done := anchorContext[key]; !done {
			anchorContext[key] = ContextStats(f.History, t.ChannelID, t.ObjectType, t.EndTime, loc)
		}
	}
	keys := make([]string, 0, len(anchorContext))
	for k := range anchorContext {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	b.WriteString("anchor context (channel/class: samples p50 p95 p99):\n")
	for _, k := range keys {
		s := anchorContext[k]
		fmt.Fprintf(&b, "  %s: n=%d p50=%.1f p95=%.1f p99=%.1f\n", k, s.Count, s.P50, s.P95, s.P99)
	}
	return b.String()
}
