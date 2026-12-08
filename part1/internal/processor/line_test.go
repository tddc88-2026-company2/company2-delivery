package processor

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
)

// horizontalLine is the line the tests use: across the middle of the image,
// drawn from left to right. Side A, to the left of the vector start → end
// as seen in the image, is above it, and side B below it. personAt gives a
// box 1/8 high, so its ground point is 1/16 below the y it is placed at.
var horizontalLine = domain.Line{
	LineID: "line-a",
	Start:  domain.Position{X: 0.25, Y: 0.5},
	End:    domain.Position{X: 0.75, Y: 0.5},
}

// Box positions whose ground point is above the line (side A), on it, and
// below it (side B), at x = 0.5.
const (
	aboveY float32 = 0.375  // ground point 0.4375
	onY    float32 = 0.4375 // ground point 0.5
	belowY float32 = 0.5625 // ground point 0.625
)

func above(trackID string) domain.Detection  { return personAt(trackID, 0.5, aboveY) }
func onLine(trackID string) domain.Detection { return personAt(trackID, 0.5, onY) }
func below(trackID string) domain.Detection  { return personAt(trackID, 0.5, belowY) }

func newLineProcessor(lines ...domain.Line) (*Processor, *fakeRepo) {
	proc, repo := newTestProcessor()
	proc.SetLineSource(StaticLines{{ChannelID: "1"}: lines})
	return proc, repo
}

// crossingsOf returns the line ID and direction of each line_crossed
// written, in order, as "line-a:a_to_b".
func crossingsOf(repo *fakeRepo) []string {
	var crossings []string
	for _, e := range repo.eventsOfType("line_crossed") {
		crossings = append(crossings, e.LineID+":"+e.Direction)
	}
	return crossings
}

func assertCrossings(t *testing.T, repo *fakeRepo, want ...string) {
	t.Helper()
	got := crossingsOf(repo)
	if len(got) != len(want) {
		t.Fatalf("line_crossed = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line_crossed = %v, want %v", got, want)
		}
	}
}

func TestU1_11_01_CrossingLineEmitsLineCrossed(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the person walks down across the line
	handleFrames(t, proc, 0, frame{above("a")}, frame{above("a")}, frame{below("a")}, frame{below("a")})

	// Assert
	assertCrossings(t, repo, "line-a:a_to_b")
	if got := repo.eventsOfType("line_crossed")[0].Timestamp; got != frameTime(2) {
		t.Errorf("line_crossed at %s, want the first frame on the other side, %s", got, frameTime(2))
	}
}

func TestU1_11_01_DirectionFollowsTheLinesVector(t *testing.T) {
	reversed := domain.Line{LineID: "line-a", Start: horizontalLine.End, End: horizontalLine.Start}
	tests := []struct {
		name   string
		line   domain.Line
		frames []frame
		want   string
	}{
		{"down across left-to-right line", horizontalLine, []frame{{above("a")}, {below("a")}}, "line-a:a_to_b"},
		{"up across left-to-right line", horizontalLine, []frame{{below("a")}, {above("a")}}, "line-a:b_to_a"},
		// Drawn the other way, below is to the left of the vector
		{"down across right-to-left line", reversed, []frame{{above("a")}, {below("a")}}, "line-a:b_to_a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newLineProcessor(tt.line)

			// Act
			handleFrames(t, proc, 0, tt.frames...)

			// Assert
			assertCrossings(t, repo, tt.want)
		})
	}
}

func TestU1_11_01_EachCrossingGivesOneEvent(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: down, wait below, then back up
	handleFrames(t, proc, 0, frame{above("a")}, frame{below("a")}, frame{below("a")}, frame{above("a")})

	// Assert
	assertCrossings(t, repo, "line-a:a_to_b", "line-a:b_to_a")
}

func TestU1_11_01_TrackFirstFrameGivesNoEvent(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the person comes into view below the line and stays there
	handleFrames(t, proc, 0, frame{below("a")}, frame{personAt("a", 0.625, belowY)})

	// Assert
	assertCrossings(t, repo)
}

func TestU1_11_01_PassingBeyondTheEndIsNotACrossing(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the person walks down right of the line's end at x = 0.75
	handleFrames(t, proc, 0, frame{personAt("a", 0.875, aboveY)}, frame{personAt("a", 0.875, belowY)})

	// Assert
	assertCrossings(t, repo)
}

func TestU1_11_01_CrossingThroughTheEndIsACrossing(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the person walks down through the line's end at x = 0.75
	handleFrames(t, proc, 0, frame{personAt("a", 0.75, aboveY)}, frame{personAt("a", 0.75, belowY)})

	// Assert
	assertCrossings(t, repo, "line-a:a_to_b")
}

func TestU1_11_01_StandingOnTheLineIsNotACrossing(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the person steps onto the line and back, first from above and
	// then from below
	handleFrames(t, proc, 0, frame{above("a")}, frame{onLine("a")}, frame{onLine("a")}, frame{above("a")})
	handleFrames(t, proc, 0, frame{below("b")}, frame{onLine("b")}, frame{below("b")})

	// Assert
	assertCrossings(t, repo)
}

func TestU1_11_01_CrossingViaTheLineGivesOneEventWhenOver(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the person stops on the line, then goes on to the other side
	handleFrames(t, proc, 0, frame{above("a")}, frame{onLine("a")}, frame{below("a")})

	// Assert
	assertCrossings(t, repo, "line-a:a_to_b")
	if got := repo.eventsOfType("line_crossed")[0].Timestamp; got != frameTime(2) {
		t.Errorf("line_crossed at %s, want when fully over, %s", got, frameTime(2))
	}
}

func TestU1_11_01_CrossingWhileMissedIsSeenInNextFrame(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the camera misses the person in the frame in which they cross
	handleFrames(t, proc, 0, frame{above("a")}, frame{}, frame{below("a")})

	// Assert
	assertCrossings(t, repo, "line-a:a_to_b")
}

func TestU1_11_01_OnlyMicroEventClassesCrossLines(t *testing.T) {
	// Arrange: Head is not in MicroEventClasses
	proc, repo := newLineProcessor(horizontalLine)

	// Act
	handleFrames(t, proc, 0,
		frame{objectAt("head", "Head", 0.5, aboveY)},
		frame{objectAt("head", "Head", 0.5, belowY)},
	)

	// Assert
	assertCrossings(t, repo)
}

func TestU1_11_01_LinesOfOtherChannelsAreNotUsed(t *testing.T) {
	// Arrange: the line belongs to channel 2, and the track is on channel 1
	proc, repo := newTestProcessor()
	proc.SetLineSource(StaticLines{{ChannelID: "2"}: {horizontalLine}})

	// Act
	handleFrames(t, proc, 0, frame{above("a")}, frame{below("a")})

	// Assert
	assertCrossings(t, repo)
}

func TestU1_11_01_LinesOfOtherCamerasAreNotUsed(t *testing.T) {
	// Arrange: both cameras use channel 1, and only camera B has the line
	proc, repo := newTestProcessor()
	proc.SetLineSource(StaticLines{{CameraID: "cam-b", ChannelID: "1"}: {horizontalLine}})
	onCamera := func(cameraID string, n int, det domain.Detection) {
		if err := proc.Handle(context.Background(), fromCamera(observation(frameTime(n), det), cameraID)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
	}

	// Act: the same track ID crosses the line's place on both cameras
	onCamera("cam-a", 0, above("a"))
	onCamera("cam-b", 0, above("a"))
	onCamera("cam-a", 1, below("a"))
	onCamera("cam-b", 1, below("a"))

	// Assert
	events := repo.eventsOfType("line_crossed")
	if len(events) != 1 || events[0].CameraID != "cam-b" {
		t.Errorf("line_crossed = %v, want one on cam-b", events)
	}
}

func TestU1_11_01_NoLineSourceGivesNoEvents(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()

	// Act
	handleFrames(t, proc, 0, frame{above("a")}, frame{below("a")})

	// Assert
	assertCrossings(t, repo)
}

func TestU1_11_01_StaleDetectionDoesNotCrossLine(t *testing.T) {
	// Arrange: the person is above the line in frame 3
	proc, repo := newLineProcessor(horizontalLine)
	handleFrames(t, proc, 3, frame{above("a")})

	// Act: a detection older than the track's last one arrives late, below
	// the line. It does not update the active-track record
	handleFrames(t, proc, 2, frame{below("a")})

	// Assert
	assertCrossings(t, repo)
}

func TestU1_11_01_NewLifecycleOfTrackIDStartsOver(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)
	handleFrames(t, proc, 0, frame{above("a")})
	endTrackAt(t, proc, 1, "a")

	// Act: the camera uses the track ID again for an object below the line
	handleFrames(t, proc, 2, frame{below("a")})

	// Assert
	assertCrossings(t, repo)
}

func TestU1_11_02_LineCrossedPayload(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act
	handleFrames(t, proc, 0, frame{above("a")}, frame{below("a")})

	// Assert
	events := repo.eventsOfType("line_crossed")
	if len(events) != 1 {
		t.Fatalf("got %d line_crossed, want 1", len(events))
	}
	e := events[0]
	if _, err := uuid.Parse(e.EventID); err != nil {
		t.Errorf("event_id = %q, want a UUID: %v", e.EventID, err)
	}
	if e.TrackID != "a" || e.LineID != "line-a" || e.Direction != domain.DirectionAToB {
		t.Errorf("track_id, line_id, direction = %q, %q, %q, want a, line-a, a_to_b", e.TrackID, e.LineID, e.Direction)
	}
	if e.ChannelID != "1" || e.ObjectType != "Human" {
		t.Errorf("channel_id, object_type = %q, %q, want 1, Human", e.ChannelID, e.ObjectType)
	}
	if e.Timestamp != frameTime(1) {
		t.Errorf("timestamp = %s, want the camera time %s", e.Timestamp, frameTime(1))
	}
	// The ground point went straight down at x = 0.5, so it crossed there
	if want := (domain.Position{X: 0.5, Y: 0.5}); e.Position == nil || *e.Position != want {
		t.Errorf("position = %v, want the crossing point %v", e.Position, want)
	}
	if det := below("a"); e.Detection == nil || *e.Detection != det {
		t.Errorf("detection = %v, want %v", e.Detection, det)
	}
}

func TestU1_11_02_PositionIsWhereThePathCrossesTheLine(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the ground point goes diagonally from (0.375, 0.4375) to
	// (0.625, 0.625), a quarter to the right for 3/16 down, so it crosses
	// y = 0.5 a third of the way, at x = 0.375 + 1/12
	handleFrames(t, proc, 0, frame{personAt("a", 0.375, aboveY)}, frame{personAt("a", 0.625, belowY)})

	// Assert
	events := repo.eventsOfType("line_crossed")
	if len(events) != 1 {
		t.Fatalf("got %d line_crossed, want 1", len(events))
	}
	got := *events[0].Position
	if math.Abs(got.X-(0.375+1.0/12)) > 1e-9 || math.Abs(got.Y-0.5) > 1e-9 {
		t.Errorf("position = %v, want (%v, 0.5)", got, 0.375+1.0/12)
	}
}

func TestU1_11_04_LineIsCheckedAtGroundPoint(t *testing.T) {
	tests := []struct {
		name   string
		frames []frame
		want   int
	}{
		// The box centre goes from above the line to below it, but the feet
		// are below it all the time
		{"centre crosses, feet do not", []frame{{personAt("a", 0.5, 30.0/64)}, {personAt("a", 0.5, 34.0/64)}}, 0},
		// The feet cross the line, but the box centre stays above it
		{"feet cross, centre does not", []frame{{above("a")}, {personAt("a", 0.5, 30.0/64)}}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			proc, repo := newLineProcessor(horizontalLine)

			// Act
			handleFrames(t, proc, 0, tt.frames...)

			// Assert
			if got := crossingsOf(repo); len(got) != tt.want {
				t.Errorf("line_crossed = %v, want %d", got, tt.want)
			}
		})
	}
}

func TestTwoLinesCrossedInOneFrameGiveOneEventEach(t *testing.T) {
	// Arrange: line-b lies below line-a
	lineB := domain.Line{LineID: "line-b", Start: domain.Position{X: 0.25, Y: 0.5625}, End: domain.Position{X: 0.75, Y: 0.5625}}
	proc, repo := newLineProcessor(horizontalLine, lineB)

	// Act
	handleFrames(t, proc, 0, frame{above("a")}, frame{below("a")})

	// Assert
	assertCrossings(t, repo, "line-a:a_to_b", "line-b:a_to_b")
}

// switchableLines is a LineSource whose lines the test can change.
type switchableLines struct{ lines []domain.Line }

func (s *switchableLines) Lines(string, string, time.Time) []domain.Line { return s.lines }

func TestRemovedLineIsForgottenWithoutEvent(t *testing.T) {
	// Arrange
	proc, repo := newTestProcessor()
	source := &switchableLines{lines: []domain.Line{horizontalLine}}
	proc.SetLineSource(source)
	handleFrames(t, proc, 0, frame{above("a")})

	// Act: the line is removed while the person crosses its place, and
	// added again
	source.lines = nil
	handleFrames(t, proc, 1, frame{below("a")})
	source.lines = []domain.Line{horizontalLine}
	handleFrames(t, proc, 2, frame{below("a")})

	// Assert
	assertCrossings(t, repo)
}

func TestRedrawnLineStartsOverWithoutEvent(t *testing.T) {
	// Arrange: the person stands above line-a
	proc, repo := newTestProcessor()
	source := &switchableLines{lines: []domain.Line{horizontalLine}}
	proc.SetLineSource(source)
	handleFrames(t, proc, 0, frame{above("a")})

	// Act: line-a is redrawn above the person, who takes a step towards
	// where it was without reaching it
	redrawn := horizontalLine
	redrawn.Start.Y, redrawn.End.Y = 0.25, 0.25
	source.lines = []domain.Line{redrawn}
	handleFrames(t, proc, 1, frame{personAt("a", 0.5, 26.0/64)})

	// Assert
	assertCrossings(t, repo)

	// Act: the person walks up across the redrawn line
	handleFrames(t, proc, 2, frame{personAt("a", 0.5, 0.125)})

	// Assert
	assertCrossings(t, repo, "line-a:b_to_a")
}

func TestNaNGroundPointKeepsLineSide(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)
	nan := below("a")
	nan.BoundingBoxBottom = float32(math.NaN())

	// Act: a frame without a usable position does not cross the line
	handleFrames(t, proc, 0, frame{above("a")}, frame{nan}, frame{above("a")}, frame{below("a")})

	// Assert
	assertCrossings(t, repo, "line-a:a_to_b")
}

func TestSideOf(t *testing.T) {
	point := domain.Position{X: 0.5, Y: 0.25}
	tests := []struct {
		name         string
		line         domain.Line
		point        domain.Position
		wantB, onAny bool
	}{
		{"above left-to-right is A", horizontalLine, point, false, true},
		{"below left-to-right is B", horizontalLine, domain.Position{X: 0.5, Y: 0.75}, true, true},
		{"on the line", horizontalLine, domain.Position{X: 0.5, Y: 0.5}, false, false},
		{"on the extension", horizontalLine, domain.Position{X: 0.9, Y: 0.5}, false, false},
		{"just above, within the margin", horizontalLine, domain.Position{X: 0.5, Y: 0.495}, false, false},
		{"just below, within the margin", horizontalLine, domain.Position{X: 0.5, Y: 0.505}, false, false},
		{"above, past the margin is A", horizontalLine, domain.Position{X: 0.5, Y: 0.48}, false, true},
		{"below, past the margin is B", horizontalLine, domain.Position{X: 0.5, Y: 0.52}, true, true},
		// The margin is a distance, whatever the line's length
		{"short line, past the margin is B", domain.Line{Start: domain.Position{X: 0.5, Y: 0.5}, End: domain.Position{X: 0.51, Y: 0.5}}, domain.Position{X: 0.505, Y: 0.52}, true, true},
		{"long line, within the margin", domain.Line{Start: domain.Position{X: 0, Y: 0.5}, End: domain.Position{X: 1, Y: 0.5}}, domain.Position{X: 0.5, Y: 0.505}, false, false},
		// Drawn downwards, the left of the vector is the image's right
		{"right of top-to-bottom is A", domain.Line{Start: domain.Position{X: 0.5, Y: 0}, End: domain.Position{X: 0.5, Y: 1}}, domain.Position{X: 0.75, Y: 0.5}, false, true},
		{"line without length", domain.Line{Start: point, End: point}, domain.Position{X: 0, Y: 0}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sideB, onSide := sideOf(tt.line, tt.point)
			if onSide != tt.onAny || (onSide && sideB != tt.wantB) {
				t.Errorf("sideOf = %v, %v, want %v, %v", sideB, onSide, tt.wantB, tt.onAny)
			}
		})
	}
}

// atGround gives a person whose ground point is at (0.5, groundY).
func atGround(trackID string, groundY float64) domain.Detection {
	return personAt(trackID, 0.5, float32(groundY-1.0/16))
}

func TestJitterAroundTheLineIsNotACrossing(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: a person stands on the line, and the bottom of the box jitters
	// a pixel or two (0.004 of the image) to both sides of it
	frames := []frame{{above("a")}}
	for i := 0; i < 10; i++ {
		frames = append(frames, frame{atGround("a", 0.496)}, frame{atGround("a", 0.504)})
	}
	frames = append(frames, frame{above("a")})
	handleFrames(t, proc, 0, frames...)

	// Assert
	assertCrossings(t, repo)
}

func TestCrossingCountsOnceClearOfTheLine(t *testing.T) {
	// Arrange
	proc, repo := newLineProcessor(horizontalLine)

	// Act: the person jitters on the line, then steps 0.02 past it
	handleFrames(t, proc, 0,
		frame{above("a")},
		frame{atGround("a", 0.496)}, frame{atGround("a", 0.504)}, frame{atGround("a", 0.496)},
		frame{atGround("a", 0.52)},
	)

	// Assert: one crossing, when clear of the line
	assertCrossings(t, repo, "line-a:a_to_b")
	if got := repo.eventsOfType("line_crossed")[0].Timestamp; got != frameTime(4) {
		t.Errorf("line_crossed at %s, want when clear of the line, %s", got, frameTime(4))
	}
}
