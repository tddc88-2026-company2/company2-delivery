package processor

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	cameraA = "00000000-0000-0000-0000-0000000000c1" // CAMERA_ID: also owns untagged data
	cameraB = "00000000-0000-0000-0000-0000000000c2"
)

var camerasNow = time.Date(2026, 10, 13, 10, 35, 0, 0, time.UTC)

// twoCameraReader has two cameras with the same channel and track IDs, plus
// one untagged row, both in the latest batch and in the training history.
func twoCameraReader() *mockReader {
	current := camerasNow.Add(-time.Minute)
	past := camerasNow.AddDate(0, 0, -7)
	return &mockReader{
		durations: []repository.TrackDuration{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "human", TrackID: "shared", Duration: 100, Time: current},
			{CameraID: cameraB, ChannelID: "1", ObjectType: "human", TrackID: "shared", Duration: 200, Time: current},
			{ChannelID: "1", ObjectType: "human", TrackID: "untagged", Duration: 300, Time: current},
		},
		history: []repository.TrackDuration{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "human", TrackID: "shared", Duration: 10, Time: past},
			{CameraID: cameraB, ChannelID: "1", ObjectType: "human", TrackID: "shared", Duration: 20, Time: past},
			{ChannelID: "1", ObjectType: "human", TrackID: "untagged", Duration: 30, Time: past},
		},
	}
}

func tracksByCamera(events []domain.EventRecord) map[string][]string {
	got := map[string][]string{}
	for _, e := range events {
		got[e.CameraID] = append(got[e.CameraID], e.TrackID)
	}
	for camera := range got {
		slices.Sort(got[camera])
	}
	return got
}

// One process handles every camera: each camera's events and baselines come
// from its own rows only, and InfluxDB is read once per window for all cameras.
func TestRunProcessesEveryCameraFromOneRead(t *testing.T) {
	// Arrange
	reader := twoCameraReader()
	writer := &mockWriter{}
	p := New(reader, writer, cameraA, "UTC", 60, 4, false, zap.NewNop())
	p.now = func() time.Time { return camerasNow }
	p.rules = []Rule{DwellRule{}}

	// Act
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Assert
	want := map[string][]string{cameraA: {"shared", "untagged"}, cameraB: {"shared"}}
	if got := tracksByCamera(writer.events); !reflect.DeepEqual(got, want) {
		t.Errorf("event tracks by camera = %v; want %v", got, want)
	}
	samples := map[string]int64{}
	for _, b := range writer.baselines {
		if b.ValidTo == nil && b.Weekday == ISOWeekday(camerasNow) && b.TimeSlot == TimeSlot(camerasNow) {
			samples[b.CameraID] = b.SampleCount
		}
	}
	if !reflect.DeepEqual(samples, map[string]int64{cameraA: 2, cameraB: 1}) {
		t.Errorf("baseline samples by camera = %v; want c1: 2 (own + untagged), c2: 1", samples)
	}
	if len(reader.queries) != 2 {
		t.Errorf("duration queries = %v; want one for the batch and one for the history", reader.queries)
	}
}

// A camera only seen in InfluxDB is processed without any configuration.
func TestRunFindsNewCamerasFromTheirData(t *testing.T) {
	// Arrange
	reader := twoCameraReader()
	writer := &mockWriter{}
	const cameraC = "00000000-0000-0000-0000-0000000000c3"
	reader.durations = append(reader.durations, repository.TrackDuration{
		CameraID: cameraC, ChannelID: "1", ObjectType: "human", TrackID: "shared", Duration: 5, Time: camerasNow.Add(-time.Minute),
	})
	p := New(reader, writer, cameraA, "UTC", 60, 4, false, zap.NewNop())
	p.now = func() time.Time { return camerasNow }
	p.rules = []Rule{DwellRule{}}

	// Act
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Assert
	if got := tracksByCamera(writer.events)[cameraC]; !reflect.DeepEqual(got, []string{"shared"}) {
		t.Errorf("new camera's events = %v; want its own track", got)
	}
}

type cameraFailingWriter struct {
	mockWriter
	failCamera string
}

func (w *cameraFailingWriter) WriteEvent(ctx context.Context, e domain.EventRecord) error {
	if e.CameraID == w.failCamera {
		return fmt.Errorf("write failed")
	}
	return w.mockWriter.WriteEvent(ctx, e)
}

func (w *cameraFailingWriter) WriteAnomaly(ctx context.Context, e domain.EventRecord, a domain.AnomalyRecord) (bool, error) {
	if e.CameraID == w.failCamera {
		return false, fmt.Errorf("write failed")
	}
	return w.mockWriter.WriteAnomaly(ctx, e, a)
}

// One camera's failure is reported but does not stop the other cameras.
func TestRunIsolatesCameraErrors(t *testing.T) {
	// Arrange
	writer := &cameraFailingWriter{failCamera: cameraA}
	p := New(twoCameraReader(), writer, cameraA, "UTC", 60, 4, false, zap.NewNop())
	p.now = func() time.Time { return camerasNow }
	p.rules = []Rule{DwellRule{}}

	// Act
	err := p.Run(context.Background())

	// Assert
	if err == nil || !strings.Contains(err.Error(), cameraA) || strings.Contains(err.Error(), cameraB) {
		t.Errorf("err = %v; want an error for %s only", err, cameraA)
	}
	if got := tracksByCamera(writer.events); !reflect.DeepEqual(got, map[string][]string{cameraB: {"shared"}}) {
		t.Errorf("event tracks by camera = %v; want the other camera's event", got)
	}
}

// Without untagged data, CAMERA_ID is an ordinary camera: no stubs or
// baseline checks for it in a cycle where it sent nothing.
func TestRunSkipsSilentCameraIDWithoutUntaggedData(t *testing.T) {
	// Arrange
	reader := twoCameraReader()
	reader.durations = reader.durations[1:2] // camera B only
	writer := &mockWriter{}
	p := New(reader, writer, cameraA, "UTC", 60, 4, true, zap.NewNop())
	p.now = func() time.Time { return camerasNow }
	p.rules = []Rule{DwellRule{}}
	p.SetUntaggedObservations(false)

	// Act
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Assert
	for _, b := range writer.baselines {
		if b.CameraID == cameraA {
			t.Fatalf("wrote a baseline for the silent CAMERA_ID: %+v", b)
		}
	}
	if got := tracksByCamera(writer.events); !reflect.DeepEqual(got, map[string][]string{cameraB: {"shared"}}) {
		t.Errorf("event tracks by camera = %v; want camera B's only", got)
	}
}

// countingReader counts the InfluxDB queries a cycle sends.
type countingReader struct {
	mockReader
	calls int
}

func (r *countingReader) QueryTrackDurations(ctx context.Context, start, stop time.Time) ([]repository.TrackDuration, error) {
	r.calls++
	return r.mockReader.QueryTrackDurations(ctx, start, stop)
}

func (r *countingReader) QueryAccelerations(ctx context.Context, start, stop time.Time) ([]repository.TrackAcceleration, error) {
	r.calls++
	return r.mockReader.QueryAccelerations(ctx, start, stop)
}

func (r *countingReader) QueryVelocities(ctx context.Context, start, stop time.Time) ([]repository.TrackVelocity, error) {
	r.calls++
	return r.mockReader.QueryVelocities(ctx, start, stop)
}

// A failed read stops the cycle instead of sending the remaining queries
// to an InfluxDB that is likely down.
func TestRunStopsAtTheFirstFailedRead(t *testing.T) {
	// Arrange
	reader := &countingReader{mockReader: mockReader{err: fmt.Errorf("influxdb unreachable")}}
	writer := &mockWriter{}
	p := New(reader, writer, cameraA, "UTC", 60, 4, false, zap.NewNop())
	p.now = func() time.Time { return camerasNow }

	// Act
	err := p.Run(context.Background())

	// Assert
	if err == nil || !strings.Contains(err.Error(), "influxdb unreachable") {
		t.Errorf("err = %v; want the read error", err)
	}
	if reader.calls != 1 {
		t.Errorf("queries after the failure: %d calls; want 1", reader.calls)
	}
	if len(writer.events) != 0 || len(writer.baselines) != 0 {
		t.Errorf("wrote %d events and %d baselines after a failed read", len(writer.events), len(writer.baselines))
	}
}

// Each camera gets its own copy of the cached rows, so a rule that reorders
// them cannot change what the next rule reads.
func TestCameraRowsAreCopies(t *testing.T) {
	// Arrange
	cycle := newCycleReader(twoCameraReader(), cameraA, true)
	view := cycle.forCamera(cameraA)
	start, stop := camerasNow.Add(-time.Hour), camerasNow

	// Act
	first, _ := view.QueryTrackDurations(context.Background(), start, stop)
	first[0].TrackID = "changed"
	second, _ := view.QueryTrackDurations(context.Background(), start, stop)

	// Assert
	if second[0].TrackID == "changed" {
		t.Error("a change to returned rows reached the cache")
	}
}

// zoneCountCallReader records the windows of the zone_object_count queries.
type zoneCountCallReader struct {
	mockReader
	windows     [][2]time.Time
	seedWindows [][2]time.Time
}

func (r *zoneCountCallReader) QueryZoneObjectCounts(ctx context.Context, start, stop time.Time) ([]repository.ZoneObjectCount, error) {
	r.windows = append(r.windows, [2]time.Time{start, stop})
	return r.mockReader.QueryZoneObjectCounts(ctx, start, stop)
}

func (r *zoneCountCallReader) QueryLatestZoneObjectCounts(ctx context.Context, from, before time.Time) ([]repository.ZoneObjectCount, error) {
	r.seedWindows = append(r.seedWindows, [2]time.Time{from, before})
	return r.mockReader.QueryLatestZoneObjectCounts(ctx, from, before)
}

// The zone count rules read every count of the batch and the 40 seconds
// before it, and the camera search reads that window too: per cycle,
// zone_object_count is read raw once over that window and once with last()
// over all the time before it, for all cameras. A camera with only
// counts older than the latest batch is not found. (A due baseline
// recalculation reads its own training window besides.)
func TestZoneCountsAreReadOncePerCycle(t *testing.T) {
	// Arrange
	const cameraC = "00000000-0000-0000-0000-0000000000c3"
	reader := &zoneCountCallReader{mockReader: mockReader{zoneCounts: []repository.ZoneObjectCount{
		{CameraID: cameraB, ChannelID: "1", ZoneID: "z", ObjectType: "human", Count: 1, Time: camerasNow.Add(-3 * time.Hour)},
		{CameraID: cameraB, ChannelID: "1", ZoneID: "z", ObjectType: "human", Count: 2, Time: camerasNow.Add(-time.Minute)},
		{CameraID: cameraC, ChannelID: "1", ZoneID: "z", ObjectType: "human", Count: 1, Time: camerasNow.Add(-2 * time.Hour)},
	}}}
	p := New(reader, &mockWriter{}, cameraA, "UTC", 60, 4, false, zap.NewNop())
	p.now = func() time.Time { return camerasNow }

	// Act
	err := p.Run(context.Background())
	found, findErr := newCycleReader(reader, cameraA, true).cameras(context.Background(), camerasNow.Add(-queryWindow), camerasNow)

	// Assert
	if err != nil || findErr != nil {
		t.Fatalf("Run err = %v, cameras err = %v", err, findErr)
	}
	var current [][2]time.Time
	for _, w := range reader.windows[:len(reader.windows)-1] { // the last is the separate search
		if w[1].Equal(camerasNow) {
			current = append(current, w)
		}
	}
	batchStart := camerasNow.Add(-queryWindow)
	if want := [][2]time.Time{{batchStart.Add(-zoneCountContext), camerasNow}}; !reflect.DeepEqual(current, want) {
		t.Errorf("raw zone_object_count queries for the latest batch = %v; want one, %v", current, want)
	}
	var seeds [][2]time.Time // the baseline training reads the last counts before its own window
	for _, w := range reader.seedWindows {
		if w[1].Equal(batchStart.Add(-zoneCountContext)) {
			seeds = append(seeds, w)
		}
	}
	if want := [][2]time.Time{{zoneCountSeedStart, batchStart.Add(-zoneCountContext)}}; !reflect.DeepEqual(seeds, want) {
		t.Errorf("last() zone_object_count queries for the latest batch = %v; want one for both cameras, %v", seeds, want)
	}
	if !reflect.DeepEqual(found, []string{cameraA, cameraB}) {
		t.Errorf("cameras = %v; want CAMERA_ID and camera B, not camera C's older counts", found)
	}
}

// The last count of each series depends on the whole window, so a window
// inside an earlier last() read is read again rather than cut from it.
func TestLatestZoneCountsAreNotCutFromAWiderRead(t *testing.T) {
	// Arrange
	older, newer := camerasNow.Add(-3*time.Hour), camerasNow.Add(-time.Hour)
	reader := &zoneCountCallReader{mockReader: mockReader{zoneCounts: []repository.ZoneObjectCount{
		{CameraID: cameraA, ChannelID: "1", ZoneID: "z", ObjectType: "human", Count: 1, Time: older},
		{CameraID: cameraA, ChannelID: "1", ZoneID: "z", ObjectType: "human", Count: 2, Time: newer},
	}}}
	view := newCycleReader(reader, cameraA, true).forCamera(cameraA)
	ctx := context.Background()

	// Act
	wide, wideErr := view.QueryLatestZoneObjectCounts(ctx, camerasNow.Add(-24*time.Hour), camerasNow)
	narrow, narrowErr := view.QueryLatestZoneObjectCounts(ctx, camerasNow.Add(-24*time.Hour), camerasNow.Add(-2*time.Hour))
	again, againErr := view.QueryLatestZoneObjectCounts(ctx, camerasNow.Add(-24*time.Hour), camerasNow)

	// Assert
	if err := errors.Join(wideErr, narrowErr, againErr); err != nil {
		t.Fatal(err)
	}
	if len(wide) != 1 || wide[0].Count != 2 || len(again) != 1 || again[0].Count != 2 {
		t.Errorf("last count over the day = %+v, then %+v; want the count 2", wide, again)
	}
	if len(narrow) != 1 || narrow[0].Count != 1 {
		t.Errorf("last count before %v = %+v; want the count 1 of %v", camerasNow.Add(-2*time.Hour), narrow, older)
	}
	if len(reader.seedWindows) != 2 {
		t.Errorf("last() queries = %v; want two, the repeated window from the cache", reader.seedWindows)
	}
}

// nearOtherCallReader records the windows of the near_other_track queries.
type nearOtherCallReader struct {
	mockReader
	windows [][2]time.Time
}

func (r *nearOtherCallReader) QueryNearOtherTracks(ctx context.Context, start, stop time.Time) ([]repository.NearOtherTrack, error) {
	r.windows = append(r.windows, [2]time.Time{start, stop})
	return r.mockReader.QueryNearOtherTracks(ctx, start, stop)
}

// The suspected collision reads near_other_track from collisionLookback
// before the batch to collisionDelay before its end, and tailgating reads the
// batch. Per cycle, near_other_track is read once over both windows for all
// cameras, and both rules are served from that read: a near event in the
// last collisionDelay of the batch, which the collision window leaves out,
// still gives a tailgating.
func TestNearOtherTracksAreReadOncePerCycle(t *testing.T) {
	// Arrange: a tailgating on camera A whose near event lies at the end of
	// the batch, and one on camera B early in the batch.
	end := fridayAt(t, 12, 15).UTC()
	start := end.Add(-queryWindow)
	lateFirst, earlyFirst := end.Add(-9*time.Second), fridayAt(t, 12, 5)
	onCamera := func(camera string, lc repository.LineCrossing) repository.LineCrossing {
		lc.CameraID = camera
		return lc
	}
	nearOn := func(camera, a, b string, at time.Time) repository.NearOtherTrack {
		n := nearOther(a, b, at)
		n.CameraID = camera
		return n
	}
	reader := &nearOtherCallReader{mockReader: mockReader{
		lineCrossings: []repository.LineCrossing{
			onCamera(cameraA, tailgatingCrossing("a", "line-1", "a_to_b", lateFirst)),
			onCamera(cameraA, tailgatingCrossing("b", "line-1", "a_to_b", lateFirst.Add(2*time.Second))),
			onCamera(cameraB, tailgatingCrossing("a", "line-1", "a_to_b", earlyFirst)),
			onCamera(cameraB, tailgatingCrossing("b", "line-1", "a_to_b", earlyFirst.Add(2*time.Second))),
		},
		nearOthers: []repository.NearOtherTrack{
			nearOn(cameraA, "a", "b", end.Add(-2*time.Second)),
			nearOn(cameraB, "a", "b", earlyFirst),
		},
	}}
	proc, writer := tailgatingProcessor(&reader.mockReader)
	proc.reader = reader
	proc.now = func() time.Time { return end }

	// Act
	err := proc.Run(context.Background())

	// Assert
	if err != nil {
		t.Fatal(err)
	}
	if want := [][2]time.Time{{start.Add(-collisionLookback), end}}; !reflect.DeepEqual(reader.windows, want) {
		t.Errorf("near_other_track queries = %v; want one for both rules and cameras, %v", reader.windows, want)
	}
	tailgated := map[string]any{}
	for _, e := range writer.events {
		if e.EventTypeID == tailgatingEventTypeID {
			tailgated[e.CameraID] = e.Attributes["near_other_track_event_id"]
		}
	}
	if want := map[string]any{cameraA: "near-a-b", cameraB: "near-a-b"}; !reflect.DeepEqual(tailgated, want) {
		t.Errorf("tailgating near events by camera = %v; want %v", tailgated, want)
	}
}

// Without untagged data, a row without a camera is dropped: it neither
// makes CAMERA_ID active nor gives it events or baselines, in Run or in
// the single-camera steps.
func TestUntaggedRowsAreDroppedWhenExcluded(t *testing.T) {
	for _, step := range []string{"Run", "RecalculateBaselines and EvaluateEvents"} {
		t.Run(step, func(t *testing.T) {
			// Arrange: camera B and an untagged row
			reader := twoCameraReader()
			reader.durations = reader.durations[1:]
			reader.history = reader.history[1:]
			writer := &mockWriter{}
			p := New(reader, writer, cameraA, "UTC", 60, 4, false, zap.NewNop())
			p.now = func() time.Time { return camerasNow }
			p.rules = []Rule{DwellRule{}}
			p.SetUntaggedObservations(false)

			// Act
			var err error
			if step == "Run" {
				err = p.Run(context.Background())
			} else if err = p.RecalculateBaselines(context.Background()); err == nil {
				err = p.EvaluateEvents(context.Background())
			}

			// Assert
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range writer.events {
				if e.CameraID == cameraA {
					t.Errorf("event for CAMERA_ID from an untagged row: %+v", e)
				}
			}
			for _, b := range writer.baselines {
				if b.CameraID == cameraA {
					t.Errorf("baseline for CAMERA_ID from an untagged row: %+v", b)
				}
			}
		})
	}
}

// Requirement: U2-29-01, U2-29-02
// Head tracks never reach a rule: they give no events, and no baseline is
// calculated from them, whatever the case of the class.
func TestU2_29_01_HeadTracksAreIgnoredByRulesAndBaselines(t *testing.T) {
	// Arrange
	current := camerasNow.Add(-time.Minute)
	past := camerasNow.AddDate(0, 0, -7)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", TrackID: "person", Duration: 100, Time: current},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", TrackID: "head", Duration: 100, Time: current},
			{CameraID: cameraA, ChannelID: "1", ObjectType: " HEAD ", TrackID: "head-upper", Duration: 100, Time: current},
		},
		history: []repository.TrackDuration{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", TrackID: "person", Duration: 10, Time: past},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", TrackID: "head", Duration: 10, Time: past},
		},
	}
	writer := &mockWriter{}
	p := New(reader, writer, cameraA, "UTC", 60, 4, false, zap.NewNop())
	p.now = func() time.Time { return camerasNow }
	p.rules = []Rule{DwellRule{}}

	// Act
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Assert
	if got, want := tracksByCamera(writer.events), map[string][]string{cameraA: {"person"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("event tracks = %v; want %v", got, want)
	}
	if len(writer.baselines) == 0 {
		t.Fatal("no baselines; want the Human dwell baselines")
	}
	for _, b := range writer.baselines {
		if isHead(b.ObjectType) {
			t.Errorf("baseline calculated from Head tracks: %+v", b)
		}
	}
}

// Requirement: U2-29-01
// Every InfluxDB source with an object class drops its Head rows and keeps
// the others before any rule reads them, so the rules over several tracks
// (groups, crowds, handovers, zone counts, collisions) never count a Head
// track. Sound has no class and is kept.
func TestU2_29_01_EveryClassedSourceDropsHead(t *testing.T) {
	// Arrange: one Head and one Human row in every source with a class
	at := camerasNow.Add(-time.Minute)
	reader := &mockReader{
		durations: []repository.TrackDuration{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		accelerations: []repository.TrackAcceleration{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		velocities: []repository.TrackVelocity{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		sharpTurns: []repository.TrackSharpTurn{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		pickups: []repository.BagPickup{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		lefts: []repository.BagLeft{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		postureChanges: []repository.TrackPostureChange{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		motionStops: []repository.TrackMotionStop{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		motionStarts: []repository.TrackMotionStart{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		zoneCounts: []repository.ZoneObjectCount{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		zoneEvents: []repository.ZoneEvent{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		lineCrossings: []repository.LineCrossing{
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Head", Time: at},
			{CameraID: cameraA, ChannelID: "1", ObjectType: "Human", Time: at}},
		soundLevels: []repository.SoundLevel{{CameraID: cameraA, ChannelID: "1", Time: at}},
	}
	r := newCycleReader(reader, cameraA, true).forCamera(cameraA)
	ctx, start, stop := context.Background(), at.Add(-time.Minute), camerasNow
	count := func(get func() (int, error)) int {
		n, err := get()
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Act
	got := map[string]int{
		"durations":       count(func() (int, error) { x, err := r.QueryTrackDurations(ctx, start, stop); return len(x), err }),
		"accelerations":   count(func() (int, error) { x, err := r.QueryAccelerations(ctx, start, stop); return len(x), err }),
		"velocities":      count(func() (int, error) { x, err := r.QueryVelocities(ctx, start, stop); return len(x), err }),
		"sharp turns":     count(func() (int, error) { x, err := r.QuerySharpTurns(ctx, start, stop); return len(x), err }),
		"bag pickups":     count(func() (int, error) { x, err := r.QueryBagPickups(ctx, start, stop); return len(x), err }),
		"bag lefts":       count(func() (int, error) { x, err := r.QueryBagLefts(ctx, start, stop); return len(x), err }),
		"posture changes": count(func() (int, error) { x, err := r.QueryPostureChanges(ctx, start, stop); return len(x), err }),
		"motion stops":    count(func() (int, error) { x, err := r.QueryMotionStops(ctx, start, stop); return len(x), err }),
		"motion starts":   count(func() (int, error) { x, err := r.QueryMotionStarts(ctx, start, stop); return len(x), err }),
		"zone counts":     count(func() (int, error) { x, err := r.QueryZoneObjectCounts(ctx, start, stop); return len(x), err }),
		"latest counts":   count(func() (int, error) { x, err := r.QueryLatestZoneObjectCounts(ctx, start, stop); return len(x), err }),
		"zone events":     count(func() (int, error) { x, err := r.QueryZoneEvents(ctx, start, stop); return len(x), err }),
		"line crossings":  count(func() (int, error) { x, err := r.QueryLineCrossings(ctx, start, stop); return len(x), err }),
		"sound levels":    count(func() (int, error) { x, err := r.QuerySoundLevels(ctx, start, stop); return len(x), err }),
	}

	// Assert: only the Human row, and the sound row, are left
	for source, n := range got {
		if n != 1 {
			t.Errorf("%s: %d rows; want 1, the Human row", source, n)
		}
	}
}

// Requirement: U2-29-01
// Only the class Head is excluded, whatever its case or surrounding spaces.
// An unclassified track and classes that merely start with "head" are kept.
func TestU2_29_01_OnlyHeadIsExcluded(t *testing.T) {
	for class, want := range map[string]bool{
		"Head": true, "head": true, "HEAD": true, " Head ": true,
		"Human": false, "Face": false, "Car": false, "unknown": false, "": false, "Headlight": false,
	} {
		if got := isHead(class); got != want {
			t.Errorf("isHead(%q) = %v; want %v", class, got, want)
		}
	}
}
