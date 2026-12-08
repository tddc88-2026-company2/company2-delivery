package clipper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/buffer"
	"go.uber.org/zap"
)

func TestBuildConcatFileContentAcrossMultipleSegments(t *testing.T) {
	segments := []buffer.Segment{
		{CameraID: "cam1", FilePath: "/data/cam1/seg_1.ts", StartTimeMs: 10000, EndTimeMs: 40000},
		{CameraID: "cam1", FilePath: "/data/cam1/seg_2.ts", StartTimeMs: 40000, EndTimeMs: 70000},
		{CameraID: "cam1", FilePath: "/data/cam1/seg_3.ts", StartTimeMs: 70000, EndTimeMs: 100000},
	}

	got := BuildConcatFileContent(35500, 78250, segments, 1.4, 1.5)
	want := "file '/data/cam1/seg_1.ts'\n" +
		"inpoint 26.900\n" +
		"file '/data/cam1/seg_2.ts'\n" +
		"file '/data/cam1/seg_3.ts'\n" +
		"outpoint 9.750\n"

	if got != want {
		t.Errorf("concat content mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestPrepareClipSingleSegmentArgsAndCacheReuse(t *testing.T) {
	cacheDir := t.TempDir()
	var calls atomic.Int32
	var capturedArgs []string
	var capturedMu sync.Mutex

	runner := func(_ context.Context, args []string) error {
		calls.Add(1)
		capturedMu.Lock()
		capturedArgs = append([]string(nil), args...)
		capturedMu.Unlock()

		outPath := args[len(args)-1]
		return os.WriteFile(outPath, []byte("mock-mp4-bytes"), 0644)
	}

	c, err := New(cacheDir, time.Minute, "ffmpeg", zap.NewNop(), WithFFmpegRunner(runner))
	if err != nil {
		t.Fatalf("failed to create clipper: %v", err)
	}
	defer func() { _ = c.Close() }()

	segs := []buffer.Segment{
		{CameraID: "cam1", FilePath: "/data/cam1/seg_1000_000000.ts", StartTimeMs: 10000, EndTimeMs: 40000},
	}

	res1, err := c.PrepareClip(context.Background(), "cam1", 15000, 25000, segs)
	if err != nil {
		t.Fatalf("PrepareClip failed: %v", err)
	}
	if res1.FileSize != int64(len("mock-mp4-bytes")) || res1.DurationMs != 10000 {
		t.Errorf("unexpected ClipResult: %+v", res1)
	}

	expectedArgs := []string{
		"-y", "-ss", "5.000", "-i", "/data/cam1/seg_1000_000000.ts", "-t", "10.000",
		"-c", "copy", "-fflags", "+bitexact", "-flags", "+bitexact", "-movflags", "+faststart", "-f", "mp4",
	}
	capturedMu.Lock()
	gotPrefix := capturedArgs[:len(capturedArgs)-1]
	capturedMu.Unlock()
	if !slices.Equal(gotPrefix, expectedArgs) {
		t.Errorf("unexpected ffmpeg args:\ngot:  %v\nwant: %v", gotPrefix, expectedArgs)
	}

	// Second call within TTL must hit cache without invoking FFmpeg again
	res2, err := c.PrepareClip(context.Background(), "cam1", 15000, 25000, segs)
	if err != nil {
		t.Fatalf("cached PrepareClip failed: %v", err)
	}
	if res2.FilePath != res1.FilePath || calls.Load() != 1 {
		t.Errorf("expected cache hit with 1 ffmpeg call, got calls=%d res2=%+v", calls.Load(), res2)
	}
}

func TestPrepareClipMultiSegmentConcatDeduplicatesConcurrentCalls(t *testing.T) {
	cacheDir := t.TempDir()
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})

	runner := func(_ context.Context, args []string) error {
		calls.Add(1)
		close(started)
		<-release

		// Verify concat file exists during execution
		idx := slices.Index(args, "-i")
		if idx == -1 || idx+1 >= len(args) {
			t.Fatalf("missing -i in ffmpeg args: %v", args)
		}
		concatData, err := os.ReadFile(args[idx+1])
		if err != nil {
			return err
		}
		if len(concatData) == 0 {
			t.Fatalf("empty concat file")
		}

		outPath := args[len(args)-1]
		return os.WriteFile(outPath, []byte("multi-segment-mp4"), 0644)
	}

	c, err := New(cacheDir, time.Minute, "ffmpeg", zap.NewNop(), WithFFmpegRunner(runner))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	segs := []buffer.Segment{
		{CameraID: "cam1", FilePath: filepath.Join(cacheDir, "seg_0.ts"), StartTimeMs: 0, EndTimeMs: 30000},
		{CameraID: "cam1", FilePath: filepath.Join(cacheDir, "seg_1.ts"), StartTimeMs: 30000, EndTimeMs: 60000},
	}

	var wg sync.WaitGroup
	results := make([]ClipResult, 2)
	errs := make([]error, 2)

	wg.Add(1)
	go func() {
		defer wg.Done()
		results[0], errs[0] = c.PrepareClip(context.Background(), "cam1", 25000, 35000, segs)
	}()

	<-started

	wg.Add(1)
	go func() {
		defer wg.Done()
		results[1], errs[1] = c.PrepareClip(context.Background(), "cam1", 25000, 35000, segs)
	}()

	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d failed: %v", i, errs[i])
		}
	}
	if calls.Load() != 1 {
		t.Errorf("expected singleflight deduplication (1 ffmpeg call), got %d", calls.Load())
	}
	if results[0].FilePath != results[1].FilePath {
		t.Errorf("expected identical file paths, got %s vs %s", results[0].FilePath, results[1].FilePath)
	}

	// Temporary concat files should be cleaned up
	matches, _ := filepath.Glob(filepath.Join(cacheDir, "*.concat.txt"))
	if len(matches) != 0 {
		t.Errorf("expected temporary concat files to be removed, found %v", matches)
	}
}

func TestClipperPruneExpired(t *testing.T) {
	cacheDir := t.TempDir()
	runner := func(_ context.Context, args []string) error {
		return os.WriteFile(args[len(args)-1], []byte("mp4"), 0644)
	}

	c, err := New(cacheDir, 20*time.Millisecond, "ffmpeg", zap.NewNop(), WithFFmpegRunner(runner))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	res, err := c.PrepareClip(context.Background(), "cam1", 1000, 2000, []buffer.Segment{
		{CameraID: "cam1", FilePath: "/tmp/s.ts", StartTimeMs: 0, EndTimeMs: 5000},
	})
	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(35 * time.Millisecond)
	pruned := c.PruneExpired()
	if pruned != 1 {
		t.Errorf("expected 1 pruned clip, got %d", pruned)
	}
	if _, err := os.Stat(res.FilePath); !os.IsNotExist(err) {
		t.Errorf("expected expired clip file %s to be deleted", res.FilePath)
	}
}

func TestPrepareClipRejectsOutputWithNoVideoStream(t *testing.T) {
	cacheDir := t.TempDir()
	var calls int
	runner := func(_ context.Context, args []string) error {
		calls++
		return os.WriteFile(args[len(args)-1], []byte("moov-only-no-video"), 0644)
	}
	verifier := func(_ context.Context, _ string) error {
		return ErrNoVideoStream
	}

	c, err := New(cacheDir, time.Minute, "ffmpeg", zap.NewNop(),
		WithFFmpegRunner(runner), WithVideoVerifier(verifier))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	segs := []buffer.Segment{
		{CameraID: "cam1", FilePath: "/tmp/s.ts", StartTimeMs: 0, EndTimeMs: 5000},
	}

	if _, err := c.PrepareClip(context.Background(), "cam1", 1000, 2000, segs); !errors.Is(err, ErrNoVideoStream) {
		t.Fatalf("expected ErrNoVideoStream, got %v", err)
	}

	leftovers, _ := filepath.Glob(filepath.Join(cacheDir, "*"))
	if len(leftovers) != 0 {
		t.Errorf("expected rejected clip artifacts to be deleted, found %v", leftovers)
	}

	if _, err := c.PrepareClip(context.Background(), "cam1", 1000, 2000, segs); !errors.Is(err, ErrNoVideoStream) {
		t.Fatalf("expected second call to also re-run and return ErrNoVideoStream, got %v", err)
	}
	if calls != 2 {
		t.Errorf("expected rejected clip not to be cached (2 ffmpeg calls), got %d", calls)
	}
}

func TestPrepareClipDoesNotRebuildOnceEndMsCovered(t *testing.T) {
	cacheDir := t.TempDir()
	var calls int
	runner := func(_ context.Context, args []string) error {
		calls++
		payload := fmt.Sprintf("mp4-build-%d-%s", calls, strings.Repeat("x", calls))
		return os.WriteFile(args[len(args)-1], []byte(payload), 0644)
	}

	c, err := New(cacheDir, time.Minute, "ffmpeg", zap.NewNop(), WithFFmpegRunner(runner))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	initial := []buffer.Segment{
		{CameraID: "cam1", FilePath: "/tmp/active.ts", StartTimeMs: 0, EndTimeMs: 15000},
	}
	first, err := c.PrepareClip(context.Background(), "cam1", 0, 10000, initial)
	if err != nil {
		t.Fatal(err)
	}

	// Active segment keeps growing past endMs (15s -> 28s), but [0, 10s] was already covered.
	later := []buffer.Segment{
		{CameraID: "cam1", FilePath: "/tmp/active.ts", StartTimeMs: 0, EndTimeMs: 28000},
	}
	second, err := c.PrepareClip(context.Background(), "cam1", 0, 10000, later)
	if err != nil {
		t.Fatal(err)
	}

	if calls != 1 {
		t.Errorf("expected no rebuild once endMs was covered, got %d calls", calls)
	}
	if second.FileSize != first.FileSize || second.FilePath != first.FilePath {
		t.Errorf("expected same cached result (%+v), got (%+v)", first, second)
	}
}

func TestPrepareClipUsesDistinctFilenameOnRebuildAndKeepsOldFileUntilPruned(t *testing.T) {
	tmpDir := t.TempDir()
	var buildNum atomic.Int32
	runner := func(ctx context.Context, args []string) error {
		n := buildNum.Add(1)
		outPath := args[len(args)-1]
		return os.WriteFile(outPath, fmt.Appendf(nil, "build-%d", n), 0644)
	}

	c, err := New(tmpDir, 40*time.Millisecond, "ffmpeg", zap.NewNop(),
		WithFFmpegRunner(runner),
		WithVideoVerifier(func(context.Context, string) error { return nil }),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	seg1 := []buffer.Segment{{CameraID: "cam1", FilePath: "/tmp/a.ts", StartTimeMs: 0, EndTimeMs: 10000}}
	first, err := c.PrepareClip(context.Background(), "cam1", 0, 10000, seg1)
	if err != nil {
		t.Fatal(err)
	}

	// Wait for TTL expiry without pruning so the second PrepareClip rebuilds
	// into a fresh filename while retiring the superseded artifact cleanly.
	time.Sleep(55 * time.Millisecond)

	second, err := c.PrepareClip(context.Background(), "cam1", 0, 10000, seg1)
	if err != nil {
		t.Fatal(err)
	}

	if first.FilePath == second.FilePath {
		t.Fatalf("expected distinct filenames across rebuilds, both used %q", first.FilePath)
	}
	if data, err := os.ReadFile(first.FilePath); err != nil || string(data) != "build-1" {
		t.Errorf("expected superseded file %q to remain intact until pruned, got %q (err=%v)", first.FilePath, string(data), err)
	}
	if data, err := os.ReadFile(second.FilePath); err != nil || string(data) != "build-2" {
		t.Errorf("expected new file %q to contain build-2, got %q (err=%v)", second.FilePath, string(data), err)
	}

	time.Sleep(60 * time.Millisecond)
	if pruned := c.PruneExpired(); pruned != 1 {
		t.Errorf("expected 1 pruned cache entry, got %d", pruned)
	}
	if _, err := os.Stat(first.FilePath); !os.IsNotExist(err) {
		t.Errorf("expected retired file %q to be deleted after TTL, err=%v", first.FilePath, err)
	}
}

func TestPrepareClipCancellingFirstCallerDoesNotKillSharedBuild(t *testing.T) {
	tmpDir := t.TempDir()
	buildStarted := make(chan struct{})
	releaseBuild := make(chan struct{})
	runner := func(ctx context.Context, args []string) error {
		close(buildStarted)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-releaseBuild:
			outPath := args[len(args)-1]
			return os.WriteFile(outPath, []byte("shared-mp4"), 0644)
		}
	}

	c, err := New(tmpDir, time.Minute, "ffmpeg", zap.NewNop(),
		WithFFmpegRunner(runner),
		WithVideoVerifier(func(context.Context, string) error { return nil }),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	segs := []buffer.Segment{{CameraID: "cam1", FilePath: "/tmp/a.ts", StartTimeMs: 0, EndTimeMs: 5000}}
	ctx1, cancel1 := context.WithCancel(context.Background())

	var wg sync.WaitGroup
	var err1, err2 error
	var res2 ClipResult

	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err1 = c.PrepareClip(ctx1, "cam1", 0, 5000, segs)
	}()

	<-buildStarted
	wg.Add(1)
	go func() {
		defer wg.Done()
		res2, err2 = c.PrepareClip(context.Background(), "cam1", 0, 5000, segs)
	}()

	// Give the second caller a moment to attach to inflight, then cancel caller 1.
	time.Sleep(20 * time.Millisecond)
	cancel1()
	time.Sleep(20 * time.Millisecond)
	close(releaseBuild)
	wg.Wait()

	if !errors.Is(err1, context.Canceled) {
		t.Errorf("expected first caller to see context.Canceled, got %v", err1)
	}
	if err2 != nil || res2.FileSize != int64(len("shared-mp4")) {
		t.Errorf("expected second caller to succeed with shared build, got res=%+v err=%v", res2, err2)
	}
}

func TestClipperNewCleansStaleFilesOnStartup(t *testing.T) {
	tmpDir := t.TempDir()
	staleMP4 := filepath.Join(tmpDir, "leftover.mp4")
	staleConcat := filepath.Join(tmpDir, "leftover.concat.txt")
	keepFile := filepath.Join(tmpDir, "unrelated.log")
	for _, p := range []string{staleMP4, staleConcat, keepFile} {
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	c, err := New(tmpDir, time.Minute, "ffmpeg", zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	if _, err := os.Stat(staleMP4); !os.IsNotExist(err) {
		t.Errorf("expected stale mp4 removed on startup, err=%v", err)
	}
	if _, err := os.Stat(staleConcat); !os.IsNotExist(err) {
		t.Errorf("expected stale concat removed on startup, err=%v", err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Errorf("expected unrelated file preserved, err=%v", err)
	}
}

func TestClipperEvictsOldestWhenTotalSizeExceedsLimit(t *testing.T) {
	tmpDir := t.TempDir()
	runner := func(ctx context.Context, args []string) error {
		return os.WriteFile(args[len(args)-1], []byte("1234567890"), 0644) // 10 bytes each
	}

	c, err := New(tmpDir, time.Minute, "ffmpeg", zap.NewNop(),
		WithFFmpegRunner(runner),
		WithVideoVerifier(func(context.Context, string) error { return nil }),
		WithMaxCacheBytes(20),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	seg1 := []buffer.Segment{{CameraID: "cam1", FilePath: "/tmp/a.ts", StartTimeMs: 0, EndTimeMs: 5000}}
	first, err := c.PrepareClip(context.Background(), "cam1", 0, 5000, seg1)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)

	seg2 := []buffer.Segment{{CameraID: "cam1", FilePath: "/tmp/b.ts", StartTimeMs: 10000, EndTimeMs: 15000}}
	second, err := c.PrepareClip(context.Background(), "cam1", 10000, 15000, seg2)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)

	// Adding a 3rd 10-byte clip exceeds 20-byte budget and should evict the oldest (first).
	seg3 := []buffer.Segment{{CameraID: "cam1", FilePath: "/tmp/c.ts", StartTimeMs: 20000, EndTimeMs: 25000}}
	third, err := c.PrepareClip(context.Background(), "cam1", 20000, 25000, seg3)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(first.FilePath); !os.IsNotExist(err) {
		t.Errorf("expected oldest clip %q to be evicted under 20-byte budget, err=%v", first.FilePath, err)
	}
	if _, err := os.Stat(second.FilePath); err != nil {
		t.Errorf("expected 2nd clip %q to remain, err=%v", second.FilePath, err)
	}
	if _, err := os.Stat(third.FilePath); err != nil {
		t.Errorf("expected 3rd clip %q to remain, err=%v", third.FilePath, err)
	}
}

// Only video-service reads its clip cache: the cache directory and the ffmpeg
// concat file give other users no access (gosec G301, G302).
func TestClipCacheIsNotReadableByOthers(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "clip_cache")
	var concatMode os.FileMode
	runner := func(_ context.Context, args []string) error {
		idx := slices.Index(args, "-i")
		if idx == -1 || idx+1 >= len(args) {
			return fmt.Errorf("missing -i in ffmpeg args: %v", args)
		}
		info, err := os.Stat(args[idx+1])
		if err != nil {
			return err
		}
		concatMode = info.Mode().Perm()
		return os.WriteFile(args[len(args)-1], []byte("multi-segment-mp4"), 0o600)
	}
	c, err := New(cacheDir, time.Minute, "ffmpeg", zap.NewNop(), WithFFmpegRunner(runner))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	segs := []buffer.Segment{
		{CameraID: "cam1", FilePath: filepath.Join(cacheDir, "seg_0.ts"), StartTimeMs: 0, EndTimeMs: 30000},
		{CameraID: "cam1", FilePath: filepath.Join(cacheDir, "seg_1.ts"), StartTimeMs: 30000, EndTimeMs: 60000},
	}

	if _, err := c.PrepareClip(context.Background(), "cam1", 25000, 35000, segs); err != nil {
		t.Fatalf("PrepareClip failed: %v", err)
	}

	info, err := os.Stat(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o750 {
		t.Errorf("cache directory has mode %o; want 750", perm)
	}
	if concatMode != 0o600 {
		t.Errorf("concat file has mode %o; want 600", concatMode)
	}
}
