package processor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/health"
)

// readyCode returns the status code /ready answers with.
func readyCode(status *health.Status) int {
	rec := httptest.NewRecorder()
	health.ReadyHandler(status)(rec, httptest.NewRequest(http.MethodGet, "/ready", nil))
	return rec.Code
}

// A cycle without cameras reads no PostgreSQL rows, so it checks PostgreSQL
// instead: /ready turns 503 while PostgreSQL is down and 200 once it is back.
func TestReady_NoCamerasDuringPostgresOutage_DropsAndRecovers(t *testing.T) {
	// Arrange: no camera has data and untagged data is excluded.
	now := camerasNow
	clock := func() time.Time { return now }
	writer := &mockWriter{}
	p := New(&mockReader{}, writer, cameraA, "UTC", 60, 4, false, zap.NewNop())
	p.now = clock
	p.SetUntaggedObservations(false)
	status := health.NewStatus(health.ReadyLimit(time.Second), clock)
	cycle := func() error {
		err := p.Run(context.Background())
		status.Record(err)
		return err
	}

	// Act and assert: PostgreSQL answers.
	if err := cycle(); err != nil {
		t.Fatalf("cycle with PostgreSQL up: %v", err)
	}
	if writer.pings != 1 {
		t.Fatalf("pings = %d; want 1 per cycle without cameras", writer.pings)
	}

	// PostgreSQL goes down: every cycle fails until the limit has passed.
	writer.pingErr = errors.New("connection refused")
	for range 61 {
		now = now.Add(time.Second)
		if err := cycle(); err == nil || !strings.Contains(err.Error(), "connection refused") {
			t.Fatalf("cycle during the outage: err = %v; want the ping error", err)
		}
	}
	if got := readyCode(status); got != http.StatusServiceUnavailable {
		t.Fatalf("/ready during the outage = %d; want 503", got)
	}

	// PostgreSQL returns: the next cycle succeeds and /ready recovers.
	writer.pingErr = nil
	now = now.Add(time.Second)
	if err := cycle(); err != nil {
		t.Fatalf("cycle after the outage: %v", err)
	}
	if got := readyCode(status); got != http.StatusOK {
		t.Fatalf("/ready after the outage = %d; want 200", got)
	}
}

// A camera reads PostgreSQL itself, so its cycle sends no extra check.
func TestRun_WithCameras_DoesNotPingPostgres(t *testing.T) {
	writer := &mockWriter{}
	p := New(twoCameraReader(), writer, cameraA, "UTC", 60, 4, false, zap.NewNop())
	p.now = func() time.Time { return camerasNow }
	p.rules = []Rule{DwellRule{}}

	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	if writer.pings != 0 {
		t.Errorf("pings = %d; want 0 when cameras read PostgreSQL", writer.pings)
	}
}
