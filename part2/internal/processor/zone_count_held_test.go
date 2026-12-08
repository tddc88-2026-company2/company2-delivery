package processor

import (
	"context"
	"fmt"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Part 1 writes zone_object_count only when a count changes, so the count of
// a zone and class that has not changed for days has its last row days back.
// These tests hold a count for longer than a day, which the zone count rules
// and their training once read only up to 24 hours back.
var heldFor = []time.Duration{30 * time.Hour, 30 * 24 * time.Hour}

// Requirement: U2-22-01, U2-22-07
// Two cars are parked in the zone for 30 hours or 30 days, then one
// leaves (2 → 1). That is a drop, not a car entering, so no unexpected class
// anomaly, whatever the car P99.
func TestU2_22_07_ADropAfterAHeldCountIsNotARise(t *testing.T) {
	left := zoneNow.Add(-20 * time.Minute)
	for _, held := range heldFor {
		t.Run(fmt.Sprintf("held %v", held), func(t *testing.T) {
			s := newZoneScenario(zoneCount(left.Add(-held), "Car", 2), zoneCount(left, "Car", 1))
			s.zeroBaseline("car", left, 0)
			s.run(t)
			if got := s.unexpected(); len(got) != 0 {
				t.Errorf("anomalies = %+v; want none for a car leaving", got)
			}
		})
	}
}

// Requirement: U2-21-01
// 12 people stay in the zone for 30 hours or 30 days, then 9 leave in
// one frame (12 → 3). The held 12 is the count at the start of the 20-second
// window, so the drop of 9 is above the P99 of 4.
func TestU2_21_01_ADropFromAHeldCountIsADecrease(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	observationStart := now.Add(-time.Hour)
	drop := observationStart.Add(5 * time.Minute)
	zoneID, zoneVerID, zones := crowdTestZones(now)
	for _, held := range heldFor {
		t.Run(fmt.Sprintf("held %v", held), func(t *testing.T) {
			writer := &mockWriter{zoneVersions: zones}
			seedCrowdBaseline(t, writer, drop, zoneVerID, "human", 4.0)
			proc := New(&mockReader{zoneCounts: []repository.ZoneObjectCount{
				{EventID: "c1", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 12, Time: drop.Add(-held)},
				{EventID: "c2", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 3, Time: drop},
			}}, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
			proc.now = func() time.Time { return now }

			if err := proc.runSuddenCrowdDisappearance(context.Background(), observationStart, now); err != nil {
				t.Fatalf("runSuddenCrowdDisappearance: %v", err)
			}

			if len(writer.anomalies) != 1 || writer.anomalies[0].ObservedValue != 9 {
				t.Errorf("anomalies = %+v; want one with the drop of 9", writer.anomalies)
			}
		})
	}
}

// Requirement: U2-20-02
// A car count of 2 written 30 hours or 30 days before the training
// window holds into it until the cars leave 3 hours in. A human count an hour
// before the window starts the channel's sampling at the window start. The
// first six 30-minute intervals are 2 for cars, not 0. A bus whose last count
// is old but that has no count in the read adds no samples of its own: it
// stays at 0, as before.
func TestU2_20_02_ACountHeldIntoTheTrainingWindowIsSampled(t *testing.T) {
	trainingStart := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	trainingEnd := trainingStart.Add(6 * time.Hour)
	zoneID, zoneVerID, zones := crowdTestZones(trainingEnd)
	for _, held := range heldFor {
		t.Run(fmt.Sprintf("held %v", held), func(t *testing.T) {
			reader := &mockReader{zoneCounts: []repository.ZoneObjectCount{
				{EventID: "bus", ChannelID: "1", ZoneID: zoneID, ObjectType: "bus", Count: 1, Time: trainingStart.Add(-held)},
				{EventID: "cars", ChannelID: "1", ZoneID: zoneID, ObjectType: "car", Count: 2, Time: trainingStart.Add(-held)},
				{EventID: "human", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 0, Time: trainingStart.Add(-time.Hour)},
				{EventID: "left", ChannelID: "1", ZoneID: zoneID, ObjectType: "car", Count: 0, Time: trainingStart.Add(3 * time.Hour)},
			}}
			proc := New(reader, &mockWriter{zoneVersions: zones}, "camera", "UTC", 60, 4, false, zap.NewNop())
			buckets := map[baselineKey][]float64{}

			if err := proc.addZoneOccupancySamples(context.Background(), buckets, map[baselineKey]string{}, trainingStart, trainingEnd, false); err != nil {
				t.Fatalf("addZoneOccupancySamples: %v", err)
			}

			// The context of the window's first slot gathers the intervals
			// of slots 0 to 3, all before the cars leave.
			samples := map[string][]float64{}
			for k, values := range buckets {
				if k.zoneVersionID == zoneVerID && k.weekday == ISOWeekday(trainingStart) && k.slot == 0 {
					samples[k.objectType] = append(samples[k.objectType], values...)
				}
			}
			for class, want := range map[string]float64{"car": 2, "bus": 0} {
				if len(samples[class]) == 0 {
					t.Errorf("no %s samples for the window's first slot", class)
				}
				for _, got := range samples[class] {
					if got != want {
						t.Errorf("%s samples for the window's first slot = %v; want every one %v", class, samples[class], want)
						break
					}
				}
			}
		})
	}
}

// Requirement: U2-21-02
// 12 people held from 30 hours or 30 days before the training window,
// then 9 leave in one frame an hour into it. That interval's largest 20-second
// decrease is 9. After a zoom at the window start, counts from before it do
// not train (U1-21-09), so the decrease is 0.
func TestU2_21_02_ADropFromACountHeldIntoTheTrainingWindowIsSampled(t *testing.T) {
	trainingStart := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	trainingEnd := trainingStart.Add(2 * time.Hour)
	zoneID, _, zones := crowdTestZones(trainingEnd)
	for _, tc := range []struct {
		held   time.Duration
		zoomed bool
		want   float64
	}{{heldFor[0], false, 9}, {heldFor[1], false, 9}, {heldFor[0], true, 0}} {
		t.Run(fmt.Sprintf("held %v, zoomed %v", tc.held, tc.zoomed), func(t *testing.T) {
			reader := &mockReader{zoneCounts: []repository.ZoneObjectCount{
				{EventID: "crowd", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 12, Time: trainingStart.Add(-tc.held)},
				{EventID: "left", ChannelID: "1", ZoneID: zoneID, ObjectType: "human", Count: 3, Time: trainingStart.Add(time.Hour)},
			}}
			proc := New(reader, &mockWriter{zoneVersions: zones}, "camera", "UTC", 60, 4, false, zap.NewNop())
			var recs []domain.BaselineRecord

			if err := proc.appendSuddenCrowdDisappearanceBaselines(context.Background(), trainingEnd, trainingStart, trainingEnd, tc.zoomed, &recs); err != nil {
				t.Fatalf("appendSuddenCrowdDisappearanceBaselines: %v", err)
			}

			highest := map[string]float64{}
			for _, r := range recs {
				if v, ok := highest[r.ObjectType]; !ok || r.Statistics.Max > v {
					highest[r.ObjectType] = r.Statistics.Max
				}
			}
			if highest["human"] != tc.want {
				t.Errorf("largest human decrease = %v; want %v", highest["human"], tc.want)
			}
		})
	}
}
