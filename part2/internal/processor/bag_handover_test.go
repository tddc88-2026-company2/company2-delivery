package processor

import (
	"context"
	"slices"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

var handoverNow = time.Date(2026, 11, 4, 15, 0, 0, 0, time.UTC)

// handedAt is when the giver was last seen with the bag in the tests below.
var handedAt = handoverNow.Add(-10 * time.Minute)

func bagLeft(track string, x, y float64, firedAfter time.Duration) repository.BagLeft {
	return repository.BagLeft{ChannelID: "1", ObjectType: "Human", TrackID: track, EventID: "left-" + track,
		X: x, Y: y, DetachmentTime: handedAt.Format(time.RFC3339Nano), Time: handedAt.Add(firedAfter)}
}

func bagPickup(track string, x, y float64, after time.Duration) repository.BagPickup {
	return repository.BagPickup{ChannelID: "1", ObjectType: "Human", TrackID: track, X: x, Y: y, Time: handedAt.Add(after)}
}

// Requirement: U2-11-01
// A bag_left by A and a bag_picked_up by B, close in place and time, record one
// "bag handover" anomaly with A as giver and B as receiver, without a baseline.
// B's pickup is confirmed before A's bag_left fires, as with Team 1's timeout.
func TestU2_11_01_RecordBagHandoverAnomaly(t *testing.T) {
	reader := &mockReader{
		lefts:   []repository.BagLeft{bagLeft("person_123", 0.50, 0.40, 6*time.Second)},
		pickups: []repository.BagPickup{bagPickup("person_456", 0.52, 0.41, 2*time.Second)},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return handoverNow }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// The drop and the pickup keep their own anomalies beside the handover.
	if len(writer.anomalies) != 3 || len(writer.baselines) != 0 {
		t.Fatalf("got %d anomalies and %d baselines; want unattended item, bag picked up and bag handover, no baselines",
			len(writer.anomalies), len(writer.baselines))
	}
	var a domain.AnomalyRecord
	var e domain.EventRecord
	for i := range writer.anomalies {
		if writer.anomalies[i].AnomalyType == "bag_handover" {
			a, e = writer.anomalies[i], writer.events[i]
		}
	}
	pickupTime := handedAt.Add(2 * time.Second)
	if a.BaselineID != "" || a.ScoreMethod != "rule_trigger" || a.Score != 1.0 || a.RuleVersion != "v1" ||
		!a.DetectedAt.Equal(pickupTime) || a.EventID != e.EventID {
		t.Errorf("unexpected anomaly: %+v", a)
	}
	want := "Bag handover detected from person_123 to person_456 at location (0.52, 0.41)"
	if a.Explanation != want {
		t.Errorf("explanation = %q; want %q", a.Explanation, want)
	}
	if e.EventTypeID != 4 || e.ChannelID != "1" || !e.StartTime.Equal(handedAt) || e.EndTime == nil || !e.EndTime.Equal(pickupTime) {
		t.Errorf("unexpected event: %+v", e)
	}
	pos, ok := e.Attributes["position"].(map[string]any)
	if !ok || pos["x"] != 0.52 || pos["y"] != 0.41 {
		t.Errorf("position = %v; want the pickup position (0.52, 0.41)", e.Attributes["position"])
	}
	if e.Attributes["previous_owner_track_id"] != "person_123" || e.Attributes["new_owner_track_id"] != "person_456" ||
		e.Attributes["bag_left_event_id"] != "left-person_123" {
		t.Errorf("unexpected attributes: %v", e.Attributes)
	}
	roles := map[string]string{}
	for _, tr := range e.AssociatedTracks {
		roles[tr.Role] = tr.SourceTrackID
	}
	if len(e.AssociatedTracks) != 2 || roles["giver"] != "person_123" || roles["receiver"] != "person_456" {
		t.Errorf("associated tracks = %+v; want person_123 as giver and person_456 as receiver", e.AssociatedTracks)
	}

	proc.now = func() time.Time { return handoverNow.Add(time.Minute) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if len(writer.anomalies) != 3 {
		t.Errorf("rerun produced %d anomalies; want 3", len(writer.anomalies))
	}
}

// Requirement: U2-11-01
// A closer pickup that shows up after the drop was paired adds no second
// handover for the same bag; the first pairing stays.
func TestBagHandover_LaterPickupAddsNoSecondHandover(t *testing.T) {
	reader := &mockReader{
		lefts:   []repository.BagLeft{bagLeft("a", 0.50, 0.40, 6*time.Second)},
		pickups: []repository.BagPickup{bagPickup("b", 0.50, 0.40, 4*time.Second)},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return handoverNow }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	reader.pickups = append(reader.pickups, bagPickup("c", 0.50, 0.40, time.Second))
	proc.now = func() time.Time { return handoverNow.Add(time.Minute) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	var receivers []string
	for i, a := range writer.anomalies {
		if a.AnomalyType == "bag_handover" {
			receivers = append(receivers, writer.events[i].Attributes["new_owner_track_id"].(string))
		}
	}
	if len(receivers) != 1 || receivers[0] != "b" {
		t.Errorf("handover receivers = %v; want only b, the first pairing", receivers)
	}
}

// bagLeftAt is a bag_left whose giver last had the bag at handedAt+detached,
// sent at handedAt+fired.
func bagLeftAt(track string, x, y float64, detached, fired time.Duration) repository.BagLeft {
	bl := bagLeft(track, x, y, fired)
	bl.DetachmentTime = handedAt.Add(detached).Format(time.RFC3339Nano)
	return bl
}

// handoverPairs returns the giver and receiver of every handover writer holds,
// in the order they were written.
func handoverPairs(writer *mockWriter) [][2]string {
	var pairs [][2]string
	for i, a := range writer.anomalies {
		if a.AnomalyType == "bag_handover" {
			attrs := writer.events[i].Attributes
			pairs = append(pairs, [2]string{attrs["previous_owner_track_id"].(string), attrs["new_owner_track_id"].(string)})
		}
	}
	return pairs
}

// handoversAt runs one cycle at handedAt+after and returns every handover
// written so far.
func handoversAt(t *testing.T, proc *Processor, writer *mockWriter, after time.Duration) [][2]string {
	t.Helper()
	proc.now = func() time.Time { return handedAt.Add(after) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run %s after handedAt: %v", after, err)
	}
	return handoverPairs(writer)
}

// Requirement: U2-11-01
// A handover is written once its 20 s window and the 3 s for Part 1's late
// writes have passed, and reruns write no second one.
func TestBagHandover_WaitsUntilTheWindowHasPassed(t *testing.T) {
	reader := &mockReader{
		lefts:   []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
		pickups: []repository.BagPickup{bagPickup("b", 0.5, 0.5, 2*time.Second)},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())

	for _, after := range []time.Duration{8 * time.Second, 22 * time.Second} {
		if got := handoversAt(t, proc, writer, after); len(got) != 0 {
			t.Fatalf("handovers %s after handedAt = %v; want none yet", after, got)
		}
	}
	want := [][2]string{{"a", "b"}}
	for _, after := range []time.Duration{23 * time.Second, time.Minute, 10 * time.Minute} {
		if got := handoversAt(t, proc, writer, after); !slices.Equal(got, want) {
			t.Fatalf("handovers %s after handedAt = %v; want %v", after, got, want)
		}
	}
}

// Requirement: U2-11-01
// Part 1 sends bag_left when the bag is only hidden, for example while the giver
// turns away, and bag_picked_up for the giver when the bag is seen again. Another
// person's pickup nearby then gives no handover. Here the giver's pickup is at
// the end of the window and reaches InfluxDB a few seconds late, as Part 1's
// batched writes can.
func TestU2_11_01_GiverPickingUpTheBagAgainIsNoHandover(t *testing.T) {
	reader := &mockReader{
		lefts:   []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
		pickups: []repository.BagPickup{bagPickup("b", 0.5, 0.5, 2*time.Second)},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())

	for _, after := range []time.Duration{8 * time.Second, 21 * time.Second} {
		if got := handoversAt(t, proc, writer, after); len(got) != 0 {
			t.Fatalf("handovers %s after handedAt = %v; want none", after, got)
		}
	}
	reader.pickups = append(reader.pickups, bagPickup("a", 0.8, 0.5, 19*time.Second))
	for _, after := range []time.Duration{23 * time.Second, 10 * time.Minute} {
		if got := handoversAt(t, proc, writer, after); len(got) != 0 {
			t.Fatalf("handovers %s after handedAt = %v; want none", after, got)
		}
	}
}

// Requirement: U2-11-01
// T2-11 01-d: a hands the bag to b, and b hands it back within the window, so
// a's pickup is b's bag and not a's own bag seen again. b's bag_left comes when
// b walks away, after a's window has passed. Until then a's pickup looks like
// a's own bag; then both handovers are written.
func TestU2_11_01_BagHandedBackIsTwoHandovers(t *testing.T) {
	reader := &mockReader{
		lefts: []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
		pickups: []repository.BagPickup{
			bagPickup("b", 0.52, 0.5, 2*time.Second),
			bagPickup("a", 0.5, 0.5, 12*time.Second),
		},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())

	if got := handoversAt(t, proc, writer, 23*time.Second); len(got) != 0 {
		t.Fatalf("handovers before b's bag_left = %v; want none", got)
	}
	reader.lefts = append(reader.lefts, bagLeftAt("b", 0.52, 0.5, 10*time.Second, 40*time.Second))
	want := [][2]string{{"a", "b"}, {"b", "a"}}
	for _, after := range []time.Duration{41 * time.Second, 10 * time.Minute} {
		if got := handoversAt(t, proc, writer, after); !slices.Equal(got, want) {
			t.Fatalf("handovers %s after handedAt = %v; want %v", after, got, want)
		}
	}
}

// Requirement: U2-11-01
// A pickup is the receiver of at most one handover, also when two drops that
// could take it are decided in different cycles: the first one decided keeps it.
// x was sent first, but y's giver last had the bag earlier, so y is decided first.
func TestBagHandover_DecidedPickupStaysWithItsDrop(t *testing.T) {
	reader := &mockReader{
		lefts: []repository.BagLeft{
			bagLeftAt("x", 0.5, 0.5, 10*time.Second, 15*time.Second),
			bagLeftAt("y", 0.5, 0.5, 8*time.Second, 20*time.Second),
		},
		pickups: []repository.BagPickup{bagPickup("p", 0.5, 0.5, 12*time.Second)},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())

	want := [][2]string{{"y", "p"}}
	for _, after := range []time.Duration{31 * time.Second, 33 * time.Second, 10 * time.Minute} {
		if got := handoversAt(t, proc, writer, after); !slices.Equal(got, want) {
			t.Fatalf("handovers %s after handedAt = %v; want %v", after, got, want)
		}
	}
}

// The cases from the timing analysis: which drop and pickup pairs are a handover.
func TestBagHandoverMatching(t *testing.T) {
	tests := []struct {
		name      string
		lefts     []repository.BagLeft
		pickups   []repository.BagPickup
		want      [][2]string // giver, receiver
		configure func(*Processor)
	}{
		{name: "own bag picked up again is no handover",
			lefts:   []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{bagPickup("a", 0.5, 0.5, 2*time.Second)}},
		{name: "pickup too far away",
			lefts:   []repository.BagLeft{bagLeft("a", 0.1, 0.1, 6*time.Second)},
			pickups: []repository.BagPickup{bagPickup("b", 0.6, 0.1, 2*time.Second)}},
		{name: "pickup 15 s after the giver last had the bag is in the 20 s window",
			lefts:   []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{bagPickup("b", 0.5, 0.5, 15*time.Second)},
			want:    [][2]string{{"a", "b"}}},
		{name: "pickup 25 s after the giver last had the bag is too late",
			lefts:   []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{bagPickup("b", 0.5, 0.5, 25*time.Second)}},
		{name: "a narrower window from the settings refuses the later pickup",
			lefts:     []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups:   []repository.BagPickup{bagPickup("b", 0.5, 0.5, 8*time.Second)},
			configure: func(p *Processor) { p.SetHandoverMatching(0.2, 5*time.Second) }},
		{name: "the giver picking up a bag again in the window means the bag was only hidden",
			lefts: []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{
				bagPickup("b", 0.5, 0.5, 2*time.Second),
				bagPickup("a", 0.6, 0.5, 12*time.Second),
			}},
		{name: "the giver picking up a bag after the window does not undo the handover",
			lefts: []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{
				bagPickup("b", 0.5, 0.5, 2*time.Second),
				bagPickup("a", 0.6, 0.5, 21*time.Second),
			},
			want: [][2]string{{"a", "b"}}},
		{name: "the giver's pickup on another channel is another track",
			lefts: []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{
				bagPickup("b", 0.5, 0.5, 2*time.Second),
				{ChannelID: "2", ObjectType: "Human", TrackID: "a", X: 0.5, Y: 0.5, Time: handedAt.Add(12 * time.Second)},
			},
			want: [][2]string{{"a", "b"}}},
		{name: "a trade, where each puts their bag down and takes the other's, is two handovers",
			lefts: []repository.BagLeft{
				bagLeftAt("a", 0.3, 0.5, 0, 6*time.Second),
				bagLeftAt("b", 0.6, 0.5, time.Second, 7*time.Second),
			},
			pickups: []repository.BagPickup{
				bagPickup("a", 0.6, 0.5, 9*time.Second),
				bagPickup("b", 0.3, 0.5, 10*time.Second),
			},
			want: [][2]string{{"a", "b"}, {"b", "a"}}},
		{name: "a bag handed back in the window is two handovers",
			lefts: []repository.BagLeft{
				bagLeft("a", 0.5, 0.5, 6*time.Second),
				bagLeftAt("b", 0.52, 0.5, 10*time.Second, 16*time.Second),
			},
			pickups: []repository.BagPickup{
				bagPickup("b", 0.52, 0.5, 2*time.Second),
				bagPickup("a", 0.5, 0.5, 12*time.Second),
			},
			want: [][2]string{{"a", "b"}, {"b", "a"}}},
		{name: "a chain from a to b to c in the window is two handovers",
			lefts: []repository.BagLeft{
				bagLeft("a", 0.5, 0.5, 6*time.Second),
				bagLeftAt("b", 0.52, 0.5, 8*time.Second, 14*time.Second),
			},
			pickups: []repository.BagPickup{
				bagPickup("b", 0.52, 0.5, 2*time.Second),
				bagPickup("c", 0.54, 0.5, 10*time.Second),
			},
			want: [][2]string{{"a", "b"}, {"b", "c"}}},
		{name: "the giver's pickup near another drop outside that drop's window is its own bag",
			lefts: []repository.BagLeft{
				bagLeft("a", 0.5, 0.5, 6*time.Second),
				bagLeftAt("c", 0.8, 0.5, -15*time.Second, -9*time.Second),
			},
			pickups: []repository.BagPickup{
				bagPickup("b", 0.5, 0.5, 2*time.Second),
				bagPickup("a", 0.8, 0.5, 12*time.Second),
			}},
		// a hands its bag to b and takes c's bag. Then the camera loses c's bag on
		// a and sees it again: that says whether a kept c's bag, not a's own.
		{name: "only the giver's first pickup after the drop says whether it got its bag back",
			lefts: []repository.BagLeft{
				bagLeft("a", 0.5, 0.5, 6*time.Second),
				bagLeftAt("c", 0.2, 0.5, 4*time.Second, 10*time.Second),
				bagLeftAt("a", 0.2, 0.5, 11*time.Second, 16*time.Second),
			},
			pickups: []repository.BagPickup{
				bagPickup("b", 0.52, 0.5, 2*time.Second),
				bagPickup("a", 0.2, 0.5, 8*time.Second),
				bagPickup("a", 0.8, 0.5, 18*time.Second),
			},
			want: [][2]string{{"a", "b"}, {"c", "a"}}},
		{name: "pickup just before the giver was last seen with the bag",
			lefts:   []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{bagPickup("b", 0.5, 0.5, -3*time.Second)},
			want:    [][2]string{{"a", "b"}}},
		{name: "pickup on another channel",
			lefts: []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{{ChannelID: "2", ObjectType: "Human", TrackID: "b",
				X: 0.5, Y: 0.5, Time: handedAt.Add(2 * time.Second)}}},
		{name: "the receiver closest in time wins",
			lefts: []repository.BagLeft{bagLeft("a", 0.5, 0.5, 6*time.Second)},
			pickups: []repository.BagPickup{
				bagPickup("far_in_time", 0.5, 0.5, 4*time.Second),
				bagPickup("close_in_time", 0.5, 0.5, time.Second),
			},
			want: [][2]string{{"a", "close_in_time"}}},
		{name: "one pickup completes only one handover",
			lefts: []repository.BagLeft{
				bagLeft("a", 0.5, 0.5, 6*time.Second),
				bagLeft("c", 0.5, 0.5, 7*time.Second),
			},
			pickups: []repository.BagPickup{bagPickup("b", 0.5, 0.5, 2*time.Second)},
			want:    [][2]string{{"a", "b"}}},
		{name: "without a detachment time the bag_left time is used",
			lefts: []repository.BagLeft{{ChannelID: "1", ObjectType: "Human", TrackID: "a",
				X: 0.5, Y: 0.5, Time: handedAt.Add(6 * time.Second)}},
			pickups: []repository.BagPickup{bagPickup("b", 0.5, 0.5, 3*time.Second)},
			want:    [][2]string{{"a", "b"}}},
		{name: "no handover without a drop",
			pickups: []repository.BagPickup{bagPickup("b", 0.5, 0.5, 2*time.Second)}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reader := &mockReader{lefts: test.lefts, pickups: test.pickups}
			writer := &mockWriter{}
			proc := New(reader, writer, "camera", "UTC", 60, 4, false, zap.NewNop())
			proc.now = func() time.Time { return handoverNow }
			if test.configure != nil {
				test.configure(proc)
			}
			if err := proc.Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := handoverPairs(writer); !slices.Equal(got, test.want) {
				t.Errorf("handovers = %v; want %v", got, test.want)
			}
		})
	}
}

// Requirement: U2-25-03, U2-25-04, U2-25-05
// bag_handover resolves zone_version_id using pu.X/Y at pickupTime (even when the
// giver's bag_left position bl.X/Y was outside that zone) and leaves zone_version_id nil
// when the pickup falls outside all configured zones.
func TestU2_25_03_BagHandoverZoneResolutionAndFallback(t *testing.T) {
	zoneAID := "00000000-0000-0000-0000-000000000f11"
	zoneAVerID := "00000000-0000-0000-0000-000000000f12"

	writer := &mockWriter{
		zoneVersions: []domain.ZoneVersion{
			{
				ZoneVersionID: zoneAVerID, ZoneID: zoneAID, VersionNumber: 1,
				Polygon:   []geometry.Position{{X: 0.5, Y: 0.4}, {X: 0.8, Y: 0.4}, {X: 0.8, Y: 0.7}, {X: 0.5, Y: 0.7}},
				ValidFrom: handoverNow.AddDate(0, -1, 0),
			},
		},
	}
	reader := &mockReader{
		// giver detached at (0.42, 0.45) just outside Zone A; receiver picked up at (0.55, 0.50) inside Zone A.
		// second pair occurs completely outside Zone A.
		lefts: []repository.BagLeft{
			bagLeft("giver-in", 0.42, 0.45, 6*time.Second),
			bagLeft("giver-out", 0.15, 0.15, 6*time.Second),
		},
		pickups: []repository.BagPickup{
			bagPickup("recv-in", 0.55, 0.50, 2*time.Second),
			bagPickup("recv-out", 0.20, 0.20, 2*time.Second),
		},
	}

	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return handoverNow }
	proc.rules = nil

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	byGiver := make(map[string]domain.EventRecord, 2)
	for _, ev := range writer.events {
		if ev.EventTypeID == handoverEventTypeID {
			byGiver[ev.Attributes["previous_owner_track_id"].(string)] = ev
		}
	}
	if len(byGiver) != 2 {
		t.Fatalf("got %d handovers; want 2", len(byGiver))
	}

	inEv := byGiver["giver-in"]
	if inEv.ZoneVersionID == nil || *inEv.ZoneVersionID != zoneAVerID ||
		inEv.Attributes["zone_id"] != zoneAID || inEv.Attributes["zone_version_id"] != zoneAVerID {
		t.Errorf("in-zone handover = %+v; want zone %s/%s from pu.X/Y", inEv, zoneAID, zoneAVerID)
	}
	outEv := byGiver["giver-out"]
	if outEv.ZoneVersionID != nil {
		t.Errorf("outside handover zone_version_id = %v; want nil", outEv.ZoneVersionID)
	}
	if _, ok := outEv.Attributes["zone_id"]; ok {
		t.Errorf("outside handover unexpectedly contains zone_id: %v", outEv.Attributes)
	}
}

// floorZoneID and floorZoneVersionID name a zone over the lower part of the
// image, y 0.6 to 1.0. A person standing in it, with standingBox, has the feet
// (0.5, 0.7) inside the zone and the box centre (0.5, 0.5) outside it.
const (
	floorZoneID        = "00000000-0000-0000-0000-000000000e21"
	floorZoneVersionID = "00000000-0000-0000-0000-000000000e22"
)

func standingBox() *repository.BoundingBox {
	return &repository.BoundingBox{Top: 0.3, Bottom: 0.7, Left: 0.45, Right: 0.55}
}

func floorZoneWriter(now time.Time) *mockWriter {
	return &mockWriter{zoneVersions: []domain.ZoneVersion{{
		ZoneVersionID: floorZoneVersionID, ZoneID: floorZoneID, VersionNumber: 1,
		Polygon:   []geometry.Position{{X: 0, Y: 0.6}, {X: 1, Y: 0.6}, {X: 1, Y: 1}, {X: 0, Y: 1}},
		ValidFrom: now.AddDate(0, -1, 0),
	}}}
}

// assertInFloorZone checks that ev is in the floor zone, and that its position
// is still the box centre.
func assertInFloorZone(t *testing.T, name string, ev domain.EventRecord) {
	t.Helper()
	if ev.ZoneVersionID == nil || *ev.ZoneVersionID != floorZoneVersionID ||
		ev.Attributes["zone_id"] != floorZoneID || ev.Attributes["zone_version_id"] != floorZoneVersionID {
		t.Errorf("%s zone = %v, attributes %v; want the floor zone by the ground point", name, ev.ZoneVersionID, ev.Attributes)
	}
	want := map[string]any{"x": 0.5, "y": 0.5}
	if got, ok := ev.Attributes["position"].(map[string]any); !ok || got["x"] != want["x"] || got["y"] != want["y"] {
		t.Errorf("%s position = %v; want the box centre %v", name, ev.Attributes["position"], want)
	}
}

// Requirement: U2-25-03
// A handover is placed in the zone by the ground point of the receiver's box at
// the pickup, not by the box centre.
func TestU2_25_03_BagHandoverUsesGroundPointForZone(t *testing.T) {
	writer := floorZoneWriter(handoverNow)
	pickup := bagPickup("receiver", 0.5, 0.5, 2*time.Second)
	pickup.BoundingBox = standingBox()
	reader := &mockReader{
		lefts:   []repository.BagLeft{bagLeft("giver", 0.5, 0.5, 6*time.Second)},
		pickups: []repository.BagPickup{pickup},
	}
	proc := New(reader, writer, "00000000-0000-0000-0000-0000000000c1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return handoverNow }
	proc.rules = nil

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var handovers []domain.EventRecord
	for _, ev := range writer.events {
		if ev.EventTypeID == handoverEventTypeID {
			handovers = append(handovers, ev)
		}
	}
	if len(handovers) != 1 {
		t.Fatalf("got %d handovers; want 1", len(handovers))
	}
	assertInFloorZone(t, "handover", handovers[0])
}
