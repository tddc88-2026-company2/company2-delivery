package processor

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// EventUnusualSoundLevel is the micro event for one sound above a camera's
// sound pressure level threshold (T1-20).
const EventUnusualSoundLevel = "unusual_sound_level"

// ErrInvalidSoundLevel is returned for a sound without a camera, with a
// start time that is not RFC 3339, or with a negative or unknown length or
// level.
var ErrInvalidSoundLevel = errors.New("invalid sound level")

// HandleSoundLevel writes one unusual_sound_level event for a sound
// ingestion reports. Ingestion has already merged the camera's periods into
// sounds, so every call is one event.
// Requirements: U1-20-01, U1-20-02
func (p *Processor) HandleSoundLevel(ctx context.Context, sound domain.SoundLevel) error {
	if err := validateSoundLevel(sound); err != nil {
		return err
	}
	duration := sound.DurationSeconds
	reached := sound.ReachedMaxLength
	event := domain.EventRecord{
		EventID:          uuid.NewString(),
		CameraID:         sound.CameraID,
		EventType:        EventUnusualSoundLevel,
		Timestamp:        sound.StartedAt,
		AudioSource:      sound.AudioSource,
		SoundLevelDBA:    sound.MaxLevelDBA,
		SoundDuration:    &duration,
		ReachedMaxLength: &reached,
	}
	if err := p.repo.WriteEvent(ctx, event); err != nil {
		return fmt.Errorf("write %s: %w", EventUnusualSoundLevel, err)
	}
	return nil
}

func validateSoundLevel(sound domain.SoundLevel) error {
	if strings.TrimSpace(sound.CameraID) == "" {
		return fmt.Errorf("%w: no camera ID", ErrInvalidSoundLevel)
	}
	if _, err := time.Parse(time.RFC3339Nano, sound.StartedAt); err != nil {
		return fmt.Errorf("%w: start time %q is not RFC 3339", ErrInvalidSoundLevel, sound.StartedAt)
	}
	if !finiteNonNegative(sound.DurationSeconds) {
		return fmt.Errorf("%w: length %v", ErrInvalidSoundLevel, sound.DurationSeconds)
	}
	if l := sound.MaxLevelDBA; l != nil && (math.IsNaN(*l) || math.IsInf(*l, 0)) {
		return fmt.Errorf("%w: level %v", ErrInvalidSoundLevel, *l)
	}
	return nil
}

func finiteNonNegative(v float64) bool {
	return v >= 0 && !math.IsInf(v, 0)
}
