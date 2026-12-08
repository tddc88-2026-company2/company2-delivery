package repository

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
)

func directionBaselineFixture(validFrom time.Time, meanDirection float64) domain.BaselineRecord {
	rec := baselineFixture(validFrom)
	rec.EventTypeID = 16
	rec.MetricName = "direction_of_travel"
	rec.Unit = "degrees"
	resultantLength := 0.75
	rec.Statistics = domain.BaselineStatistics{
		Avg: 5.25, P50: 5, P95: 10, P99: 12.5, Min: 0, Max: 14,
		MeanDirection: &meanDirection, ResultantLength: &resultantLength,
	}
	return rec
}

// Requirement: U2-10-03
// A baseline whose mean direction moved is a changed baseline, even when the quantiles
// of the deviations are the same, so it is stored as a new row.
func TestU2_10_03_BaselineUnchanged_ComparesMeanDirection(t *testing.T) {
	base := directionBaselineFixture(fixedNow, 90)
	open := *openFixture(base)
	cases := []struct {
		name            string
		meanDirection   *float64
		resultantLength *float64
		want            bool
	}{
		{"same mean direction", f64(90), f64(0.75), true},
		{"moved mean direction", f64(95), f64(0.75), false},
		{"mean direction missing", nil, f64(0.75), false},
		{"changed resultant length", f64(90), f64(0.5), false},
		{"resultant length missing", f64(90), nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := base
			rec.Statistics.MeanDirection = c.meanDirection
			rec.Statistics.ResultantLength = c.resultantLength

			got := BaselineUnchanged(open, rec, DefaultBaselineMaxAge)

			if got != c.want {
				t.Errorf("BaselineUnchanged = %v; want %v", got, c.want)
			}
		})
	}
}

func f64(v float64) *float64 { return &v }

// Requirement: U2-10-03
// The mean direction is compared as a direction: a mean that moves across the 0/360
// boundary by a rounding error is the same baseline and gets no new row.
func TestU2_10_03_BaselineUnchanged_MeanDirectionAcrossZero(t *testing.T) {
	cases := []struct {
		name       string
		open, next float64
		want       bool
	}{
		{"rounding error across the boundary", 359.9999999999, 0.0000000001, true},
		{"rounding error across the boundary, other way", 0.0000000001, 359.9999999999, true},
		{"real change across the boundary", 359, 1, false},
		{"half a turn", 0, 180, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := directionBaselineFixture(fixedNow, c.open)
			open := *openFixture(base)
			rec := directionBaselineFixture(fixedNow, c.next)

			got := BaselineUnchanged(open, rec, DefaultBaselineMaxAge)

			if got != c.want {
				t.Errorf("BaselineUnchanged(mean %v -> %v) = %v; want %v", c.open, c.next, got, c.want)
			}
		})
	}
}

// Requirement: U2-10-03
// The mean direction is part of the statistics JSON of a direction baseline only, so
// the rows of every other rule keep their format.
func TestU2_10_03_MeanDirectionIsStoredInStatisticsJSON(t *testing.T) {
	direction := directionBaselineFixture(fixedNow, 90).Statistics
	other := baselineFixture(fixedNow).Statistics

	directionJSON, err := json.Marshal(direction)
	if err != nil {
		t.Fatal(err)
	}
	otherJSON, err := json.Marshal(other)
	if err != nil {
		t.Fatal(err)
	}

	if want := `{"avg":5.25,"p50":5,"p95":10,"p99":12.5,"min":0,"max":14,"mean_direction":90,"resultant_length":0.75}`; string(directionJSON) != want {
		t.Errorf("direction statistics = %s; want %s", directionJSON, want)
	}
	if want := `{"avg":10.5,"p50":9,"p95":20,"p99":25.25,"min":5,"max":30}`; string(otherJSON) != want {
		t.Errorf("other statistics = %s; want %s", otherJSON, want)
	}
}

// Requirement: U2-10-03, U2-10-04
// The mean direction and the P99 of the angular deviations are stored in PostgreSQL and
// come back with the latest matching baseline.
func TestU2_10_03_Integration_DirectionBaselineIsStoredAndRetrieved(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set; disposable PostgreSQL required")
	}
	ctx := context.Background()
	repo, err := NewPostgresRepository(ctx, dbURL, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	rec := directionBaselineFixture(time.Now().UTC().Add(-time.Hour), 271.5)
	rec.CameraID = uuid.New().String()
	id, err := repo.WriteBaseline(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}

	got, found, err := repo.LatestBaseline(ctx, BaselineLookup{
		CameraID: rec.CameraID, ChannelID: rec.ChannelID, ObjectType: rec.ObjectType, EventTypeID: rec.EventTypeID,
		MetricName: rec.MetricName, Weekday: rec.Weekday, TimeSlot: rec.TimeSlot, Timezone: rec.Timezone, BufferMinutes: rec.BufferMinutes,
	})

	if err != nil || !found || got.BaselineID != id {
		t.Fatalf("got = %+v, found = %v, err = %v; want baseline %s", got, found, err, id)
	}
	stats := got.Statistics
	if stats.MeanDirection == nil || *stats.MeanDirection != 271.5 || stats.ResultantLength == nil || *stats.ResultantLength != 0.75 || stats.P99 != 12.5 {
		t.Fatalf("statistics = %+v; want mean direction 271.5, resultant length 0.75 and P99 12.5", stats)
	}
}
