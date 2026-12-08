package processor

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

type recordingRepository struct {
	observations []domain.TrackObservation
	events       []domain.EventRecord
	features     []domain.TrackFeature

	writeErr        error
	writeEventErr   error
	writeFeatureErr error
}

func (r *recordingRepository) Write(_ context.Context, observation domain.TrackObservation) error {
	r.observations = append(r.observations, observation)
	return r.writeErr
}

func (r *recordingRepository) WriteEvent(_ context.Context, event domain.EventRecord) error {
	r.events = append(r.events, event)
	return r.writeEventErr
}

func (r *recordingRepository) WriteFeature(_ context.Context, feature domain.TrackFeature) error {
	r.features = append(r.features, feature)
	return r.writeFeatureErr
}

func (r *recordingRepository) Close() {}

func TestHandle_TrackLifecycle_WritesCalculatedFeature(t *testing.T) {
	repository := &recordingRepository{}
	processor := New(repository, zap.NewNop(), testMotion)
	start := domain.TrackObservation{
		ChannelID: "camera-1",
		Timestamp: "2026-10-09T10:00:00Z",
		Detections: []domain.Detection{{
			ObjectTrackID: "track-1",
			ClassType:     "person",
		}},
	}
	end := domain.TrackObservation{
		ChannelID: "camera-1",
		Timestamp: "2026-10-09T10:00:00.5Z",
		Detections: []domain.Detection{{
			ObjectTrackID:     "track-1",
			ClassType:         "person",
			BoundingBoxTop:    4,
			BoundingBoxBottom: 4,
			BoundingBoxLeft:   3,
			BoundingBoxRight:  3,
		}},
		TrackEvents: []domain.TrackEvent{{
			ObjectTrackID: "track-1",
			EventType:     "TrackEnded",
		}},
	}

	if err := processor.Handle(context.Background(), start); err != nil {
		t.Fatalf("Handle(start) returned error: %v", err)
	}
	if err := processor.Handle(context.Background(), end); err != nil {
		t.Fatalf("Handle(end) returned error: %v", err)
	}

	if len(repository.observations) != 2 {
		t.Fatalf("written observations = %d; want 2", len(repository.observations))
	}
	if len(repository.events) != 2 {
		t.Fatalf("written events = %d; want 2", len(repository.events))
	}
	if repository.events[0].EventType != "track_started" ||
		repository.events[1].EventType != "track_ended" {
		t.Errorf("event types = %q, %q; want track_started, track_ended",
			repository.events[0].EventType, repository.events[1].EventType)
	}
	if len(repository.features) != 1 {
		t.Fatalf("written features = %d; want 1", len(repository.features))
	}

	feature := repository.features[0]
	if feature.TrackID != "track-1" || feature.ObjectType != "person" {
		t.Errorf("feature identity = %q/%q; want track-1/person", feature.TrackID, feature.ObjectType)
	}
	if feature.Duration != 0.5 {
		t.Errorf("feature duration = %v; want 0.5", feature.Duration)
	}
	if feature.ObservationCount != 2 {
		t.Errorf("feature observation count = %d; want 2", feature.ObservationCount)
	}
	if feature.EndX != 3 || feature.EndY != 4 {
		t.Errorf("feature end position = (%v, %v); want (3, 4)", feature.EndX, feature.EndY)
	}
	if feature.AverageImageSpeed != 10 || feature.MaximumImageSpeed != 10 {
		t.Errorf("feature speeds = average %v, maximum %v; want 10, 10",
			feature.AverageImageSpeed, feature.MaximumImageSpeed)
	}
}

// fakeRepo records the events the processor writes.
type fakeRepo struct {
	events   []domain.EventRecord
	updates  []domain.EventRecord
	features []domain.TrackFeature
}

func (f *fakeRepo) Write(context.Context, domain.TrackObservation) error { return nil }

func (f *fakeRepo) WriteEvent(_ context.Context, e domain.EventRecord) error {
	f.events = append(f.events, e)
	return nil
}

func (f *fakeRepo) UpdateEvent(_ context.Context, e domain.EventRecord) error {
	f.updates = append(f.updates, e)
	return nil
}

func (f *fakeRepo) WriteFeature(_ context.Context, feature domain.TrackFeature) error {
	f.features = append(f.features, feature)
	return nil
}

func (f *fakeRepo) Close() {}

func (f *fakeRepo) eventsOfType(eventType string) []domain.EventRecord {
	var out []domain.EventRecord
	for _, e := range f.events {
		if e.EventType == eventType {
			out = append(out, e)
		}
	}
	return out
}

// testMotion is the motion configuration the tests run with: with a frame
// every 100 ms, motion_start needs four frames in a row above 0.05 (300 ms)
// and motion_stop six frames in a row below 0.05 (500 ms). The tests do not
// depend on the configured defaults.
var testMotion = MotionConfig{
	StartMinSpeed:         0.05,
	StartDuration:         300 * time.Millisecond,
	StopMaxSpeed:          0.05,
	StopDuration:          500 * time.Millisecond,
	SpeedUpThreshold:      1.0,
	BrakingThreshold:      1.0,
	AccelerationWindow:    1500 * time.Millisecond,
	DirectionThresholdDeg: 60,
	MinDirectionSpeed:     0.15,
	Window:                500 * time.Millisecond,
	MicroEventClasses:     map[string]bool{"human": true, "car": true},
	LostTrackTimeout:      time.Second,
}

func newTestProcessor() (*Processor, *fakeRepo) {
	return newTestProcessorWithMotion(testMotion)
}

func newTestProcessorWithMotion(motion MotionConfig) (*Processor, *fakeRepo) {
	repo := &fakeRepo{}
	return New(repo, zap.NewNop(), motion), repo
}

func observation(timestamp string, dets ...domain.Detection) domain.TrackObservation {
	return domain.TrackObservation{
		ChannelID:  "1",
		Timestamp:  timestamp,
		Detections: dets,
	}
}

func human(trackID string) domain.Detection {
	return domain.Detection{
		ObjectTrackID:     trackID,
		ClassType:         "Human",
		ClassScore:        0.5,
		BoundingBoxTop:    0.1,
		BoundingBoxBottom: 0.9,
		BoundingBoxLeft:   0.2,
		BoundingBoxRight:  0.4,
	}
}

func TestU1_02_02_NewTrackEmitsStartedOnce(t *testing.T) {
	proc, repo := newTestProcessor()
	ctx := context.Background()

	frames := []domain.TrackObservation{
		observation("2026-10-09T19:22:17.457416Z", human("track-a")),
		observation("2026-10-09T19:22:17.657416Z", human("track-a")),
		observation("2026-10-09T19:22:17.857416Z", human("track-a"), human("track-b")),
	}
	for _, f := range frames {
		if err := proc.Handle(ctx, f); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	started := repo.eventsOfType("track_started")
	if len(started) != 2 {
		t.Fatalf("want 2 track_started events (one per track), got %d", len(started))
	}
	if started[0].TrackID != "track-a" || started[1].TrackID != "track-b" {
		t.Errorf("unexpected track IDs: %q, %q", started[0].TrackID, started[1].TrackID)
	}
	for _, id := range []string{"track-a", "track-b"} {
		if trackOf(proc, id) == nil {
			t.Errorf("%s missing from active-track record", id)
		}
	}
}

func TestU1_02_03_StartedPayloadFields(t *testing.T) {
	proc, repo := newTestProcessor()
	const ts = "2026-10-09T19:22:17.457416Z"

	if err := proc.Handle(context.Background(), observation(ts, human("track-a"))); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	started := repo.eventsOfType("track_started")
	if len(started) != 1 {
		t.Fatalf("want 1 track_started event, got %d", len(started))
	}
	e := started[0]
	if e.EventID == "" {
		t.Error("event ID is empty")
	}
	if e.TrackID != "track-a" {
		t.Errorf("track ID = %q, want track-a", e.TrackID)
	}
	if e.Timestamp != ts {
		t.Errorf("timestamp = %q, want camera timestamp %q", e.Timestamp, ts)
	}
	if e.Detection == nil {
		t.Fatal("detection (position, score) missing from payload")
	}
	if *e.Detection != human("track-a") {
		t.Errorf("detection = %+v, want it unchanged from the camera", *e.Detection)
	}
}

func TestU1_02_01_ClassificationNotOverridden(t *testing.T) {
	proc, repo := newTestProcessor()
	det := human("track-a")
	det.ClassType = "Vehicle"
	det.ClassScore = 0.31

	if err := proc.Handle(context.Background(), observation("2026-10-09T19:22:17Z", det)); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	e := repo.eventsOfType("track_started")[0]
	if e.ObjectType != "Vehicle" || e.Detection.ClassScore != 0.31 {
		t.Errorf("got type %q score %v, want Vehicle 0.31", e.ObjectType, e.Detection.ClassScore)
	}
}

func TestU1_02_03_EventIDsAreUnique(t *testing.T) {
	proc, repo := newTestProcessor()
	ctx := context.Background()
	for _, id := range []string{"track-a", "track-b", "track-c"} {
		if err := proc.Handle(ctx, observation("2026-10-09T19:22:17Z", human(id))); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	seen := map[string]bool{}
	for _, e := range repo.events {
		if seen[e.EventID] {
			t.Fatalf("duplicate event ID %q", e.EventID)
		}
		seen[e.EventID] = true
	}
}

func TestU1_03_02_StoppedPayloadFields(t *testing.T) {
	proc, repo := newTestProcessor()
	ctx := context.Background()

	first := human("track-a")
	last := human("track-a")
	last.BoundingBoxLeft = 0.6
	last.BoundingBoxRight = 0.8

	frames := []domain.TrackObservation{
		observation("2026-10-09T19:22:17.457416Z", first),
		observation("2026-10-09T19:22:17.657416Z", last),
		{
			ChannelID:   "1",
			Timestamp:   "2026-10-09T19:22:17.857416Z",
			TrackEvents: []domain.TrackEvent{{ObjectTrackID: "track-a", EventType: "TrackEnded"}},
		},
	}
	for _, f := range frames {
		if err := proc.Handle(ctx, f); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	ended := repo.eventsOfType("track_ended")
	if len(ended) != 1 {
		t.Fatalf("want 1 track_ended event, got %d", len(ended))
	}
	if ended[0].Detection == nil {
		t.Fatal("final position missing from payload")
	}
	if *ended[0].Detection != last {
		t.Errorf("detection = %+v, want the last detection %+v", *ended[0].Detection, last)
	}
	if want := "2026-10-09T19:22:17.657416Z"; ended[0].Timestamp != want {
		t.Errorf("timestamp = %q, want the last detection's camera timestamp %q", ended[0].Timestamp, want)
	}

	started := repo.eventsOfType("track_started")[0]
	if ended[0].TrackID != started.TrackID {
		t.Errorf("track ID = %q, want the started event's %q", ended[0].TrackID, started.TrackID)
	}
	if _, err := uuid.Parse(ended[0].EventID); err != nil {
		t.Errorf("event ID %q is not a UUID: %v", ended[0].EventID, err)
	}
	if ended[0].EventID == started.EventID {
		t.Errorf("event ID %q is the same as the started event's", ended[0].EventID)
	}
}

func TestU1_03_04_TrackLostAfterTimeout(t *testing.T) {
	tests := []struct {
		name      string
		nextFrame string
		wantEnded int
	}{
		{"just under 1000 ms", "2026-10-09T19:22:18.456416Z", 0},
		{"at 1000 ms", "2026-10-09T19:22:18.457416Z", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proc, repo := newTestProcessor()
			ctx := context.Background()

			const lastSeen = "2026-10-09T19:22:17.457416Z"
			if err := proc.Handle(ctx, observation(lastSeen, human("track-a"))); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if err := proc.Handle(ctx, observation(tt.nextFrame)); err != nil {
				t.Fatalf("Handle: %v", err)
			}

			ended := repo.eventsOfType("track_ended")
			if len(ended) != tt.wantEnded {
				t.Fatalf("want %d track_ended events, got %d", tt.wantEnded, len(ended))
			}
			if tt.wantEnded == 1 && ended[0].Timestamp != lastSeen {
				t.Errorf("timestamp = %q, want last seen %q", ended[0].Timestamp, lastSeen)
			}
		})
	}
}

func TestU1_03_04_TimeoutOnlyEndsTracksOnSameChannel(t *testing.T) {
	proc, repo := newTestProcessor()
	ctx := context.Background()

	if err := proc.Handle(ctx, observation("2026-10-09T19:22:17Z", human("track-a"))); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	other := observation("2026-10-09T19:22:20Z")
	other.ChannelID = "2"
	if err := proc.Handle(ctx, other); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	if ended := repo.eventsOfType("track_ended"); len(ended) != 0 {
		t.Fatalf("want no track_ended from another channel's frame, got %d", len(ended))
	}
}

func TestU1_03_04_SameIDWithinLostTrackTimeoutContinuesTrack(t *testing.T) {
	tests := []struct {
		name        string
		gapFrames   int // frames of 100 ms without the track
		wantStarted int
		wantEnded   int
	}{
		{"back just within the timeout", 49, 1, 0},
		{"back at the timeout", 50, 2, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange: a 5 s timeout, and a person missed by the camera who
			// comes back 0.3 image widths away with the same track ID
			motion := testMotion
			motion.LostTrackTimeout = 5 * time.Second
			proc, repo := newTestProcessorWithMotion(motion)
			ctx := context.Background()
			var frames []domain.TrackObservation
			for i := 0; i < 5; i++ {
				frames = append(frames, observation(frameTime(i), humanAt("track-a", 0.2)))
			}
			back := 4 + tt.gapFrames
			// The channel goes on sending frames during the gap
			frames = append(frames, observation(frameTime(back-1)))
			for i := back; i < back+5; i++ {
				frames = append(frames, observation(frameTime(i), humanAt("track-a", 0.5)))
			}

			// Act
			for _, f := range frames {
				if err := proc.Handle(ctx, f); err != nil {
					t.Fatalf("Handle: %v", err)
				}
			}

			// Assert
			if got := len(repo.eventsOfType("track_started")); got != tt.wantStarted {
				t.Errorf("track_started = %d, want %d", got, tt.wantStarted)
			}
			if got := len(repo.eventsOfType("track_ended")); got != tt.wantEnded {
				t.Errorf("track_ended = %d, want %d", got, tt.wantEnded)
			}
			if tt.wantEnded > 0 {
				return
			}
			// The continued track spans the gap, and no speed is measured
			// across the gap, so the jump gives no speed peak
			ended := observation(frameTime(back + 5))
			ended.TrackEvents = []domain.TrackEvent{{ObjectTrackID: "track-a", EventType: "TrackEnded"}}
			if err := proc.Handle(ctx, ended); err != nil {
				t.Fatalf("Handle: %v", err)
			}
			if len(repo.features) != 1 {
				t.Fatalf("track_features = %d, want 1", len(repo.features))
			}
			if got, want := repo.features[0].Duration, float64(back+4)/10; math.Abs(got-want) > 1e-6 {
				t.Errorf("duration = %v s, want %v s", got, want)
			}
			if got := repo.features[0].MaximumImageSpeed; got > 0.1 {
				t.Errorf("maximum speed = %v, want no peak from the jump of 0.3", got)
			}
			if got := len(repo.eventsOfType("acceleration_of_object")); got != 0 {
				t.Errorf("acceleration_of_object = %d, want 0 from the gap", got)
			}
		})
	}
}

func TestU1_03_04_MotionStartsOverAfterGapOfLostTrackTime(t *testing.T) {
	tests := []struct {
		name      string
		gapFrames int // frames of 100 ms without the track
		wantFresh bool
	}{
		{"back within 1000 ms", 9, false},
		{"back after 2 s", 20, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange: a moving track, missed by the camera and back with
			// the same ID within the 5 s timeout
			motion := testMotion
			motion.LostTrackTimeout = 5 * time.Second
			proc, _ := newTestProcessorWithMotion(motion)
			ctx := context.Background()
			for i := 0; i < 10; i++ {
				if err := proc.Handle(ctx, observation(frameTime(i), humanAt("track-a", 0.2+float32(i)*moveStep))); err != nil {
					t.Fatalf("Handle: %v", err)
				}
			}
			state := proc.tracks[trackKey{channel: "1", track: "track-a"}]
			if state.Motion != domain.MotionMoving {
				t.Fatalf("motion before the gap = %v, want moving", state.Motion)
			}

			// Act
			back := observation(frameTime(9+tt.gapFrames), humanAt("track-a", 0.6))
			if err := proc.Handle(ctx, back); err != nil {
				t.Fatalf("Handle: %v", err)
			}

			// Assert: the same track either way
			state = proc.tracks[trackKey{channel: "1", track: "track-a"}]
			if state.StartTime != frameTime(0) || state.ObservationCount != 11 {
				t.Errorf("start = %s, observations = %d, want the track continued from %s with 11",
					state.StartTime, state.ObservationCount, frameTime(0))
			}
			fresh := len(state.MotionData.Samples) == 1 && state.Motion == domain.MotionUnknown
			if fresh != tt.wantFresh {
				t.Errorf("motion samples = %d, motion = %v; want fresh motion state %v",
					len(state.MotionData.Samples), state.Motion, tt.wantFresh)
			}
		})
	}
}

const (
	cameraA = "00000000-0000-0000-0000-0000000000c1"
	cameraB = "00000000-0000-0000-0000-0000000000c2"
)

// fromCamera returns obs as sent by the camera with cameraID.
func fromCamera(obs domain.TrackObservation, cameraID string) domain.TrackObservation {
	obs.CameraID = cameraID
	return obs
}

func TestSameTrackIDOnTwoCamerasKeepsSeparateTracks(t *testing.T) {
	// Arrange: each camera numbers its own tracks, both on channel 1
	proc, repo := newTestProcessor()
	ctx := context.Background()
	const ts = "2026-10-09T19:22:17Z"

	// Act
	for _, camera := range []string{cameraA, cameraB} {
		if err := proc.Handle(ctx, fromCamera(observation(ts, human("track-a")), camera)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Assert
	started := repo.eventsOfType("track_started")
	if len(started) != 2 {
		t.Fatalf("want a track_started per camera, got %d", len(started))
	}
	if started[0].CameraID != cameraA || started[1].CameraID != cameraB {
		t.Errorf("track_started cameras = %q, %q, want %q, %q",
			started[0].CameraID, started[1].CameraID, cameraA, cameraB)
	}
	if len(proc.tracks) != 2 {
		t.Errorf("active tracks = %d, want one per camera", len(proc.tracks))
	}
	if len(proc.bags) != 2 {
		t.Errorf("bag states = %d, want one per camera", len(proc.bags))
	}
}

func TestTimeoutOnlyEndsTracksOfSameCamera(t *testing.T) {
	// Arrange: camera A's track, then a later frame from camera B on the
	// same channel
	proc, repo := newTestProcessor()
	ctx := context.Background()
	if err := proc.Handle(ctx, fromCamera(observation("2026-10-09T19:22:17Z", human("track-a")), cameraA)); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	// Act
	if err := proc.Handle(ctx, fromCamera(observation("2026-10-09T19:22:20Z"), cameraB)); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	// Assert
	if ended := repo.eventsOfType("track_ended"); len(ended) != 0 {
		t.Fatalf("want no track_ended from another camera's frame, got %d", len(ended))
	}
}

func TestTrackEndedAndFeatureCarryTheCameraID(t *testing.T) {
	// Arrange
	repo := &recordingRepository{}
	proc := New(repo, zap.NewNop(), testMotion)
	ctx := context.Background()

	// Act: the track is lost after the timeout on its own camera
	for _, obs := range []domain.TrackObservation{
		observation("2026-10-09T19:22:17Z", human("track-a")),
		observation("2026-10-09T19:22:19Z"),
	} {
		if err := proc.Handle(ctx, fromCamera(obs, cameraB)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Assert
	if len(repo.features) != 1 || repo.features[0].CameraID != cameraB {
		t.Fatalf("features = %+v, want one from %q", repo.features, cameraB)
	}
	for _, event := range repo.events {
		if event.CameraID != cameraB {
			t.Errorf("%s camera = %q, want %q", event.EventType, event.CameraID, cameraB)
		}
	}
}

func TestU1_03_03_EndedTrackRemovedFromRecord(t *testing.T) {
	proc, repo := newTestProcessor()
	ctx := context.Background()

	frames := []domain.TrackObservation{
		observation("2026-10-09T19:22:17Z", human("track-a")),
		observation("2026-10-09T19:22:19Z"),
		observation("2026-10-09T19:22:20Z", human("track-a")),
	}
	for i, f := range frames {
		if err := proc.Handle(ctx, f); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if i == 1 {
			if trackOf(proc, "track-a") != nil {
				t.Fatal("lost track still in active-track record")
			}
		}
	}

	if started := repo.eventsOfType("track_started"); len(started) != 2 {
		t.Errorf("want a new track_started after the track ended, got %d in total", len(started))
	}
	if ended := repo.eventsOfType("track_ended"); len(ended) != 1 {
		t.Errorf("want exactly 1 track_ended, got %d", len(ended))
	}
}

func TestU1_03_04_ReturningTrackAfterTimeoutStartsNewLifecycle(t *testing.T) {
	proc, repo := newTestProcessor()
	ctx := context.Background()

	const lastSeen = "2026-10-09T19:22:17.000Z"
	const returned = "2026-10-09T19:22:18.200Z"
	frames := []domain.TrackObservation{
		observation(lastSeen, human("track-a")),
		observation("2026-10-09T19:22:17.999Z"),
		observation(returned, human("track-a")),
	}
	for _, f := range frames {
		if err := proc.Handle(ctx, f); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	ended := repo.eventsOfType("track_ended")
	if len(ended) != 1 {
		t.Fatalf("want 1 track_ended for the lost track, got %d", len(ended))
	}
	if ended[0].Timestamp != lastSeen {
		t.Errorf("track_ended timestamp = %q, want last seen %q", ended[0].Timestamp, lastSeen)
	}
	started := repo.eventsOfType("track_started")
	if len(started) != 2 {
		t.Fatalf("want a new track_started for the returning track, got %d in total", len(started))
	}
	if started[1].Timestamp != returned {
		t.Errorf("second track_started timestamp = %q, want %q", started[1].Timestamp, returned)
	}
	if state := trackOf(proc, "track-a"); state == nil || state.StartTime != returned {
		t.Error("active-track record does not hold the new lifecycle")
	}
}

func TestU1_03_02_StoppedClassMatchesLastDetection(t *testing.T) {
	proc, repo := newTestProcessor()
	ctx := context.Background()

	unclassified := human("track-a")
	unclassified.ClassType = "unknown"
	unclassified.ClassScore = 0
	classified := human("track-a")
	classified.ClassScore = 0.8

	frames := []domain.TrackObservation{
		observation("2026-10-09T19:22:17.457416Z", unclassified),
		observation("2026-10-09T19:22:17.657416Z", classified),
		{
			ChannelID:   "1",
			Timestamp:   "2026-10-09T19:22:17.857416Z",
			TrackEvents: []domain.TrackEvent{{ObjectTrackID: "track-a", EventType: "TrackEnded"}},
		},
	}
	for _, f := range frames {
		if err := proc.Handle(ctx, f); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	if started := repo.eventsOfType("track_started"); started[0].ObjectType != "unknown" {
		t.Errorf("track_started type = %q, want unknown", started[0].ObjectType)
	}
	e := repo.eventsOfType("track_ended")[0]
	if e.ObjectType != "Human" || e.Detection.ClassScore != 0.8 {
		t.Errorf("track_ended type %q score %v, want Human 0.8 from the last detection",
			e.ObjectType, e.Detection.ClassScore)
	}
}

func TestTrackFeaturesAndStoppedHaveLatestKnownClass(t *testing.T) {
	tests := []struct {
		name    string
		classes []string // one frame each
		want    string
	}{
		{"unknown first", []string{"unknown", "unknown", "unknown", "Human", "Human"}, "Human"},
		{"never classified", []string{"unknown", "unknown", "unknown"}, "unknown"},
		{"classified from the first frame", []string{"Human", "Human", "Human"}, "Human"},
		{"unknown last", []string{"Human", "Human", "unknown"}, "Human"},
		{"empty class last", []string{"Human", "Human", ""}, "Human"},
		{"reclassified", []string{"Car", "Truck", "Truck"}, "Truck"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proc, repo := newTestProcessor()
			ended := observation(frameTime(len(tt.classes)))
			ended.TrackEvents = []domain.TrackEvent{{ObjectTrackID: "track-a", EventType: "TrackEnded"}}
			var frames []domain.TrackObservation
			for i, class := range tt.classes {
				det := human("track-a")
				det.ClassType = class
				frames = append(frames, observation(frameTime(i), det))
			}
			for _, f := range append(frames, ended) {
				if err := proc.Handle(context.Background(), f); err != nil {
					t.Fatalf("Handle: %v", err)
				}
			}

			stopped := repo.eventsOfType("track_ended")
			if len(repo.features) != 1 || len(stopped) != 1 {
				t.Fatalf("features = %d, track_ended = %d, want 1 of each", len(repo.features), len(stopped))
			}
			if got := repo.features[0].ObjectType; got != tt.want {
				t.Errorf("track_features type = %q, want %q", got, tt.want)
			}
			if got := stopped[0].ObjectType; got != tt.want {
				t.Errorf("track_ended type = %q, want %q", got, tt.want)
			}
			if got := repo.eventsOfType("track_started")[0].ObjectType; got != tt.classes[0] {
				t.Errorf("track_started type = %q, want the first frame's %q", got, tt.classes[0])
			}
		})
	}
}

// frameTime returns the camera time of frame n, with a frame every 100 ms as
// the camera sends while objects are in view.
func frameTime(n int) string {
	start := time.Date(2026, 10, 9, 19, 22, 17, 0, time.UTC)
	return start.Add(time.Duration(n) * 100 * time.Millisecond).Format(time.RFC3339Nano)
}

// humanAt returns a detection of trackID with the box's left edge at left.
func humanAt(trackID string, left float32) domain.Detection {
	det := human(trackID)
	det.BoundingBoxLeft = left
	det.BoundingBoxRight = left + 0.25
	return det
}

// moveStep is how far a moving box goes per frame. It is a power of two, so
// that the box centre and the measured speed are exact in floating point.
const moveStep float32 = 1.0 / 64

// moveSpeed is the speed the processor measures for a box that moves
// moveStep in one frame, calculated the same way so that it is exactly equal.
func moveSpeed() float64 {
	return speedOf(moveStep)
}

// speedOf is the speed the processor measures for a box that moves step in
// one frame.
func speedOf(step float32) float64 {
	return float64(step) / (100 * time.Millisecond).Seconds()
}

// path is the left edge of a box in each frame, one frame every 100 ms.
type path []float32

// startAt returns a path with its first frame at left.
func startAt(left float32) path {
	return path{left}
}

// stay adds n frames that keep the last position.
func (p path) stay(n int) path {
	last := p[len(p)-1]
	for i := 0; i < n; i++ {
		p = append(p, last)
	}
	return p
}

// move adds n frames that each move step from the previous one.
func (p path) move(n int, step float32) path {
	for i := 0; i < n; i++ {
		p = append(p, p[len(p)-1]+step)
	}
	return p
}

// handlePath feeds track-a along p to proc, with p's first frame as frame
// number first.
func handlePath(t *testing.T, proc *Processor, first int, p path) {
	t.Helper()
	for i, left := range p {
		obs := observation(frameTime(first+i), humanAt("track-a", left))
		if err := proc.Handle(context.Background(), obs); err != nil {
			t.Fatalf("Handle frame %d: %v", first+i, err)
		}
	}
}

// stationary returns a path for a track that is first seen at left and then
// stays still long enough to become stationary: the 500 ms stop window of
// testMotion, from frame 1, the first frame with a speed, to frame 6. Frame 7
// is the first frame that can start a movement.
func stationary(left float32) path {
	return startAt(left).stay(6)
}

func TestU1_10_01_StationaryToMovingEmitsMotionStartOnce(t *testing.T) {
	// Arrange: stationary from frame 6, moving from frame 7. Frame 10 is
	// 300 ms after frame 7.
	proc, repo := newTestProcessor()
	p := stationary(0.25).move(4, moveStep)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	if started := repo.eventsOfType("motion_start"); len(started) != 1 {
		t.Fatalf("want 1 motion_start, got %d", len(started))
	}
	if got := trackOf(proc, "track-a").Motion; got != domain.MotionMoving {
		t.Errorf("motion state = %v, want moving after motion_start", got)
	}
}

func TestU1_10_01_NewTrackStartsUnknown(t *testing.T) {
	// Arrange
	proc, _ := newTestProcessor()

	// Act
	handlePath(t, proc, 0, startAt(0.25))

	// Assert
	if got := trackOf(proc, "track-a").Motion; got != domain.MotionUnknown {
		t.Errorf("motion state of a new track = %v, want unknown", got)
	}
}

func TestU1_10_01_TrackEnteringInMotionEmitsNoMotionStart(t *testing.T) {
	// Arrange: the track moves from its first frame, like a vehicle that
	// enters the view already moving
	proc, repo := newTestProcessor()

	// Act
	handlePath(t, proc, 0, startAt(0.25).move(20, moveStep))

	// Assert
	if started := repo.eventsOfType("motion_start"); len(started) != 0 {
		t.Errorf("want no motion_start for a track never seen still, got %d", len(started))
	}
	if got := trackOf(proc, "track-a").Motion; got != domain.MotionMoving {
		t.Errorf("motion state = %v, want moving without an event", got)
	}
}

func TestU1_10_01_StillnessMustLastBeforeMotionStart(t *testing.T) {
	tests := []struct {
		name        string
		stillFrames int
		wantStarted int
	}{
		// Frames 1-5 are 400 ms: the track is still unknown when it moves
		{"still for 400 ms", 5, 0},
		// Frames 1-6 are 500 ms: the track is stationary when it moves
		{"still for 500 ms", 6, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newTestProcessor()

			// Act
			handlePath(t, proc, 0, startAt(0.25).stay(tt.stillFrames).move(10, moveStep))

			// Assert
			if started := repo.eventsOfType("motion_start"); len(started) != tt.wantStarted {
				t.Errorf("want %d motion_start, got %d", tt.wantStarted, len(started))
			}
		})
	}
}

func TestU1_10_01_BriefPauseOfEnteringTrackIsNotStillness(t *testing.T) {
	// Arrange: the track enters moving in frames 1-2, pauses in frames 3-6
	// and moves on from frame 7. The pause is 300 ms, so the track was never
	// seen still for 500 ms and must not get motion_start. Without a restart
	// when the run changes direction, frames 1-6 would count as 500 ms still.
	proc, repo := newTestProcessor()
	p := startAt(0.25).move(2, moveStep).stay(4).move(10, moveStep)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	if started := repo.eventsOfType("motion_start"); len(started) != 0 {
		t.Errorf("want no motion_start for a track never seen still, got %d", len(started))
	}
}

func TestU1_10_01_SpeedBetweenThresholdsIsNotStillness(t *testing.T) {
	// Arrange: the stop speed is below the start speed, and the track drifts
	// at about 0.02 per second, between the two, for 1 s before it moves.
	// It was never below the stop speed, so it was never seen still.
	motion := testMotion
	motion.StopMaxSpeed = 0.01
	proc, repo := newTestProcessorWithMotion(motion)
	p := startAt(0.25).move(10, moveStep/8).move(10, moveStep)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	if started := repo.eventsOfType("motion_start"); len(started) != 0 {
		t.Errorf("want no motion_start for a track never seen still, got %d", len(started))
	}
}

func TestU1_10_01_NoMotionStartBelowMinSpeed(t *testing.T) {
	tests := []struct {
		name string
		path path
	}{
		{"still", startAt(0.25).stay(20)},
		// moveStep/8 per frame is about 0.02 per second, below v_min 0.05
		{"slow drift", stationary(0.25).move(20, moveStep/8)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newTestProcessor()

			// Act
			handlePath(t, proc, 0, tt.path)

			// Assert
			if started := repo.eventsOfType("motion_start"); len(started) != 0 {
				t.Errorf("want no motion_start, got %d", len(started))
			}
		})
	}
}

func TestU1_10_01_SpeedAtMinSpeedCountsAsStationary(t *testing.T) {
	tests := []struct {
		name        string
		minSpeed    float64
		wantStarted int
	}{
		{"speed equal to v_min", moveSpeed(), 0},
		{"speed just above v_min", math.Nextafter(moveSpeed(), 0), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			motion := testMotion
			motion.StartMinSpeed = tt.minSpeed
			proc, repo := newTestProcessorWithMotion(motion)

			// Act
			handlePath(t, proc, 0, stationary(0.25).move(10, moveStep))

			// Assert
			if started := repo.eventsOfType("motion_start"); len(started) != tt.wantStarted {
				t.Errorf("want %d motion_start, got %d", tt.wantStarted, len(started))
			}
		})
	}
}

func TestU1_10_01_ContinuedMovementEmitsNoFurtherMotionStart(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()

	// Act
	handlePath(t, proc, 0, stationary(0.25).move(30, moveStep))

	// Assert
	if started := repo.eventsOfType("motion_start"); len(started) != 1 {
		t.Errorf("want 1 motion_start for continued movement, got %d", len(started))
	}
}

func TestU1_10_01_NewLifecycleStartsUnknown(t *testing.T) {
	// Arrange: the track is stationary, moves in frames 7-9 and is then lost.
	// It returns in frame 20 and moves in frames 21-23. Each run is 200 ms,
	// but together they would be far more than 300 ms if the new lifecycle
	// kept the old one's motion state.
	proc, repo := newTestProcessor()

	// Act
	handlePath(t, proc, 0, stationary(0.25).move(3, moveStep))
	handlePath(t, proc, 20, startAt(0.5).move(3, moveStep))

	// Assert
	if ended := repo.eventsOfType("track_ended"); len(ended) != 1 {
		t.Fatalf("want the track lost once, got %d track_ended", len(ended))
	}
	if started := repo.eventsOfType("motion_start"); len(started) != 0 {
		t.Errorf("want no motion_start, got %d", len(started))
	}
	if got := trackOf(proc, "track-a").Motion; got != domain.MotionUnknown {
		t.Errorf("motion state of the new lifecycle = %v, want unknown", got)
	}
}

func TestU1_10_02_MotionStartPayloadFields(t *testing.T) {
	// Arrange: stationary from frame 6, first frame above v_min is frame 7
	proc, repo := newTestProcessor()
	p := stationary(0.25).move(4, moveStep)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	started := repo.eventsOfType("motion_start")
	if len(started) != 1 {
		t.Fatalf("want 1 motion_start, got %d", len(started))
	}
	e := started[0]
	if _, err := uuid.Parse(e.EventID); err != nil {
		t.Errorf("event ID %q is not a UUID: %v", e.EventID, err)
	}
	if trackStarted := repo.eventsOfType("track_started")[0]; e.EventID == trackStarted.EventID {
		t.Errorf("event ID %q is the same as the track_started event's", e.EventID)
	}
	if e.Detection == nil || e.Velocity == nil {
		t.Fatalf("position or initial velocity missing from payload: %+v", e)
	}

	// The rest of the payload is compared at once. Time, position and
	// velocity are those of frame 7, the first frame above v_min.
	type payload struct {
		ChannelID, TrackID, ObjectType, Timestamp string
		Detection                                 domain.Detection
		Velocity                                  float64
	}
	got := payload{e.ChannelID, e.TrackID, e.ObjectType, e.Timestamp, *e.Detection, *e.Velocity}
	want := payload{"1", "track-a", "Human", frameTime(7), humanAt("track-a", p[7]), moveSpeed()}
	if got != want {
		t.Errorf("payload =\n%+v\nwant\n%+v", got, want)
	}
}

func TestU1_10_03_MotionStartAfterConfiguredDuration(t *testing.T) {
	tests := []struct {
		name         string
		movingFrames int
		wantStarted  int
	}{
		{"200 ms above v_min", 3, 0},
		{"300 ms above v_min", 4, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newTestProcessor()

			// Act
			handlePath(t, proc, 0, stationary(0.25).move(tt.movingFrames, moveStep))

			// Assert
			if started := repo.eventsOfType("motion_start"); len(started) != tt.wantStarted {
				t.Errorf("want %d motion_start, got %d", tt.wantStarted, len(started))
			}
		})
	}
}

func TestU1_10_03_BriefExceedanceEmitsNothing(t *testing.T) {
	// Arrange: a stationary box jumps away and back, two frames above v_min,
	// three times with still frames in between
	proc, repo := newTestProcessor()
	p := stationary(0.25)
	for i := 0; i < 3; i++ {
		p = p.move(1, 4*moveStep).move(1, -4*moveStep).stay(2)
	}

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	if started := repo.eventsOfType("motion_start"); len(started) != 0 {
		t.Errorf("want no motion_start for jitter, got %d", len(started))
	}
	if got := trackOf(proc, "track-a").Motion; got != domain.MotionStationary {
		t.Errorf("motion state = %v, want still stationary after jitter", got)
	}
}

func TestU1_10_03_DipBelowMinSpeedRestartsDuration(t *testing.T) {
	// Arrange: stationary from frame 6, moving in frames 7-9, still in frame
	// 10, moving again from frame 11. Without the restart motion_start would
	// come in frame 10 with frame 7's time.
	proc, repo := newTestProcessor()
	p := stationary(0.25).move(3, moveStep).stay(1).move(4, moveStep)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	started := repo.eventsOfType("motion_start")
	if len(started) != 1 {
		t.Fatalf("want 1 motion_start, got %d", len(started))
	}
	if want := frameTime(11); started[0].Timestamp != want {
		t.Errorf("timestamp = %q, want the start of the second run %q", started[0].Timestamp, want)
	}
}

// startThenStill returns a path that is stationary until frame 6, moves in
// frames 7-10, so that motion_start is emitted in frame 10, and is then still
// for stillFrames frames from frame 11.
func startThenStill(stillFrames int) path {
	return stationary(0.25).move(4, moveStep).stay(stillFrames)
}

// motionEventTypes returns the types of the motion events written, in order.
func motionEventTypes(repo *fakeRepo) []string {
	var types []string
	for _, e := range repo.events {
		if e.EventType == "motion_start" || e.EventType == "motion_stop" {
			types = append(types, e.EventType)
		}
	}
	return types
}

func TestU1_08_01_MovingToStillEmitsMotionStopOnce(t *testing.T) {
	// Arrange: still from frame 11 for far longer than 500 ms
	proc, repo := newTestProcessor()

	// Act
	handlePath(t, proc, 0, startThenStill(20))

	// Assert
	if stopped := repo.eventsOfType("motion_stop"); len(stopped) != 1 {
		t.Fatalf("want 1 motion_stop, got %d", len(stopped))
	}
	if got := trackOf(proc, "track-a").Motion; got != domain.MotionStationary {
		t.Errorf("motion state = %v, want stationary after motion_stop", got)
	}
}

func TestU1_08_01_TrackEnteringInMotionCanStop(t *testing.T) {
	// Arrange: the track enters moving, so it becomes moving without
	// motion_start, and is then still from frame 11
	proc, repo := newTestProcessor()

	// Act
	handlePath(t, proc, 0, startAt(0.25).move(10, moveStep).stay(6))

	// Assert
	if got := strings.Join(motionEventTypes(repo), ","); got != "motion_stop" {
		t.Errorf("motion events = %q, want only motion_stop", got)
	}
}

func TestU1_08_01_StationaryTrackEmitsNoMotionStop(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()

	// Act
	handlePath(t, proc, 0, startAt(0.25).stay(20))

	// Assert
	if types := motionEventTypes(repo); len(types) != 0 {
		t.Errorf("want no motion events for a track that never moved, got %v", types)
	}
}

func TestU1_08_01_MotionStopAfterStabilizationWindow(t *testing.T) {
	tests := []struct {
		name        string
		stillFrames int
		wantStopped int
	}{
		{"400 ms below the stop speed", 5, 0},
		{"500 ms below the stop speed", 6, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newTestProcessor()

			// Act
			handlePath(t, proc, 0, startThenStill(tt.stillFrames))

			// Assert
			if stopped := repo.eventsOfType("motion_stop"); len(stopped) != tt.wantStopped {
				t.Errorf("want %d motion_stop, got %d", tt.wantStopped, len(stopped))
			}
		})
	}
}

func TestU1_08_01_SpeedAtStopMaxSpeedCountsAsMoving(t *testing.T) {
	// The track starts moving at moveStep per frame and then slows down to
	// slowStep per frame, which is still above zero, for 1 s.
	const slowStep = moveStep / 8
	tests := []struct {
		name        string
		stopSpeed   float64
		wantStopped int
	}{
		{"speed equal to the stop speed", speedOf(slowStep), 0},
		{"speed just below the stop speed", math.Nextafter(speedOf(slowStep), 1), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			motion := testMotion
			motion.StopMaxSpeed = tt.stopSpeed
			proc, repo := newTestProcessorWithMotion(motion)

			// Act
			handlePath(t, proc, 0, stationary(0.25).move(4, moveStep).move(10, slowStep))

			// Assert
			if stopped := repo.eventsOfType("motion_stop"); len(stopped) != tt.wantStopped {
				t.Errorf("want %d motion_stop, got %d", tt.wantStopped, len(stopped))
			}
		})
	}
}

func TestU1_08_01_BriefDipEmitsNothing(t *testing.T) {
	// Arrange: a 300 ms pause in frames 11-13, then moving again
	proc, repo := newTestProcessor()
	p := startThenStill(3).move(10, moveStep)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	if stopped := repo.eventsOfType("motion_stop"); len(stopped) != 0 {
		t.Errorf("want no motion_stop for a brief pause, got %d", len(stopped))
	}
	if got := trackOf(proc, "track-a").Motion; got != domain.MotionMoving {
		t.Errorf("motion state = %v, want still moving after a brief pause", got)
	}
}

func TestU1_08_01_MovementRestartsStabilizationWindow(t *testing.T) {
	// Arrange: a pause in frames 11-13, moving in frames 14-15, still from
	// frame 16. Without the restart motion_stop would come in frame 16 with
	// frame 11's time.
	proc, repo := newTestProcessor()
	p := startThenStill(3).move(2, moveStep).stay(6)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	stopped := repo.eventsOfType("motion_stop")
	if len(stopped) != 1 {
		t.Fatalf("want 1 motion_stop, got %d", len(stopped))
	}
	if want := frameTime(16); stopped[0].Timestamp != want {
		t.Errorf("timestamp = %q, want the start of the second still run %q", stopped[0].Timestamp, want)
	}
}

func TestU1_08_01_TrackEndedDuringWindowEmitsNothing(t *testing.T) {
	// Arrange: still in frames 11-13, and the camera ends the track in frame
	// 14, before the 500 ms window is over
	proc, repo := newTestProcessor()
	p := startThenStill(3)
	handlePath(t, proc, 0, p)
	ended := domain.TrackObservation{
		ChannelID:   "1",
		Timestamp:   frameTime(len(p)),
		TrackEvents: []domain.TrackEvent{{ObjectTrackID: "track-a", EventType: "TrackEnded"}},
	}

	// Act
	if err := proc.Handle(context.Background(), ended); err != nil {
		t.Fatalf("Handle: %v", err)
	}

	// Assert
	if got := repo.eventsOfType("track_ended"); len(got) != 1 {
		t.Fatalf("want 1 track_ended, got %d", len(got))
	}
	if stopped := repo.eventsOfType("motion_stop"); len(stopped) != 0 {
		t.Errorf("want no motion_stop for a track that left, got %d", len(stopped))
	}
}

func TestU1_08_01_MotionStartsAgainAfterStop(t *testing.T) {
	// Arrange: motion_start in frame 10, motion_stop in frame 16 after still
	// frames 11-16, and moving again in frames 17-20
	proc, repo := newTestProcessor()
	p := startThenStill(6).move(4, moveStep)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	got := strings.Join(motionEventTypes(repo), ",")
	if want := "motion_start,motion_stop,motion_start"; got != want {
		t.Errorf("motion events = %s, want %s", got, want)
	}
}

func TestU1_08_02_MotionStopPayloadFields(t *testing.T) {
	// Arrange: motion_start in frame 10, first frame below the stop speed is
	// frame 11
	proc, repo := newTestProcessor()
	p := startThenStill(6)

	// Act
	handlePath(t, proc, 0, p)

	// Assert
	stopped := repo.eventsOfType("motion_stop")
	if len(stopped) != 1 {
		t.Fatalf("want 1 motion_stop, got %d", len(stopped))
	}
	e := stopped[0]
	if _, err := uuid.Parse(e.EventID); err != nil {
		t.Errorf("event ID %q is not a UUID: %v", e.EventID, err)
	}
	if motionStart := repo.eventsOfType("motion_start")[0]; e.EventID == motionStart.EventID {
		t.Errorf("event ID %q is the same as the motion_start event's", e.EventID)
	}
	if e.Detection == nil {
		t.Fatalf("position missing from payload: %+v", e)
	}
	if e.Velocity != nil {
		t.Errorf("velocity = %v, want none for motion_stop", *e.Velocity)
	}

	// The rest of the payload is compared at once. Time and position are
	// those of frame 11, the first frame below the stop speed.
	type payload struct {
		ChannelID, TrackID, ObjectType, Timestamp string
		Detection                                 domain.Detection
	}
	got := payload{e.ChannelID, e.TrackID, e.ObjectType, e.Timestamp, *e.Detection}
	want := payload{"1", "track-a", "Human", frameTime(11), humanAt("track-a", p[11])}
	if got != want {
		t.Errorf("payload =\n%+v\nwant\n%+v", got, want)
	}
}

func TestHandle_TrackFeatureEdgeCases(t *testing.T) {
	tests := []struct {
		name         string
		observations int
	}{
		{"single observation", 1},
		{"identical timestamps", 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &recordingRepository{}
			p := New(repo, zap.NewNop(), testMotion)

			obs := domain.TrackObservation{
				ChannelID: "camera-1",
				Timestamp: "2026-10-09T10:00:00Z",
				Detections: []domain.Detection{{
					ObjectTrackID: "track-1",
					ClassType:     "person",
				}},
			}

			for i := 0; i < tt.observations; i++ {
				if err := p.Handle(context.Background(), obs); err != nil {
					t.Fatal(err)
				}
			}

			obs.Detections = nil
			obs.TrackEvents = []domain.TrackEvent{{
				ObjectTrackID: "track-1",
				EventType:     "TrackEnded",
			}}

			if err := p.Handle(context.Background(), obs); err != nil {
				t.Fatal(err)
			}

			if len(repo.features) != 1 {
				t.Fatalf("expected 1 feature, got %d", len(repo.features))
			}

			feature := repo.features[0]
			if feature.Duration != 0 ||
				feature.AverageImageSpeed != 0 ||
				feature.MaximumImageSpeed != 0 {
				t.Errorf("expected zero duration and speed, got %+v", feature)
			}

			if feature.ObservationCount != tt.observations {
				t.Errorf("observation count = %d; want %d",
					feature.ObservationCount, tt.observations)
			}
		})
	}
}

func TestHandle_EventEdgeCases(t *testing.T) {
	t.Run("unknown track ended", func(t *testing.T) {
		repo := &recordingRepository{}
		p := New(repo, zap.NewNop(), testMotion)

		obs := domain.TrackObservation{
			Timestamp: "2026-10-09T10:00:00Z",
			TrackEvents: []domain.TrackEvent{{
				ObjectTrackID: "unknown",
				EventType:     "TrackEnded",
			}},
		}

		if err := p.Handle(context.Background(), obs); err != nil {
			t.Fatal(err)
		}
		if len(repo.features) != 0 {
			t.Errorf("expected no features, got %d", len(repo.features))
		}
	})

	t.Run("invalid timestamp", func(t *testing.T) {
		repo := &recordingRepository{}
		p := New(repo, zap.NewNop(), testMotion)

		obs := domain.TrackObservation{
			Timestamp: "invalid",
			Detections: []domain.Detection{{
				ObjectTrackID: "track-1",
				ClassType:     "person",
			}},
		}

		for i := 0; i < 2; i++ {
			if err := p.Handle(context.Background(), obs); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("unexpected event type", func(t *testing.T) {
		repo := &recordingRepository{}
		p := New(repo, zap.NewNop(), testMotion)

		obs := domain.TrackObservation{
			Timestamp: "2026-10-09T10:00:00Z",
			Detections: []domain.Detection{{
				ObjectTrackID: "track-1",
				ClassType:     "person",
			}},
			TrackEvents: []domain.TrackEvent{{
				ObjectTrackID: "track-1",
				EventType:     "UnexpectedEvent",
			}},
		}

		if err := p.Handle(context.Background(), obs); err != nil {
			t.Fatal(err)
		}
		if len(repo.features) != 0 {
			t.Errorf("unexpected event ended the track")
		}
	})
}

func TestHandle_RepositoryErrors(t *testing.T) {
	failure := errors.New("repository failed")
	obs := domain.TrackObservation{
		ChannelID: "camera-1",
		Timestamp: "2026-10-09T10:00:00Z",
		Detections: []domain.Detection{{
			ObjectTrackID: "track-1",
			ClassType:     "person",
		}},
		TrackEvents: []domain.TrackEvent{{
			ObjectTrackID: "track-1",
			EventType:     "TrackEnded",
		}},
	}

	t.Run("Write", func(t *testing.T) {
		repo := &recordingRepository{writeErr: failure}
		p := New(repo, zap.NewNop(), testMotion)

		if err := p.Handle(context.Background(), obs); !errors.Is(err, failure) {
			t.Errorf("expected repository error, got %v", err)
		}
	})

	t.Run("WriteEvent", func(t *testing.T) {
		repo := &recordingRepository{writeEventErr: failure}
		p := New(repo, zap.NewNop(), testMotion)

		if err := p.Handle(context.Background(), obs); err != nil {
			t.Fatal(err)
		}
		if len(repo.features) != 1 {
			t.Error("processing stopped after WriteEvent failure")
		}
	})

	t.Run("WriteFeature", func(t *testing.T) {
		repo := &recordingRepository{writeFeatureErr: failure}
		p := New(repo, zap.NewNop(), testMotion)

		if err := p.Handle(context.Background(), obs); err != nil {
			t.Fatal(err)
		}
		if len(repo.events) != 2 {
			t.Error("expected track_started and track_ended events")
		}
	})
}

type concurrentRepo struct {
	sync.Mutex
}

func (r *concurrentRepo) Write(context.Context, domain.TrackObservation) error {
	return nil
}

func (r *concurrentRepo) WriteEvent(context.Context, domain.EventRecord) error {
	return nil
}

func (r *concurrentRepo) WriteFeature(context.Context, domain.TrackFeature) error {
	return nil
}

func (r *concurrentRepo) Close() {}

func TestHandle_Concurrent(t *testing.T) {
	p := New(&concurrentRepo{}, zap.NewNop(), testMotion)

	var wg sync.WaitGroup

	for i := 0; i < 20; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			obs := domain.TrackObservation{
				ChannelID: "camera-1",
				Timestamp: "2026-10-09T10:00:00Z",
				Detections: []domain.Detection{{
					ObjectTrackID: "track-1",
					ClassType:     "person",
				}},
			}

			if err := p.Handle(context.Background(), obs); err != nil {
				t.Errorf("Handle returned error: %v", err)
			}
		}()
	}

	wg.Wait()
}

// trackOf returns the active track with trackID on any camera and channel,
// or nil when there is none.
func trackOf(proc *Processor, trackID string) *domain.TrackState {
	for k, state := range proc.tracks {
		if k.track == trackID {
			return state
		}
	}
	return nil
}
