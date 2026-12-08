package processor

import (
	"context"
	"fmt"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

// Unusual sound level (T2-24) is a boolean event like entered zone and line
// crossed: every sound Part 1 reports (T1-20) is an anomaly, unless the user
// has turned flagging off for its camera, weekday and time (T3-24). It is
// seeded in migration 000027.
const (
	soundLevelEventTypeID int16 = 21
	soundLevelCode              = "unusual_sound_level"
	// soundObjectType is the class a sound's anomaly, rate baseline and rule
	// name, since a sound has no track.
	soundObjectType = "sound"
)

// runSoundLevels records one "unusual sound level" anomaly for every
// unusual_sound_level event Part 1 emitted in [start, end), with the highest
// level, the length and the source event. A sound has no track or zone.
// Reruns over the same window write nothing new.
// Requirement: U2-24-01, U2-24-02
func (p *Processor) runSoundLevels(ctx context.Context, start, end time.Time) error {
	sounds, err := p.reader.QuerySoundLevels(ctx, start, end)
	if err != nil {
		return err
	}
	for _, s := range sounds {
		at := s.Time
		stop := at.Add(time.Duration(s.DurationSeconds * float64(time.Second)))
		attributes := map[string]any{
			"source_event_id":    s.EventID,
			"audio_source":       s.AudioSource,
			"duration_seconds":   s.DurationSeconds,
			"reached_max_length": s.ReachedMaxLength,
		}
		if s.MaxLevelDBA != nil {
			attributes["max_level_dba"] = *s.MaxLevelDBA
		}
		eventID := StableEventID(p.cameraID, s.ChannelID, "", at, soundLevelEventTypeID)
		event := domain.EventRecord{
			EventID:     eventID,
			EventTypeID: soundLevelEventTypeID,
			CameraID:    p.cameraID,
			ChannelID:   s.ChannelID,
			ObjectType:  soundObjectType,
			StartTime:   at,
			EndTime:     &stop,
			Attributes:  attributes,
			CreatedAt:   at,
		}
		anomaly := booleanAnomaly(eventID, soundObjectType, soundLevelCode, at, soundExplanation(s.MaxLevelDBA, s.DurationSeconds))
		if s.MaxLevelDBA != nil {
			anomaly.ObservedValue = *s.MaxLevelDBA
		}
		if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
			return fmt.Errorf("write %s anomaly: %w", soundLevelCode, err)
		}
	}
	return nil
}

// soundExplanation describes a sound for the anomaly's explanation.
func soundExplanation(level *float64, seconds float64) string {
	if level == nil {
		return fmt.Sprintf("Sound above the camera's threshold for %.1f s.", seconds)
	}
	return fmt.Sprintf("Sound above the camera's threshold for %.1f s, at most %.1f dBA.", seconds, *level)
}
