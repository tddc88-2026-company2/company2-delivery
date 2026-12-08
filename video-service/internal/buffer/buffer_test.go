package buffer

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	part1pb "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
	"go.uber.org/zap"
)

type fakeRecorder struct {
	camDir        string
	baseMs        int64
	segDur        time.Duration
	onSegment     func(SegmentEvent)
	chunksPerSeg  int
	mu            sync.Mutex
	currentFile   *os.File
	currentPath   string
	currentIdx    int
	chunksInSeg   int
	closed        bool
	sessionsCount *int
}

func newFakeRecorderFactory(chunksPerSeg int, sessionCounter *int) RecorderFactory {
	return func(camDir string, sessionBaseMs int64, segmentDuration time.Duration, onSegment func(SegmentEvent)) (SegmentRecorder, error) {
		if sessionCounter != nil {
			*sessionCounter++
		}
		return &fakeRecorder{
			camDir:        camDir,
			baseMs:        sessionBaseMs,
			segDur:        segmentDuration,
			onSegment:     onSegment,
			chunksPerSeg:  chunksPerSeg,
			sessionsCount: sessionCounter,
		}, nil
	}
}

func (f *fakeRecorder) ensureOpenLocked() error {
	if f.currentFile != nil {
		return nil
	}
	f.currentPath = filepath.Join(f.camDir, fmt.Sprintf("seg_%d_%06d.ts", f.baseMs, f.currentIdx))
	file, err := os.OpenFile(f.currentPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	f.currentFile = file
	return nil
}

func (f *fakeRecorder) finalizeCurrentLocked() {
	if f.currentFile == nil {
		return
	}
	_ = f.currentFile.Close()
	f.currentFile = nil

	segSec := f.segDur.Seconds()
	if segSec <= 0 {
		segSec = 1
	}
	ev := SegmentEvent{
		Index:    f.currentIdx,
		FilePath: f.currentPath,
		StartSec: float64(f.currentIdx) * segSec,
		EndSec:   float64(f.currentIdx+1) * segSec,
	}
	f.currentIdx++
	f.chunksInSeg = 0
	if f.onSegment != nil {
		f.onSegment(ev)
	}
}

func (f *fakeRecorder) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, fmt.Errorf("recorder closed")
	}
	if err := f.ensureOpenLocked(); err != nil {
		return 0, err
	}
	n, err := f.currentFile.Write(p)
	if err != nil {
		return n, err
	}
	f.chunksInSeg++
	if f.chunksPerSeg > 0 && f.chunksInSeg >= f.chunksPerSeg {
		f.finalizeCurrentLocked()
	}
	return n, nil
}

func (f *fakeRecorder) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	f.finalizeCurrentLocked()
	return nil
}

func TestBufferWriteRotateAndQueryIncludesActiveSegment(t *testing.T) {
	tmpDir := t.TempDir()

	// Rotate every 2 chunks
	buf, err := New(tmpDir, 2*time.Second, 24*time.Hour, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(2, nil)))
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	defer func() { _ = buf.Close() }()

	// Write 3 chunks: chunks 1 & 2 finalize seg 0 [1000, 2000], chunk 3 stays active in seg 1 [2000, 3000]
	for i := 1; i <= 3; i++ {
		if err := buf.WriteChunk(&part1pb.VideoChunk{
			CameraId:    "cam1",
			TimestampMs: int64(i * 1000),
			Payload:     []byte(fmt.Sprintf("ts-chunk-%d", i)),
		}); err != nil {
			t.Fatalf("failed to write chunk %d: %v", i, err)
		}
	}

	// Range spanning finalized seg 0 and active seg 1
	segs := buf.GetSegmentsForRange("cam1", 1500, 2800)
	if len(segs) != 2 {
		t.Fatalf("expected 2 overlapping segments (1 finalized + 1 active), got %d: %+v", len(segs), segs)
	}
	if segs[0].StartTimeMs != 1000 || segs[0].EndTimeMs != 2000 {
		t.Errorf("unexpected seg[0] bounds: %+v", segs[0])
	}
	if segs[1].StartTimeMs != 2000 || segs[1].EndTimeMs != 3000 {
		t.Errorf("unexpected seg[1] bounds: %+v", segs[1])
	}
	for _, s := range segs {
		if filepath.Ext(s.FilePath) != ".ts" {
			t.Errorf("expected .ts extension, got %s", s.FilePath)
		}
		if _, err := os.Stat(s.FilePath); err != nil {
			t.Errorf("expected segment file to exist at %s: %v", s.FilePath, err)
		}
	}

	// Active recording must still accept chunk 4 without having been stopped
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: 4000,
		Payload:     []byte("ts-chunk-4"),
	}); err != nil {
		t.Fatalf("expected active recorder to continue after query: %v", err)
	}

	segsAll := buf.GetSegmentsForRange("cam1", 0, 5000)
	if len(segsAll) != 2 {
		t.Fatalf("expected 2 finalized segments after chunk 4, got %d", len(segsAll))
	}
}

func TestBufferReconnectGapRotatesSession(t *testing.T) {
	tmpDir := t.TempDir()
	sessionCount := 0

	buf, err := New(tmpDir, 30*time.Second, 24*time.Hour, zap.NewNop(),
		WithReconnectGap(5*time.Second),
		WithRecorderFactory(newFakeRecorderFactory(100, &sessionCount)))
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	defer func() { _ = buf.Close() }()

	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: 1000,
		Payload:     []byte("a"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: 2000,
		Payload:     []byte("b"),
	}); err != nil {
		t.Fatal(err)
	}
	// Jump 20 seconds (> 5s reconnect gap)
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: 22000,
		Payload:     []byte("c"),
	}); err != nil {
		t.Fatal(err)
	}

	if sessionCount != 2 {
		t.Fatalf("expected 2 recorder sessions after reconnect gap, got %d", sessionCount)
	}

	// Gap [5000, 15000] should return no segments
	if segs := buf.GetSegmentsForRange("cam1", 5000, 15000); len(segs) != 0 {
		t.Errorf("expected no segments inside reconnect gap, got %+v", segs)
	}
}

func TestBufferPruneOlderThan24Hours(t *testing.T) {
	tmpDir := t.TempDir()

	buf, err := New(tmpDir, time.Second, 24*time.Hour, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(1, nil)))
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	defer func() { _ = buf.Close() }()

	nowMs := time.Now().UnixMilli()
	oldTs := nowMs - int64((25 * time.Hour).Milliseconds())
	recentTs := nowMs - int64((2 * time.Hour).Milliseconds())

	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: oldTs,
		Payload:     []byte("old"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: recentTs,
		Payload:     []byte("recent"),
	}); err != nil {
		t.Fatal(err)
	}

	deleted := buf.PruneOlderThan(24 * time.Hour)
	if deleted != 1 {
		t.Errorf("expected 1 deleted segment, got %d", deleted)
	}

	if segs := buf.GetSegmentsForRange("cam1", 0, nowMs); len(segs) != 1 || segs[0].StartTimeMs != recentTs {
		t.Errorf("expected only recent segment to survive, got %+v", segs)
	}
}

func TestBufferReloadFromDiskAndOrphanCleanup(t *testing.T) {
	tmpDir := t.TempDir()

	buf1, err := New(tmpDir, 2*time.Second, 24*time.Hour, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(1, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := buf1.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: 10000,
		Payload:     []byte("persisted-ts"),
	}); err != nil {
		t.Fatal(err)
	}
	_ = buf1.Close()

	camDir := filepath.Join(tmpDir, "cam1")
	partPath := filepath.Join(camDir, "cam1_999.part")
	tmpIdxPath := filepath.Join(camDir, "index.json.tmp")
	emptyTSPath := filepath.Join(camDir, "seg_99999_000000.ts")
	unindexedTSPath := filepath.Join(camDir, "seg_15000_000000.ts")

	_ = os.WriteFile(partPath, []byte("orphan"), 0644)
	_ = os.WriteFile(tmpIdxPath, []byte("{"), 0644)
	_ = os.WriteFile(emptyTSPath, []byte{}, 0644)
	_ = os.WriteFile(unindexedTSPath, []byte("crash-leftover-ts"), 0644)

	buf2, err := New(tmpDir, 2*time.Second, 24*time.Hour, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(1, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = buf2.Close() }()

	for _, removed := range []string{partPath, tmpIdxPath, emptyTSPath} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Errorf("expected %s to be cleaned up on startup", removed)
		}
	}

	segs := buf2.GetSegmentsForRange("cam1", 9000, 20000)
	if len(segs) != 2 {
		t.Fatalf("expected 2 recovered segments (1 indexed + 1 non-empty unindexed .ts), got %d: %+v", len(segs), segs)
	}
}

func TestBufferDuplicateChunkSkipping(t *testing.T) {
	tmpDir := t.TempDir()

	buf, err := New(tmpDir, time.Second, time.Minute, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(1, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = buf.Close() }()

	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId:    "cam1",
		TimestampMs: 5000,
		Payload:     []byte("frame-5000"),
	}); err != nil {
		t.Fatal(err)
	}

	// Duplicate and older timestamps must be ignored
	for _, ts := range []int64{4000, 5000} {
		if err := buf.WriteChunk(&part1pb.VideoChunk{
			CameraId:    "cam1",
			TimestampMs: ts,
			Payload:     []byte("dup"),
		}); err != nil {
			t.Fatalf("unexpected error skipping duplicate ts %d: %v", ts, err)
		}
	}

	if segs := buf.GetSegmentsForRange("cam1", 0, 10000); len(segs) != 1 {
		t.Errorf("expected 1 segment after duplicate writes, got %d", len(segs))
	}
}

func TestBufferInvalidDir(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "not_a_dir")
	if err != nil {
		t.Fatal(err)
	}
	_ = tmpFile.Close()
	defer func() { _ = os.Remove(tmpFile.Name()) }()

	if _, err := New(tmpFile.Name(), time.Second, time.Minute, zap.NewNop()); err == nil {
		t.Error("expected error when baseDir is a file, got nil")
	}
}

func TestParseSegmentCSVLine(t *testing.T) {
	ev, ok := parseSegmentCSVLine("seg_1000_000001.ts,30.000000,60.000000", "/data/cam1", 1)
	if !ok {
		t.Fatalf("expected valid CSV line to parse")
	}
	if ev.FilePath != "/data/cam1/seg_1000_000001.ts" || ev.StartSec != 30 || ev.EndSec != 60 || ev.Index != 1 {
		t.Errorf("unexpected parsed event: %+v", ev)
	}
	if _, ok := parseSegmentCSVLine("badline", "/data/cam1", 0); ok {
		t.Error("expected invalid CSV line to return false")
	}
}

func TestBufferSameMillisecondSequenceTieBreak(t *testing.T) {
	tmpDir := t.TempDir()
	buf, err := New(tmpDir, time.Second, time.Minute, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(10, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = buf.Close() }()

	chunks := []*part1pb.VideoChunk{
		{CameraId: "cam1", TimestampMs: 5000, SequenceNumber: 1, Payload: []byte("A")},
		{CameraId: "cam1", TimestampMs: 5000, SequenceNumber: 2, Payload: []byte("B")},
		{CameraId: "cam1", TimestampMs: 5000, SequenceNumber: 2, Payload: []byte("dupB")},
		{CameraId: "cam1", TimestampMs: 5000, SequenceNumber: 1, Payload: []byte("dupA")},
		{CameraId: "cam1", TimestampMs: 4999, SequenceNumber: 9, Payload: []byte("old")},
		{CameraId: "cam1", TimestampMs: 5001, SequenceNumber: 3, Payload: []byte("C")},
	}
	for _, c := range chunks {
		if err := buf.WriteChunk(c); err != nil {
			t.Fatalf("unexpected WriteChunk error for ts=%d seq=%d: %v", c.TimestampMs, c.SequenceNumber, err)
		}
	}

	if err := buf.Close(); err != nil {
		t.Fatalf("failed to close buffer: %v", err)
	}

	segPath := filepath.Join(tmpDir, "cam1", "seg_5000_000000.ts")
	got, err := os.ReadFile(segPath)
	if err != nil {
		t.Fatalf("failed to read recorded segment: %v", err)
	}
	if string(got) != "ABC" {
		t.Errorf("recorded payload = %q, want %q", string(got), "ABC")
	}
}

func TestBufferStartCleanerFlushesIdleSession(t *testing.T) {
	tmpDir := t.TempDir()
	buf, err := New(tmpDir, 30*time.Second, time.Minute, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(100, nil)),
		WithReconnectGap(120*time.Millisecond),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = buf.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	buf.StartCleaner(ctx, time.Hour)

	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 1000, SequenceNumber: 1, Payload: []byte("part1-"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 1050, SequenceNumber: 2, Payload: []byte("part2"),
	}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	var segs []Segment
	for time.Now().Before(deadline) {
		buf.mu.RLock()
		active := buf.sessions["cam1"]
		buf.mu.RUnlock()
		segs = buf.GetSegmentsForRange("cam1", 1000, 1050)
		if active == nil && len(segs) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if len(segs) != 1 {
		t.Fatalf("expected 1 flushed segment after idle timeout, got %d", len(segs))
	}
	got, err := os.ReadFile(segs[0].FilePath)
	if err != nil {
		t.Fatalf("failed to read flushed segment: %v", err)
	}
	if string(got) != "part1-part2" {
		t.Errorf("flushed segment content = %q, want %q", string(got), "part1-part2")
	}
}

func TestFFmpegRecorderFiniteStreamFlushesNonEmptySegment(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed in this environment")
	}

	rawH264, err := exec.Command(
		ffmpegPath, "-y",
		"-f", "lavfi", "-i", "testsrc=duration=6:size=320x240:rate=15",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-g", "15", "-f", "h264", "pipe:1",
	).Output()
	if err != nil || len(rawH264) == 0 {
		t.Fatalf("failed to generate synthetic H.264 stream: err=%v len=%d", err, len(rawH264))
	}

	tmpDir := t.TempDir()
	buf, err := New(tmpDir, 30*time.Second, time.Minute, zap.NewNop(),
		WithFFmpegPath(ffmpegPath),
		WithReconnectGap(200*time.Millisecond),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = buf.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	buf.StartCleaner(ctx, time.Hour)

	const chunkSize = 2048
	for i, seq := 0, int64(1); i < len(rawH264); i, seq = i+chunkSize, seq+1 {
		end := i + chunkSize
		if end > len(rawH264) {
			end = len(rawH264)
		}
		if err := buf.WriteChunk(&part1pb.VideoChunk{
			CameraId: "cam1", TimestampMs: 1000 + (seq-1)*80, SequenceNumber: seq, Payload: rawH264[i:end],
		}); err != nil {
			t.Fatalf("WriteChunk failed: %v", err)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	var segs []Segment
	for time.Now().Before(deadline) {
		segs = buf.GetSegmentsForRange("cam1", 1000, 10000)
		if len(segs) > 0 {
			if info, err := os.Stat(segs[0].FilePath); err == nil && info.Size() > 0 {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	if len(segs) == 0 {
		t.Fatalf("expected non-empty flushed segment after finite H.264 stream went idle")
	}
	info, err := os.Stat(segs[0].FilePath)
	if err != nil || info.Size() == 0 {
		t.Fatalf("expected flushed segment %s to be non-empty, err=%v size=%v", segs[0].FilePath, err, info)
	}
}

type slowCloseRecorder struct {
	inner        SegmentRecorder
	closeStarted chan struct{}
	releaseClose chan struct{}
	once         sync.Once
}

func (s *slowCloseRecorder) Write(p []byte) (int, error) {
	return s.inner.Write(p)
}

func (s *slowCloseRecorder) Close() error {
	s.once.Do(func() {
		close(s.closeStarted)
		<-s.releaseClose
	})
	return s.inner.Close()
}

func TestBufferFlushIdleSessionDeduplicatesDuringSlowClose(t *testing.T) {
	tmpDir := t.TempDir()
	baseFactory := newFakeRecorderFactory(100, nil)
	closeStarted := make(chan struct{})
	releaseClose := make(chan struct{})
	var firstOnce sync.Once

	factory := func(camDir string, sessionBaseMs int64, segDur time.Duration, onSeg func(SegmentEvent)) (SegmentRecorder, error) {
		rec, err := baseFactory(camDir, sessionBaseMs, segDur, onSeg)
		if err != nil {
			return nil, err
		}
		wrapped := false
		firstOnce.Do(func() { wrapped = true })
		if wrapped {
			return &slowCloseRecorder{inner: rec, closeStarted: closeStarted, releaseClose: releaseClose}, nil
		}
		return rec, nil
	}

	buf, err := New(tmpDir, 30*time.Second, time.Minute, zap.NewNop(),
		WithRecorderFactory(factory),
		WithReconnectGap(5*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = buf.Close() }()

	initial := []*part1pb.VideoChunk{
		{CameraId: "cam1", TimestampMs: 1000, SequenceNumber: 1, Payload: []byte("A")},
		{CameraId: "cam1", TimestampMs: 1100, SequenceNumber: 2, Payload: []byte("B")},
		{CameraId: "cam1", TimestampMs: 1200, SequenceNumber: 3, Payload: []byte("C")},
	}
	for _, c := range initial {
		if err := buf.WriteChunk(c); err != nil {
			t.Fatal(err)
		}
	}

	time.Sleep(50 * time.Millisecond)
	flushDone := make(chan int, 1)
	go func() {
		flushDone <- buf.FlushIdleSessions(30 * time.Millisecond)
	}()

	<-closeStarted

	// Re-send the same chunks while the first recorder's Close() is still in flight
	// (so b.sessions["cam1"] is empty and b.segments["cam1"] has not been populated yet),
	// followed by one genuinely newer chunk sharing the last millisecond.
	for _, c := range initial {
		if err := buf.WriteChunk(c); err != nil {
			t.Fatalf("unexpected error for duplicate chunk seq=%d: %v", c.SequenceNumber, err)
		}
	}
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 1200, SequenceNumber: 4, Payload: []byte("D"),
	}); err != nil {
		t.Fatal(err)
	}

	close(releaseClose)
	if flushed := <-flushDone; flushed != 1 {
		t.Fatalf("expected 1 flushed session, got %d", flushed)
	}
	if err := buf.Close(); err != nil {
		t.Fatal(err)
	}

	segs := buf.GetSegmentsForRange("cam1", 1000, 1300)
	var combined strings.Builder
	for _, seg := range segs {
		data, err := os.ReadFile(seg.FilePath)
		if err != nil {
			t.Fatal(err)
		}
		combined.Write(data)
	}
	if combined.String() != "ABCD" {
		t.Errorf("recorded payload = %q, want %q (duplicates leaked during slow Close)", combined.String(), "ABCD")
	}
}

func TestBufferStartCleanerZeroIntervalDoesNotPanic(t *testing.T) {
	tmpDir := t.TempDir()
	buf, err := New(tmpDir, 30*time.Second, time.Minute, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(10, nil)),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = buf.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	buf.StartCleaner(ctx, 0)
}

func TestBufferAllowsRecordingAfterBackwardsClockJump(t *testing.T) {
	tmpDir := t.TempDir()
	buf, err := New(tmpDir, 30*time.Second, time.Minute, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(10, nil)),
		WithReconnectGap(5*time.Second),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = buf.Close() }()

	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 100000, SequenceNumber: 1, Payload: []byte("before"),
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(25 * time.Millisecond)
	if flushed := buf.FlushIdleSessions(10 * time.Millisecond); flushed != 1 {
		t.Fatalf("expected 1 flushed session, got %d", flushed)
	}

	// Simulate camera clock jumping backwards by 60 seconds (> 5s reconnectGap).
	if err := buf.WriteChunk(&part1pb.VideoChunk{
		CameraId: "cam1", TimestampMs: 40000, SequenceNumber: 1, Payload: []byte("after"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := buf.Close(); err != nil {
		t.Fatal(err)
	}

	segs := buf.GetSegmentsForRange("cam1", 39000, 41000)
	if len(segs) != 1 {
		t.Fatalf("expected recorded segment after 60s clock jump, got %d", len(segs))
	}
}

// Only video-service reads its recordings: the buffer's base directory and a
// camera's directory give other users no access (gosec G301).
func TestBufferDirectoriesAreNotReadableByOthers(t *testing.T) {
	baseDir := filepath.Join(t.TempDir(), "raw_video")
	buf, err := New(baseDir, 2*time.Second, 24*time.Hour, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(2, nil)))
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	defer func() { _ = buf.Close() }()

	if err := buf.WriteChunk(&part1pb.VideoChunk{CameraId: "cam1", TimestampMs: 1000, Payload: []byte("ts")}); err != nil {
		t.Fatalf("failed to write chunk: %v", err)
	}

	for _, dir := range []string{baseDir, filepath.Join(baseDir, "cam1")} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}
		if perm := info.Mode().Perm(); perm != 0o750 {
			t.Errorf("%s has mode %o; want 750", dir, perm)
		}
	}
}

// A camera directory left by an older version with 0755 is closed to other
// users when the buffer writes to it again.
func TestBufferClosesAnExistingCameraDirectory(t *testing.T) {
	baseDir := t.TempDir()
	camDir := filepath.Join(baseDir, "cam1")
	if err := os.Mkdir(camDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(camDir, 0o755); err != nil {
		t.Fatal(err)
	}
	buf, err := New(baseDir, 2*time.Second, 24*time.Hour, zap.NewNop(),
		WithRecorderFactory(newFakeRecorderFactory(2, nil)))
	if err != nil {
		t.Fatalf("failed to create buffer: %v", err)
	}
	defer func() { _ = buf.Close() }()

	if err := buf.WriteChunk(&part1pb.VideoChunk{CameraId: "cam1", TimestampMs: 1000, Payload: []byte("ts")}); err != nil {
		t.Fatalf("failed to write chunk: %v", err)
	}

	info, err := os.Stat(camDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o750 {
		t.Errorf("existing camera directory has mode %o; want 750", perm)
	}
}
