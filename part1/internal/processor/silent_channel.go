package processor

import (
	"context"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

const (
	// streamLostTimeout is how long a camera channel may send nothing, by
	// the wall clock, before EndSilentChannels ends its tracks. An empty
	// view still sends a frame every 2 s, so only a stream that has stopped
	// (camera reboot, pulled cable, ingestion stopped) stays silent this
	// long. It is the time after which camera health marks a camera
	// unavailable, and well above LOST_TRACK_TIMEOUT_MS (below 10 s).
	streamLostTimeout = 30 * time.Second
	// SilentChannelInterval is how often RunSilentChannels checks.
	SilentChannelInterval = 5 * time.Second
)

// EndSilentChannels ends the open tracks of every camera channel that has
// sent nothing for streamLostTimeout before now, without waiting for the
// camera to send again. Their track_ended and track_features keep the last
// detection's time, and the zone counts fall in zone_object_count events
// marked domain.ReasonStreamLost, just after the channel's last observation
// in camera time, so the counts stay in time order. Bag states are left
// alone: their own outage handling covers the time without frames.
func (p *Processor) EndSilentChannels(ctx context.Context, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for channel, arrived := range p.lastArrival {
		if now.Sub(arrived) < streamLostTimeout {
			continue
		}
		delete(p.lastArrival, channel)
		p.endChannelTracks(ctx, channel)
	}
}

// endChannelTracks ends every open track of channel and writes the zone
// counts that changed, marked domain.ReasonStreamLost.
func (p *Processor) endChannelTracks(ctx context.Context, channel channelKey) {
	last := p.lastObservation[channel]
	for k, state := range p.tracks {
		if k.camera != channel.camera || k.channel != channel.channel {
			continue
		}
		if seen, err := time.Parse(time.RFC3339Nano, state.LastSeen); err == nil && seen.After(last) {
			last = seen
		}
		p.endTrack(ctx, state)
	}
	if len(p.changedZoneCounts) == 0 {
		return
	}
	// 1 ms after the last observation: a count written in that frame has
	// the same series and time, and would be overwritten in InfluxDB.
	timestamp := last.Add(time.Millisecond).UTC().Format(time.RFC3339Nano)
	p.emitZoneCounts(ctx, timestamp, domain.ReasonStreamLost)
}

// confirmReturnedZoneCounts makes the first frame of a channel that sends
// again after its counts fell marked domain.ReasonStreamLost write each of
// those counts again, without a mark: 0 when the frame shows the zone and
// class empty. The marked 0 only says that the camera saw nothing; the
// unmarked one says the zone is empty, so Part 2 takes the next entry as a
// rise from 0 rather than comparing it with the count before the outage.
func (p *Processor) confirmReturnedZoneCounts(channel channelKey) {
	for key := range p.awaitingReturn {
		if key.camera != channel.camera || key.channel != channel.channel {
			continue
		}
		delete(p.awaitingReturn, key)
		count := p.zoneCounts[key]
		if count == nil {
			count = &zoneCount{}
			p.zoneCounts[key] = count
		}
		// Not a count that can be written, so emitZoneCounts writes this
		// frame's count whatever it is.
		count.written = -1
		p.changedZoneCounts[key] = true
	}
}

// RunSilentChannels calls EndSilentChannels every interval until ctx is done.
func (p *Processor) RunSilentChannels(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			p.EndSilentChannels(ctx, now)
		}
	}
}
