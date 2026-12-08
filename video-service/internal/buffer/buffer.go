package buffer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	part1pb "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
	"go.uber.org/zap"
)

const (
	indexFileName       = "index.json"
	defaultReconnectGap = 5 * time.Second
)

// ErrBufferClosed is returned when writing to a closed Buffer.
var ErrBufferClosed = errors.New("video buffer is closed")

// Segment represents a recorded MPEG-TS (.ts) video segment.
type Segment struct {
	CameraID    string
	FilePath    string
	StartTimeMs int64
	EndTimeMs   int64
}

type indexEntry struct {
	File    string `json:"file"`
	StartMs int64  `json:"start_ms"`
	EndMs   int64  `json:"end_ms"`
}

// Option configures optional Buffer behavior.
type Option func(*Buffer)

// WithFFmpegPath sets the ffmpeg binary path used for stream-copy recording.
func WithFFmpegPath(path string) Option {
	return func(b *Buffer) {
		if path != "" {
			b.ffmpegPath = path
		}
	}
}

// WithRecorderFactory injects a custom RecorderFactory (primarily for testing).
func WithRecorderFactory(factory RecorderFactory) Option {
	return func(b *Buffer) {
		b.recorderFactory = factory
	}
}

// WithReconnectGap sets the chunk timestamp gap threshold that triggers a new recording session.
func WithReconnectGap(gap time.Duration) Option {
	return func(b *Buffer) {
		b.reconnectGap = gap
	}
}

type cameraSession struct {
	cameraID      string
	camDir        string
	baseMs        int64
	activeIndex   int
	activeStartMs int64
	lastChunkMs   int64
	lastChunkSeq  int64
	lastWallWrite time.Time
	chunkCount    int
	recorder      SegmentRecorder

	writeMu sync.Mutex
	closed  bool
}

func (s *cameraSession) closeRecorder() {
	s.writeMu.Lock()
	if s.closed {
		s.writeMu.Unlock()
		return
	}
	s.closed = true
	rec := s.recorder
	s.writeMu.Unlock()

	if rec != nil {
		_ = rec.Close()
	}
}

// Buffer manages rolling MPEG-TS (.ts) video segments on disk per camera.
type Buffer struct {
	baseDir         string
	segmentDuration time.Duration
	retention       time.Duration
	reconnectGap    time.Duration
	ffmpegPath      string
	recorderFactory RecorderFactory
	logger          *zap.Logger

	mu         sync.RWMutex
	indexMu    sync.Mutex
	closed     bool
	sessions   map[string]*cameraSession
	segments   map[string][]Segment
	lastChunks map[string]chunkWatermark

	stopCleanup chan struct{}
	closeOnce   sync.Once
}

type chunkWatermark struct {
	timestampMs int64
	seq         int64
	recordedAt  time.Time
}

func isDuplicateChunk(timestampMs, seq, lastMs, lastSeq int64) bool {
	return timestampMs < lastMs || (timestampMs == lastMs && seq <= lastSeq)
}

func (b *Buffer) watermarkTTL() time.Duration {
	if ttl := 2 * b.reconnectGap; ttl > 30*time.Second {
		return ttl
	}
	return 30 * time.Second
}

func (b *Buffer) saveWatermarkLocked(camID string, sess *cameraSession) {
	if sess != nil && sess.chunkCount > 0 {
		b.lastChunks[camID] = chunkWatermark{
			timestampMs: sess.lastChunkMs,
			seq:         sess.lastChunkSeq,
			recordedAt:  time.Now(),
		}
	}
}

// dirMode is the mode of the directories the buffer creates. Only video-service
// reads its recordings, so other users get no access (gosec G301). MkdirAll
// leaves an existing directory as it is, so a base directory that a volume or
// the image created keeps its mode; the files in it are closed to other users
// by the process umask (cmd/server).
const dirMode os.FileMode = 0o750

// New creates a new video Buffer using rolling MPEG-TS segments.
func New(baseDir string, segmentDuration, retention time.Duration, logger *zap.Logger, opts ...Option) (*Buffer, error) {
	if err := os.MkdirAll(baseDir, dirMode); err != nil {
		return nil, fmt.Errorf("failed to create base directory %s: %w", baseDir, err)
	}
	if segmentDuration <= 0 {
		segmentDuration = 30 * time.Second
	}

	b := &Buffer{
		baseDir:         baseDir,
		segmentDuration: segmentDuration,
		retention:       retention,
		reconnectGap:    defaultReconnectGap,
		ffmpegPath:      "ffmpeg",
		logger:          logger,
		sessions:        make(map[string]*cameraSession),
		segments:        make(map[string][]Segment),
		lastChunks:      make(map[string]chunkWatermark),
		stopCleanup:     make(chan struct{}),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	if b.recorderFactory == nil {
		b.recorderFactory = newFFmpegRecorderFactory(b.ffmpegPath, b.logger)
	}

	b.loadExistingSegments()

	return b, nil
}

func (b *Buffer) loadExistingSegments() {
	camDirs, err := os.ReadDir(b.baseDir)
	if err != nil {
		return
	}
	for _, camDir := range camDirs {
		if !camDir.IsDir() {
			continue
		}
		camID := camDir.Name()
		if !IsSafeCameraID(camID) {
			continue
		}
		b.loadCameraSegments(camID, filepath.Join(b.baseDir, camID))
	}
}

func (b *Buffer) loadCameraSegments(camID, dirPath string) {
	knownFiles := make(map[string]struct{})
	var loaded []Segment

	if entries, ok := readIndexFile(filepath.Join(dirPath, indexFileName)); ok {
		for _, entry := range entries {
			name := filepath.Base(entry.File)
			fullPath := filepath.Join(dirPath, name)
			info, err := os.Stat(fullPath)
			if err != nil || info.IsDir() || info.Size() == 0 {
				continue
			}
			knownFiles[name] = struct{}{}
			loaded = append(loaded, Segment{
				CameraID:    camID,
				FilePath:    fullPath,
				StartTimeMs: entry.StartMs,
				EndTimeMs:   entry.EndMs,
			})
		}
	}

	files, err := os.ReadDir(dirPath)
	if err != nil {
		b.segments[camID] = loaded
		return
	}

	segDurMs := b.segmentDuration.Milliseconds()
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		name := f.Name()
		fullPath := filepath.Join(dirPath, name)
		if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".tmp") {
			if err := os.Remove(fullPath); err == nil && b.logger != nil {
				b.logger.Info("Cleaned up orphaned temp file", zap.String("path", fullPath))
			}
			continue
		}
		if !strings.HasSuffix(name, ".ts") {
			continue
		}
		if _, exists := knownFiles[name]; exists {
			continue
		}

		info, err := f.Info()
		if err != nil || info.Size() == 0 {
			_ = os.Remove(fullPath)
			continue
		}

		startMs, endMs, ok := recoverTSSegmentRange(name, segDurMs, info.ModTime().UnixMilli())
		if !ok {
			continue
		}
		loaded = append(loaded, Segment{
			CameraID:    camID,
			FilePath:    fullPath,
			StartTimeMs: startMs,
			EndTimeMs:   endMs,
		})
	}

	sort.Slice(loaded, func(i, j int) bool {
		return loaded[i].StartTimeMs < loaded[j].StartTimeMs
	})
	b.segments[camID] = loaded
}

func recoverTSSegmentRange(name string, segDurMs, modTimeMs int64) (int64, int64, bool) {
	stem := strings.TrimSuffix(name, ".ts")
	parts := strings.Split(stem, "_")
	// seg_<sessionBaseMs>_<index>
	if len(parts) == 3 && parts[0] == "seg" {
		baseMs, err1 := strconv.ParseInt(parts[1], 10, 64)
		idx, err2 := strconv.ParseInt(parts[2], 10, 64)
		if err1 != nil || err2 != nil || idx < 0 {
			return 0, 0, false
		}
		startMs := baseMs + idx*segDurMs
		endMs := startMs + segDurMs
		if modTimeMs >= startMs && modTimeMs < endMs {
			endMs = modTimeMs
		}
		if endMs < startMs {
			endMs = startMs
		}
		return startMs, endMs, true
	}
	// Legacy/explicit naming fallback: <camID>_<startMs>_<endMs>.ts
	if len(parts) >= 3 {
		startMs, err1 := strconv.ParseInt(parts[len(parts)-2], 10, 64)
		endMs, err2 := strconv.ParseInt(parts[len(parts)-1], 10, 64)
		if err1 == nil && err2 == nil {
			return startMs, endMs, true
		}
	}
	return 0, 0, false
}

// StartCleaner runs a background retention cleaner and idle-session flusher loop.
func (b *Buffer) StartCleaner(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	var idleCh <-chan time.Time
	var idleTicker *time.Ticker
	if b.reconnectGap > 0 {
		idleTicker = time.NewTicker(idleCheckInterval(b.reconnectGap))
		idleCh = idleTicker.C
	}
	go func() {
		defer ticker.Stop()
		if idleTicker != nil {
			defer idleTicker.Stop()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-b.stopCleanup:
				return
			case <-ticker.C:
				b.PruneOlderThan(b.retention)
			case <-idleCh:
				b.FlushIdleSessions(b.reconnectGap)
			}
		}
	}()
}

func idleCheckInterval(idleTimeout time.Duration) time.Duration {
	step := idleTimeout / 2
	if step < 50*time.Millisecond {
		return 50 * time.Millisecond
	}
	if step > time.Second {
		return time.Second
	}
	return step
}

// FlushIdleSessions closes active recorder sessions that have not received a chunk
// within idleTimeout so finite or interrupted streams flush pending segments to disk.
func (b *Buffer) FlushIdleSessions(idleTimeout time.Duration) int {
	if idleTimeout <= 0 {
		return 0
	}
	now := time.Now()
	var expired []*cameraSession

	b.mu.Lock()
	for camID, sess := range b.sessions {
		if sess.chunkCount > 0 && now.Sub(sess.lastWallWrite) >= idleTimeout {
			b.saveWatermarkLocked(camID, sess)
			expired = append(expired, sess)
			delete(b.sessions, camID)
		}
	}
	b.mu.Unlock()

	for _, sess := range expired {
		sess.closeRecorder()
	}
	return len(expired)
}

// WriteChunk writes an incoming raw H.264 chunk to the camera's active MPEG-TS recorder session.
func (b *Buffer) WriteChunk(chunk *part1pb.VideoChunk) error {
	if chunk == nil || chunk.CameraId == "" || len(chunk.Payload) == 0 {
		return nil
	}
	camID := chunk.CameraId
	if !IsSafeCameraID(camID) {
		return fmt.Errorf("invalid camera_id %q: contains invalid characters", camID)
	}

	sess, err := b.prepareSessionForChunk(camID, chunk.TimestampMs, chunk.SequenceNumber)
	if err != nil || sess == nil {
		return err
	}

	sess.writeMu.Lock()
	if sess.closed {
		sess.writeMu.Unlock()
		return fmt.Errorf("recording session closed for camera %s", camID)
	}
	_, writeErr := sess.recorder.Write(chunk.Payload)
	sess.writeMu.Unlock()

	if writeErr != nil {
		b.retireBrokenSession(camID, sess)
		sess.closeRecorder()
		return fmt.Errorf("failed to write video chunk to recorder: %w", writeErr)
	}
	return nil
}

func (b *Buffer) prepareSessionForChunk(camID string, timestampMs, seq int64) (*cameraSession, error) {
	for {
		b.mu.Lock()
		if b.closed {
			b.mu.Unlock()
			return nil, ErrBufferClosed
		}

		sess := b.sessions[camID]

		// Skip duplicate chunks (e.g. Part 1 subscriber pre-fill of recent chunks on reconnect),
		// breaking same-millisecond ties with SequenceNumber so large keyframes split across reads survive.
		// A backwards timestamp jump larger than reconnectGap is treated as a clock reset rather than a duplicate.
		gapMs := b.reconnectGap.Milliseconds()
		if sess != nil && sess.chunkCount > 0 {
			if b.reconnectGap > 0 && sess.lastChunkMs-timestampMs > gapMs {
				b.saveWatermarkLocked(camID, sess)
				delete(b.sessions, camID)
				b.mu.Unlock()
				sess.closeRecorder()
				continue
			}
			if isDuplicateChunk(timestampMs, seq, sess.lastChunkMs, sess.lastChunkSeq) {
				b.mu.Unlock()
				return nil, nil
			}
		} else {
			clockReset := false
			if wm, ok := b.lastChunks[camID]; ok {
				if time.Since(wm.recordedAt) > b.watermarkTTL() || (b.reconnectGap > 0 && wm.timestampMs-timestampMs > gapMs) {
					delete(b.lastChunks, camID)
					clockReset = b.reconnectGap > 0 && wm.timestampMs-timestampMs > gapMs
				} else if isDuplicateChunk(timestampMs, seq, wm.timestampMs, wm.seq) {
					b.mu.Unlock()
					return nil, nil
				}
			}
			if !clockReset {
				if segs := b.segments[camID]; len(segs) > 0 && timestampMs <= segs[len(segs)-1].EndTimeMs {
					if b.reconnectGap <= 0 || segs[len(segs)-1].EndTimeMs-timestampMs <= gapMs {
						b.mu.Unlock()
						return nil, nil
					}
				}
			}
		}

		if sess != nil && sess.chunkCount > 0 && b.reconnectGap > 0 && timestampMs-sess.lastChunkMs > b.reconnectGap.Milliseconds() {
			// Close the previous session outside b.mu so pending segments flush cleanly without deadlock.
			b.saveWatermarkLocked(camID, sess)
			delete(b.sessions, camID)
			b.mu.Unlock()
			sess.closeRecorder()
			continue
		}

		if sess == nil {
			newSess, err := b.startNewSessionLocked(camID, timestampMs)
			if err != nil {
				b.mu.Unlock()
				return nil, err
			}
			b.sessions[camID] = newSess
			sess = newSess
		}

		if sess.chunkCount == 0 {
			sess.activeStartMs = timestampMs
		}
		sess.lastChunkMs = timestampMs
		sess.lastChunkSeq = seq
		sess.lastWallWrite = time.Now()
		sess.chunkCount++
		b.mu.Unlock()
		return sess, nil
	}
}

func (b *Buffer) retireBrokenSession(camID string, sess *cameraSession) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sessions[camID] == sess {
		b.saveWatermarkLocked(camID, sess)
		delete(b.sessions, camID)
	}
}

func (b *Buffer) startNewSessionLocked(camID string, baseMs int64) (*cameraSession, error) {
	camDir := filepath.Join(b.baseDir, camID)
	if err := os.MkdirAll(camDir, dirMode); err != nil {
		return nil, fmt.Errorf("failed to create camera dir %s: %w", camDir, err)
	}
	// A camera directory is always the buffer's own, so one left over from an
	// older version with 0755 is closed too. A failure is not worth losing the
	// recording over: the process umask closes the new files in it anyway.
	if err := os.Chmod(camDir, dirMode); err != nil {
		b.logger.Warn("Failed to close camera dir to other users", zap.String("camera", camID), zap.Error(err))
	}

	sess := &cameraSession{
		cameraID:      camID,
		camDir:        camDir,
		baseMs:        baseMs,
		activeStartMs: baseMs,
		lastChunkMs:   baseMs,
	}

	rec, err := b.recorderFactory(camDir, baseMs, b.segmentDuration, func(ev SegmentEvent) {
		b.handleSegmentFinalized(sess, ev)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to start segment recorder: %w", err)
	}
	sess.recorder = rec
	return sess, nil
}

func (b *Buffer) handleSegmentFinalized(sess *cameraSession, ev SegmentEvent) {
	info, err := os.Stat(ev.FilePath)
	if err != nil || info.Size() == 0 {
		_ = os.Remove(ev.FilePath)
		return
	}

	b.mu.Lock()
	startMs := sess.activeStartMs
	remaining := sess.lastChunkMs - startMs
	segDurMs := int64(math.Round((ev.EndSec - ev.StartSec) * 1000))

	var endMs int64
	if segDurMs > 0 && remaining >= segDurMs && remaining-segDurMs >= b.segmentDuration.Milliseconds()/2 {
		// Multiple buffered segments flushed together: preserve individual segment durations.
		endMs = startMs + segDurMs
	} else {
		// Normal live rotation or closing segment: anchor to actual chunk timestamp to avoid FPS clock drift.
		endMs = sess.lastChunkMs
	}
	if endMs < startMs {
		endMs = startMs
	}

	seg := Segment{
		CameraID:    sess.cameraID,
		FilePath:    ev.FilePath,
		StartTimeMs: startMs,
		EndTimeMs:   endMs,
	}
	b.segments[sess.cameraID] = append(b.segments[sess.cameraID], seg)
	sess.activeIndex = ev.Index + 1
	sess.activeStartMs = endMs
	camID := sess.cameraID
	b.mu.Unlock()

	if err := b.persistCameraIndex(camID); err != nil && b.logger != nil {
		b.logger.Warn("Failed to persist segment index", zap.String("camera", camID), zap.Error(err))
	}
}

// GetSegmentsForRange returns all MPEG-TS segments overlapping [startMs, endMs],
// including the currently active segment if its range overlaps (without stopping recording).
func (b *Buffer) GetSegmentsForRange(camID string, startMs, endMs int64) []Segment {
	b.mu.RLock()
	defer b.mu.RUnlock()

	seen := make(map[string]struct{})
	var result []Segment
	for _, seg := range b.segments[camID] {
		if seg.StartTimeMs <= endMs && seg.EndTimeMs >= startMs {
			result = append(result, seg)
			seen[seg.FilePath] = struct{}{}
		}
	}

	if sess := b.sessions[camID]; sess != nil && sess.chunkCount > 0 {
		if sess.activeStartMs <= endMs && sess.lastChunkMs >= startMs {
			activePath := filepath.Join(sess.camDir, SegmentFileName(sess.baseMs, sess.activeIndex))
			if _, dup := seen[activePath]; !dup {
				if info, err := os.Stat(activePath); err == nil && info.Size() > 0 {
					result = append(result, Segment{
						CameraID:    camID,
						FilePath:    activePath,
						StartTimeMs: sess.activeStartMs,
						EndTimeMs:   sess.lastChunkMs,
					})
				}
			}
		}
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].StartTimeMs < result[j].StartTimeMs
	})

	return result
}

// PruneOlderThan deletes segment files older than retention from now.
func (b *Buffer) PruneOlderThan(retention time.Duration) int {
	now := time.Now()
	cutoffMs := now.Add(-retention).UnixMilli()
	wmTTL := b.watermarkTTL()
	var changedCams []string

	b.mu.Lock()
	deletedCount := 0
	for camID, wm := range b.lastChunks {
		if now.Sub(wm.recordedAt) > wmTTL {
			delete(b.lastChunks, camID)
		}
	}
	for camID, segs := range b.segments {
		var surviving []Segment
		camChanged := false
		for _, seg := range segs {
			if seg.EndTimeMs < cutoffMs {
				if err := os.Remove(seg.FilePath); err != nil && !os.IsNotExist(err) && b.logger != nil {
					b.logger.Warn("Failed to delete expired segment file",
						zap.String("path", seg.FilePath), zap.Error(err))
				}
				deletedCount++
				camChanged = true
			} else {
				surviving = append(surviving, seg)
			}
		}
		if camChanged {
			b.segments[camID] = surviving
			changedCams = append(changedCams, camID)
		}
	}
	b.mu.Unlock()

	for _, camID := range changedCams {
		if err := b.persistCameraIndex(camID); err != nil && b.logger != nil {
			b.logger.Warn("Failed to update segment index after prune", zap.String("camera", camID), zap.Error(err))
		}
	}

	return deletedCount
}

// Close flushes all active recorder sessions and stops the background cleaner.
func (b *Buffer) Close() error {
	b.closeOnce.Do(func() {
		close(b.stopCleanup)

		b.mu.Lock()
		b.closed = true
		active := make([]*cameraSession, 0, len(b.sessions))
		for camID, sess := range b.sessions {
			active = append(active, sess)
			delete(b.sessions, camID)
		}
		b.mu.Unlock()

		for _, sess := range active {
			sess.closeRecorder()
		}
	})
	return nil
}

func readIndexFile(path string) ([]indexEntry, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var entries []indexEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, false
	}
	return entries, true
}

func (b *Buffer) persistCameraIndex(camID string) error {
	b.indexMu.Lock()
	defer b.indexMu.Unlock()

	b.mu.RLock()
	snapshot := append([]Segment(nil), b.segments[camID]...)
	b.mu.RUnlock()

	return writeIndexFile(filepath.Join(b.baseDir, camID, indexFileName), snapshot)
}

func writeIndexFile(path string, segments []Segment) error {
	entries := make([]indexEntry, 0, len(segments))
	for _, seg := range segments {
		entries = append(entries, indexEntry{
			File:    filepath.Base(seg.FilePath),
			StartMs: seg.StartTimeMs,
			EndMs:   seg.EndTimeMs,
		})
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// SegmentFileName formats the segment filename for a session base timestamp and segment index.
func SegmentFileName(baseMs int64, index int) string {
	return fmt.Sprintf("seg_%d_%06d.ts", baseMs, index)
}

// SegmentPattern formats the FFmpeg segment output pattern for a camera directory and session.
func SegmentPattern(camDir string, baseMs int64) string {
	return filepath.Join(camDir, fmt.Sprintf("seg_%d_%%06d.ts", baseMs))
}

// IsSafeCameraID reports whether camID contains only path-safe identifier characters.
func IsSafeCameraID(camID string) bool {
	if camID == "" || len(camID) > 128 || strings.Contains(camID, "..") || strings.Contains(camID, "/") || strings.Contains(camID, "\\") {
		return false
	}
	for _, c := range camID {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '-' || c == '_':
		default:
			return false
		}
	}
	return true
}
