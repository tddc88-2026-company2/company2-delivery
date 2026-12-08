package domain

import (
	"testing"
	"time"
)

// A zone or line version is active over [ValidFrom, ValidTo), the
// tstzrange(valid_from, valid_to) of the exclusion constraints on
// zone_versions and line_versions (migration 000013).
func TestActiveAt(t *testing.T) {
	from := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	cases := []struct {
		name string
		from time.Time
		to   *time.Time
		at   time.Time
		want bool
	}{
		{"before ValidFrom", from, &to, from.Add(-time.Nanosecond), false},
		{"at ValidFrom", from, &to, from, true},
		{"just before ValidTo", from, &to, to.Add(-time.Nanosecond), true},
		{"at ValidTo", from, &to, to, false},
		{"at ValidTo, given in another time zone", from, &to, to.In(time.FixedZone("CET", 3600)), false},
		{"open ValidTo", from, nil, from.AddDate(10, 0, 0), true},
		{"zero ValidFrom", time.Time{}, &to, from, true},
		{"ValidTo equal to ValidFrom", from, &from, from, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := (ZoneVersion{ValidFrom: c.from, ValidTo: c.to}).ActiveAt(c.at); got != c.want {
				t.Errorf("ZoneVersion.ActiveAt(%v) = %v; want %v", c.at, got, c.want)
			}
			if got := (LineVersion{ValidFrom: c.from, ValidTo: c.to}).ActiveAt(c.at); got != c.want {
				t.Errorf("LineVersion.ActiveAt(%v) = %v; want %v", c.at, got, c.want)
			}
		})
	}
}
