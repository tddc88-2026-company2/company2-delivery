package processor

import (
	"context"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// newEvent returns an event of eventType for the track with key k at
// timestamp, triggered by det and with det's class. Each emitter adds the
// fields of its own event type.
func newEvent(k trackKey, eventType, timestamp string, det domain.Detection) domain.EventRecord {
	return domain.EventRecord{
		EventID:    uuid.NewString(),
		CameraID:   k.camera,
		ChannelID:  k.channel,
		TrackID:    k.track,
		ObjectType: det.ClassType,
		EventType:  eventType,
		Timestamp:  timestamp,
		Detection:  &det,
	}
}

// writeEvent writes event to the repository. A failed write is logged as
// "failed to write <event type> event" and does not stop the processing.
func (p *Processor) writeEvent(ctx context.Context, event domain.EventRecord) {
	if err := p.repo.WriteEvent(ctx, event); err != nil {
		p.logger.Error("failed to write "+event.EventType+" event",
			zap.String("event_type", event.EventType), zap.Error(err))
	}
}
