package health

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// clock is a settable time source for Status.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestStatus() (*Status, *clock) {
	c := &clock{t: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	return NewStatus(time.Minute, c.now), c
}

// get calls handler and returns the status code and the decoded JSON body.
func get(t *testing.T, handler http.HandlerFunc) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q; want application/json", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body.String(), err)
	}
	return rec.Code, body
}

func TestReadyLimit_IsFiveIntervalsButAtLeastOneMinute(t *testing.T) {
	for _, tc := range []struct {
		name     string
		interval time.Duration
		want     time.Duration
	}{
		{"default 1s interval", time.Second, time.Minute},
		{"12s interval reaches the minimum", 12 * time.Second, time.Minute},
		{"1m interval", time.Minute, 5 * time.Minute},
		{"1h maximum interval", time.Hour, 5 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReadyLimit(tc.interval); got != tc.want {
				t.Errorf("ReadyLimit(%v) = %v; want %v", tc.interval, got, tc.want)
			}
		})
	}
}

func TestReady_AtStartupBeforeAnyCycle_Answers200(t *testing.T) {
	status, c := newTestStatus()
	c.t = c.t.Add(time.Minute)

	code, body := get(t, ReadyHandler(status))

	if code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("got %d %v; want 200 ok", code, body)
	}
	if body["last_success"] != nil {
		t.Errorf("last_success = %v; want null before the first cycle", body["last_success"])
	}
}

func TestReady_NoSuccessWithinLimitOfStartup_Answers503WithError(t *testing.T) {
	status, c := newTestStatus()
	status.Failure(errors.New("influxdb unreachable"))
	c.t = c.t.Add(time.Minute + time.Second)
	status.Failure(errors.New("influxdb unreachable"))

	code, body := get(t, ReadyHandler(status))

	if code != http.StatusServiceUnavailable || body["status"] != "unhealthy" {
		t.Fatalf("got %d %v; want 503 unhealthy", code, body)
	}
	if body["last_success"] != nil {
		t.Errorf("last_success = %v; want null", body["last_success"])
	}
	if body["consecutive_failures"] != float64(2) {
		t.Errorf("consecutive_failures = %v; want 2", body["consecutive_failures"])
	}
	if body["last_error"] != "influxdb unreachable" {
		t.Errorf("last_error = %v; want influxdb unreachable", body["last_error"])
	}
}

func TestReady_FailuresWithinLimitOfLastSuccess_Answers200(t *testing.T) {
	status, c := newTestStatus()
	status.Success()
	c.t = c.t.Add(time.Minute)
	status.Failure(errors.New("query failed"))

	code, body := get(t, ReadyHandler(status))

	if code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("got %d %v; want 200 ok", code, body)
	}
	if body["consecutive_failures"] != float64(1) || body["last_error"] != "query failed" {
		t.Errorf("got %v; want 1 failure with its error", body)
	}
}

func TestReady_LastSuccessOlderThanLimit_Answers503WithLastSuccess(t *testing.T) {
	status, c := newTestStatus()
	status.Success()
	c.t = c.t.Add(time.Minute + time.Second)
	status.Failure(errors.New("postgres unreachable"))

	code, body := get(t, ReadyHandler(status))

	if code != http.StatusServiceUnavailable || body["status"] != "unhealthy" {
		t.Fatalf("got %d %v; want 503 unhealthy", code, body)
	}
	if body["last_success"] != "2026-12-03T10:00:00Z" {
		t.Errorf("last_success = %v; want 2026-12-03T10:00:00Z", body["last_success"])
	}
	if body["last_error"] != "postgres unreachable" {
		t.Errorf("last_error = %v; want postgres unreachable", body["last_error"])
	}
}

func TestReady_SuccessAfterOutage_Answers200AndClearsFailures(t *testing.T) {
	status, c := newTestStatus()
	c.t = c.t.Add(2 * time.Minute)
	status.Failure(errors.New("postgres unreachable"))
	if code, _ := get(t, ReadyHandler(status)); code != http.StatusServiceUnavailable {
		t.Fatalf("before recovery: got %d; want 503", code)
	}

	status.Success()
	code, body := get(t, ReadyHandler(status))

	if code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("got %d %v; want 200 ok", code, body)
	}
	if body["consecutive_failures"] != float64(0) {
		t.Errorf("consecutive_failures = %v; want 0", body["consecutive_failures"])
	}
	if _, ok := body["last_error"]; ok {
		t.Errorf("last_error = %v; want none after a success", body["last_error"])
	}
	if body["last_success"] != "2026-12-03T10:02:00Z" {
		t.Errorf("last_success = %v; want 2026-12-03T10:02:00Z", body["last_success"])
	}
}

// Liveness takes no Status, so a failing database never restarts Part 2.
func TestHealth_Answers200(t *testing.T) {
	code, body := get(t, Handler())

	if code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("liveness got %d %v; want 200 ok", code, body)
	}
}

func TestStatus_ConcurrentUpdatesAndReads(t *testing.T) {
	status, _ := newTestStatus()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			status.Failure(errors.New("failed"))
			status.Success()
		}
	}()
	for range 100 {
		status.report()
	}
	<-done

	if code, _ := status.report(); code != http.StatusOK {
		t.Errorf("got %d; want 200 after a final success", code)
	}
}
