// Package health provides Part 2's HTTP health checks: /health for liveness
// and /ready for readiness, which reports whether processing cycles succeed.
package health

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

type healthResponse struct {
	Status    string `json:"status"`
	Timestamp string `json:"timestamp"`
	Service   string `json:"service"`
}

// Handler returns the liveness handler. It always responds 200 OK while the
// process serves HTTP and does not depend on the databases: restarting Part 2
// does not help while a database is down.
func Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(healthResponse{
			Status:    "ok",
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Service:   "part2",
		})
	}
}

// minReadyLimit is the shortest time without a successful cycle that ReadyLimit
// allows, so a short interval does not turn a brief outage into unreadiness.
const minReadyLimit = time.Minute

// ReadyLimit returns how long Part 2 stays ready without a successful
// processing cycle: five intervals, but at least one minute.
func ReadyLimit(interval time.Duration) time.Duration {
	return max(5*interval, minReadyLimit)
}

// Status records the outcome of the processing cycles. It is safe for
// concurrent use by the processing loop and the HTTP server.
type Status struct {
	mu          sync.Mutex
	now         func() time.Time
	limit       time.Duration
	started     time.Time
	lastSuccess time.Time
	failures    int
	lastErr     string
}

// NewStatus returns a Status that counts its startup as the last success, so
// Part 2 is ready until the first cycle has had limit to succeed.
func NewStatus(limit time.Duration, now func() time.Time) *Status {
	return &Status{now: now, limit: limit, started: now()}
}

// Success records a processing cycle that completed without an error.
func (s *Status) Success() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastSuccess = s.now()
	s.failures = 0
	s.lastErr = ""
}

// Failure records a processing cycle that failed with err.
func (s *Status) Failure(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures++
	s.lastErr = err.Error()
}

// Record records a processing cycle that returned err: a success when err is
// nil, otherwise a failure.
func (s *Status) Record(err error) {
	if err != nil {
		s.Failure(err)
		return
	}
	s.Success()
}

type readyResponse struct {
	Status              string  `json:"status"`
	Timestamp           string  `json:"timestamp"`
	Service             string  `json:"service"`
	LastSuccess         *string `json:"last_success"`
	ConsecutiveFailures int     `json:"consecutive_failures"`
	LastError           string  `json:"last_error,omitempty"`
}

// report returns the HTTP status and body for the readiness check: 503 when
// no cycle has succeeded within the limit, counted from startup before the
// first success.
func (s *Status) report() (int, readyResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	body := readyResponse{
		Status:              "ok",
		Timestamp:           now.UTC().Format(time.RFC3339),
		Service:             "part2",
		ConsecutiveFailures: s.failures,
		LastError:           s.lastErr,
	}
	since := s.started
	if !s.lastSuccess.IsZero() {
		since = s.lastSuccess
		last := s.lastSuccess.UTC().Format(time.RFC3339)
		body.LastSuccess = &last
	}
	if now.Sub(since) > s.limit {
		body.Status = "unhealthy"
		return http.StatusServiceUnavailable, body
	}
	return http.StatusOK, body
}

// ReadyHandler returns the readiness handler. It responds 200 while a
// processing cycle has succeeded within the limit, and otherwise 503 with the
// last success (null before the first), the consecutive failures and the last
// error.
func ReadyHandler(status *Status) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		code, body := status.report()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
}
