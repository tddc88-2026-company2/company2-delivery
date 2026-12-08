package buffer

import (
	"bufio"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// SegmentEvent describes a segment completed and finalized by a SegmentRecorder.
type SegmentEvent struct {
	Index    int
	FilePath string
	StartSec float64
	EndSec   float64
}

// SegmentRecorder consumes raw H.264 bytes for one continuous camera stream
// and produces MPEG-TS (.ts) segment files.
type SegmentRecorder interface {
	io.WriteCloser
}

// RecorderFactory creates a SegmentRecorder writing segments into camDir for a session.
// sessionBaseMs identifies the stream session start timestamp.
// onSegment is invoked sequentially from the recorder's output reader as segments finalize.
type RecorderFactory func(
	camDir string,
	sessionBaseMs int64,
	segmentDuration time.Duration,
	onSegment func(SegmentEvent),
) (SegmentRecorder, error)

func newFFmpegRecorderFactory(ffmpegPath string, logger *zap.Logger) RecorderFactory {
	if ffmpegPath == "" {
		ffmpegPath = "ffmpeg"
	}
	return func(
		camDir string,
		sessionBaseMs int64,
		segmentDuration time.Duration,
		onSegment func(SegmentEvent),
	) (SegmentRecorder, error) {
		return startFFmpegRecorder(ffmpegPath, camDir, sessionBaseMs, segmentDuration, onSegment, logger)
	}
}

const maxStderrTailBytes = 8 * 1024

type tailBuffer struct {
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	if t.max <= 0 {
		return len(p), nil
	}
	if len(p) >= t.max {
		t.buf = append(t.buf[:0], p[len(p)-t.max:]...)
		return len(p), nil
	}
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		excess := len(t.buf) - t.max
		copy(t.buf, t.buf[excess:])
		t.buf = t.buf[:t.max]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	return string(t.buf)
}

type ffmpegRecorder struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	logger    *zap.Logger
	stderrBuf tailBuffer

	readerDone chan struct{}
	closeOnce  sync.Once
	closeErr   error
}

func startFFmpegRecorder(
	ffmpegPath string,
	camDir string,
	sessionBaseMs int64,
	segmentDuration time.Duration,
	onSegment func(SegmentEvent),
	logger *zap.Logger,
) (*ffmpegRecorder, error) {
	if segmentDuration <= 0 {
		segmentDuration = 30 * time.Second
	}
	pattern := SegmentPattern(camDir, sessionBaseMs)

	args := []string{
		"-hide_banner",
		"-loglevel", "warning",
		// Raw H.264 Annex-B input has no container timestamps; FFmpeg's mpegts muxer rejects NOPTS packets.
		"-use_wallclock_as_timestamps", "1",
		"-fflags", "+genpts",
		"-f", "h264",
		"-i", "pipe:0",
		"-c", "copy",
		"-f", "segment",
		"-segment_time", strconv.FormatFloat(segmentDuration.Seconds(), 'f', -1, 64),
		"-segment_format", "mpegts",
		"-segment_list", "pipe:1",
		"-segment_list_type", "csv",
		"-reset_timestamps", "1",
		pattern,
	}

	cmd := exec.Command(ffmpegPath, args...)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create ffmpeg stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("failed to create ffmpeg stdout pipe: %w", err)
	}
	rec := &ffmpegRecorder{
		cmd:        cmd,
		stdin:      stdin,
		logger:     logger,
		stderrBuf:  tailBuffer{max: maxStderrTailBytes},
		readerDone: make(chan struct{}),
	}
	cmd.Stderr = &rec.stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("failed to start ffmpeg (%s): %w", ffmpegPath, err)
	}

	go func() {
		defer close(rec.readerDone)
		scanner := bufio.NewScanner(stdout)
		idx := 0
		for scanner.Scan() {
			ev, ok := parseSegmentCSVLine(scanner.Text(), camDir, idx)
			if !ok {
				continue
			}
			idx++
			if onSegment != nil {
				onSegment(ev)
			}
		}
		if err := scanner.Err(); err != nil && logger != nil {
			logger.Warn("Error reading ffmpeg segment list", zap.Error(err))
		}
	}()

	return rec, nil
}

func parseSegmentCSVLine(line, camDir string, idx int) (SegmentEvent, bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return SegmentEvent{}, false
	}
	parts := strings.Split(line, ",")
	if len(parts) < 3 {
		return SegmentEvent{}, false
	}
	startSec, err1 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	endSec, err2 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
	if err1 != nil || err2 != nil {
		return SegmentEvent{}, false
	}
	name := strings.TrimSpace(parts[0])
	if name == "" {
		return SegmentEvent{}, false
	}
	return SegmentEvent{
		Index:    idx,
		FilePath: filepath.Join(camDir, filepath.Base(name)),
		StartSec: startSec,
		EndSec:   endSec,
	}, true
}

func (r *ffmpegRecorder) Write(p []byte) (int, error) {
	return r.stdin.Write(p)
}

func (r *ffmpegRecorder) Close() error {
	r.closeOnce.Do(func() {
		_ = r.stdin.Close()
		<-r.readerDone
		err := r.cmd.Wait()
		if err != nil && r.logger != nil {
			// Context cancellation isn't used here, so wait error indicates non-zero exit.
			r.logger.Warn("ffmpeg recorder exited with error",
				zap.Error(err),
				zap.String("stderr", strings.TrimSpace(r.stderrBuf.String())))
		}
		r.closeErr = err
	})
	return r.closeErr
}

// Verify ffmpegRecorder implements SegmentRecorder at compile time.
var _ SegmentRecorder = (*ffmpegRecorder)(nil)
