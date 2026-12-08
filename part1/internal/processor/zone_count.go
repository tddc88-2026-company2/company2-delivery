package processor

import (
	"context"
	"sort"

	"github.com/google/uuid"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// zoneCountKey identifies one count for zone_object_count: the objects of
// one class in one zone of a camera's channel.
type zoneCountKey struct {
	camera, channel, zone, class string
}

// zoneCount is the number of objects in a zone now, and the number in the
// last zone_object_count written for it.
type zoneCount struct {
	current, written int
}

// countZone changes the count of class in the zone of state's camera
// channel by delta and marks it changed in this frame. A count that is not
// held, because its zone was removed, is not lowered.
func (p *Processor) countZone(state *domain.TrackState, zoneID, class string, delta int) {
	key := zoneCountKey{camera: state.CameraID, channel: state.ChannelID, zone: zoneID, class: class}
	count := p.zoneCounts[key]
	if count == nil {
		if delta < 0 {
			return
		}
		count = &zoneCount{}
		p.zoneCounts[key] = count
	}
	if count.current+delta < 0 {
		return
	}
	count.current += delta
	p.changedZoneCounts[key] = true
}

// forgetRemovedZoneCounts forgets, without an event, the counts of the zones
// of obs's camera channel that are no longer configured.
func (p *Processor) forgetRemovedZoneCounts(obs domain.TrackObservation, zones []domain.Zone) {
	configured := make(map[string]bool, len(zones))
	for _, zone := range zones {
		configured[zone.ZoneID] = true
	}
	for key := range p.zoneCounts {
		if key.camera == obs.CameraID && key.channel == obs.ChannelID && !configured[key.zone] {
			delete(p.zoneCounts, key)
			delete(p.changedZoneCounts, key)
		}
	}
}

// emitZoneCounts writes one zone_object_count for each count changed in
// this frame whose number differs from the last one written, so a count
// that changes several times in a frame gives one event with the final
// number, and one that ends the frame where it was gives none. It runs
// after every track has been updated or ended in the frame, or after
// EndSilentChannels ended a channel's tracks. timestamp is the time of the
// events and reason their Reason.
func (p *Processor) emitZoneCounts(ctx context.Context, timestamp, reason string) {
	if len(p.changedZoneCounts) == 0 {
		return
	}
	keys := make([]zoneCountKey, 0, len(p.changedZoneCounts))
	for key := range p.changedZoneCounts {
		keys = append(keys, key)
	}
	// A fixed order, so that the events of one frame are written the same
	// way every time.
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.zone != b.zone {
			return a.zone < b.zone
		}
		return a.class < b.class
	})

	for _, key := range keys {
		count := p.zoneCounts[key]
		if count.current != count.written {
			p.emitZoneCountEvent(ctx, key, count.current, timestamp, reason)
			count.written = count.current
			if reason == domain.ReasonStreamLost {
				p.awaitingReturn[key] = true
			}
		}
		if count.current == 0 {
			delete(p.zoneCounts, key)
		}
	}
	clear(p.changedZoneCounts)
}

// emitZoneCountEvent writes zone_object_count with the new number of objects
// of key's class in key's zone, at timestamp: the time of the frame in which
// it changed. It describes the zone, so it has no track ID or detection.
func (p *Processor) emitZoneCountEvent(
	ctx context.Context,
	key zoneCountKey,
	n int,
	timestamp, reason string,
) {
	objectCount := int64(n)
	event := domain.EventRecord{
		EventID:     uuid.NewString(),
		CameraID:    key.camera,
		ChannelID:   key.channel,
		ObjectType:  key.class,
		EventType:   "zone_object_count",
		Timestamp:   timestamp,
		ZoneID:      key.zone,
		ObjectCount: &objectCount,
		Reason:      reason,
	}
	p.writeEvent(ctx, event)
}
