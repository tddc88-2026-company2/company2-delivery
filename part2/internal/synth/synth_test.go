package synth

import (
	"math"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

var stockholm = mustLocation("Europe/Stockholm")

func mustLocation(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// testConfig anchors on a Tuesday at 03:04 local time, the customer's
// night-time example, with two weeks of light history.
func testConfig(seed int64) Config {
	return Config{Seed: seed, Weeks: 2, TracksPerSlot: 4, Anchor: time.Date(2026, 10, 13, 3, 4, 0, 0, stockholm), Location: stockholm}
}

func generate(t *testing.T, cfg Config) Fixture {
	t.Helper()
	f, err := Generate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestGenerate_SameSeedIsDeterministic(t *testing.T) {
	first := generate(t, testConfig(7))

	second := generate(t, testConfig(7))
	other := generate(t, testConfig(8))

	if !reflect.DeepEqual(first, second) {
		t.Fatal("same seed produced different fixtures")
	}
	if reflect.DeepEqual(first.History, other.History) {
		t.Fatal("different seeds produced identical history")
	}
	if first.Anomalies[0].Track.TrackID == other.Anomalies[0].Track.TrackID {
		t.Fatal("different seeds produced the same scripted track id")
	}
}

func TestGenerate_TracksLookLikePart1Features(t *testing.T) {
	cfg := testConfig(1)
	cfg.Classes = []string{"Human", "Head", "unknown"}
	cfg.Channels = []string{"1", "2"}
	uuidV4 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

	fixture := generate(t, cfg)

	cutoff := cfg.Anchor.Add(-2 * time.Hour)
	seen := map[string]bool{}
	perChannel := map[string]int{}
	for _, track := range fixture.History {
		if !track.EndTime.Before(cutoff) {
			t.Errorf("history track %s ends at %s, inside the evaluation batch", track.TrackID, track.EndTime)
		}
		perChannel[track.ChannelID]++
	}
	for _, track := range fixture.Normal {
		if !track.EndTime.After(cfg.Anchor.Add(-10*time.Minute)) || !track.EndTime.Before(cfg.Anchor) {
			t.Errorf("normal track %s ends at %s, not in the last minutes before the anchor", track.TrackID, track.EndTime)
		}
	}
	for _, track := range fixture.All() {
		if !uuidV4.MatchString(track.TrackID) {
			t.Errorf("track id %q is not a UUID v4", track.TrackID)
		}
		if seen[track.TrackID] {
			t.Errorf("track id %q is used twice", track.TrackID)
		}
		seen[track.TrackID] = true
		if track.ChannelID != "1" && track.ChannelID != "2" {
			t.Errorf("track %s on unexpected channel %q", track.TrackID, track.ChannelID)
		}
		assertFeatureShape(t, track)
	}
	if perChannel["1"] == 0 || perChannel["2"] == 0 {
		t.Errorf("history per channel = %v; want both channels covered", perChannel)
	}
}

func assertFeatureShape(t *testing.T, track Track) {
	t.Helper()
	c := classByName(track.ObjectType)
	if c.name != track.ObjectType {
		t.Errorf("%s has object type %q, not the camera spelling %q", track.TrackID, track.ObjectType, c.name)
	}
	normal := track.Duration >= c.minDuration && track.Duration <= c.maxDuration
	scripted := track.Duration >= AnomalyDurationMin && track.Duration <= AnomalyDurationMax
	if !normal && !scripted && track.Duration < c.maxDuration {
		t.Errorf("%s %s duration %.1f outside [%.1f, %.1f]", track.ObjectType, track.TrackID, track.Duration, c.minDuration, c.maxDuration)
	}
	frames := math.Round(track.Duration * FrameRate)
	if math.Abs(track.Duration-frames/FrameRate) > 1e-9 {
		t.Errorf("%s duration %.3f is not a whole number of frames", track.TrackID, track.Duration)
	}
	if track.ObservationCount != int(frames)+1 {
		t.Errorf("%s observation_count %d; want %d for %.1f s at %v fps", track.TrackID, track.ObservationCount, int(frames)+1, track.Duration, FrameRate)
	}
	for name, v := range map[string]float64{"start_x": track.StartX, "start_y": track.StartY, "end_x": track.EndX, "end_y": track.EndY} {
		if v < 0 || v > 1 {
			t.Errorf("%s %s = %.3f outside the frame", track.TrackID, name, v)
		}
	}
	if track.StartX < c.halfW-1e-9 || track.StartX > 1-c.halfW+1e-9 || track.StartY < c.halfH-1e-9 || track.StartY > 1-c.halfH+1e-9 {
		t.Errorf("%s %s starts at (%.3f, %.3f); the box centre must stay %.2f/%.2f from the edge", track.ObjectType, track.TrackID, track.StartX, track.StartY, c.halfW, c.halfH)
	}
	displacement := math.Hypot(track.EndX-track.StartX, track.EndY-track.StartY)
	if track.Duration > 0 && track.AverageImageSpeed*track.Duration < displacement-1e-3 {
		t.Errorf("%s average speed %.3f over %.1f s cannot cover displacement %.3f", track.TrackID, track.AverageImageSpeed, track.Duration, displacement)
	}
	if track.MaximumImageSpeed < track.AverageImageSpeed {
		t.Errorf("%s maximum speed %.3f below average %.3f", track.TrackID, track.MaximumImageSpeed, track.AverageImageSpeed)
	}
}

func TestGenerate_WeeklyRhythm(t *testing.T) {
	cfg := testConfig(3)
	cfg.Classes = []string{"Human"}

	fixture := generate(t, cfg)

	var day, night, weekday, weekend []float64
	for _, track := range fixture.History {
		local := track.EndTime.In(stockholm)
		if isNight(local.Hour()) {
			night = append(night, track.Duration)
		} else if local.Hour() >= 9 && local.Hour() < 18 {
			day = append(day, track.Duration)
		}
		if local.Weekday() == time.Saturday || local.Weekday() == time.Sunday {
			weekend = append(weekend, track.Duration)
		} else {
			weekday = append(weekday, track.Duration)
		}
	}
	// Nights span 8 hours and office hours 9, so compare per hour.
	if float64(len(night))/8 >= float64(len(day))/9 {
		t.Errorf("night has %d tracks and day %d; want nights quieter per hour", len(night), len(day))
	}
	if median(night) >= median(day) {
		t.Errorf("night median %.1f s >= day median %.1f s; want shorter dwell at night", median(night), median(day))
	}
	// Two weeks hold 4 weekend days and 11 weekdays (the anchor day included).
	if float64(len(weekend))/4 >= float64(len(weekday))/11 {
		t.Errorf("weekend has %d tracks over 4 days and weekdays %d over 11; want quieter weekends", len(weekend), len(weekday))
	}
}

func TestGenerate_ScenariosProduceTheExpectedOutcome(t *testing.T) {
	cases := map[string]struct {
		anomalies int
		class     string
		anomaly   string
		classes   []string
	}{
		"night-dock":   {anomalies: 1, class: "Human", anomaly: "significant_dwell_time", classes: []string{"Human", "Head", "unknown"}},
		"closing-time": {anomalies: 1, class: "Human", anomaly: "significant_dwell_time", classes: []string{"Human", "Head", "unknown"}},
		"quiet":        {anomalies: 0, classes: []string{"Human", "Head", "unknown"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(5)
			cfg.Scenario = name

			fixture := generate(t, cfg)

			if fixture.Scenario.Name != name || len(fixture.Anomalies) != tc.anomalies {
				t.Fatalf("scenario %s produced %d scripted tracks; want %d", fixture.Scenario.Name, len(fixture.Anomalies), tc.anomalies)
			}
			if got := historyClasses(fixture.History); !reflect.DeepEqual(got, tc.classes) {
				t.Errorf("history classes = %v; want %v", got, tc.classes)
			}
			for _, a := range fixture.Anomalies {
				stats := referenceStats(fixture.History, a.Track, stockholm)
				threshold, anomalyType := Threshold(a.Track.ObjectType, stats)
				if a.Track.ObjectType != tc.class || a.AnomalyType != tc.anomaly || anomalyType != tc.anomaly {
					t.Errorf("scripted %s track expects %s; want %s %s", a.Track.ObjectType, a.AnomalyType, tc.class, tc.anomaly)
				}
				if a.Track.ChannelID != "1" || !a.Track.EndTime.Equal(cfg.Anchor.Add(-90*time.Second)) {
					t.Errorf("scripted track on channel %s ends at %s; want channel 1, 90 s before the anchor", a.Track.ChannelID, a.Track.EndTime)
				}
				if stats.Count == 0 || !closeStats(a.Stats, stats) || math.Abs(a.Threshold-threshold) > 1e-9 {
					t.Errorf("expected stats %+v (threshold %.2f); test computed %+v (threshold %.2f)", a.Stats, a.Threshold, stats, threshold)
				}
				if a.Track.Duration <= threshold {
					t.Errorf("scripted %s track lasts %.1f s, not above the %.1f s threshold", a.Track.ObjectType, a.Track.Duration, threshold)
				}
				if name == "closing-time" && (a.Track.Duration < threshold*1.1 || a.Track.Duration > threshold*1.5) {
					t.Errorf("closing-time track lasts %.1f s; want moderately above the %.1f s threshold", a.Track.Duration, threshold)
				}
			}
			for _, track := range fixture.Normal {
				threshold, _ := Threshold(track.ObjectType, referenceStats(fixture.History, track, stockholm))
				if track.Duration > threshold {
					t.Errorf("normal %s track %s lasts %.1f s, above its %.1f s threshold", track.ObjectType, track.TrackID, track.Duration, threshold)
				}
			}
		})
	}
}

func TestGenerate_NightDockIsRemarkableAtNightOnly(t *testing.T) {
	cfg := testConfig(2)
	cfg.Weeks = 4
	cfg.Classes = []string{"Human"}
	night := generate(t, cfg)
	cfg.Anchor = time.Date(2026, 10, 13, 14, 4, 0, 0, stockholm)
	day := generate(t, cfg)

	if night.Anomalies[0].Threshold > 12 || night.Anomalies[0].Threshold >= AnomalyDurationMin {
		t.Errorf("night p99 = %.1f s; want a few seconds, well below %.0f s", night.Anomalies[0].Threshold, AnomalyDurationMin)
	}
	if day.Anomalies[0].Threshold <= 2*night.Anomalies[0].Threshold || day.Anomalies[0].Threshold >= AnomalyDurationMin {
		t.Errorf("day p99 = %.1f s; want much longer than the night p99 %.1f s but still below %.0f s", day.Anomalies[0].Threshold, night.Anomalies[0].Threshold, AnomalyDurationMin)
	}
}

// Normal tracks never exceed the threshold Part 2 learns for their context, even
// with one week of history and one track per slot, where percentiles sit on a
// handful of samples.
func TestGenerate_NormalTracksStayBelowContextThreshold(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Stockholm")
	for seed := int64(1); seed <= 20; seed++ {
		for _, scenario := range []string{"quiet", "night-dock", "closing-time"} {
			f, err := Generate(Config{Seed: seed, Weeks: 1, TracksPerSlot: 1, Scenario: scenario, Anchor: time.Date(2026, 10, 13, 0, 1, 0, 0, loc), Location: loc})
			if err != nil {
				t.Fatal(err)
			}
			for _, tr := range f.Normal {
				stats := ContextStats(f.History, tr.ChannelID, tr.ObjectType, tr.EndTime, loc)
				threshold, _ := Threshold(tr.ObjectType, stats)
				if stats.Count > 0 && tr.Duration > threshold {
					t.Errorf("seed %d %s: normal %s track %.1f s exceeds context threshold %.3f s (%d samples)", seed, scenario, tr.ObjectType, tr.Duration, threshold, stats.Count)
				}
			}
		}
	}
}

func TestGenerate_RejectsInvalidConfig(t *testing.T) {
	anchor := time.Date(2026, 10, 13, 1, 4, 0, 0, time.UTC)
	cases := map[string]Config{
		"unknown class":    {Anchor: anchor, Classes: []string{"drone"}},
		"unknown scenario": {Anchor: anchor, Scenario: "ufo"},
		"empty channel":    {Anchor: anchor, Channels: []string{"1", " "}},
		"zero anchor":      {},
	}

	for name, cfg := range cases {
		if _, err := Generate(cfg); err == nil {
			t.Errorf("%s: Generate accepted invalid config %+v", name, cfg)
		}
	}
}

func TestDescribe_SummaryListsScenarioAndContext(t *testing.T) {
	fixture := generate(t, testConfig(1))

	out := Describe(fixture, stockholm, true)

	for _, want := range []string{"scenario night-dock", fixture.Anomalies[0].Track.TrackID, "significant_dwell_time", "anchor context", "1/Human: n="} {
		if !strings.Contains(out, want) {
			t.Errorf("summary lacks %q:\n%s", want, out)
		}
	}
}

// referenceStats recomputes the context percentiles independently of
// ContextStats: same channel and class, same weekday, local minute of day
// within the track's slot widened by an hour on each side.
func referenceStats(history []Track, track Track, loc *time.Location) Stats {
	local := track.EndTime.In(loc)
	slotStart := (local.Hour()*60 + local.Minute()) / 30 * 30
	var vals []float64
	for _, h := range history {
		hl := h.EndTime.In(loc)
		if h.ChannelID != track.ChannelID || h.ObjectType != track.ObjectType {
			continue
		}
		for _, dayOffset := range []int{-1, 0, 1} {
			minute := hl.Hour()*60 + hl.Minute() - dayOffset*24*60
			if hl.AddDate(0, 0, dayOffset).Weekday() == local.Weekday() && minute >= slotStart-60 && minute < slotStart+90 {
				vals = append(vals, h.Duration)
				break
			}
		}
	}
	sort.Float64s(vals)
	pct := func(p float64) float64 {
		if len(vals) == 0 {
			return 0
		}
		idx := p / 100 * float64(len(vals)-1)
		lo := int(idx)
		if lo+1 >= len(vals) {
			return vals[lo]
		}
		return vals[lo]*(1-(idx-float64(lo))) + vals[lo+1]*(idx-float64(lo))
	}
	return Stats{Count: len(vals), P50: pct(50), P95: pct(95), P99: pct(99)}
}

func closeStats(a, b Stats) bool {
	return a.Count == b.Count && math.Abs(a.P50-b.P50) < 1e-9 && math.Abs(a.P95-b.P95) < 1e-9 && math.Abs(a.P99-b.P99) < 1e-9
}

func historyClasses(tracks []Track) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tracks {
		if !seen[t.ObjectType] {
			seen[t.ObjectType] = true
			out = append(out, t.ObjectType)
		}
	}
	return out
}

func median(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sorted := append([]float64(nil), vals...)
	sort.Float64s(sorted)
	return sorted[len(sorted)/2]
}
