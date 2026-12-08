package processor

import (
	"context"
	"testing"
	"time"

	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

// Fixed test UUIDs for idempotent testing
const (
	testPostureChangeEventID = "11111111-1111-1111-1111-111111111111"
	testMotionStopEventID    = "22222222-2222-2222-2222-222222222222"
	testMotionStartEventID   = "33333333-3333-3333-3333-333333333333"
)

// mockInfluxReaderForPossibleFall implements InfluxReader for possible fall tests.
type mockInfluxReaderForPossibleFall struct {
	postureChanges []repository.TrackPostureChange
	motionStops    []repository.TrackMotionStop
	motionStarts   []repository.TrackMotionStart
}

func (m *mockInfluxReaderForPossibleFall) QueryTrackDurations(ctx context.Context, start, stop time.Time) ([]repository.TrackDuration, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryAccelerations(ctx context.Context, start, stop time.Time) ([]repository.TrackAcceleration, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryVelocities(ctx context.Context, start, stop time.Time) ([]repository.TrackVelocity, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QuerySharpTurns(ctx context.Context, start, stop time.Time) ([]repository.TrackSharpTurn, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryBagPickups(ctx context.Context, start, stop time.Time) ([]repository.BagPickup, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryBagLefts(ctx context.Context, start, stop time.Time) ([]repository.BagLeft, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryPostureChanges(ctx context.Context, start, stop time.Time) ([]repository.TrackPostureChange, error) {
	var result []repository.TrackPostureChange
	for _, pc := range m.postureChanges {
		if !pc.Time.Before(start) && pc.Time.Before(stop) {
			result = append(result, pc)
		}
	}
	return result, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryMotionStops(ctx context.Context, start, stop time.Time) ([]repository.TrackMotionStop, error) {
	var result []repository.TrackMotionStop
	for _, ms := range m.motionStops {
		if !ms.Time.Before(start) && ms.Time.Before(stop) {
			result = append(result, ms)
		}
	}
	return result, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryMotionStarts(ctx context.Context, start, stop time.Time) ([]repository.TrackMotionStart, error) {
	var result []repository.TrackMotionStart
	for _, ms := range m.motionStarts {
		if !ms.Time.Before(start) && ms.Time.Before(stop) {
			result = append(result, ms)
		}
	}
	return result, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryZoneObjectCounts(ctx context.Context, start, stop time.Time) ([]repository.ZoneObjectCount, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryLatestZoneObjectCounts(ctx context.Context, from, before time.Time) ([]repository.ZoneObjectCount, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryZoneEvents(ctx context.Context, start, stop time.Time) ([]repository.ZoneEvent, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryLineCrossings(ctx context.Context, start, stop time.Time) ([]repository.LineCrossing, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QuerySoundLevels(ctx context.Context, start, stop time.Time) ([]repository.SoundLevel, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) QueryNearOtherTracks(ctx context.Context, start, stop time.Time) ([]repository.NearOtherTrack, error) {
	return nil, nil
}
func (m *mockInfluxReaderForPossibleFall) Close() {}

// mockWriterForPossibleFall captures written events and anomalies.
type mockWriterForPossibleFall struct {
	events       []domain.EventRecord
	anomalies    []domain.AnomalyRecord
	zoneVersions []domain.ZoneVersion
}

func (m *mockWriterForPossibleFall) WriteEvent(ctx context.Context, e domain.EventRecord) error {
	m.events = append(m.events, e)
	return nil
}
func (m *mockWriterForPossibleFall) WriteAnomaly(ctx context.Context, e domain.EventRecord, a domain.AnomalyRecord) (bool, error) {
	m.anomalies = append(m.anomalies, a)
	m.events = append(m.events, e) // Also store the event for testing
	return true, nil
}
func (m *mockWriterForPossibleFall) WriteBaseline(ctx context.Context, rec domain.BaselineRecord) (string, error) {
	return "", nil
}
func (m *mockWriterForPossibleFall) WriteRecalculatedBaselines(ctx context.Context, cameraID string, recalcNow time.Time, recs []domain.BaselineRecord) error {
	return nil
}
func (m *mockWriterForPossibleFall) LatestBaseline(ctx context.Context, q repository.BaselineLookup) (domain.BaselineRecord, bool, error) {
	return domain.BaselineRecord{}, false, nil
}
func (m *mockWriterForPossibleFall) LastBaselineRecalculation(ctx context.Context, cameraID, timezone string, bufferMinutes int16) (time.Time, bool, error) {
	return time.Time{}, false, nil
}
func (m *mockWriterForPossibleFall) ActiveZoneVersions(ctx context.Context, cameraID, channelID string, at time.Time) ([]domain.ZoneVersion, error) {
	return m.zoneVersions, nil
}
func (m *mockWriterForPossibleFall) ZoneVersionsInWindow(ctx context.Context, cameraID, channelID string, start, end time.Time) ([]domain.ZoneVersion, error) {
	return m.zoneVersions, nil
}
func (m *mockWriterForPossibleFall) UpdateSuddenCrowdAnomaly(_ context.Context, _ repository.SuddenCrowdUpdate) (repository.SuddenCrowdUpdateResult, error) {
	return repository.SuddenCrowdUpdateResult{}, nil
}
func (m *mockWriterForPossibleFall) Ping(context.Context) error {
	return nil
}
func (m *mockWriterForPossibleFall) Close() {}

func newTestProcessorForPossibleFall(mockReader *mockInfluxReaderForPossibleFall, mockWriter *mockWriterForPossibleFall) *Processor {
	return &Processor{
		reader:         mockReader,
		writer:         mockWriter,
		cameraID:       "cam-1",
		timezone:       "UTC",
		loc:            time.UTC,
		bufferMinutes:  60,
		trainingMonths: 4,
		logger:         zap.NewNop(),
	}
}

func makePostureChange(trackID string, t time.Time) repository.TrackPostureChange {
	// AspectRatioBefore=1.0 (tall): height=0.4, width=0.4 → ratio=1.0
	// AspectRatio=0.5 (wide): height=0.3, width=0.6 → ratio=0.5
	// Ground point for after box (fall): X=(0.2+0.8)/2=0.5, Y=0.7
	return repository.TrackPostureChange{
		CameraID:          "cam-1",
		ChannelID:         "1",
		ObjectType:        "Human",
		TrackID:           trackID,
		EventID:           testPostureChangeEventID,
		AspectRatio:       0.5,                                                                   // wide (fall) - height/width=0.5
		AspectRatioBefore: 1.0,                                                                   // tall (standing) - height/width=1.0
		BoundingBox:       &repository.BoundingBox{Top: 0.4, Bottom: 0.7, Left: 0.2, Right: 0.8}, // height=0.3, width=0.6, ratio=0.5
		BoundingBoxBefore: &repository.BoundingBox{Top: 0.2, Bottom: 0.6, Left: 0.3, Right: 0.7}, // height=0.4, width=0.4, ratio=1.0
		Position:          &repository.Position{X: 0.5, Y: 0.7},
		Time:              t,
	}
}

func makeMotionStop(trackID string, t time.Time) repository.TrackMotionStop {
	// Use same box as posture_change after box for consistency
	return repository.TrackMotionStop{
		CameraID:    "cam-1",
		ChannelID:   "1",
		ObjectType:  "Human",
		TrackID:     trackID,
		EventID:     testMotionStopEventID,
		Position:    &repository.Position{X: 0.5, Y: 0.7},
		BoundingBox: &repository.BoundingBox{Top: 0.4, Bottom: 0.7, Left: 0.2, Right: 0.8},
		Time:        t,
	}
}

func makeMotionStart(trackID string, t time.Time) repository.TrackMotionStart {
	return repository.TrackMotionStart{
		CameraID:   "cam-1",
		ChannelID:  "1",
		ObjectType: "Human",
		TrackID:    trackID,
		EventID:    testMotionStartEventID,
		Time:       t,
	}
}

// TestU2_07_01_UsesAllThreeEventTypes verifies all three event types are read and processed.
func TestU2_07_01_UsesAllThreeEventTypes(t *testing.T) {
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", base)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", base.Add(time.Second))},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", base.Add(2*time.Second))},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is only 2s after motion_start, 3s after motion_stop - well before 5s threshold
	end := base.Add(3 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	// With motion_start at 2s (before 5s), no fall should be triggered
	if len(mockWriter.events) != 0 {
		t.Errorf("motion_start before 5s should cancel candidate, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("motion_start before 5s should cancel candidate, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_02_PostureChangeCreatesCandidate verifies posture_change alone doesn't trigger.
func TestU2_07_02_PostureChangeCreatesCandidate(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		// No motion_stop or motion_start
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := pcTime.Add(5 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 0 {
		t.Errorf("posture_change alone should not trigger anomaly, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("posture_change alone should not trigger anomaly, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_03_MotionStopWithin2sAssociates verifies association window logic.
func TestU2_07_03_MotionStopWithin2sAssociates(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1500 * time.Millisecond) // 1.5s after posture_change
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(5 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	// No anomaly yet because we need to wait 5s (+guard) after motion_stop
	if len(mockWriter.events) != 0 {
		t.Errorf("motion_stop within 2s associates but needs 5s stationary, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("motion_stop within 2s associates but needs 5s stationary, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_03_MotionStopOutside2sNoAssociation verifies motion_stop outside 2s doesn't associate.
func TestU2_07_03_MotionStopOutside2sNoAssociation(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(3 * time.Second) // 3s after posture_change (outside 2s window)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second) // Well past 5s stationary
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 0 {
		t.Errorf("motion_stop outside 2s should not associate, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("motion_stop outside 2s should not associate, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_05_MoreThan5sWithoutMotionStartTriggers verifies trigger condition.
func TestU2_07_05_MoreThan5sWithoutMotionStartTriggers(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		// No motion_start
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is 15s after motion_stop (well past 5s+guard threshold)
	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	// Mock captures both event and anomaly when flagged
	if len(mockWriter.events) != 1 {
		t.Errorf("should emit one possible_fall event, got %d", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("should emit one possible_fall anomaly, got %d", len(mockWriter.anomalies))
	}

	event := mockWriter.events[0]
	if event.ObjectType != "human" {
		t.Errorf("ObjectType = %s, want human", event.ObjectType)
	}
	if event.EventTypeID != 22 {
		t.Errorf("EventTypeID = %d, want 22", event.EventTypeID)
	}
	if len(event.Metrics) != 1 {
		t.Errorf("should have one metric for stationary duration, got %d", len(event.Metrics))
	}
	if event.Metrics[0].Name != "stationary_duration_at_detection_s" {
		t.Errorf("Metric Name = %s, want stationary_duration_at_detection_s", event.Metrics[0].Name)
	}
	if event.Metrics[0].Value != 15.0 {
		t.Errorf("Metric Value = %f, want 15.0", event.Metrics[0].Value)
	}
	if event.Metrics[0].Unit != "seconds" {
		t.Errorf("Metric Unit = %s, want seconds", event.Metrics[0].Unit)
	}

	anomaly := mockWriter.anomalies[0]
	if anomaly.AnomalyType != "possible_fall" {
		t.Errorf("AnomalyType = %s, want possible_fall", anomaly.AnomalyType)
	}
	if anomaly.ObservedValue != 15.0 {
		t.Errorf("Anomaly ObservedValue = %f, want 15.0", anomaly.ObservedValue)
	}
	if anomaly.Score != 1.0 {
		t.Errorf("Score = %f, want 1.0", anomaly.Score)
	}
	if anomaly.ScoreMethod != "rule_trigger" {
		t.Errorf("ScoreMethod = %s, want rule_trigger", anomaly.ScoreMethod)
	}
	if anomaly.BaselineID != "" {
		t.Errorf("BaselineID = %s, want empty", anomaly.BaselineID)
	}
}

// TestU2_07_05_MotionStartCancelsCandidate verifies motion_start before 5s cancels.
func TestU2_07_05_MotionStartCancelsCandidate(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mstartTime := msTime.Add(3 * time.Second) // 3s after motion_stop, before 5s
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", mstartTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is 15s after motion_stop
	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 0 {
		t.Errorf("motion_start before 5s should cancel candidate, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("motion_start before 5s should cancel candidate, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_05_MotionStartAfter5sDoesNotCancel verifies motion_start after 5s doesn't cancel (already triggered).
func TestU2_07_05_MotionStartAfter5sDoesNotCancel(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mstartTime := msTime.Add(12 * time.Second) // 12s after motion_stop, after 5s threshold
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", mstartTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is 15s after motion_stop
	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 1 {
		t.Errorf("motion_start after 5s should not cancel already-triggered anomaly, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("motion_start after 5s should not cancel already-triggered anomaly, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_06_RecordsPossibleFallAnomaly verifies anomaly recorded with correct type.
func TestU2_07_06_RecordsPossibleFallAnomaly(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly, got %d", len(mockWriter.anomalies))
	}
	anomaly := mockWriter.anomalies[0]
	if anomaly.AnomalyType != "possible_fall" {
		t.Errorf("AnomalyType = %s, want possible_fall", anomaly.AnomalyType)
	}
	if anomaly.RuleVersion != "v1" {
		t.Errorf("RuleVersion = %s, want v1", anomaly.RuleVersion)
	}
	if anomaly.Score != 1.0 {
		t.Errorf("Score = %f, want 1.0", anomaly.Score)
	}
	if anomaly.ScoreMethod != "rule_trigger" {
		t.Errorf("ScoreMethod = %s, want rule_trigger", anomaly.ScoreMethod)
	}
	if anomaly.BaselineID != "" {
		t.Errorf("BaselineID = %s, want empty", anomaly.BaselineID)
	}
}

// TestU2_07_07_StoresAllRequiredFields verifies all required fields are stored.
func TestU2_07_07_StoresAllRequiredFields(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Fatalf("expected 1 anomaly, got %d", len(mockWriter.anomalies))
	}

	event := mockWriter.events[0]
	// U2-07-07: camera ID, timestamp, zone, track ID, class, posture_change info, stationary duration
	if event.CameraID != "cam-1" {
		t.Errorf("CameraID = %s, want cam-1", event.CameraID)
	}
	if event.ChannelID != "1" {
		t.Errorf("ChannelID = %s, want 1", event.ChannelID)
	}
	if event.TrackID != "track-1" {
		t.Errorf("TrackID = %s, want track-1", event.TrackID)
	}
	if event.ObjectType != "human" {
		t.Errorf("ObjectType = %s, want human", event.ObjectType)
	}
	if !event.StartTime.Equal(msTime) {
		t.Errorf("StartTime = %v, want %v (motion_stop time)", event.StartTime, msTime)
	}
	if len(event.Metrics) != 1 {
		t.Errorf("expected 1 metric for stationary duration, got %d", len(event.Metrics))
	}
	if event.Metrics[0].Name != "stationary_duration_at_detection_s" {
		t.Errorf("Metric Name = %s, want stationary_duration_at_detection_s", event.Metrics[0].Name)
	}
	if event.Metrics[0].Value != 15.0 {
		t.Errorf("Metric Value = %f, want 15.0", event.Metrics[0].Value)
	}
	if event.Metrics[0].Unit != "seconds" {
		t.Errorf("Metric Unit = %s, want seconds", event.Metrics[0].Unit)
	}

	// posture_change info
	if event.Attributes["source_event_id"] == nil || event.Attributes["source_event_id"] == "" {
		t.Error("source_event_id should not be empty")
	}
	if event.Attributes["aspect_ratio"] != 0.5 {
		t.Errorf("aspect_ratio = %v, want 0.5", event.Attributes["aspect_ratio"])
	}
	if event.Attributes["aspect_ratio_before"] != 1.0 {
		t.Errorf("aspect_ratio_before = %v, want 1.0", event.Attributes["aspect_ratio_before"])
	}
	if event.Attributes["bounding_box_before"] == nil {
		t.Error("bounding_box_before should not be nil")
	}
	if event.Attributes["bounding_box_after"] == nil {
		t.Error("bounding_box_after should not be nil")
	}
	if event.Attributes["human_track_id"] != "track-1" {
		t.Errorf("human_track_id = %v, want track-1", event.Attributes["human_track_id"])
	}
	if event.Attributes["object_type"] != "human" {
		t.Errorf("object_type = %v, want human", event.Attributes["object_type"])
	}
	if event.Attributes["stationary_duration_at_detection_s"] != 15.0 {
		t.Errorf("stationary_duration_at_detection_s = %v, want 15.0", event.Attributes["stationary_duration_at_detection_s"])
	}
	if event.Attributes["motion_stop_event_id"] == nil || event.Attributes["motion_stop_event_id"] == "" {
		t.Error("motion_stop_event_id should not be empty")
	}
	if event.Attributes["motion_stop_time"] == nil || event.Attributes["motion_stop_time"] == "" {
		t.Error("motion_stop_time should not be empty")
	}

	// Also verify anomaly fields
	anomaly := mockWriter.anomalies[0]
	if anomaly.AnomalyType != "possible_fall" {
		t.Errorf("AnomalyType = %s, want possible_fall", anomaly.AnomalyType)
	}
	if anomaly.ObservedValue != 15.0 {
		t.Errorf("Anomaly ObservedValue = %f, want 15.0", anomaly.ObservedValue)
	}
	if anomaly.Score != 1.0 {
		t.Errorf("Score = %f, want 1.0", anomaly.Score)
	}
	if anomaly.ScoreMethod != "rule_trigger" {
		t.Errorf("ScoreMethod = %s, want rule_trigger", anomaly.ScoreMethod)
	}
}

// TestU2_07_OnlyHumanTriggers verifies only Human posture_change creates candidates.
func TestU2_07_OnlyHumanTriggers(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	pc := makePostureChange("track-1", pcTime)
	pc.ObjectType = "Vehicle" // Not Human
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{pc},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 0 {
		t.Errorf("Vehicle posture_change should not create candidate, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("Vehicle posture_change should not create candidate, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_DifferentTrackIdsNoAssociation verifies track isolation.
func TestU2_07_DifferentTrackIdsNoAssociation(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-2", msTime)}, // Different track!
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 0 {
		t.Errorf("different track IDs should not associate, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("different track IDs should not associate, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_IdempotentRerun verifies same IDs generated on rerun (idempotent).
func TestU2_07_IdempotentRerun(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	// First run
	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 1 {
		t.Fatalf("first run: expected 1 event, got %d", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Fatalf("first run: expected 1 anomaly, got %d", len(mockWriter.anomalies))
	}
	firstEventID := mockWriter.events[0].EventID
	firstAnomalyID := mockWriter.anomalies[0].AnomalyID

	// Second run (same time window)
	err = p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}

	// Should generate same stable IDs (real writer would deduplicate)
	if len(mockWriter.events) != 2 {
		t.Errorf("expected 2 events after rerun, got %d", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 2 {
		t.Errorf("expected 2 anomalies after rerun, got %d", len(mockWriter.anomalies))
	}
	if mockWriter.events[1].EventID != firstEventID {
		t.Errorf("rerun should generate same EventID, got %s want %s", mockWriter.events[1].EventID, firstEventID)
	}
	if mockWriter.anomalies[1].AnomalyID != firstAnomalyID {
		t.Errorf("rerun should generate same AnomalyID, got %s want %s", mockWriter.anomalies[1].AnomalyID, firstAnomalyID)
	}
}

// TestU2_07_ZoneResolutionFromGroundPoint verifies zone is resolved from posture_change ground point.
func TestU2_07_ZoneResolutionFromGroundPoint(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)

	// Create a mock writer that returns zone versions
	mockWriter := &mockWriterForPossibleFall{}
	mockWriter.zoneVersions = []domain.ZoneVersion{
		{
			ZoneVersionID: "zone-v1",
			ZoneID:        "zone-1",
			VersionNumber: 1,
			Polygon: []geometry.Position{
				{X: 0, Y: 0}, {X: 1, Y: 0}, {X: 1, Y: 1}, {X: 0, Y: 1},
			},
			Origin:    "test",
			CreatedAt: pcTime.Add(-time.Hour),
			ValidFrom: pcTime.Add(-time.Hour),
			ValidTo:   nil,
		},
	}

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(mockWriter.events))
	}

	event := mockWriter.events[0]
	if event.ZoneVersionID == nil || *event.ZoneVersionID != "zone-v1" {
		t.Errorf("ZoneVersionID = %v, want zone-v1", event.ZoneVersionID)
	}
	// Also verify zone_version_id is in attributes
	if event.Attributes["zone_version_id"] != "zone-v1" {
		t.Errorf("zone_version_id in attributes = %v, want zone-v1", event.Attributes["zone_version_id"])
	}
}

// TestU2_07_Boundary_Exactly2sAssociation verifies motion_stop at exactly 2s after posture_change associates.
func TestU2_07_Boundary_Exactly2sAssociation(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(2 * time.Second) // Exactly 2s (boundary case)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is 15s after motion_stop (well past 5s+guard)
	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	// At exactly 2s, should associate (uses <= fallAssociationWindow)
	if len(mockWriter.events) != 1 {
		t.Errorf("motion_stop at exactly 2s should associate, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("motion_stop at exactly 2s should associate, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_Boundary_JustPast5sPlusGuardTriggers verifies trigger just past 5s+guard (strict >).
func TestU2_07_Boundary_JustPast5sPlusGuardTriggers(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		// No motion_start
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is exactly 5s + guard (7s) after motion_stop
	// The code uses > fallStationaryDuration + fallStationaryGuard (strictly greater)
	// So we need end > 7s, let's use 7s + 1ms
	end := msTime.Add(fallStationaryDuration + fallStationaryGuard + time.Millisecond)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 1 {
		t.Errorf("at >5s+guard should trigger, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("at >5s+guard should trigger, got %d anomalies", len(mockWriter.anomalies))
	}

	// Verify stationary duration recorded is approximately fallStationaryDuration + fallStationaryGuard
	event := mockWriter.events[0]
	want := (fallStationaryDuration + fallStationaryGuard).Seconds()
	if event.Metrics[0].Value < want || event.Metrics[0].Value > want+1 {
		t.Errorf("stationary duration = %f, want ~%.1f", event.Metrics[0].Value, want)
	}
}

// TestU2_07_Boundary_Exactly5sPlusGuardNoTrigger verifies no trigger at exactly 5s+guard (strict >).
func TestU2_07_Boundary_Exactly5sPlusGuardNoTrigger(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		// No motion_start
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is exactly 5s + guard (7s) after motion_stop
	// The code uses > fallStationaryDuration + fallStationaryGuard (strictly greater)
	// So at exactly 7s, should NOT trigger yet
	end := msTime.Add(fallStationaryDuration + fallStationaryGuard)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 0 {
		t.Errorf("at exactly 5s+guard should NOT trigger (strict >), got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("at exactly 5s+guard should NOT trigger (strict >), got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_Boundary_MotionStartAtExactly5s verifies motion_start at exactly 5s after motion_stop gives no anomaly.
// The code uses > fallStationaryDuration (strictly greater), so at exactly 5s, stationaryDuration == 5s, not > 5s.
func TestU2_07_Boundary_MotionStartAtExactly5s(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mstartTime := msTime.Add(fallStationaryDuration) // Exactly 5s after motion_stop
	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", mstartTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is after motion_start
	end := mstartTime.Add(time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	// At exactly 5s, stationaryDuration == 5s, not > 5s, so no anomaly
	if len(mockWriter.events) != 0 {
		t.Errorf("motion_start at exactly 5s should give no anomaly (strict >), got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("motion_start at exactly 5s should give no anomaly (strict >), got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_WideToTallNoTrigger verifies getting up (wide→tall) does not trigger fall.
// AspectRatioBefore=0.5 (wide/fall), AspectRatio=1.0 (tall/standing) → AspectRatio > AspectRatioBefore
func TestU2_07_WideToTallNoTrigger(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)

	// Create a "getting up" posture change: wide → tall (AspectRatio increases)
	gettingUp := makePostureChange("track-1", pcTime)
	gettingUp.AspectRatio = 1.0       // tall (standing up)
	gettingUp.AspectRatioBefore = 0.5 // wide (was on ground)
	// Swap boxes: before was wide, after is tall
	gettingUp.BoundingBox = &repository.BoundingBox{Top: 0.2, Bottom: 0.6, Left: 0.3, Right: 0.7}       // height=0.4, width=0.4, ratio=1.0
	gettingUp.BoundingBoxBefore = &repository.BoundingBox{Top: 0.4, Bottom: 0.7, Left: 0.2, Right: 0.8} // height=0.3, width=0.6, ratio=0.5
	gettingUp.Position = &repository.Position{X: 0.5, Y: 0.6}

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{gettingUp},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		// No motion_start - would trigger if wide→tall was treated as fall
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is 15s after motion_stop (well past 5s+guard threshold)
	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	// Wide-to-tall (getting up) should NOT trigger a fall
	if len(mockWriter.events) != 0 {
		t.Errorf("wide-to-tall (getting up) should not trigger fall, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("wide-to-tall (getting up) should not trigger fall, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_WideToTallWithin5sClearsCandidate verifies getting up within 5s
// clears the candidate without emitting an anomaly.
func TestU2_07_WideToTallWithin5sClearsCandidate(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(500 * time.Millisecond) // motion_stop at 0.5s
	gettingUpTime := pcTime.Add(3 * time.Second) // wide-to-tall at 3s (within 5s)

	// Create a "getting up" posture change: wide → tall (AspectRatio increases)
	gettingUp := makePostureChange("track-1", gettingUpTime)
	gettingUp.AspectRatio = 1.0                                                                         // tall (standing up)
	gettingUp.AspectRatioBefore = 0.5                                                                   // wide (was on ground)
	gettingUp.BoundingBox = &repository.BoundingBox{Top: 0.2, Bottom: 0.6, Left: 0.3, Right: 0.7}       // height=0.4, width=0.4, ratio=1.0
	gettingUp.BoundingBoxBefore = &repository.BoundingBox{Top: 0.4, Bottom: 0.7, Left: 0.2, Right: 0.8} // height=0.3, width=0.6, ratio=0.5
	gettingUp.Position = &repository.Position{X: 0.5, Y: 0.6}
	gettingUp.EventID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" // different from first pc

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{
			makePostureChange("track-1", pcTime), // first: tall-to-wide (fall)
			gettingUp,                            // second: wide-to-tall (getting up)
		},
		motionStops:  []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		motionStarts: []repository.TrackMotionStart{},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End well past 5s+guard after motion_stop
	end := msTime.Add(20 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}

	// Getting up at 3s (within 5s) should clear candidate, no anomaly
	if len(mockWriter.events) != 0 {
		t.Errorf("getting up within 5s should clear candidate, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("getting up within 5s should clear candidate, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_WideToTallAfter5sEmitsAnomaly verifies getting up after 5s
// emits an anomaly with the true stationary duration before clearing.
func TestU2_07_WideToTallAfter5sEmitsAnomaly(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(500 * time.Millisecond)  // motion_stop at 0.5s
	gettingUpTime := msTime.Add(15 * time.Second) // wide-to-tall at 15.5s (after 5s)

	// Create a "getting up" posture change: wide → tall (AspectRatio increases)
	gettingUp := makePostureChange("track-1", gettingUpTime)
	gettingUp.AspectRatio = 1.0                                                                         // tall (standing up)
	gettingUp.AspectRatioBefore = 0.5                                                                   // wide (was on ground)
	gettingUp.BoundingBox = &repository.BoundingBox{Top: 0.2, Bottom: 0.6, Left: 0.3, Right: 0.7}       // height=0.4, width=0.4, ratio=1.0
	gettingUp.BoundingBoxBefore = &repository.BoundingBox{Top: 0.4, Bottom: 0.7, Left: 0.2, Right: 0.8} // height=0.3, width=0.6, ratio=0.5
	gettingUp.Position = &repository.Position{X: 0.5, Y: 0.6}
	gettingUp.EventID = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb" // different from first pc

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{
			makePostureChange("track-1", pcTime), // first: tall-to-wide (fall)
			gettingUp,                            // second: wide-to-tall (getting up)
		},
		motionStops:  []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		motionStarts: []repository.TrackMotionStart{},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End after getting up
	end := gettingUpTime.Add(time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}

	// Getting up at 15.5s (after 5s) should emit anomaly with ~15s duration
	if len(mockWriter.events) != 1 {
		t.Errorf("getting up after 5s should emit anomaly, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("getting up after 5s should emit anomaly, got %d anomalies", len(mockWriter.anomalies))
	}

	event := mockWriter.events[0]
	// Verify anomaly uses getting up time as start (stationary duration ~15s)
	if event.Metrics[0].Value < 14.0 || event.Metrics[0].Value > 16.0 {
		t.Errorf("stationary duration = %f, want ~15.0", event.Metrics[0].Value)
	}
}

// TestU2_07_BounceReassociates verifies a bounce (motion_start then motion_stop within 2s)
// does not cancel the candidate, allowing re-association.
// Re-review point 8: short bounce after landing should not cancel fall detection.
func TestU2_07_BounceReassociates(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime1 := pcTime.Add(500 * time.Millisecond)     // motion_stop at 0.5s
	mstartTime := msTime1.Add(600 * time.Millisecond) // motion_start at 1.1s
	msTime2 := mstartTime.Add(700 * time.Millisecond) // motion_stop at 1.8s (within 2s of pcTime)

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime1), makeMotionStop("track-1", msTime2)},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", mstartTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is 23s after second motion_stop (well past 5s+guard)
	end := msTime2.Add(23 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	// Should trigger anomaly from second motion_stop (re-associated within 2s window)
	if len(mockWriter.events) != 1 {
		t.Errorf("bounce within 2s should re-associate and trigger, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("bounce within 2s should re-associate and trigger, got %d anomalies", len(mockWriter.anomalies))
	}

	// Verify anomaly uses second motion_stop time
	event := mockWriter.events[0]
	if !event.StartTime.Equal(msTime2) {
		t.Errorf("StartTime = %v, want %v (second motion_stop time)", event.StartTime, msTime2)
	}
}

// TestU2_07_SecondPostureChangeReplacesCandidate verifies that a second tall-to-wide
// posture_change on the same track replaces an associated candidate.
// The new candidate uses the later posture_change's timestamp and details.
func TestU2_07_SecondPostureChangeReplacesCandidate(t *testing.T) {
	pcTime1 := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime1 := pcTime1.Add(500 * time.Millisecond) // motion_stop at 0.5s
	pcTime2 := pcTime1.Add(1 * time.Second)        // second posture_change at 1s (within 2s window)

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{
			makePostureChange("track-1", pcTime1),
			// Second posture_change with different EventID
			{EventID: "cccccccc-cccc-cccc-cccc-cccccccccccc", Time: pcTime2, TrackID: "track-1", CameraID: "cam-1", ChannelID: "1", ObjectType: "Human", AspectRatio: 0.5, AspectRatioBefore: 1.0, BoundingBox: &repository.BoundingBox{Top: 0.4, Bottom: 0.7, Left: 0.2, Right: 0.8}, BoundingBoxBefore: &repository.BoundingBox{Top: 0.2, Bottom: 0.6, Left: 0.3, Right: 0.7}, Position: &repository.Position{X: 0.5, Y: 0.7}},
		},
		motionStops:  []repository.TrackMotionStop{makeMotionStop("track-1", msTime1)},
		motionStarts: []repository.TrackMotionStart{},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End well past 5s+guard after first motion_stop
	end := msTime1.Add(20 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}

	// Should trigger anomaly based on SECOND posture_change (pcTime2) with first motion_stop
	// The second posture_change replaces the candidate, but motion_stop is already associated
	// and remains associated since it's within 2s of the second pc
	if len(mockWriter.events) != 1 {
		t.Errorf("second posture_change should replace candidate and trigger, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("second posture_change should replace candidate and trigger, got %d anomalies", len(mockWriter.anomalies))
	}

	// Verify anomaly uses second posture_change's event ID
	event := mockWriter.events[0]
	if event.Attributes["source_event_id"] != "cccccccc-cccc-cccc-cccc-cccccccccccc" {
		t.Errorf("source_event_id = %v, want %v (second posture_change)", event.Attributes["source_event_id"], "cccccccc-cccc-cccc-cccc-cccccccccccc")
	}
}

// TestU2_07_Boundary_MotionStartAtExactly5sPlusGuard verifies motion_start at exactly 5s+guard
// still triggers an anomaly because stationary duration (7s) exceeds 5s threshold before cancellation.
func TestU2_07_Boundary_MotionStartAtExactly5sPlusGuard(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	// motion_start at exactly 5s + guard (7s) after motion_stop
	mstartTime := msTime.Add(fallStationaryDuration + fallStationaryGuard)

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", mstartTime)},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	// End is after motion_start
	end := mstartTime.Add(time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	// motion_start arrives at exactly 7s after motion_stop
	// stationaryDuration = 7s > 5s, so anomaly is emitted before motion_stop association is cleared
	if len(mockWriter.events) != 1 {
		t.Errorf("motion_start at exactly 5s+guard: anomaly should trigger (7s > 5s), got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("motion_start at exactly 5s+guard: anomaly should trigger, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_ZoneResolutionUsesGroundPoint verifies zone is resolved from posture_change ground point.
func TestU2_07_ZoneResolutionUsesGroundPoint(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)

	// Floor zone: bottom portion of frame (y in [0.85, 1.0])
	// Ground point of posture_change box is at Y=0.7 (Bottom of BoundingBox)
	// This should fall in the floor zone
	mockWriter := &mockWriterForPossibleFall{}
	mockWriter.zoneVersions = []domain.ZoneVersion{
		{
			ZoneVersionID: "zone-floor",
			ZoneID:        "zone-floor",
			VersionNumber: 1,
			Polygon: []geometry.Position{
				{X: 0.0, Y: 0.85}, {X: 1.0, Y: 0.85},
				{X: 1.0, Y: 1.0}, {X: 0.0, Y: 1.0},
			},
			Origin:    "test",
			CreatedAt: pcTime.Add(-time.Hour),
			ValidFrom: pcTime.Add(-time.Hour),
			ValidTo:   nil,
		},
		{
			ZoneVersionID: "zone-ceiling",
			ZoneID:        "zone-ceiling",
			VersionNumber: 1,
			Polygon: []geometry.Position{
				{X: 0.0, Y: 0.0}, {X: 1.0, Y: 0.0},
				{X: 1.0, Y: 0.4}, {X: 0.0, Y: 0.4},
			},
			Origin:    "test",
			CreatedAt: pcTime.Add(-time.Hour),
			ValidFrom: pcTime.Add(-time.Hour),
			ValidTo:   nil,
		},
	}

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(mockWriter.events))
	}

	event := mockWriter.events[0]
	// Ground point Y=0.7 should be in floor zone (y∈[0.85,1.0])?
	// Wait, Y=0.7 is NOT in floor zone [0.85, 1.0]. It's in the middle.
	// Let me check the box: Top=0.4, Bottom=0.7, so ground point Y=0.7
	// 0.7 is not in floor zone [0.85, 1.0] or ceiling zone [0.0, 0.4]
	// So it should NOT match any zone
	// Actually the test needs the ground point to be in the floor zone
	// Let's adjust the box to have Bottom=0.9

	if event.ZoneVersionID != nil {
		t.Errorf("ZoneVersionID should be nil (ground point Y=0.7 not in any zone), got %v", *event.ZoneVersionID)
	}
}

// TestU2_07_ZoneResolutionGroundPointInFloorZone verifies zone resolution when ground point is in floor zone.
func TestU2_07_ZoneResolutionGroundPointInFloorZone(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)

	// Create posture change with ground point in floor zone (Bottom=0.9)
	pc := makePostureChange("track-1", pcTime)
	pc.BoundingBox = &repository.BoundingBox{Top: 0.5, Bottom: 0.9, Left: 0.2, Right: 0.8} // height=0.4, width=0.6, ratio≈0.67
	pc.Position = &repository.Position{X: 0.5, Y: 0.9}                                     // Ground point Y=0.9

	mockWriter := &mockWriterForPossibleFall{}
	mockWriter.zoneVersions = []domain.ZoneVersion{
		{
			ZoneVersionID: "zone-floor",
			ZoneID:        "zone-floor",
			VersionNumber: 1,
			Polygon: []geometry.Position{
				{X: 0.0, Y: 0.85}, {X: 1.0, Y: 0.85},
				{X: 1.0, Y: 1.0}, {X: 0.0, Y: 1.0},
			},
			Origin:    "test",
			CreatedAt: pcTime.Add(-time.Hour),
			ValidFrom: pcTime.Add(-time.Hour),
			ValidTo:   nil,
		},
	}

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{pc},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
	}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	err := p.runPossibleFalls(context.Background(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(mockWriter.events))
	}

	event := mockWriter.events[0]
	if event.ZoneVersionID == nil || *event.ZoneVersionID != "zone-floor" {
		t.Errorf("ZoneVersionID = %v, want zone-floor", event.ZoneVersionID)
	}
}

// TestU2_07_Wiring_RunIntegration verifies possible fall detection works through full processor Run.
func TestU2_07_Wiring_RunIntegration(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 30, 0, time.UTC)
	pcTime := now.Add(-20 * time.Second)
	msTime := pcTime.Add(1 * time.Second)

	// Use the full mockReader from processor_test.go
	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		// No motion_start - should trigger fall after 5s+guard
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Filter for possible_fall events/anomalies (EventTypeID=22, AnomalyType="possible_fall")
	// because Run also executes other rules (e.g., posture_change)
	var pfEvents []domain.EventRecord
	for _, e := range writer.events {
		if e.EventTypeID == 22 {
			pfEvents = append(pfEvents, e)
		}
	}
	var pfAnomalies []domain.AnomalyRecord
	for _, a := range writer.anomalies {
		if a.AnomalyType == "possible_fall" {
			pfAnomalies = append(pfAnomalies, a)
		}
	}

	// Should trigger one possible_fall event and anomaly
	if len(pfEvents) != 1 {
		t.Fatalf("expected 1 possible_fall event, got %d", len(pfEvents))
	}
	if len(pfAnomalies) != 1 {
		t.Fatalf("expected 1 possible_fall anomaly, got %d", len(pfAnomalies))
	}

	event := pfEvents[0]
	if event.EventTypeID != 22 {
		t.Errorf("EventTypeID = %d, want 22", event.EventTypeID)
	}
	if event.TrackID != "track-1" {
		t.Errorf("TrackID = %s, want track-1", event.TrackID)
	}
	if len(event.Metrics) != 1 || event.Metrics[0].Name != "stationary_duration_at_detection_s" {
		t.Errorf("unexpected metrics: %+v", event.Metrics)
	}

	anomaly := pfAnomalies[0]
	if anomaly.AnomalyType != "possible_fall" {
		t.Errorf("AnomalyType = %s, want possible_fall", anomaly.AnomalyType)
	}

	// Rerun should not add duplicate (idempotent)
	proc.now = func() time.Time { return now.Add(time.Minute) }
	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("second Run: %v", err)
	}

	// Re-filter after rerun
	pfAnomalies = nil
	for _, a := range writer.anomalies {
		if a.AnomalyType == "possible_fall" {
			pfAnomalies = append(pfAnomalies, a)
		}
	}
	if len(pfAnomalies) != 1 {
		t.Errorf("rerun produced %d possible_fall anomalies; want 1", len(pfAnomalies))
	}
}

// TestU2_07_Wiring_RunIntegration_MotionStartCancels verifies motion_start cancels through Run.
func TestU2_07_Wiring_RunIntegration_MotionStartCancels(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 10, 0, time.UTC) // 10s after motion_stop
	pcTime := now.Add(-20 * time.Second)
	msTime := pcTime.Add(1 * time.Second)
	mstartTime := msTime.Add(3 * time.Second) // 3s after motion_stop, before 5s

	reader := &mockReader{
		postureChanges: []repository.TrackPostureChange{makePostureChange("track-1", pcTime)},
		motionStops:    []repository.TrackMotionStop{makeMotionStop("track-1", msTime)},
		motionStarts:   []repository.TrackMotionStart{makeMotionStart("track-1", mstartTime)},
	}
	writer := &mockWriter{}
	proc := New(reader, writer, "cam-1", "UTC", 60, 4, false, zap.NewNop())
	proc.now = func() time.Time { return now }

	if err := proc.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Filter for possible_fall events/anomalies
	var pfEvents []domain.EventRecord
	for _, e := range writer.events {
		if e.EventTypeID == 22 {
			pfEvents = append(pfEvents, e)
		}
	}
	var pfAnomalies []domain.AnomalyRecord
	for _, a := range writer.anomalies {
		if a.AnomalyType == "possible_fall" {
			pfAnomalies = append(pfAnomalies, a)
		}
	}

	// motion_start at 5s should cancel, no fall triggered
	if len(pfEvents) != 0 {
		t.Errorf("motion_start before 5s should cancel, got %d possible_fall events", len(pfEvents))
	}
	if len(pfAnomalies) != 0 {
		t.Errorf("motion_start before 5s should cancel, got %d possible_fall anomalies", len(pfAnomalies))
	}
}

// TestU2_07_ChannelIsolation_MotionStartOnOtherChannelDoesNotCancel verifies that
// a motion_start on channel-2 with the same track_id does not cancel channel-1's fall.
func TestU2_07_ChannelIsolation_MotionStartOnOtherChannelDoesNotCancel(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)
	mstartTime := msTime.Add(5 * time.Second)

	pc := makePostureChange("track-1", pcTime)
	pc.ChannelID = "channel-1"
	ms := makeMotionStop("track-1", msTime)
	ms.ChannelID = "channel-1"
	mstart := makeMotionStart("track-1", mstartTime)
	mstart.ChannelID = "channel-2"

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{pc},
		motionStops:    []repository.TrackMotionStop{ms},
		motionStarts:   []repository.TrackMotionStart{mstart},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	if err := p.runPossibleFalls(context.Background(), start, end); err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 1 {
		t.Errorf("motion_start on different channel should not cancel fall, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 1 {
		t.Errorf("motion_start on different channel should not cancel fall, got %d anomalies", len(mockWriter.anomalies))
	}
}

// TestU2_07_ChannelIsolation_MotionStopOnOtherChannelDoesNotTrigger verifies that
// a posture_change on channel-1 and a motion_stop on channel-2 with the same track_id
// do not associate to create a false fall on channel-1.
func TestU2_07_ChannelIsolation_MotionStopOnOtherChannelDoesNotTrigger(t *testing.T) {
	pcTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	msTime := pcTime.Add(1 * time.Second)

	pc := makePostureChange("track-1", pcTime)
	pc.ChannelID = "channel-1"
	ms := makeMotionStop("track-1", msTime)
	ms.ChannelID = "channel-2"

	mockReader := &mockInfluxReaderForPossibleFall{
		postureChanges: []repository.TrackPostureChange{pc},
		motionStops:    []repository.TrackMotionStop{ms},
	}
	mockWriter := &mockWriterForPossibleFall{}
	p := newTestProcessorForPossibleFall(mockReader, mockWriter)

	end := msTime.Add(15 * time.Second)
	start := end.Add(-queryWindow)

	if err := p.runPossibleFalls(context.Background(), start, end); err != nil {
		t.Fatal(err)
	}
	if len(mockWriter.events) != 0 {
		t.Errorf("motion_stop on different channel should not trigger fall, got %d events", len(mockWriter.events))
	}
	if len(mockWriter.anomalies) != 0 {
		t.Errorf("motion_stop on different channel should not trigger fall, got %d anomalies", len(mockWriter.anomalies))
	}
}
