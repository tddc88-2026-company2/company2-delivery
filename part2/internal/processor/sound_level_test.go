package processor

import (
	"regexp"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

func sound(at time.Time, level *float64, seconds float64) repository.SoundLevel {
	return repository.SoundLevel{
		ChannelID: "1", EventID: "influx-sound-1", AudioSource: "AudioDevice0Input0",
		MaxLevelDBA: level, DurationSeconds: seconds, Time: at,
	}
}

func dBA(v float64) *float64 { return &v }

// Requirement: U2-24-01, U2-24-02
// Every sound Part 1 reports is an "unusual sound level" anomaly on the
// camera, without a track or zone, with the highest level, the length and the
// source event.
func TestU2_24_01_SoundsAreAnomalies(t *testing.T) {
	at := fridayAt(t, 12, 5)
	writer := zoneLineCycle(t, &mockReader{soundLevels: []repository.SoundLevel{
		sound(at, dBA(68.354507), 27.541),
	}}, nil)

	if len(writer.anomalies) != 1 || len(writer.events) != 1 {
		t.Fatalf("%d anomalies and %d events; want 1 of each", len(writer.anomalies), len(writer.events))
	}
	e, a := writer.events[0], writer.anomalies[0]
	if e.EventTypeID != soundLevelEventTypeID || !e.IsAnomaly || e.CameraID != zoneLineTestCamera || e.ChannelID != "1" {
		t.Errorf("event = %+v; want an unusual sound level anomaly on the camera's channel 1", e)
	}
	if e.ObjectType != "sound" || e.TrackID != "" || len(e.AssociatedTracks) != 0 || e.ZoneVersionID != nil || e.LineVersionID != nil {
		t.Errorf("event = %+v; want a sound without track, zone or line", e)
	}
	if a.AnomalyType != "unusual_sound_level" || a.Score != 1 || a.BaselineID != "" || a.ObjectType != "sound" || a.EventID != e.EventID {
		t.Errorf("anomaly = %+v; want a High boolean anomaly of the event without baseline", a)
	}
	if a.Explanation != "Sound above the camera's threshold for 27.5 s, at most 68.4 dBA." {
		t.Errorf("explanation = %q", a.Explanation)
	}
}

// Requirement: U2-24-02
// The sound stores the camera, its start, its end from the length, the highest
// level and the source event the anomaly links to.
func TestU2_24_02_SoundStoresCameraTimeLevelLengthAndSource(t *testing.T) {
	at := fridayAt(t, 12, 5)
	writer := zoneLineCycle(t, &mockReader{soundLevels: []repository.SoundLevel{
		sound(at, dBA(81.25), 2.5),
	}}, nil)

	e, a := writer.events[0], writer.anomalies[0]
	if !e.StartTime.Equal(at) || e.EndTime == nil || !e.EndTime.Equal(at.Add(2500*time.Millisecond)) {
		t.Errorf("time = %v to %v; want %v for 2.5 s", e.StartTime, e.EndTime, at)
	}
	want := map[string]any{
		"source_event_id":    "influx-sound-1",
		"audio_source":       "AudioDevice0Input0",
		"max_level_dba":      81.25,
		"duration_seconds":   2.5,
		"reached_max_length": false,
	}
	for name, value := range want {
		if e.Attributes[name] != value {
			t.Errorf("attribute %s = %v; want %v", name, e.Attributes[name], value)
		}
	}
	if a.ObservedValue != 81.25 || !a.DetectedAt.Equal(at) {
		t.Errorf("anomaly = %+v; want the level as observed value at %v", a, at)
	}
}

// Requirement: U2-24-02
// A sound that reached the maximum length before the camera reported a level
// is still an anomaly, without a level.
func TestU2_24_02_SoundWithoutLevelHasNoLevel(t *testing.T) {
	s := sound(fridayAt(t, 12, 5), nil, 30)
	s.ReachedMaxLength = true
	writer := zoneLineCycle(t, &mockReader{soundLevels: []repository.SoundLevel{s}}, nil)

	if len(writer.anomalies) != 1 {
		t.Fatalf("%d anomalies; want 1", len(writer.anomalies))
	}
	e, a := writer.events[0], writer.anomalies[0]
	if _, ok := e.Attributes["max_level_dba"]; ok || e.Attributes["reached_max_length"] != true {
		t.Errorf("attributes = %v; want no level and the maximum length reached", e.Attributes)
	}
	if a.ObservedValue != 1 || a.Explanation != "Sound above the camera's threshold for 30.0 s." {
		t.Errorf("anomaly = %+v; want the boolean value and no level in the explanation", a)
	}
}

// Requirement: U2-24-01, U3-24-05
// Don't flag in the Baselines view stores a sound as a normal event, and the
// lookup names the camera's channel, the class "sound", no zone, and the
// weekday and slot.
func TestU2_24_01_DontFlagStoresASoundAsNormal(t *testing.T) {
	writer := zoneLineCycle(t, &mockReader{soundLevels: []repository.SoundLevel{
		sound(fridayAt(t, 12, 8), dBA(70), 3),
	}}, &domain.ThresholdOverride{OverrideID: "rule", Mode: domain.OverrideIgnore})

	if len(writer.anomalies) != 0 || len(writer.events) != 1 || writer.events[0].IsAnomaly {
		t.Fatalf("%d anomalies, events %+v; want one normal event", len(writer.anomalies), writer.events)
	}
	q := writer.lookups[0]
	if q.EventTypeID != soundLevelEventTypeID || q.ObjectType != "sound" || q.ChannelID != "1" || q.ZoneVersionID != nil ||
		q.Weekday != 5 || q.TimeSlot != 24 || q.MetricName != booleanRateMetric {
		t.Errorf("lookup = %+v; want sound on channel 1, no zone, Friday slot 24", q)
	}
}

// Requirement: U2-24-01
// A rerun over the same window writes the same IDs, and two sounds get one
// event each.
func TestU2_24_01_SoundEventIDsAreStable(t *testing.T) {
	reader := &mockReader{soundLevels: []repository.SoundLevel{
		sound(fridayAt(t, 12, 5), dBA(70), 3), sound(fridayAt(t, 12, 6), dBA(75), 4),
	}}
	first := zoneLineCycle(t, reader, nil)
	second := zoneLineCycle(t, reader, nil)
	if len(first.events) != 2 || first.events[0].EventID == first.events[1].EventID {
		t.Fatalf("events = %+v; want two with their own IDs", first.events)
	}
	for i := range first.events {
		if first.events[i].EventID != second.events[i].EventID || first.anomalies[i].AnomalyID != second.anomalies[i].AnomalyID {
			t.Error("a rerun gave a sound new IDs")
		}
	}
}

// Requirement: U2-24-01
// Migration 000027 seeds the event type with the ID Part 2 writes and marks it
// boolean, and its rate baselines and rules name the class "sound".
func TestU2_24_01_MigrationSeedsTheSoundType(t *testing.T) {
	up, err := migrations.FS.ReadFile("000027_seed_unusual_sound_level_event_type.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile(`\(21, 'unusual_sound_level', '[^']+', '[^']+(''[^']+)*', 'micro_event', true\)`)
	if !row.Match(up) {
		t.Error("migration does not seed unusual_sound_level as boolean type 21")
	}
	if got := booleanObjectType(soundLevelEventTypeID, soundLevelCode, ""); got != "sound" {
		t.Errorf("object type = %q; want sound", got)
	}
}
