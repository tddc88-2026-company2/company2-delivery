// Package zonesync fetches the zones and lines from Part 3 when Part 1
// starts. After that, Part 3 sends every change itself through
// ReplaceZoneConfig.
package zonesync

import (
	"context"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/zoneconfig"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

// RetryInterval is how often Part 1 calls GetZoneConfig until it has the
// zones, as agreed with Part 3. Each call may take at most as long,
// so that a Part 3 that does not answer does not stop the calls.
const RetryInterval = 5 * time.Second

// Provider is what Run needs from Part 3. The generated
// part1_part3.ZoneConfigProviderClient satisfies it.
type Provider interface {
	GetZoneConfig(
		ctx context.Context,
		in *part1_part3.GetZoneConfigRequest,
		opts ...grpc.CallOption,
	) (*part1_part3.ZoneConfig, error)
}

// Run calls GetZoneConfig and puts the answer in store, once every
// interval, until store has received a Config, either from these calls or
// from Part 3 calling ReplaceZoneConfig, or until ctx is cancelled. Until
// then Part 1 runs without zones. Each call times out after interval. Run
// logs a warning on the first failed call only, and an info line when it
// has the zones.
func Run(
	ctx context.Context,
	provider Provider,
	store *zoneconfig.Store,
	interval time.Duration,
	logger *zap.Logger,
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	warned := false
	for !store.Received() {
		err := fetch(ctx, provider, store, interval)
		if err == nil {
			logger.Info("got zone config from Part 3")
			return
		}
		if !warned {
			logger.Warn("could not get zone config from Part 3, running without zones and retrying",
				zap.Duration("interval", interval), zap.Error(err))
			warned = true
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	logger.Info("zone config already received from Part 3")
}

// fetch makes one GetZoneConfig call and replaces the zones in store with
// the answer. A Config older than one Part 3 has pushed meanwhile is ignored
// by store, so it cannot undo the push.
func fetch(ctx context.Context, provider Provider, store *zoneconfig.Store, timeout time.Duration) error {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	pb, err := provider.GetZoneConfig(callCtx, &part1_part3.GetZoneConfigRequest{})
	if err != nil {
		return err
	}
	cfg, err := zoneconfig.FromProto(pb)
	if err != nil {
		return err
	}
	_, err = store.Replace(cfg)
	return err
}
