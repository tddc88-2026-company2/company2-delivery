package clipper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/buffer"
	"go.uber.org/zap"
)

// ErrNoVideoStream indicates FFmpeg finished without producing any decodable video stream.
var ErrNoVideoStream = errors.New("clip contains no video stream")

// ClipResult describes a prepared MP4 clip ready for streaming.
type ClipResult struct {
	FilePath   string
	FileSize   int64
	DurationMs int64
}

// FFmpegRunner executes an ffmpeg invocation with the given arguments.
type FFmpegRunner func(ctx context.Context, args []string) error

// VideoVerifier checks that a generated clip file contains valid playable video.
type VideoVerifier func(ctx context.Context, path string) error

// StartTimeProber returns the timestamp in seconds that a segment file starts at.
type StartTimeProber func(ctx context.Context, path string) (float64, error)

// Option configures optional Clipper behavior.
type Option func(*Clipper)

// WithFFmpegRunner overrides the FFmpeg subprocess executor (primarily for testing).
func WithFFmpegRunner(runner FFmpegRunner) Option {
	return func(c *Clipper) {
		c.runner = runner
	}
}

// WithVideoVerifier overrides post-extraction clip verification (primarily for testing).
func WithVideoVerifier(verifier VideoVerifier) Option {
	return func(c *Clipper) {
		c.verifier = verifier
	}
}

// WithStartTimeProber overrides how a segment's start timestamp is read (primarily for testing).
func WithStartTimeProber(prober StartTimeProber) Option {
	return func(c *Clipper) {
		c.startTimeProber = prober
	}
}

const (
	defaultBuildTimeout  = 2 * time.Minute
	defaultMaxCacheBytes = 512 * 1024 * 1024
)

// WithMaxCacheBytes caps total disk usage across cached and retired MP4 clips.
func WithMaxCacheBytes(maxBytes int64) Option {
	return func(c *Clipper) {
		if maxBytes > 0 {
			c.maxCacheBytes = maxBytes
		}
	}
}

type cacheEntry struct {
	result    ClipResult
	expiresAt time.Time
	lastUsed  time.Time
}

type retiredClip struct {
	path      string
	fileSize  int64
	expiresAt time.Time
}

type inflightCall struct {
	done   chan struct{}
	result ClipResult
	err    error
}

// Clipper extracts on-demand MP4 clips from one or more MPEG-TS segments via stream copy
// and caches them briefly so info checks and subsequent byte-range streams reuse one artifact.
type Clipper struct {
	cacheDir        string
	cacheTTL        time.Duration
	maxCacheBytes   int64
	ffmpegPath      string
	runner          FFmpegRunner
	verifier        VideoVerifier
	startTimeProber StartTimeProber
	logger          *zap.Logger

	buildSeq    atomic.Uint64
	mu          sync.Mutex
	cache       map[string]cacheEntry
	retired     []retiredClip
	inflight    map[string]*inflightCall
	closed      bool
	stopCleanup chan struct{}
	closeOnce   sync.Once
}

// Only video-service reads its clip cache: a cache directory the clipper creates
// and the ffmpeg concat file it writes give other users no access (gosec G301,
// G302). An existing directory, such as a volume, keeps its mode, and ffmpeg's
// MP4 clips are closed to other users by the process umask (cmd/server).
const (
	cacheDirMode  os.FileMode = 0o750
	cacheFileMode os.FileMode = 0o600
)

// New creates a new on-demand MP4 Clipper.
func New(cacheDir string, cacheTTL time.Duration, ffmpegPath string, logger *zap.Logger, opts ...Option) (*Clipper, error) {
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), "video-service-cache")
	}
	if err := os.MkdirAll(cacheDir, cacheDirMode); err != nil {
		return nil, fmt.Errorf("failed to create clip cache directory %s: %w", cacheDir, err)
	}
	cleanStaleCacheDir(cacheDir)
	if cacheTTL <= 0 {
		cacheTTL = 10 * time.Minute
	}
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}

	c := &Clipper{
		cacheDir:      cacheDir,
		cacheTTL:      cacheTTL,
		maxCacheBytes: defaultMaxCacheBytes,
		ffmpegPath:    ffmpegPath,
		logger:        logger,
		cache:         make(map[string]cacheEntry),
		inflight:      make(map[string]*inflightCall),
		stopCleanup:   make(chan struct{}),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	if c.runner == nil {
		c.runner = c.execFFmpeg
		if c.verifier == nil {
			c.verifier = c.verifyHasVideoStream
		}
		if c.startTimeProber == nil {
			c.startTimeProber = c.probeStartTime
		}
	}

	return c, nil
}

func (c *Clipper) execFFmpeg(ctx context.Context, args []string) error {
	cmd := exec.CommandContext(ctx, c.ffmpegPath, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg failed: %w (stderr: %s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (c *Clipper) ffprobeBinary() string {
	dir := filepath.Dir(c.ffmpegPath)
	if dir == "." || dir == "" {
		return "ffprobe"
	}
	return filepath.Join(dir, "ffprobe")
}

func (c *Clipper) verifyHasVideoStream(ctx context.Context, path string) error {
	cmd := exec.CommandContext(ctx, c.ffprobeBinary(),
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=codec_type",
		"-of", "csv=p=0",
		path,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: ffprobe failed: %v (%s)", ErrNoVideoStream, err, strings.TrimSpace(stderr.String()))
	}
	if strings.TrimSpace(stdout.String()) == "" {
		return fmt.Errorf("%w: %s", ErrNoVideoStream, path)
	}
	return nil
}

// probeStartTime reads the timestamp a segment file starts at. FFmpeg's mpegts
// muxer does not start at 0 but, by default, at 1.4 seconds.
func (c *Clipper) probeStartTime(ctx context.Context, path string) (float64, error) {
	cmd := exec.CommandContext(ctx, c.ffprobeBinary(),
		"-v", "error",
		"-show_entries", "format=start_time",
		"-of", "default=noprint_wrappers=1:nokey=1",
		path,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("failed to read start time of %s: %w (%s)", path, err, strings.TrimSpace(stderr.String()))
	}
	startSec, err := strconv.ParseFloat(strings.TrimSpace(stdout.String()), 64)
	if err != nil {
		return 0, fmt.Errorf("failed to parse start time of %s: %w", path, err)
	}
	return startSec, nil
}

// StartCleaner starts a background goroutine that removes expired cached MP4 clips.
func (c *Clipper) StartCleaner(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.stopCleanup:
				return
			case <-ticker.C:
				c.PruneExpired()
			}
		}
	}()
}

// PrepareClip extracts (or returns cached) MP4 clip covering [startMs, endMs] across segments.
func (c *Clipper) PrepareClip(
	ctx context.Context,
	cameraID string,
	startMs, endMs int64,
	segments []buffer.Segment,
) (ClipResult, error) {
	if len(segments) == 0 {
		return ClipResult{}, fmt.Errorf("no segments available for camera %s", cameraID)
	}

	key := cacheKey(cameraID, startMs, endMs)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ClipResult{}, fmt.Errorf("clipper is closed")
	}
	if entry, ok := c.cache[key]; ok && time.Now().Before(entry.expiresAt) {
		if info, err := os.Stat(entry.result.FilePath); err == nil && info.Size() == entry.result.FileSize {
			now := time.Now()
			entry.expiresAt = now.Add(c.cacheTTL)
			entry.lastUsed = now
			c.cache[key] = entry
			c.mu.Unlock()
			return entry.result, nil
		}
		c.retirePathLocked(entry.result.FilePath, entry.result.FileSize)
		delete(c.cache, key)
	}

	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		return waitInflight(ctx, call)
	}

	call := &inflightCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	buildCtx, cancelBuild := context.WithTimeout(context.WithoutCancel(ctx), defaultBuildTimeout)
	go func() {
		defer cancelBuild()
		res, err := c.buildClip(buildCtx, key, startMs, endMs, segments)

		var cleanupPaths []string
		c.mu.Lock()
		delete(c.inflight, key)
		if err == nil {
			if c.closed {
				cleanupPaths = append(cleanupPaths, res.FilePath)
			} else {
				now := time.Now()
				if old, existed := c.cache[key]; existed && old.result.FilePath != res.FilePath {
					c.retirePathLocked(old.result.FilePath, old.result.FileSize)
				}
				c.cache[key] = cacheEntry{
					result:    res,
					expiresAt: now.Add(c.cacheTTL),
					lastUsed:  now,
				}
				cleanupPaths = append(cleanupPaths, c.evictToBudgetLocked(key)...)
			}
		}
		c.mu.Unlock()
		for _, p := range cleanupPaths {
			_ = os.Remove(p)
		}

		call.result = res
		call.err = err
		close(call.done)
	}()

	return waitInflight(ctx, call)
}

func waitInflight(ctx context.Context, call *inflightCall) (ClipResult, error) {
	select {
	case <-ctx.Done():
		return ClipResult{}, ctx.Err()
	case <-call.done:
		return call.result, call.err
	}
}

func (c *Clipper) retirePathLocked(path string, fileSize int64) {
	if path != "" {
		c.retired = append(c.retired, retiredClip{
			path:      path,
			fileSize:  fileSize,
			expiresAt: time.Now().Add(c.cacheTTL),
		})
	}
}

func (c *Clipper) evictToBudgetLocked(keepKey string) []string {
	if c.maxCacheBytes <= 0 {
		return nil
	}
	var total int64
	for _, entry := range c.cache {
		total += entry.result.FileSize
	}
	for _, rc := range c.retired {
		total += rc.fileSize
	}
	if total <= c.maxCacheBytes {
		return nil
	}

	var evicted []string
	// Drop oldest retired builds first.
	for len(c.retired) > 0 && total > c.maxCacheBytes {
		rc := c.retired[0]
		c.retired = c.retired[1:]
		total -= rc.fileSize
		evicted = append(evicted, rc.path)
	}
	// Evict least-recently-used cache entries (never evicting the just-built keepKey).
	for total > c.maxCacheBytes {
		oldestKey := ""
		var oldestTime time.Time
		for k, entry := range c.cache {
			if k == keepKey {
				continue
			}
			if oldestKey == "" || entry.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = entry.lastUsed
			}
		}
		if oldestKey == "" {
			break
		}
		entry := c.cache[oldestKey]
		delete(c.cache, oldestKey)
		total -= entry.result.FileSize
		evicted = append(evicted, entry.result.FilePath)
	}
	return evicted
}

func cleanStaleCacheDir(cacheDir string) {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".mp4") || strings.HasSuffix(name, ".concat.txt") {
			_ = os.Remove(filepath.Join(cacheDir, name))
		}
	}
}

func (c *Clipper) buildClip(
	ctx context.Context,
	key string,
	startMs, endMs int64,
	segments []buffer.Segment,
) (ClipResult, error) {
	seq := c.buildSeq.Add(1)
	nowNano := time.Now().UnixNano()
	tmpOut := filepath.Join(c.cacheDir, fmt.Sprintf("%s.%d.%d.tmp.mp4", key, nowNano, seq))
	finalOut := filepath.Join(c.cacheDir, fmt.Sprintf("%s.%d.%d.mp4", key, nowNano, seq))

	args, cleanupConcat, err := c.buildFFmpegArgs(ctx, key, startMs, endMs, segments, tmpOut)
	if err != nil {
		return ClipResult{}, err
	}
	if cleanupConcat != nil {
		defer cleanupConcat()
	}

	if err := c.runner(ctx, args); err != nil {
		_ = os.Remove(tmpOut)
		return ClipResult{}, err
	}

	info, err := os.Stat(tmpOut)
	if err != nil {
		_ = os.Remove(tmpOut)
		return ClipResult{}, fmt.Errorf("failed to stat generated clip: %w", err)
	}
	if info.Size() == 0 {
		_ = os.Remove(tmpOut)
		return ClipResult{}, fmt.Errorf("ffmpeg produced empty mp4 clip")
	}

	if c.verifier != nil {
		if err := c.verifier(ctx, tmpOut); err != nil {
			_ = os.Remove(tmpOut)
			return ClipResult{}, err
		}
	}

	if err := os.Rename(tmpOut, finalOut); err != nil {
		_ = os.Remove(tmpOut)
		return ClipResult{}, fmt.Errorf("failed to finalize mp4 clip: %w", err)
	}

	return ClipResult{
		FilePath:   finalOut,
		FileSize:   info.Size(),
		DurationMs: computeClipDurationMs(startMs, endMs, segments),
	}, nil
}

func (c *Clipper) buildFFmpegArgs(
	ctx context.Context,
	key string,
	startMs, endMs int64,
	segments []buffer.Segment,
	outPath string,
) ([]string, func(), error) {
	if len(segments) == 1 {
		seg := segments[0]
		args := []string{"-y"}
		clippedStart := startMs
		if startMs > seg.StartTimeMs {
			offsetSec := float64(startMs-seg.StartTimeMs) / 1000.0
			args = append(args, "-ss", formatSeconds(offsetSec))
		} else {
			clippedStart = seg.StartTimeMs
		}
		args = append(args, "-i", seg.FilePath)
		if endMs < seg.EndTimeMs && endMs > clippedStart {
			durSec := float64(endMs-clippedStart) / 1000.0
			args = append(args, "-t", formatSeconds(durSec))
		}
		args = append(args, "-c", "copy", "-fflags", "+bitexact", "-flags", "+bitexact", "-movflags", "+faststart", "-f", "mp4", outPath)
		return args, nil, nil
	}

	firstStartSec, lastStartSec, err := c.concatStartTimes(ctx, startMs, endMs, segments)
	if err != nil {
		return nil, nil, err
	}
	concatContent := BuildConcatFileContent(startMs, endMs, segments, firstStartSec, lastStartSec)
	concatPath := filepath.Join(c.cacheDir, fmt.Sprintf("%s.%d.concat.txt", key, time.Now().UnixNano()))
	if err := os.WriteFile(concatPath, []byte(concatContent), cacheFileMode); err != nil {
		return nil, nil, fmt.Errorf("failed to write ffmpeg concat file: %w", err)
	}
	cleanup := func() { _ = os.Remove(concatPath) }

	args := []string{
		"-y",
		"-f", "concat",
		"-safe", "0",
		"-i", concatPath,
		"-c", "copy",
		"-fflags", "+bitexact",
		"-flags", "+bitexact",
		"-movflags", "+faststart",
		"-f", "mp4",
		outPath,
	}
	return args, cleanup, nil
}

// concatStartTimes returns the start timestamps of the first and the last segment,
// reading only those that the clip trims. A failure is returned rather than
// guessed around: a wrong start time would give a clip that plays, but out of
// step with the time it was asked for.
func (c *Clipper) concatStartTimes(
	ctx context.Context,
	startMs, endMs int64,
	segments []buffer.Segment,
) (firstSec, lastSec float64, err error) {
	if c.startTimeProber == nil {
		return 0, 0, nil
	}
	first, last := segments[0], segments[len(segments)-1]
	if trimsStart(startMs, first) {
		if firstSec, err = c.startTimeProber(ctx, first.FilePath); err != nil {
			return 0, 0, err
		}
	}
	if trimsEnd(endMs, last) {
		if lastSec, err = c.startTimeProber(ctx, last.FilePath); err != nil {
			return 0, 0, err
		}
	}
	return firstSec, lastSec, nil
}

// trimsStart reports whether a clip from startMs begins inside its first segment.
func trimsStart(startMs int64, first buffer.Segment) bool {
	return startMs > first.StartTimeMs
}

// trimsEnd reports whether a clip to endMs ends inside its last segment.
func trimsEnd(endMs int64, last buffer.Segment) bool {
	return endMs < last.EndTimeMs && endMs > last.StartTimeMs
}

// BuildConcatFileContent formats an FFmpeg concat demuxer input file spanning segments,
// applying inpoint on the first segment and outpoint on the last segment when trimmed.
// Unlike -ss, which counts from the start of the file, inpoint and outpoint are
// timestamps in it, so the segments' own start timestamps are added to them.
func BuildConcatFileContent(
	startMs, endMs int64,
	segments []buffer.Segment,
	firstStartSec, lastStartSec float64,
) string {
	var b strings.Builder
	lastIdx := len(segments) - 1

	for i, seg := range segments {
		fmt.Fprintf(&b, "file '%s'\n", escapeConcatPath(seg.FilePath))
		if i == 0 && trimsStart(startMs, seg) {
			inSec := firstStartSec + float64(startMs-seg.StartTimeMs)/1000.0
			fmt.Fprintf(&b, "inpoint %s\n", formatSeconds(inSec))
		}
		if i == lastIdx && trimsEnd(endMs, seg) {
			outSec := lastStartSec + float64(endMs-seg.StartTimeMs)/1000.0
			fmt.Fprintf(&b, "outpoint %s\n", formatSeconds(outSec))
		}
	}
	return b.String()
}

// PruneExpired removes cached clips whose TTL has elapsed.
func (c *Clipper) PruneExpired() int {
	now := time.Now()
	c.mu.Lock()
	var expired []string
	pruned := 0
	for key, entry := range c.cache {
		if now.After(entry.expiresAt) {
			expired = append(expired, entry.result.FilePath)
			delete(c.cache, key)
			pruned++
		}
	}
	var stillRetired []retiredClip
	for _, rc := range c.retired {
		if now.After(rc.expiresAt) {
			expired = append(expired, rc.path)
		} else {
			stillRetired = append(stillRetired, rc)
		}
	}
	c.retired = stillRetired
	c.mu.Unlock()

	for _, path := range expired {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) && c.logger != nil {
			c.logger.Warn("Failed to remove expired cached clip", zap.String("path", path), zap.Error(err))
		}
	}
	return pruned
}

// Close stops the cache cleaner and deletes cached temporary MP4 files.
func (c *Clipper) Close() error {
	c.closeOnce.Do(func() {
		close(c.stopCleanup)

		c.mu.Lock()
		c.closed = true
		paths := make([]string, 0, len(c.cache)+len(c.retired))
		for k, entry := range c.cache {
			paths = append(paths, entry.result.FilePath)
			delete(c.cache, k)
		}
		for _, rc := range c.retired {
			paths = append(paths, rc.path)
		}
		c.retired = nil
		c.mu.Unlock()

		for _, p := range paths {
			_ = os.Remove(p)
		}
	})
	return nil
}

// cacheKey hashes only camera, start, and end so StreamVideoClip serves the exact
// cached artifact prepared during GetVideoClipInfo even while active segments grow.
func cacheKey(cameraID string, startMs, endMs int64) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%d|%d", cameraID, startMs, endMs)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// computeClipDurationMs is the length of [startMs, endMs] that segments,
// sorted by start, cover: the sum of each segment's part of the range, with
// overlaps counted once. FFmpeg joins the segments back to back, so a gap
// between them is not part of the clip.
func computeClipDurationMs(startMs, endMs int64, segments []buffer.Segment) int64 {
	var total int64
	coveredUntil := startMs
	for _, seg := range segments {
		from := max(seg.StartTimeMs, coveredUntil)
		to := min(seg.EndTimeMs, endMs)
		if to > from {
			total += to - from
			coveredUntil = to
		}
	}
	if total > 0 {
		return total
	}
	if endMs > startMs {
		return endMs - startMs
	}
	return 0
}

func formatSeconds(sec float64) string {
	return strconv.FormatFloat(sec, 'f', 3, 64)
}

func escapeConcatPath(p string) string {
	return strings.ReplaceAll(p, "'", `'\''`)
}
