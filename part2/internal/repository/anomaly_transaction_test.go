package repository

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

func TestWriteAnomaly_TransactionFailures(t *testing.T) {
	for _, tc := range []struct {
		name, stage string
		tx          mockTx
		beginErr    error
	}{
		{name: "begin", stage: "begin anomaly", beginErr: errors.New("begin failed")},
		{name: "event", stage: "insert event", tx: mockTx{failStatement: "INSERT INTO events"}},
		{name: "track", stage: "write track", tx: mockTx{trackErr: errors.New("track failed")}},
		{name: "link", stage: "link event track", tx: mockTx{failStatement: "INSERT INTO event_tracks"}},
		{name: "anomaly", stage: "insert anomaly", tx: mockTx{failStatement: "INSERT INTO anomalies"}},
		{name: "commit", stage: "commit anomaly", tx: mockTx{commitErr: errors.New("commit failed")}},
		{name: "success"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := NewPostgresRepositoryWithPool(&mockPool{tx: &tc.tx, beginErr: tc.beginErr}, zap.NewNop())
			_, err := repo.WriteAnomaly(context.Background(), domain.EventRecord{ChannelID: "entrance", TrackID: "track"}, domain.AnomalyRecord{})
			if tc.stage == "" {
				if err != nil || !tc.tx.committed {
					t.Fatalf("success not committed: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.stage) || tc.tx.committed {
				t.Fatalf("expected %s failure without commit, got %v", tc.stage, err)
			}
			if tc.beginErr == nil && !tc.tx.rolledBack {
				t.Fatal("failed write did not roll back")
			}
		})
	}
}

// boundArguments returns the arguments bound to the first executed statement
// containing fragment.
func boundArguments(t *testing.T, tx *mockTx, fragment string) []any {
	t.Helper()
	for i, statement := range tx.executedStatements {
		if strings.Contains(statement, fragment) {
			return tx.arguments[i]
		}
	}
	t.Fatalf("no statement containing %q was executed: %v", fragment, tx.executedStatements)
	return nil
}

// Requirement: U2-05-06
// WHEN a dwell-time anomaly is recorded, THE system SHALL store the baseline
// parameters associated with the observation. The anomalies INSERT binds the
// detection's baseline_id, threshold_value, rule_version and baseline_p95 to
// the corresponding columns and the transaction commits.
func TestU2_05_06_AnomalyInsertReceivesBaselineParameters(t *testing.T) {
	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())
	detected := time.Date(2026, 10, 13, 10, 34, 0, 0, time.UTC)
	threshold := 29.8
	event := domain.EventRecord{
		EventID: "a3f1c2d4-0000-4000-8000-000000000001", EventTypeID: 1,
		CameraID: "00000000-0000-0000-0000-0000000000c1", ChannelID: "1", ObjectType: "human", TrackID: "loiterer",
		StartTime: detected.Add(-100 * time.Second), EndTime: &detected, CreatedAt: detected,
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: "a3f1c2d4-0000-4000-8000-000000000002", EventID: event.EventID,
		BaselineID: "a3f1c2d4-0000-4000-8000-0000000000b1", ObjectType: "human", AnomalyType: "significant_dwell_time",
		ObservedValue: 100, ThresholdValue: &threshold, BaselineP95: 20, Score: 1, ScoreMethod: "percentile",
		RuleVersion: "v1", Explanation: "Human track observed for 100.0s", DetectedAt: detected,
	}

	if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
		t.Fatal(err)
	}

	// Column order of the INSERT: anomaly_id, event_id, baseline_id, anomaly_type,
	// observed_value, threshold_value, score, score_method, rule_version,
	// explanation, detected_at, channel_id, object_type, track_id,
	// observed_duration, baseline_p95, threshold_source, default_threshold,
	// severity.
	// (19 columns; acceleration/speed/location removed)
	args := boundArguments(t, tx, "INSERT INTO anomalies")
	if len(args) != 19 {
		t.Fatalf("anomaly INSERT bound %d arguments; want 19: %v", len(args), args)
	}
	if args[2] != anomaly.BaselineID {
		t.Errorf("baseline_id = %v; want %q", args[2], anomaly.BaselineID)
	}
	if bound, ok := args[5].(*float64); !ok || bound == nil || *bound != threshold {
		t.Errorf("threshold_value = %v; want %v", args[5], threshold)
	}
	if args[8] != "v1" {
		t.Errorf("rule_version = %v; want %q", args[8], "v1")
	}
	if args[15] != 20.0 {
		t.Errorf("baseline_p95 = %v; want 20", args[15])
	}
	// A percentile anomaly written without an origin has the rule's own
	// threshold.
	if args[16] != domain.OverrideDefault {
		t.Errorf("threshold_source = %v; want %q", args[16], domain.OverrideDefault)
	}
	if bound, ok := args[17].(*float64); !ok || bound == nil || *bound != threshold {
		t.Errorf("default_threshold = %v; want %v", args[17], threshold)
	}
	if !tx.committed {
		t.Error("anomaly transaction was not committed")
	}
}

// The origin of a threshold that a user's rule set is stored as the processor
// gave it: the rule's mode, and the rule's own threshold beside the user's.
func TestAnomalyInsertKeepsTheOriginOfAUsersThreshold(t *testing.T) {
	tx := &mockTx{}
	repo := NewPostgresRepositoryWithPool(&mockPool{tx: tx}, zap.NewNop())
	detected := time.Date(2026, 10, 13, 10, 34, 0, 0, time.UTC)
	threshold, learned := 50.0, 29.8
	event := domain.EventRecord{
		EventID: "a3f1c2d4-0000-4000-8000-000000000011", EventTypeID: 1,
		CameraID: "00000000-0000-0000-0000-0000000000c1", ChannelID: "1", ObjectType: "human", TrackID: "loiterer",
		StartTime: detected.Add(-100 * time.Second), EndTime: &detected, CreatedAt: detected,
	}
	anomaly := domain.AnomalyRecord{
		AnomalyID: "a3f1c2d4-0000-4000-8000-000000000012", EventID: event.EventID,
		BaselineID: "a3f1c2d4-0000-4000-8000-0000000000b1", ObjectType: "human", AnomalyType: "significant_dwell_time",
		ObservedValue: 100, ThresholdValue: &threshold, Score: 1, ScoreMethod: "percentile",
		ThresholdSource: domain.OverrideValue, DefaultThreshold: &learned,
		RuleVersion: "v1", Explanation: "set by a user", DetectedAt: detected,
	}
	if _, err := repo.WriteAnomaly(context.Background(), event, anomaly); err != nil {
		t.Fatal(err)
	}
	args := boundArguments(t, tx, "INSERT INTO anomalies")
	if args[16] != domain.OverrideValue {
		t.Errorf("threshold_source = %v; want %q", args[16], domain.OverrideValue)
	}
	if bound, ok := args[17].(*float64); !ok || bound == nil || *bound != learned {
		t.Errorf("default_threshold = %v; want the rule's own threshold %v", args[17], learned)
	}
}

func TestWriteAnomaly_InvalidMetadata(t *testing.T) {
	repo := NewPostgresRepositoryWithPool(&mockPool{beginErr: errors.New("must not begin")}, zap.NewNop())
	_, err := repo.WriteAnomaly(context.Background(), domain.EventRecord{ChannelID: "1", Attributes: map[string]any{"unsupported": make(chan int)}}, domain.AnomalyRecord{})
	if err == nil || !strings.Contains(err.Error(), "marshal event attributes") {
		t.Fatalf("invalid metadata silently replaced: %v", err)
	}
}

// WriteAnomaly reports whether the anomaly row was new: true for a first insert,
// false when ON CONFLICT DO NOTHING keeps the existing row.
func TestWriteAnomalyReportsWhetherARowWasInserted(t *testing.T) {
	event := domain.EventRecord{ChannelID: "entrance", TrackID: "track"}
	for _, tc := range []struct {
		name     string
		conflict bool
		want     bool
	}{
		{name: "first write", want: true},
		{name: "repeat of the same anomaly", conflict: true, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := NewPostgresRepositoryWithPool(&mockPool{tx: &mockTx{anomalyConflict: tc.conflict}}, zap.NewNop())
			inserted, err := repo.WriteAnomaly(context.Background(), event, domain.AnomalyRecord{})
			if err != nil || inserted != tc.want {
				t.Fatalf("WriteAnomaly = (%v, %v); want (%v, nil)", inserted, err, tc.want)
			}
		})
	}
}
