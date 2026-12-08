package processor

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// One Part 2 process handles every camera. Each processing cycle reads every
// query window once for all cameras, groups the rows by camera, then runs the
// rules once per camera on that camera's rows only. Cameras share channel and
// track IDs, so no rule ever sees another camera's data.

// readWindow identifies one InfluxDB read within a cycle.
type readWindow struct{ start, stop time.Time }

// groupedRead is one InfluxDB read result grouped by camera, kept for the
// rest of the cycle. A failed read is kept too, so it is not repeated for
// every camera.
type groupedRead[T any] struct {
	byCamera map[string][]T
	err      error
}

// readCache holds one InfluxReader query's reads in a cycle.
type readCache[T any] struct {
	query    func(context.Context, time.Time, time.Time) ([]T, error)
	cameraID func(T) string
	rowTime  func(T) time.Time
	// cameraOf maps a row's camera ID to the camera that processes it;
	// ok is false for a row no camera processes.
	cameraOf func(string) (string, bool)
	reads    map[readWindow]groupedRead[T]
	// exact is set for a query whose rows depend on the whole window, such
	// as the last row per series, so a narrower window is never cut from a
	// wider read.
	exact bool
}

func newReadCache[T any](query func(context.Context, time.Time, time.Time) ([]T, error),
	cameraID func(T) string, rowTime func(T) time.Time, cameraOf func(string) (string, bool)) *readCache[T] {
	return &readCache[T]{query: query, cameraID: cameraID, rowTime: rowTime, cameraOf: cameraOf, reads: map[readWindow]groupedRead[T]{}}
}

// newExactReadCache is newReadCache for a query whose rows depend on the whole
// window, such as the last row per series: only the same window is served
// from the cache.
func newExactReadCache[T any](query func(context.Context, time.Time, time.Time) ([]T, error),
	cameraID func(T) string, rowTime func(T) time.Time, cameraOf func(string) (string, bool)) *readCache[T] {
	c := newReadCache(query, cameraID, rowTime, cameraOf)
	c.exact = true
	return c
}

// isHead reports whether class is Head, which Part 2 ignores: a Head box lies
// inside a person already tracked as Human, so it would only give duplicate
// detections (T2-29).
// Requirement: U2-29-01, U2-29-02
func isHead(class string) bool {
	return strings.EqualFold(strings.TrimSpace(class), "head")
}

// withoutHead wraps a query so its Head rows never reach a rule or a
// baseline.
func withoutHead[T any](query func(context.Context, time.Time, time.Time) ([]T, error),
	class func(T) string) func(context.Context, time.Time, time.Time) ([]T, error) {
	return func(ctx context.Context, start, stop time.Time) ([]T, error) {
		rows, err := query(ctx, start, stop)
		return slices.DeleteFunc(rows, func(x T) bool { return isHead(class(x)) }), err
	}
}

// read returns the rows of [start, stop) by camera. A window inside one
// already read is served from that read, so InfluxDB gets one query per
// window and cycle; the rows are grouped by camera as they arrive.
func (c *readCache[T]) read(ctx context.Context, start, stop time.Time) (map[string][]T, error) {
	key := readWindow{start.UTC(), stop.UTC()}
	if cached, ok := c.reads[key]; ok {
		return cached.byCamera, cached.err
	}
	for window, cached := range c.reads {
		if !c.exact && cached.err == nil && !window.start.After(key.start) && !key.stop.After(window.stop) {
			byCamera := make(map[string][]T)
			for camera, rows := range cached.byCamera {
				for _, row := range rows {
					if at := c.rowTime(row); !at.Before(key.start) && at.Before(key.stop) {
						byCamera[camera] = append(byCamera[camera], row)
					}
				}
			}
			c.reads[key] = groupedRead[T]{byCamera: byCamera}
			return byCamera, nil
		}
	}
	rows, err := c.query(ctx, start, stop)
	byCamera := make(map[string][]T)
	for _, row := range rows {
		if camera, ok := c.cameraOf(c.cameraID(row)); ok {
			byCamera[camera] = append(byCamera[camera], row)
		}
	}
	c.reads[key] = groupedRead[T]{byCamera: byCamera, err: err}
	return byCamera, err
}

// forCamera returns camera's rows of [start, stop) as a slice of its own,
// so a rule that reorders them leaves the cache unchanged.
func (c *readCache[T]) forCamera(ctx context.Context, camera string, start, stop time.Time) ([]T, error) {
	byCamera, err := c.read(ctx, start, stop)
	return slices.Clone(byCamera[camera]), err
}

// camerasIn returns the cameras with rows in [start, stop). It reads
// [start-lookback, stop), the window the rules read for this query, so the
// rules then need no query of their own.
func (c *readCache[T]) camerasIn(ctx context.Context, start, stop time.Time, lookback time.Duration) ([]string, error) {
	if _, err := c.read(ctx, start.Add(-lookback), stop); err != nil {
		return nil, err
	}
	byCamera, err := c.read(ctx, start, stop)
	return slices.Collect(maps.Keys(byCamera)), err
}

// zoneCountSeedStart is where the read of the last count of each series
// (QueryLatestZoneObjectCounts) starts: the start of Unix time, so a count is
// found however long it has held. Part 1 writes a count only when it changes,
// so the count of a zone where nothing changes, such as parked cars, can be
// days old, and a later drop must not look like a rise from 0. InfluxDB
// answers its range |> filter |> last() from the newest data of each series:
// locally about 10 ms over 60 days of counts, as fast as over one day. A step
// such as map() before last() stops that and took about 0.3 s.
var zoneCountSeedStart = time.Unix(0, 0).UTC()

// zoneCountContext is how far before the latest batch the zone count rules
// need every count, not only the last one: a sudden crowd drop at the batch
// start looks back one 20-second window (calculate20sDecrease), and the
// earlier drops it is compared with look back one more
// (maxPriorDecreaseInWindow).
const zoneCountContext = 2 * suddenCrowdWindow

// zoneCountHistory returns the zone_object_count rows the zone count rules
// evaluate the batch [start, end) with: the last count of each series before
// start-zoneCountContext, however old, then every count of
// [start-zoneCountContext, end). The rules use an earlier count only as the
// count before a later one, so these rows give the same results as every
// earlier count, while the raw read stays as short as the batch and the older
// counts cost one row per series.
// Requirement: U2-20-01, U2-21-01, U2-22-01
func (p *Processor) zoneCountHistory(ctx context.Context, start, end time.Time) ([]repository.ZoneObjectCount, error) {
	rawStart := start.Add(-zoneCountContext)
	counts, err := p.reader.QueryZoneObjectCounts(ctx, rawStart, end)
	if err != nil {
		return nil, err
	}
	seeds, err := p.reader.QueryLatestZoneObjectCounts(ctx, zoneCountSeedStart, rawStart)
	if err != nil {
		return nil, err
	}
	return append(seeds, counts...), nil
}

// withHeldCounts returns counts after the last count before `before` of each
// of their series (channel, zone and class of p.reader's camera), however old,
// so a count held since then starts the series instead of 0. A series
// without a row in counts gets none, so an old count adds no series of its
// own. counts must not be earlier than before.
// Requirement: U2-20-02, U2-21-02
func (p *Processor) withHeldCounts(ctx context.Context, counts []repository.ZoneObjectCount, before time.Time) ([]repository.ZoneObjectCount, error) {
	if len(counts) == 0 {
		return counts, nil
	}
	held, err := p.reader.QueryLatestZoneObjectCounts(ctx, zoneCountSeedStart, before)
	if err != nil {
		return nil, err
	}
	inRead := make(map[zoneClassKey]bool)
	for _, c := range counts {
		inRead[zoneClassKey{c.ChannelID, c.ZoneID, normalizedClass(c.ObjectType)}] = true
	}
	var out []repository.ZoneObjectCount
	for _, c := range held {
		if inRead[zoneClassKey{c.ChannelID, c.ZoneID, normalizedClass(c.ObjectType)}] {
			out = append(out, c)
		}
	}
	return append(out, counts...), nil
}

// cycleReader reads InfluxDB for one processing cycle and serves every camera
// its own rows from that single read. It is not safe for concurrent use.
type cycleReader struct {
	// fallback is the camera of untagged rows: the InfluxDB reader assigns
	// it, and rows that still lack a camera are counted as its while it owns
	// the untagged data (processFallback); otherwise they are dropped. It is
	// processed every cycle only when it owns the untagged data.
	fallback        string
	processFallback bool

	// source and cameraOf serve the reads that are not cached.
	source   repository.InfluxReader
	cameraOf func(string) (string, bool)

	durations      *readCache[repository.TrackDuration]
	accelerations  *readCache[repository.TrackAcceleration]
	velocities     *readCache[repository.TrackVelocity]
	sharpTurns     *readCache[repository.TrackSharpTurn]
	bagPickups     *readCache[repository.BagPickup]
	bagLefts       *readCache[repository.BagLeft]
	postureChanges *readCache[repository.TrackPostureChange]
	motionStops    *readCache[repository.TrackMotionStop]
	motionStarts   *readCache[repository.TrackMotionStart]
	zoneCounts     *readCache[repository.ZoneObjectCount]
	zoneCountSeeds *readCache[repository.ZoneObjectCount]
	zoneEvents     *readCache[repository.ZoneEvent]
	lineCrossings  *readCache[repository.LineCrossing]
	nearOthers     *readCache[repository.NearOtherTrack]
	soundLevels    *readCache[repository.SoundLevel]
}

func newCycleReader(source repository.InfluxReader, fallback string, processFallback bool) *cycleReader {
	cameraOf := func(id string) (string, bool) {
		if id != "" {
			return id, true
		}
		return fallback, processFallback
	}
	return &cycleReader{
		fallback:        fallback,
		processFallback: processFallback,
		source:          source,
		cameraOf:        cameraOf,
		// Every source with an object class drops Head rows here, so no rule
		// or baseline sees them (U2-29-01, U2-29-02). Sound has no class.
		durations:      newReadCache(withoutHead(source.QueryTrackDurations, func(x repository.TrackDuration) string { return x.ObjectType }), func(x repository.TrackDuration) string { return x.CameraID }, func(x repository.TrackDuration) time.Time { return x.Time }, cameraOf),
		accelerations:  newReadCache(withoutHead(source.QueryAccelerations, func(x repository.TrackAcceleration) string { return x.ObjectType }), func(x repository.TrackAcceleration) string { return x.CameraID }, func(x repository.TrackAcceleration) time.Time { return x.Time }, cameraOf),
		velocities:     newReadCache(withoutHead(source.QueryVelocities, func(x repository.TrackVelocity) string { return x.ObjectType }), func(x repository.TrackVelocity) string { return x.CameraID }, func(x repository.TrackVelocity) time.Time { return x.Time }, cameraOf),
		sharpTurns:     newReadCache(withoutHead(source.QuerySharpTurns, func(x repository.TrackSharpTurn) string { return x.ObjectType }), func(x repository.TrackSharpTurn) string { return x.CameraID }, func(x repository.TrackSharpTurn) time.Time { return x.Time }, cameraOf),
		bagPickups:     newReadCache(withoutHead(source.QueryBagPickups, func(x repository.BagPickup) string { return x.ObjectType }), func(x repository.BagPickup) string { return x.CameraID }, func(x repository.BagPickup) time.Time { return x.Time }, cameraOf),
		bagLefts:       newReadCache(withoutHead(source.QueryBagLefts, func(x repository.BagLeft) string { return x.ObjectType }), func(x repository.BagLeft) string { return x.CameraID }, func(x repository.BagLeft) time.Time { return x.Time }, cameraOf),
		postureChanges: newReadCache(withoutHead(source.QueryPostureChanges, func(x repository.TrackPostureChange) string { return x.ObjectType }), func(x repository.TrackPostureChange) string { return x.CameraID }, func(x repository.TrackPostureChange) time.Time { return x.Time }, cameraOf),
		motionStops:    newReadCache(withoutHead(source.QueryMotionStops, func(x repository.TrackMotionStop) string { return x.ObjectType }), func(x repository.TrackMotionStop) string { return x.CameraID }, func(x repository.TrackMotionStop) time.Time { return x.Time }, cameraOf),
		motionStarts:   newReadCache(withoutHead(source.QueryMotionStarts, func(x repository.TrackMotionStart) string { return x.ObjectType }), func(x repository.TrackMotionStart) string { return x.CameraID }, func(x repository.TrackMotionStart) time.Time { return x.Time }, cameraOf),
		zoneCounts:     newReadCache(withoutHead(source.QueryZoneObjectCounts, func(x repository.ZoneObjectCount) string { return x.ObjectType }), func(x repository.ZoneObjectCount) string { return x.CameraID }, func(x repository.ZoneObjectCount) time.Time { return x.Time }, cameraOf),
		zoneCountSeeds: newExactReadCache(withoutHead(source.QueryLatestZoneObjectCounts, func(x repository.ZoneObjectCount) string { return x.ObjectType }), func(x repository.ZoneObjectCount) string { return x.CameraID }, func(x repository.ZoneObjectCount) time.Time { return x.Time }, cameraOf),
		zoneEvents:     newReadCache(withoutHead(source.QueryZoneEvents, func(x repository.ZoneEvent) string { return x.ObjectType }), func(x repository.ZoneEvent) string { return x.CameraID }, func(x repository.ZoneEvent) time.Time { return x.Time }, cameraOf),
		lineCrossings:  newReadCache(withoutHead(source.QueryLineCrossings, func(x repository.LineCrossing) string { return x.ObjectType }), func(x repository.LineCrossing) string { return x.CameraID }, func(x repository.LineCrossing) time.Time { return x.Time }, cameraOf),
		// near_other_track is not filtered here. The suspected collision
		// evaluates only Human and Car pairs, so a Head in it never counts.
		// Tailgating pairs it with two line crossings, whose Head rows are
		// already dropped: a Head is never in a pair, and a track reclassified
		// as Head in the near frame still counts.
		nearOthers:  newReadCache(source.QueryNearOtherTracks, func(x repository.NearOtherTrack) string { return x.CameraID }, func(x repository.NearOtherTrack) time.Time { return x.Time }, cameraOf),
		soundLevels: newReadCache(source.QuerySoundLevels, func(x repository.SoundLevel) string { return x.CameraID }, func(x repository.SoundLevel) time.Time { return x.Time }, cameraOf),
	}
}

// cameras lists, sorted, the cameras with data in [start, stop), so a camera
// appears as soon as Part 1 tags its data. The fallback camera is listed even
// without data when it owns the untagged data. The first failed read stops
// the search: without that data no camera can be processed this cycle.
func (c *cycleReader) cameras(ctx context.Context, start, stop time.Time) ([]string, error) {
	withData, err := c.camerasWithData(ctx, start, stop)
	if err != nil {
		return nil, err
	}
	if c.processFallback && !slices.Contains(withData, c.fallback) {
		withData = append(withData, c.fallback)
		slices.Sort(withData)
	}
	return withData, nil
}

// camerasWithData returns, sorted, the cameras that have rows in [start, stop),
// without the fallback camera that cameras adds even when it has none. The
// reads are kept for the cycle, so calling it after cameras costs no query.
func (c *cycleReader) camerasWithData(ctx context.Context, start, stop time.Time) ([]string, error) {
	found := map[string]struct{}{}
	// Read the zone count rules' raw window here, so their reads are served
	// from this read and zone_object_count is queried once. The last count
	// before it is read once, when the first camera's rules ask for it.
	sources := []struct {
		camerasIn func(context.Context, time.Time, time.Time, time.Duration) ([]string, error)
		lookback  time.Duration
	}{
		{c.durations.camerasIn, 0}, {c.accelerations.camerasIn, collisionLookback}, {c.velocities.camerasIn, 0},
		{c.sharpTurns.camerasIn, 0}, {c.bagPickups.camerasIn, 0}, {c.bagLefts.camerasIn, 0},
		{c.postureChanges.camerasIn, 0}, {c.motionStops.camerasIn, 0}, {c.motionStarts.camerasIn, 0},
		{c.zoneCounts.camerasIn, zoneCountContext}, {c.zoneEvents.camerasIn, 0},
		{c.lineCrossings.camerasIn, 0}, {c.collisionMeetingCameras, collisionLookback}, {c.soundLevels.camerasIn, 0},
	}
	for _, source := range sources {
		ids, err := source.camerasIn(ctx, start, stop, source.lookback)
		if err != nil {
			return nil, fmt.Errorf("read InfluxDB: %w", err)
		}
		for _, id := range ids {
			found[id] = struct{}{}
		}
	}
	return slices.Sorted(maps.Keys(found)), nil
}

// collisionMeetingCameras lists the cameras with a meeting runCollisions evaluates
// this cycle: those of the batch moved back by collisionDelay. It first reads
// [start-lookback, stop), which holds both the window runCollisions reads and
// the batch runTailgating reads, so near_other_track is queried once per
// cycle and both rules are served from the cache.
func (c *cycleReader) collisionMeetingCameras(ctx context.Context, start, stop time.Time, lookback time.Duration) ([]string, error) {
	if _, err := c.nearOthers.read(ctx, start.Add(-lookback), stop); err != nil {
		return nil, err
	}
	return c.nearOthers.camerasIn(ctx, start.Add(-collisionDelay), stop.Add(-collisionDelay), lookback-collisionDelay)
}

// forCamera returns an InfluxReader that serves only camera's rows.
func (c *cycleReader) forCamera(camera string) repository.InfluxReader {
	return cameraReader{cycle: c, camera: camera}
}

// cameraReader is one camera's view of a cycleReader.
type cameraReader struct {
	cycle  *cycleReader
	camera string
}

func (r cameraReader) QueryTrackDurations(ctx context.Context, start, stop time.Time) ([]repository.TrackDuration, error) {
	return r.cycle.durations.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryAccelerations(ctx context.Context, start, stop time.Time) ([]repository.TrackAcceleration, error) {
	return r.cycle.accelerations.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryVelocities(ctx context.Context, start, stop time.Time) ([]repository.TrackVelocity, error) {
	return r.cycle.velocities.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QuerySharpTurns(ctx context.Context, start, stop time.Time) ([]repository.TrackSharpTurn, error) {
	return r.cycle.sharpTurns.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryBagPickups(ctx context.Context, start, stop time.Time) ([]repository.BagPickup, error) {
	return r.cycle.bagPickups.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryBagLefts(ctx context.Context, start, stop time.Time) ([]repository.BagLeft, error) {
	return r.cycle.bagLefts.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryPostureChanges(ctx context.Context, start, stop time.Time) ([]repository.TrackPostureChange, error) {
	return r.cycle.postureChanges.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryMotionStops(ctx context.Context, start, stop time.Time) ([]repository.TrackMotionStop, error) {
	return r.cycle.motionStops.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryMotionStarts(ctx context.Context, start, stop time.Time) ([]repository.TrackMotionStart, error) {
	return r.cycle.motionStarts.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryZoneObjectCounts(ctx context.Context, start, stop time.Time) ([]repository.ZoneObjectCount, error) {
	return r.cycle.zoneCounts.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryLatestZoneObjectCounts(ctx context.Context, from, before time.Time) ([]repository.ZoneObjectCount, error) {
	return r.cycle.zoneCountSeeds.forCamera(ctx, r.camera, from, before)
}

func (r cameraReader) QueryZoneEvents(ctx context.Context, start, stop time.Time) ([]repository.ZoneEvent, error) {
	return r.cycle.zoneEvents.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryLineCrossings(ctx context.Context, start, stop time.Time) ([]repository.LineCrossing, error) {
	return r.cycle.lineCrossings.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QueryNearOtherTracks(ctx context.Context, start, stop time.Time) ([]repository.NearOtherTrack, error) {
	return r.cycle.nearOthers.forCamera(ctx, r.camera, start, stop)
}

func (r cameraReader) QuerySoundLevels(ctx context.Context, start, stop time.Time) ([]repository.SoundLevel, error) {
	return r.cycle.soundLevels.forCamera(ctx, r.camera, start, stop)
}

// QueryTrackClassScores serves camera's rows of the source's class scores, or
// none when the source cannot read them. It is not cached, since it reads
// only the tracks it is asked for.
func (r cameraReader) QueryTrackClassScores(ctx context.Context, start, stop time.Time, trackIDs []string) ([]repository.TrackClassScore, error) {
	source, ok := r.cycle.source.(classScoreReader)
	if !ok {
		return nil, nil
	}
	rows, err := source.QueryTrackClassScores(ctx, start, stop, trackIDs)
	if err != nil {
		return nil, err
	}
	var mine []repository.TrackClassScore
	for _, row := range rows {
		if camera, ok := r.cycle.cameraOf(row.CameraID); ok && camera == r.camera {
			mine = append(mine, row)
		}
	}
	return mine, nil
}

// Close does nothing: the cycle does not own the source reader.
func (cameraReader) Close() {}
