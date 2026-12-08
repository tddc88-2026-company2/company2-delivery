package processor

import (
	"context"
	"math"
	"testing"

	"github.com/google/uuid"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// testProximity is D_prox in the proximity tests. It and every position below
// are multiples of 1/64, so that the box centres and distances are exact in
// floating point and a distance can equal D_prox exactly.
const testProximity = 0.25

// step is the smallest distance the positions below differ by.
const step = 1.0 / 64

// testProximityClasses are the classes compared in the proximity tests, the
// same as the default PROXIMITY_CLASSES.
var testProximityClasses = map[string]bool{
	"human": true, "car": true, "bus": true, "truck": true, "bike": true, "vehicle": true, "vehicleother": true,
}

func newProximityProcessor() (*Processor, *fakeRepo) {
	motion := testMotion
	motion.ProximityDistance = testProximity
	motion.ProximityClasses = testProximityClasses
	return newTestProcessorWithMotion(motion)
}

// objectAt returns a detection of trackID of the given class with its
// bounding box centred on (x, y).
func objectAt(trackID, class string, x, y float32) domain.Detection {
	return domain.Detection{
		ObjectTrackID:     trackID,
		ClassType:         class,
		ClassScore:        0.8,
		BoundingBoxLeft:   x - 1.0/16,
		BoundingBoxRight:  x + 1.0/16,
		BoundingBoxTop:    y - 1.0/16,
		BoundingBoxBottom: y + 1.0/16,
	}
}

func personAt(trackID string, x, y float32) domain.Detection {
	return objectAt(trackID, "Human", x, y)
}

// frame is the detections of one observation.
type frame []domain.Detection

// handleFrames feeds one observation per frame on channel 1, a frame every
// 100 ms, starting at frame number first.
func handleFrames(t *testing.T, proc *Processor, first int, frames ...frame) {
	t.Helper()
	for i, dets := range frames {
		obs := observation(frameTime(first+i), dets...)
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle frame %d: %v", first+i, err)
		}
	}
}

// endTrackAt sends the camera's TrackEnded for trackID in frame n.
func endTrackAt(t *testing.T, proc *Processor, n int, trackID string) {
	t.Helper()
	obs := domain.TrackObservation{
		ChannelID:   "1",
		Timestamp:   frameTime(n),
		TrackEvents: []domain.TrackEvent{{ObjectTrackID: trackID, EventType: "TrackEnded"}},
	}
	if err := proc.Handle(context.Background(), obs); err != nil {
		t.Fatalf("Handle frame %d: %v", n, err)
	}
}

// nearPairsOf returns the pairs of the near_other_track events written, as
// "first/second", in order.
func nearPairsOf(repo *fakeRepo) []string {
	var pairs []string
	for _, e := range repo.eventsOfType("near_other_track") {
		pairs = append(pairs, e.TrackID+"/"+e.OtherTrackID)
	}
	return pairs
}

func TestU1_06_01_TracksComingTogetherEmitOneEvent(t *testing.T) {
	// Arrange: B moves towards A from 0.5 away. At 0.25 it is at D_prox, which
	// is not below it, and at 0.125 it is within it
	proc, repo := newProximityProcessor()

	// Act
	handleFrames(t, proc, 0,
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.75, 0.5)},
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.625, 0.5)},
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.5, 0.5)},
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.375, 0.5)},
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.3125, 0.5)},
	)

	// Assert
	near := repo.eventsOfType("near_other_track")
	if len(near) != 1 {
		t.Fatalf("want 1 near_other_track, got %d", len(near))
	}
	if want := frameTime(3); near[0].Timestamp != want {
		t.Errorf("timestamp = %q, want the first frame within D_prox %q", near[0].Timestamp, want)
	}
}

func TestU1_06_01_TracksFarApartEmitNothing(t *testing.T) {
	// Arrange
	proc, repo := newProximityProcessor()
	far := frame{personAt("a", 0.25, 0.5), personAt("b", 0.75, 0.5)}

	// Act
	handleFrames(t, proc, 0, far, far, far, far, far, far, far, far, far, far)

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 0 {
		t.Errorf("want no near_other_track, got %v", pairs)
	}
}

func TestU1_06_01_DistanceAroundThreshold(t *testing.T) {
	tests := []struct {
		name     string
		distance float32
		wantNear int
	}{
		{"just above D_prox", testProximity + step, 0},
		{"exactly D_prox", testProximity, 0},
		{"just below D_prox", testProximity - step, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newProximityProcessor()

			// Act
			handleFrames(t, proc, 0, frame{personAt("a", 0.25, 0.5), personAt("b", 0.25+tt.distance, 0.5)})

			// Assert
			if got := len(repo.eventsOfType("near_other_track")); got != tt.wantNear {
				t.Errorf("want %d near_other_track, got %d", tt.wantNear, got)
			}
		})
	}
}

func TestU1_06_01_SamePositionEmitsDistanceZero(t *testing.T) {
	// Arrange
	proc, repo := newProximityProcessor()

	// Act
	handleFrames(t, proc, 0, frame{personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5)})

	// Assert
	near := repo.eventsOfType("near_other_track")
	if len(near) != 1 {
		t.Fatalf("want 1 near_other_track, got %d", len(near))
	}
	if near[0].Distance == nil || *near[0].Distance != 0 {
		t.Errorf("distance = %v, want 0 and present", near[0].Distance)
	}
}

func TestU1_06_01_EachPairOfThreeTracks(t *testing.T) {
	// Arrange
	proc, repo := newProximityProcessor()

	// Act
	handleFrames(t, proc, 0, frame{personAt("c", 0.5, 0.5), personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5)})

	// Assert
	got := nearPairsOf(repo)
	want := []string{"a/b", "a/c", "b/c"}
	if len(got) != len(want) {
		t.Fatalf("pairs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("pairs = %v, want %v", got, want)
			break
		}
	}
}

func TestU1_06_01_OnlyTracksInRecordAndFrameAreCompared(t *testing.T) {
	t.Run("ended track", func(t *testing.T) {
		// Arrange: B ends in frame 1, and A then moves to where B was
		proc, repo := newProximityProcessor()
		handleFrames(t, proc, 0, frame{personAt("a", 0.25, 0.5), personAt("b", 0.75, 0.5)})
		endTrackAt(t, proc, 1, "b")

		// Act
		handleFrames(t, proc, 2, frame{personAt("a", 0.75, 0.5)})

		// Assert
		if pairs := nearPairsOf(repo); len(pairs) != 0 {
			t.Errorf("want no near_other_track with an ended track, got %v", pairs)
		}
	})
	t.Run("track missing from the frame", func(t *testing.T) {
		// Arrange: B is in the record but not detected in frame 1, when A
		// moves to where B was
		proc, repo := newProximityProcessor()
		handleFrames(t, proc, 0, frame{personAt("a", 0.25, 0.5), personAt("b", 0.75, 0.5)})

		// Act
		handleFrames(t, proc, 1, frame{personAt("a", 0.75, 0.5)})

		// Assert
		if pairs := nearPairsOf(repo); len(pairs) != 0 {
			t.Errorf("want no near_other_track with a stale position, got %v", pairs)
		}
	})
}

func TestU1_06_01_OnlyProximityClassesAreCompared(t *testing.T) {
	tests := []struct {
		name     string
		one      string
		other    string
		wantNear int
	}{
		{"human and car", "Human", "Car", 1},
		{"human and bus", "Human", "Bus", 1},
		{"human and truck", "Human", "Truck", 1},
		// A cyclist is a Human box on top of a Bike box, so this pair is also
		// how every cyclist looks
		{"human and bike", "Human", "Bike", 1},
		{"human and vehicle without a subclass", "Human", "Vehicle", 1},
		{"human and other vehicle", "Human", "VehicleOther", 1},
		{"two vehicles", "Car", "Truck", 1},
		{"class in other case", "human", "BUS", 1},
		// The camera reports a person's head and face as tracks of their own
		// inside the person's box, so a person would always be near them
		{"human and head", "Human", "Head", 0},
		{"human and face", "Human", "Face", 0},
		{"human and unclassified", "Human", "unknown", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newProximityProcessor()

			// Act
			handleFrames(t, proc, 0, frame{objectAt("a", tt.one, 0.5, 0.5), objectAt("b", tt.other, 0.5, 0.5)})

			// Assert
			if got := len(repo.eventsOfType("near_other_track")); got != tt.wantNear {
				t.Errorf("want %d near_other_track, got %d", tt.wantNear, got)
			}
		})
	}
}

func TestU1_06_01_ConfiguredProximityClassesAreUsed(t *testing.T) {
	// Arrange: only Human is compared
	motion := testMotion
	motion.ProximityDistance = testProximity
	motion.ProximityClasses = map[string]bool{"human": true}
	proc, repo := newTestProcessorWithMotion(motion)

	// Act
	handleFrames(t, proc, 0, frame{personAt("a", 0.5, 0.5), objectAt("b", "Car", 0.5, 0.5), personAt("c", 0.5, 0.5)})

	// Assert
	if got := nearPairsOf(repo); len(got) != 1 || got[0] != "a/c" {
		t.Errorf("pairs = %v, want only [a/c], the two humans", got)
	}
}

func TestU1_06_01_ProximityClassesDoNotDependOnMicroEventClasses(t *testing.T) {
	// Arrange: only Human may emit the other micro events, but Bus is still
	// compared for near_other_track
	proc, repo := newProximityProcessor()
	proc.motion.MicroEventClasses = map[string]bool{"human": true}

	// Act
	handleFrames(t, proc, 0, frame{personAt("a", 0.5, 0.5), objectAt("b", "Bus", 0.5, 0.5)})

	// Assert
	if got := nearPairsOf(repo); len(got) != 1 {
		t.Errorf("pairs = %v, want one near_other_track for the human and the bus", got)
	}
}

func TestU1_06_01_TracksOnOtherChannelsAreNotCompared(t *testing.T) {
	// Arrange: the same image position on two cameras is not the same place
	proc, repo := newProximityProcessor()
	ctx := context.Background()
	camera1 := observation(frameTime(0), personAt("a", 0.5, 0.5))
	camera2 := observation(frameTime(0), personAt("b", 0.5, 0.5))
	camera2.ChannelID = "2"

	// Act
	for _, obs := range []domain.TrackObservation{camera1, camera2} {
		if err := proc.Handle(ctx, obs); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 0 {
		t.Errorf("want no near_other_track across channels, got %v", pairs)
	}
}

func TestU1_06_01_MissingPositionEmitsNothing(t *testing.T) {
	// Arrange: A's box is NaN in frame 1, and valid again and near B in frame 2
	proc, repo := newProximityProcessor()
	nan := float32(math.NaN())
	broken := personAt("a", 0.5, 0.5)
	broken.BoundingBoxLeft, broken.BoundingBoxRight = nan, nan

	// Act
	handleFrames(t, proc, 0,
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.75, 0.5)},
		frame{broken, personAt("b", 0.75, 0.5)},
		frame{personAt("a", 0.75, 0.5), personAt("b", 0.75, 0.5)},
	)

	// Assert
	near := repo.eventsOfType("near_other_track")
	if len(near) != 1 {
		t.Fatalf("want 1 near_other_track, once the position is valid again; got %d", len(near))
	}
	if want := frameTime(2); near[0].Timestamp != want {
		t.Errorf("timestamp = %q, want %q", near[0].Timestamp, want)
	}
}

func TestU1_06_02_NearTrackPayloadFields(t *testing.T) {
	// Arrange: "track-b" is listed first in the frame, but "track-a" sorts first
	proc, repo := newProximityProcessor()
	b := objectAt("track-b", "Car", 0.5, 0.5)
	a := personAt("track-a", 0.5+0.125, 0.5)

	// Act
	handleFrames(t, proc, 0,
		frame{objectAt("track-b", "Car", 0.5, 0.5), personAt("track-a", 0.875, 0.5)},
		frame{b, a},
	)

	// Assert
	near := repo.eventsOfType("near_other_track")
	if len(near) != 1 {
		t.Fatalf("want 1 near_other_track, got %d", len(near))
	}
	e := near[0]
	if _, err := uuid.Parse(e.EventID); err != nil {
		t.Errorf("event ID %q is not a UUID: %v", e.EventID, err)
	}
	if e.Position == nil || e.OtherPosition == nil || e.Distance == nil || e.Detection == nil {
		t.Fatalf("position, distance or detection missing from payload: %+v", e)
	}
	if e.Velocity != nil {
		t.Errorf("velocity = %v, want none for near_other_track", *e.Velocity)
	}

	// The rest of the payload is compared at once. The camera time is that
	// of frame 1, where the pair first came within D_prox.
	type payload struct {
		ChannelID, TrackID, ObjectType, OtherTrackID, OtherObjectType, Timestamp string
		Position, OtherPosition                                                  domain.Position
		Distance                                                                 float64
		Detection                                                                domain.Detection
	}
	got := payload{e.ChannelID, e.TrackID, e.ObjectType, e.OtherTrackID, e.OtherObjectType, e.Timestamp,
		*e.Position, *e.OtherPosition, *e.Distance, *e.Detection}
	want := payload{"1", "track-a", "Human", "track-b", "Car", frameTime(1),
		domain.Position{X: 0.625, Y: 0.5}, domain.Position{X: 0.5, Y: 0.5}, 0.125, a}
	if got != want {
		t.Errorf("payload =\n%+v\nwant\n%+v", got, want)
	}
}

func TestU1_06_02_DistanceIsEuclidean(t *testing.T) {
	// Arrange: 12 and 16 steps apart along the axes, which is 20 steps in a
	// straight line, like 3, 4 and 5
	motion := testMotion
	motion.ProximityDistance = 0.5
	proc, repo := newTestProcessorWithMotion(motion)

	// Act
	handleFrames(t, proc, 0, frame{personAt("a", 0.25, 0.25), personAt("b", 0.25+12*step, 0.25+16*step)})

	// Assert
	near := repo.eventsOfType("near_other_track")
	if len(near) != 1 || near[0].Distance == nil {
		t.Fatalf("want 1 near_other_track with a distance, got %+v", near)
	}
	if want := 20 * step; *near[0].Distance != want {
		t.Errorf("distance = %v, want %v", *near[0].Distance, want)
	}
}

func TestU1_06_02_EventIDsAreUnique(t *testing.T) {
	// Arrange: four tracks at one place are six pairs
	proc, repo := newProximityProcessor()

	// Act
	handleFrames(t, proc, 0, frame{
		personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5), personAt("c", 0.5, 0.5), personAt("d", 0.5, 0.5),
	})

	// Assert
	near := repo.eventsOfType("near_other_track")
	if len(near) != 6 {
		t.Fatalf("want 6 near_other_track, got %d", len(near))
	}
	seen := map[string]bool{}
	for _, e := range near {
		if seen[e.EventID] {
			t.Fatalf("duplicate event ID %q", e.EventID)
		}
		seen[e.EventID] = true
	}
}

func TestU1_06_03_StayingNearEmitsOnce(t *testing.T) {
	// Arrange: within D_prox for ten frames, with a varying distance down to 0
	proc, repo := newProximityProcessor()
	var frames []frame
	for i := 0; i < 10; i++ {
		frames = append(frames, frame{personAt("a", 0.5, 0.5), personAt("b", 0.5+float32(i%4)*step, 0.5)})
	}

	// Act
	handleFrames(t, proc, 0, frames...)

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 1 {
		t.Errorf("want 1 near_other_track while the pair stays near, got %v", pairs)
	}
}

func TestU1_06_03_NewTrackNearAPairThatIsAlreadyNear(t *testing.T) {
	// Arrange: A and B are near from frame 0, and C joins them in frame 1
	proc, repo := newProximityProcessor()

	// Act
	handleFrames(t, proc, 0,
		frame{personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5)},
		frame{personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5), personAt("c", 0.5, 0.5)},
	)

	// Assert
	got := nearPairsOf(repo)
	want := []string{"a/b", "a/c", "b/c"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("pairs = %v, want %v: no new event for a/b", got, want)
	}
}

func TestU1_06_03_IndependentPairs(t *testing.T) {
	// Arrange: A and B near each other on the left, C and D on the right
	proc, repo := newProximityProcessor()
	pairs := frame{personAt("a", 0.125, 0.5), personAt("b", 0.125, 0.5), personAt("c", 0.875, 0.5), personAt("d", 0.875, 0.5)}

	// Act
	handleFrames(t, proc, 0, pairs, pairs, pairs)

	// Assert
	got := nearPairsOf(repo)
	if len(got) != 2 || got[0] != "a/b" || got[1] != "c/d" {
		t.Errorf("pairs = %v, want [a/b c/d]", got)
	}
}

func TestU1_06_03_RepeatedMessageEmitsOnce(t *testing.T) {
	// Arrange: the same frame, with the same camera time, arrives three times
	proc, repo := newProximityProcessor()
	obs := observation(frameTime(0), personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5))

	// Act
	for i := 0; i < 3; i++ {
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 1 {
		t.Errorf("want 1 near_other_track for a repeated message, got %v", pairs)
	}
}

func TestU1_06_03_MissedFrameDoesNotEmitAgain(t *testing.T) {
	// Arrange: the camera misses B in frame 1, and B is near A again in frame 2
	proc, repo := newProximityProcessor()

	// Act
	handleFrames(t, proc, 0,
		frame{personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5)},
		frame{personAt("a", 0.5, 0.5)},
		frame{personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5)},
	)

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 1 {
		t.Errorf("want 1 near_other_track, got %v", pairs)
	}
}

func TestU1_06_03_PairApartAndBackEmitsAgain(t *testing.T) {
	// Arrange: near, then at D_prox, which counts as apart, then near again
	proc, repo := newProximityProcessor()

	// Act
	handleFrames(t, proc, 0,
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.25, 0.5)},
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.25+testProximity, 0.5)},
		frame{personAt("a", 0.25, 0.5), personAt("b", 0.25, 0.5)},
	)

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 2 {
		t.Errorf("want a new near_other_track after the pair was apart, got %v", pairs)
	}
}

func TestU1_06_03_ReusedTrackIDEmitsAgain(t *testing.T) {
	// Arrange: A and B are near, A ends, and a new track with A's ID comes
	// up near B
	proc, repo := newProximityProcessor()
	handleFrames(t, proc, 0, frame{personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5)})
	endTrackAt(t, proc, 1, "a")

	// Act
	handleFrames(t, proc, 2, frame{personAt("a", 0.5, 0.5), personAt("b", 0.5, 0.5)})

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 2 {
		t.Errorf("want a new near_other_track for the new lifecycle, got %v", pairs)
	}
	if len(proc.nearPairs) != 1 {
		t.Errorf("near pairs = %v, want only the new lifecycle's pair", proc.nearPairs)
	}
}

func TestU1_06_01_LateFrameDoesNotUseNewerPositions(t *testing.T) {
	// Arrange: A moves to where B is in frame 2, without B. Frame 1 then
	// arrives late, with B. It is older than A's latest frame, so A keeps its
	// frame 2 position and is not part of frame 1. Comparing A anyway would
	// put A's position from frame 2 next to B's from frame 1.
	proc, repo := newProximityProcessor()
	ctx := context.Background()
	frames := []domain.TrackObservation{
		observation(frameTime(0), personAt("a", 0.25, 0.5), personAt("b", 0.75, 0.5)),
		observation(frameTime(2), personAt("a", 0.75, 0.5)),
		observation(frameTime(1), personAt("a", 0.25, 0.5), personAt("b", 0.75, 0.5)),
	}

	// Act
	for _, obs := range frames {
		if err := proc.Handle(ctx, obs); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 0 {
		t.Errorf("want no near_other_track from positions of different frames, got %v", pairs)
	}
}

func TestU1_06_01_TrackIsNotNearItself(t *testing.T) {
	// Arrange: the same track appears twice in one frame
	proc, repo := newProximityProcessor()

	// Act
	handleFrames(t, proc, 0, frame{personAt("a", 0.5, 0.5), personAt("a", 0.5, 0.5)})

	// Assert
	if pairs := nearPairsOf(repo); len(pairs) != 0 {
		t.Errorf("want no near_other_track for a track and itself, got %v", pairs)
	}
}
