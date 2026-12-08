package zonesync

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/zoneconfig"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

// testInterval stands in for RetryInterval, so that the tests do not wait
// 5 seconds per call. The tests check what Run does, not how long it waits.
const testInterval = 10 * time.Millisecond

const camera = "00000000-0000-0000-0000-0000000000c1"

// fakeProvider is Part 3. It fails the first failures calls as if Part 3
// were down, and then answers with config.
type fakeProvider struct {
	mu       sync.Mutex
	failures int
	config   *part1_part3.ZoneConfig
	calls    int
	// beforeAnswer, when set, runs before a successful answer.
	beforeAnswer func()
}

func (f *fakeProvider) GetZoneConfig(
	context.Context, *part1_part3.GetZoneConfigRequest, ...grpc.CallOption,
) (*part1_part3.ZoneConfig, error) {
	f.mu.Lock()
	f.calls++
	failing := f.calls <= f.failures
	f.mu.Unlock()
	if failing {
		return nil, status.Error(codes.Unavailable, "part3 is down")
	}
	if f.beforeAnswer != nil {
		f.beforeAnswer()
	}
	return f.config, nil
}

func (f *fakeProvider) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func configWithZone(id string, version int64) *part1_part3.ZoneConfig {
	return &part1_part3.ZoneConfig{
		Zones: []*part1_part3.Zone{{
			ZoneId:    id,
			CameraId:  camera,
			ChannelId: "1",
			Polygon:   []*part1_part3.Point{{X: 0.25, Y: 0.25}, {X: 0.75, Y: 0.25}, {X: 0.5, Y: 0.75}},
		}},
		Version: version,
	}
}

func heldZoneIDs(store *zoneconfig.Store) []string {
	var ids []string
	for _, z := range store.Zones(camera, "1", time.Time{}) {
		ids = append(ids, z.ZoneID)
	}
	return ids
}

// runWithTimeout runs Run and fails the test if it has not returned within
// a second.
func runWithTimeout(t *testing.T, ctx context.Context, provider Provider, store *zoneconfig.Store) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		Run(ctx, provider, store, testInterval, zap.NewNop())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not return")
	}
}

func TestRetryIntervalIsFiveSeconds(t *testing.T) {
	if RetryInterval != 5*time.Second {
		t.Errorf("RetryInterval = %v, want 5s as agreed with Part 3", RetryInterval)
	}
}

func TestU1_18_06_StartupGetsZonesFromPart3(t *testing.T) {
	// Arrange
	provider := &fakeProvider{config: configWithZone("entrance", 1)}
	store := zoneconfig.New()

	// Act
	runWithTimeout(t, context.Background(), provider, store)

	// Assert
	if got := heldZoneIDs(store); len(got) != 1 || got[0] != "entrance" {
		t.Errorf("zones = %v, want [entrance]", got)
	}
	if provider.callCount() != 1 {
		t.Errorf("calls = %d, want 1", provider.callCount())
	}
}

func TestU1_18_06_StartupWhilePart3IsDownRetriesUntilItAnswers(t *testing.T) {
	// Arrange: Part 3 is down for the first three calls
	provider := &fakeProvider{failures: 3, config: configWithZone("entrance", 1)}
	store := zoneconfig.New()

	// Act
	runWithTimeout(t, context.Background(), provider, store)

	// Assert
	if provider.callCount() != 4 {
		t.Errorf("calls = %d, want 4: three failed, one answered", provider.callCount())
	}
	if got := heldZoneIDs(store); len(got) != 1 || got[0] != "entrance" {
		t.Errorf("zones = %v, want [entrance]", got)
	}
}

func TestU1_18_06_StartupWhilePart3StaysDownRunsWithoutZones(t *testing.T) {
	// Arrange: Part 3 never answers
	provider := &fakeProvider{failures: 1 << 30}
	store := zoneconfig.New()
	ctx, cancel := context.WithCancel(context.Background())

	// Act: let Run retry a few times, then shut Part 1 down
	go func() {
		for provider.callCount() < 3 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	runWithTimeout(t, ctx, provider, store)

	// Assert
	if provider.callCount() < 3 {
		t.Errorf("calls = %d, want at least 3 retries", provider.callCount())
	}
	if store.Received() {
		t.Error("store has a Config, want none while Part 3 is down")
	}
}

func TestU1_18_06_PushFromPart3StopsTheRetries(t *testing.T) {
	// Arrange: Part 3 is down for its first call, and then pushes the
	// zones through ReplaceZoneConfig
	store := zoneconfig.New()
	provider := &fakeProvider{failures: 1 << 30}
	go func() {
		for provider.callCount() < 1 {
			time.Sleep(time.Millisecond)
		}
		cfg, _ := zoneconfig.FromProto(configWithZone("pushed", 5))
		_, _ = store.Replace(cfg)
	}()

	// Act
	runWithTimeout(t, context.Background(), provider, store)

	// Assert
	if got := heldZoneIDs(store); len(got) != 1 || got[0] != "pushed" {
		t.Errorf("zones = %v, want [pushed]", got)
	}
}

func TestU1_18_06_OlderAnswerDoesNotUndoAPush(t *testing.T) {
	// Arrange: Part 3 pushes version 5 while it answers the call with the
	// older version 4
	store := zoneconfig.New()
	provider := &fakeProvider{config: configWithZone("older", 4)}
	provider.beforeAnswer = func() {
		cfg, _ := zoneconfig.FromProto(configWithZone("pushed", 5))
		_, _ = store.Replace(cfg)
	}

	// Act
	runWithTimeout(t, context.Background(), provider, store)

	// Assert
	if got := heldZoneIDs(store); len(got) != 1 || got[0] != "pushed" {
		t.Errorf("zones = %v, want the pushed [pushed]", got)
	}
}

func TestU1_18_06_InvalidAnswerIsRetried(t *testing.T) {
	// Arrange: Part 3 answers with a zone of two points
	invalid := configWithZone("bad", 1)
	invalid.Zones[0].Polygon = invalid.Zones[0].Polygon[:2]
	provider := &fakeProvider{config: invalid}
	store := zoneconfig.New()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for provider.callCount() < 2 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()

	// Act
	runWithTimeout(t, ctx, provider, store)

	// Assert
	if provider.callCount() < 2 {
		t.Errorf("calls = %d, want the invalid answer retried", provider.callCount())
	}
	if store.Received() {
		t.Error("store accepted an invalid Config")
	}
}

func TestU1_18_06_CallThatHangsTimesOut(t *testing.T) {
	// Arrange: the first call never answers until its context ends
	store := zoneconfig.New()
	provider := &hangingProvider{answer: configWithZone("entrance", 1)}

	// Act
	runWithTimeout(t, context.Background(), provider, store)

	// Assert: the hanging call timed out and the next one got the zones
	if got := heldZoneIDs(store); len(got) != 1 || got[0] != "entrance" {
		t.Errorf("zones = %v, want [entrance]", got)
	}
}

// hangingProvider's first call blocks until its context is cancelled; the
// next ones answer.
type hangingProvider struct {
	mu     sync.Mutex
	calls  int
	answer *part1_part3.ZoneConfig
}

func (h *hangingProvider) GetZoneConfig(
	ctx context.Context, _ *part1_part3.GetZoneConfigRequest, _ ...grpc.CallOption,
) (*part1_part3.ZoneConfig, error) {
	h.mu.Lock()
	h.calls++
	first := h.calls == 1
	h.mu.Unlock()
	if first {
		<-ctx.Done()
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("first call ended without its timeout")
		}
		return nil, ctx.Err()
	}
	return h.answer, nil
}
