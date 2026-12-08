package clipper

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/buffer"
	"go.uber.org/zap"
)

const (
	timingFPS = 30
	// timingBaseMs is the camera time of the first frame of the recording.
	timingBaseMs = int64(1_700_000_000_000)
	// timingSegmentSec is a whole number of keyframe intervals, so the
	// segments are exactly this long.
	timingSegmentSec = 4
)

// shownFrame is a frame of a clip: when the player shows it, and which frame it is.
type shownFrame struct {
	sec  float64
	hash string
}

func runTool(t *testing.T, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %v failed: %v (%s)", name, args, err, stderr.String())
	}
	return string(out)
}

// decodeFrames lists the frames of a video with the times stored in it.
func decodeFrames(t *testing.T, path string) []shownFrame {
	t.Helper()
	out := runTool(t, "ffmpeg", "-v", "error", "-copyts", "-i", path, "-f", "framemd5", "-")
	var timeBase float64
	var frames []shownFrame
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if rest, ok := strings.CutPrefix(line, "#tb 0: "); ok {
			var num, den float64
			if _, err := fmt.Sscanf(rest, "%f/%f", &num, &den); err != nil {
				t.Fatalf("bad time base %q: %v", line, err)
			}
			timeBase = num / den
			continue
		}
		fields := strings.Split(line, ",")
		if strings.HasPrefix(line, "#") || len(fields) < 6 {
			continue
		}
		pts, err := strconv.ParseFloat(strings.TrimSpace(fields[2]), 64)
		if err != nil {
			t.Fatalf("bad frame line %q: %v", line, err)
		}
		frames = append(frames, shownFrame{sec: pts * timeBase, hash: strings.TrimSpace(fields[5])})
	}
	return frames
}

// recordTimingSegments records numbered test frames into MPEG-TS segments as the
// recorder does, and returns them with the second each frame was recorded at.
func recordTimingSegments(t *testing.T) ([]buffer.Segment, map[string]float64) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not installed in this environment", tool)
		}
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "source.mp4")
	runTool(t, "ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=320x180:rate=%d:duration=%d", timingFPS, 3*timingSegmentSec),
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-bf", "0",
		"-g", strconv.Itoa(timingFPS), "-keyint_min", strconv.Itoa(timingFPS), "-sc_threshold", "0",
		source)
	runTool(t, "ffmpeg", "-v", "error", "-i", source, "-c", "copy",
		"-f", "segment", "-segment_time", strconv.Itoa(timingSegmentSec), "-segment_format", "mpegts",
		"-reset_timestamps", "1", filepath.Join(dir, "seg_%d.ts"))

	recordedAt := make(map[string]float64)
	for i, frame := range decodeFrames(t, source) {
		recordedAt[frame.hash] = float64(i) / timingFPS
	}
	if want := 3 * timingSegmentSec * timingFPS; len(recordedAt) != want {
		t.Fatalf("expected %d distinct source frames, got %d", want, len(recordedAt))
	}

	var segments []buffer.Segment
	for i := range 3 {
		startMs := timingBaseMs + int64(i*timingSegmentSec*1000)
		segments = append(segments, buffer.Segment{
			CameraID:    "cam1",
			FilePath:    filepath.Join(dir, fmt.Sprintf("seg_%d.ts", i)),
			StartTimeMs: startMs,
			EndTimeMs:   startMs + timingSegmentSec*1000,
		})
	}
	return segments, recordedAt
}

// The markings are placed at (camera time - requested clip start) in the video,
// so every frame must be shown exactly that long into the clip, whether or not
// the clip spans several segments.
func TestU3_34_03_ClipShowsEachFrameAtItsTimeFromTheRequestedStart(t *testing.T) {
	segments, recordedAt := recordTimingSegments(t)

	for _, tc := range []struct {
		name             string
		startMs, endMs   int64
		firstSeg, endSeg int
	}{
		{"within one segment", 500, 3300, 0, 1},
		{"within one segment, from a keyframe", 1000, 3000, 0, 1},
		{"across two segments", 2300, 6500, 0, 2},
		{"across two segments, from a keyframe", 2000, 6000, 0, 2},
		{"across two segments, from late in the first", 3000, 7500, 0, 2},
		{"across two segments, after the first one's last keyframe", 3500, 7500, 0, 2},
		{"across three segments", 2700, 9400, 0, 3},
		{"whole first segment, trimmed last", 0, 6500, 0, 2},
		{"trimmed first segment, whole last", 2300, 8000, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(t.TempDir(), time.Minute, "ffmpeg", zap.NewNop())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()

			clip, err := c.PrepareClip(context.Background(), "cam1",
				timingBaseMs+tc.startMs, timingBaseMs+tc.endMs, segments[tc.firstSeg:tc.endSeg])
			if err != nil {
				t.Fatalf("PrepareClip failed: %v", err)
			}

			frames := decodeFrames(t, clip.FilePath)
			if len(frames) == 0 {
				t.Fatal("clip has no frames")
			}
			startSec := float64(tc.startMs) / 1000
			const tolerance = 2.0 / timingFPS
			for i, frame := range frames {
				recorded, ok := recordedAt[frame.hash]
				if !ok {
					t.Fatalf("frame %d of the clip is not a source frame", i)
				}
				if lead := startSec + frame.sec - recorded; math.Abs(lead) > tolerance {
					t.Fatalf("frame %d: the markings are %.3f s ahead of the video", i, lead)
				}
			}
			// The clip must also reach the requested end.
			lastSec := recordedAt[frames[len(frames)-1].hash]
			if wantSec := float64(tc.endMs) / 1000; math.Abs(lastSec-wantSec) > 3.0/timingFPS {
				t.Errorf("clip ends at %.3f s, want %.3f s", lastSec, wantSec)
			}
		})
	}
}

func TestPrepareClipFailsWhenASegmentStartTimeCannotBeRead(t *testing.T) {
	errProbe := errors.New("probe failed")
	segs := []buffer.Segment{
		{CameraID: "cam1", FilePath: "/tmp/first.ts", StartTimeMs: 0, EndTimeMs: 30000},
		{CameraID: "cam1", FilePath: "/tmp/last.ts", StartTimeMs: 30000, EndTimeMs: 60000},
	}
	for _, unreadable := range []string{"/tmp/first.ts", "/tmp/last.ts"} {
		cacheDir := t.TempDir()
		runner := func(_ context.Context, args []string) error {
			t.Errorf("ffmpeg must not run when %s cannot be probed", unreadable)
			return os.WriteFile(args[len(args)-1], []byte("mp4"), 0o600)
		}
		c, err := New(cacheDir, time.Minute, "ffmpeg", zap.NewNop(), WithFFmpegRunner(runner),
			WithStartTimeProber(func(_ context.Context, path string) (float64, error) {
				if path == unreadable {
					return 0, errProbe
				}
				return 1.4, nil
			}))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.PrepareClip(context.Background(), "cam1", 25000, 35000, segs); !errors.Is(err, errProbe) {
			t.Errorf("expected the probe error for %s, got %v", unreadable, err)
		}
		_ = c.Close()
	}
}

func TestPrepareClipProbesOnlyTrimmedSegments(t *testing.T) {
	segs := []buffer.Segment{
		{CameraID: "cam1", FilePath: "/tmp/first.ts", StartTimeMs: 0, EndTimeMs: 30000},
		{CameraID: "cam1", FilePath: "/tmp/last.ts", StartTimeMs: 30000, EndTimeMs: 60000},
	}
	for _, tc := range []struct {
		startMs, endMs int64
		want           string
	}{
		{0, 60000, ""},
		{25000, 60000, "/tmp/first.ts"},
		{0, 35000, "/tmp/last.ts"},
		{25000, 35000, "/tmp/first.ts /tmp/last.ts"},
	} {
		var probed []string
		c, err := New(t.TempDir(), time.Minute, "ffmpeg", zap.NewNop(),
			WithFFmpegRunner(func(_ context.Context, args []string) error {
				return os.WriteFile(args[len(args)-1], []byte("mp4"), 0o600)
			}),
			WithStartTimeProber(func(_ context.Context, path string) (float64, error) {
				probed = append(probed, path)
				return 1.4, nil
			}))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.PrepareClip(context.Background(), "cam1", tc.startMs, tc.endMs, segs); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(probed, " "); got != tc.want {
			t.Errorf("clip %d-%d probed %q, want %q", tc.startMs, tc.endMs, got, tc.want)
		}
		_ = c.Close()
	}
}

func TestProbeStartTimeReportsUnreadableFiles(t *testing.T) {
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed in this environment")
	}
	c, err := New(t.TempDir(), time.Minute, "ffmpeg", zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.probeStartTime(context.Background(), filepath.Join(t.TempDir(), "missing.ts")); err == nil {
		t.Error("expected an error for a missing segment")
	}
}

func TestClipDurationIsTheCoveredPartOfTheRange(t *testing.T) {
	seg := func(startMs, endMs int64) buffer.Segment {
		return buffer.Segment{StartTimeMs: startMs, EndTimeMs: endMs}
	}
	cases := []struct {
		name           string
		startMs, endMs int64
		segs           []buffer.Segment
		want           int64
	}{
		{"touching segments", 1200, 2800, []buffer.Segment{seg(1000, 2000), seg(2000, 3000)}, 1600},
		{"gap between segments", 20000, 70000, []buffer.Segment{seg(0, 30000), seg(60000, 90000)}, 20000},
		{"overlapping segments", 0, 60000, []buffer.Segment{seg(0, 40000), seg(30000, 35000), seg(40000, 60000)}, 60000},
		{"recording ends inside the range", 1000, 5000, []buffer.Segment{seg(0, 3000)}, 2000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := computeClipDurationMs(tc.startMs, tc.endMs, tc.segs); got != tc.want {
				t.Errorf("computeClipDurationMs = %d, want %d", got, tc.want)
			}
		})
	}
}
