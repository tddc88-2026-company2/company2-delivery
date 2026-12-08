package processor

import (
	"context"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// processTrackEvents handles explicit track lifecycle events.
func (p *Processor) processTrackEvents(
	ctx context.Context,
	obs domain.TrackObservation,
) {
	for _, event := range obs.TrackEvents {
		if event.EventType != "TrackEnded" &&
			event.EventType != "track_ended" {
			continue
		}

		k := keyOf(obs, event.ObjectTrackID)
		if state, exists := p.tracks[k]; exists {
			p.endTrack(ctx, state)
		}
		// Also for a track that was already lost: the camera has now ended it.
		p.endBagTrack(ctx, k)
	}
}

// endLostTracks ends tracks that have exceeded the timeout.
func (p *Processor) endLostTracks(
	ctx context.Context,
	obs domain.TrackObservation,
) {
	now, err := time.Parse(time.RFC3339Nano, obs.Timestamp)
	if err != nil {
		return
	}

	for k, state := range p.tracks {
		// Only the camera's own clock says whether its tracks are lost.
		if !k.sameSource(obs) {
			continue
		}

		lastSeen, err := time.Parse(
			time.RFC3339Nano, state.LastSeen,
		)
		if err != nil {
			continue
		}

		if now.Sub(lastSeen) >= p.motion.LostTrackTimeout {
			p.endTrack(ctx, state)
		}
	}
}

// endTrack writes the final event and calculated track features.
func (p *Processor) endTrack(
	ctx context.Context,
	state *domain.TrackState,
) {
	startTime, _ := time.Parse(
		time.RFC3339Nano, state.StartTime,
	)
	endTime, _ := time.Parse(
		time.RFC3339Nano, state.LastSeen,
	)

	duration := endTime.Sub(startTime).Seconds()

	avgSpeed := 0.0
	if duration > 0 {
		avgSpeed = state.TotalDistance / duration
	}

	feature := domain.TrackFeature{
		CameraID:          state.CameraID,
		ChannelID:         state.ChannelID,
		TrackID:           state.TrackID,
		ObjectType:        state.ObjectType,
		StartTime:         state.StartTime,
		EndTime:           state.LastSeen,
		Duration:          duration,
		ObservationCount:  state.ObservationCount,
		StartX:            state.StartX,
		StartY:            state.StartY,
		EndX:              state.CurrentX,
		EndY:              state.CurrentY,
		AverageImageSpeed: avgSpeed,
		MaximumImageSpeed: state.MaxSpeed,
	}

	// An episode or turn still in progress ends with the track, before
	// track_ended.
	p.endVelocityEpisode(ctx, state)
	p.endTurn(ctx, state)

	// The last detection can be unclassified, so track_ended takes the same
	// class as the features.
	ended := newEvent(key(state), "track_ended", state.LastSeen, state.LastDetection)
	ended.ObjectType = state.ObjectType
	p.writeEvent(ctx, ended)

	if err := p.repo.WriteFeature(ctx, feature); err != nil {
		p.logger.Error(
			"failed to write track features",
			zap.Error(err),
		)
	}
	// A track that ends inside a zone gets no exited_zone, but it is no
	// longer counted in the zone.
	for zoneID, class := range state.InsideZones {
		p.countZone(state, zoneID, class, -1)
	}
	p.forgetPairs(key(state))
	delete(p.tracks, key(state))
}
