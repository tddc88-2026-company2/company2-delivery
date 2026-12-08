package processor

import (
	"context"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// arrivedAt is the wall-clock time the test frames arrive at.
var arrivedAt = time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)

// newSilentChannelProcessor returns a zone processor whose frames arrive at
// arrivedAt by the wall clock.
func newSilentChannelProcessor() (*Processor, *fakeRepo) {
	proc, repo := newZoneProcessor(squareZone)
	proc.now = func() time.Time { return arrivedAt }
	return proc, repo
}

func trackIDsOf(events []domain.EventRecord) []string {
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.TrackID)
	}
	return ids
}

func TestSilentChannelEndsItsTracksAndLowersTheCounts(t *testing.T) {
	// Arrange: a inside the zone and b outside, then the stream stops
	proc, repo := newSilentChannelProcessor()
	handleFrames(t, proc, 0, frame{inside("a"), outside("b")}, frame{inside("a"), outside("b")})

	// Act: no frame for streamLostTimeout by the wall clock
	proc.EndSilentChannels(context.Background(), arrivedAt.Add(streamLostTimeout))

	// Assert: both tracks end at their last detection, with features
	ended := repo.eventsOfType("track_ended")
	if len(ended) != 2 {
		t.Fatalf("track_ended = %v, want a and b", trackIDsOf(ended))
	}
	for _, e := range ended {
		if e.Timestamp != frameTime(1) {
			t.Errorf("track_ended of %s at %s, want the last detection, %s", e.TrackID, e.Timestamp, frameTime(1))
		}
	}
	if len(repo.features) != 2 {
		t.Errorf("track_features = %d, want 2", len(repo.features))
	}

	// Assert: the count falls just after the last observation, marked as a
	// lost stream
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0")
	drop := repo.eventsOfType("zone_object_count")[1]
	last, _ := time.Parse(time.RFC3339Nano, frameTime(1))
	if want := last.Add(time.Millisecond).Format(time.RFC3339Nano); drop.Timestamp != want {
		t.Errorf("count 0 at %s, want 1 ms after the last observation, %s", drop.Timestamp, want)
	}
	if drop.Reason != domain.ReasonStreamLost {
		t.Errorf("count 0 reason = %q, want %q", drop.Reason, domain.ReasonStreamLost)
	}
	if first := repo.eventsOfType("zone_object_count")[0]; first.Reason != "" {
		t.Errorf("count from a frame has reason %q, want none", first.Reason)
	}
}

func TestChannelWithARecentFrameIsLeftAlone(t *testing.T) {
	// Arrange
	proc, repo := newSilentChannelProcessor()
	handleFrames(t, proc, 0, frame{inside("a")})

	// Act: just under the timeout
	proc.EndSilentChannels(context.Background(), arrivedAt.Add(streamLostTimeout-time.Second))

	// Assert: nothing ended or lowered
	if ended := repo.eventsOfType("track_ended"); len(ended) != 0 {
		t.Errorf("track_ended = %v, want none", trackIDsOf(ended))
	}
	assertZoneCounts(t, repo, "zone-a/Human=1")
}

func TestOnlyTheSilentChannelIsEnded(t *testing.T) {
	// Arrange: channel 1 stops, channel 2 keeps sending
	proc, repo := newSilentChannelProcessor()
	handleFrames(t, proc, 0, frame{inside("a")})
	proc.now = func() time.Time { return arrivedAt.Add(streamLostTimeout) }
	other := observation(frameTime(1), personAt("c", outsideX, outsideY))
	other.ChannelID = "2"
	if err := proc.Handle(context.Background(), other); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	// Act
	proc.EndSilentChannels(context.Background(), arrivedAt.Add(streamLostTimeout))

	// Assert: only a, on channel 1, ended
	if got := trackIDsOf(repo.eventsOfType("track_ended")); len(got) != 1 || got[0] != "a" {
		t.Errorf("track_ended = %v, want [a]", got)
	}
}

func TestChannelThatSendsAgainStartsNormally(t *testing.T) {
	// Arrange: the stream stops with a inside, and its tracks are ended
	proc, repo := newSilentChannelProcessor()
	handleFrames(t, proc, 0, frame{inside("a")})
	proc.EndSilentChannels(context.Background(), arrivedAt.Add(streamLostTimeout))

	// Act: the camera sends again 10 minutes later, with a new person
	// inside; the next check comes soon after
	proc.now = func() time.Time { return arrivedAt.Add(10 * time.Minute) }
	handleFrames(t, proc, 6000, frame{inside("d")}, frame{inside("d")})
	proc.EndSilentChannels(context.Background(), arrivedAt.Add(10*time.Minute+5*time.Second))

	// Assert: a is not ended again, and d is counted from its frame,
	// without a mark
	if got := trackIDsOf(repo.eventsOfType("track_ended")); len(got) != 1 || got[0] != "a" {
		t.Errorf("track_ended = %v, want only a", got)
	}
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0", "zone-a/Human=1")
	if back := repo.eventsOfType("zone_object_count")[2]; back.Timestamp != frameTime(6000) || back.Reason != "" {
		t.Errorf("count after the outage = %+v, want at %s without a reason", back, frameTime(6000))
	}
}

func TestSilentChannelLeavesBagStatesAlone(t *testing.T) {
	// Arrange: a person with a confirmed bag, then the stream stops
	s := newBagScene(t)
	s.play("111"+repeat("0", 10), 0.5)
	bags := len(s.proc.bags)
	if bags == 0 {
		t.Fatal("expected a bag state before the outage")
	}

	// Act
	s.proc.EndSilentChannels(context.Background(), time.Now().Add(streamLostTimeout))

	// Assert: the track ended, but its bag state is kept, and no bag event
	if len(s.proc.bags) != bags {
		t.Errorf("bag states = %d, want %d", len(s.proc.bags), bags)
	}
	if len(s.repo.eventsOfType("track_ended")) != 1 {
		t.Errorf("track_ended = %d, want 1", len(s.repo.eventsOfType("track_ended")))
	}
	s.assertBagEvents(0, 0)
}

// reasonsOf returns the reasons of the zone_object_count events, in order.
func reasonsOf(repo *fakeRepo) []string {
	var reasons []string
	for _, e := range repo.eventsOfType("zone_object_count") {
		reasons = append(reasons, e.Reason)
	}
	return reasons
}

func TestChannelBackBeforeTheCheckIsEndedAsALostStream(t *testing.T) {
	// Arrange: a inside, then nothing; the last check before the camera is
	// back comes just under the timeout
	proc, repo := newSilentChannelProcessor()
	handleFrames(t, proc, 0, frame{inside("a")})
	proc.EndSilentChannels(context.Background(), arrivedAt.Add(streamLostTimeout-time.Second))

	// Act: the camera is back, empty, just after the timeout, before the
	// next check
	proc.now = func() time.Time { return arrivedAt.Add(streamLostTimeout + time.Second) }
	handleFrames(t, proc, 310, frame{})

	// Assert: a ends as with the check, with a marked 0 just after its last
	// detection, and the returning frame confirms the zone empty
	if got := trackIDsOf(repo.eventsOfType("track_ended")); len(got) != 1 || got[0] != "a" {
		t.Fatalf("track_ended = %v, want [a]", got)
	}
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0", "zone-a/Human=0")
	if got := reasonsOf(repo); got[1] != domain.ReasonStreamLost || got[2] != "" {
		t.Errorf("reasons = %q, want the drop marked and the returning count not", got)
	}
	if back := repo.eventsOfType("zone_object_count")[2]; back.Timestamp != frameTime(310) {
		t.Errorf("returning count at %s, want the returning frame, %s", back.Timestamp, frameTime(310))
	}
}

func TestEmptyReturnConfirmsTheZoneEmptySoTheNextEntryCounts(t *testing.T) {
	// Arrange: a inside, then the stream stops and the check ends a
	proc, repo := newSilentChannelProcessor()
	handleFrames(t, proc, 0, frame{inside("a")})
	proc.EndSilentChannels(context.Background(), arrivedAt.Add(streamLostTimeout))

	// Act: the camera is back with the zone empty, and later d enters
	proc.now = func() time.Time { return arrivedAt.Add(10 * time.Minute) }
	handleFrames(t, proc, 6000, frame{}, frame{}, frame{inside("d")})

	// Assert: one unmarked 0 in the returning frame only, then d's 1
	assertZoneCounts(t, repo, "zone-a/Human=1", "zone-a/Human=0", "zone-a/Human=0", "zone-a/Human=1")
	if got := reasonsOf(repo); got[1] != domain.ReasonStreamLost || got[2] != "" || got[3] != "" {
		t.Errorf("reasons = %q, want only the drop marked", got)
	}
	if back := repo.eventsOfType("zone_object_count")[2]; back.Timestamp != frameTime(6000) {
		t.Errorf("returning count at %s, want the first returning frame, %s", back.Timestamp, frameTime(6000))
	}
}
