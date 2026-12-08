package main

import (
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestLogCycleDurationWarnsOnlyWhenACycleExceedsTheInterval(t *testing.T) {
	for _, tc := range []struct {
		duration time.Duration
		warns    bool
	}{
		{9 * time.Second, false},
		{10 * time.Second, false},
		{11 * time.Second, true},
	} {
		core, logs := observer.New(zapcore.InfoLevel)
		logCycleDuration(zap.New(core), tc.duration, 10*time.Second)
		if got := logs.FilterMessage("processor run finished").Len(); got != 1 {
			t.Fatalf("duration %v: %d finished lines, want 1", tc.duration, got)
		}
		if got := logs.FilterLevelExact(zapcore.WarnLevel).Len(); got != map[bool]int{true: 1, false: 0}[tc.warns] {
			t.Fatalf("duration %v: %d warnings, want warning = %v", tc.duration, got, tc.warns)
		}
	}
}
