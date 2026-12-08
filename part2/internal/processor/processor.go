// Package processor implements the statistical baseline computation and anomaly detection for Part 2.
package processor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
)

const (
	// queryWindow is the default lookback of a processing cycle: each cycle
	// evaluates the events whose timestamps lie within this long before now
	// (EVENT_LOOKBACK). An event that reaches InfluxDB later than that is
	// never evaluated.
	queryWindow = 1 * time.Hour

	// lateDataWindow is how far before the event lookback a cycle looks for
	// cameras with data, so that a camera with data only there, whose clock is
	// behind or whose data is late, is warned about even if it never had data
	// within the lookback, also after a restart.
	lateDataWindow = 24 * time.Hour
	// lateDataCheckInterval and lateDataReadTimeout bound the read of the
	// cameras with data before the lookback: it only serves the warning, so it
	// runs at most once a minute and gives up after 2 s instead of the
	// client's 20 s.
	lateDataCheckInterval = time.Minute
	lateDataReadTimeout   = 2 * time.Second

	// postgresPingTimeout bounds the PostgreSQL check of a cycle without a
	// camera to process, so an unreachable database fails the cycle quickly.
	postgresPingTimeout = 2 * time.Second

	// DefaultBaselineRecalcInterval is the fixed 14-day schedule between statistical baseline recalculations.
	// Requirement: U2-14-20
	DefaultBaselineRecalcInterval = 14 * 24 * time.Hour

	// ViewChangeRelearnInterval is how often a camera's baselines are learned
	// again while its data since its latest zoom covers less than the
	// recalculation interval, so they grow from the new view's first hours
	// to a full window instead of staying as first learned.
	// Requirement: U1-21-09
	ViewChangeRelearnInterval = 24 * time.Hour

	// baselineAttemptInterval is the least time between two attempts to
	// recalculate a camera's baselines. An attempt that fails or finds no
	// history leaves the recalculation due, and each attempt reads the whole
	// training window, so it must not run again in every cycle. A new zoom does
	// not wait (mayAttemptRecalculation).
	baselineAttemptInterval = 10 * time.Second
)

// Processor reads from InfluxDB, computes baselines, and writes results to PostgreSQL.
type Processor struct {
	reader         repository.InfluxReader
	writer         repository.PostgresWriter
	cameraID       string
	timezone       string
	loc            *time.Location
	bufferMinutes  int16
	trainingMonths int
	recalcInterval time.Duration
	demoStubs      bool
	handover       handoverMatching
	tailgating     tailgatingMatching
	rules          []Rule
	now            func() time.Time
	logger         *zap.Logger
	// eventLookback is how far before a cycle's time it evaluates events
	// (EVENT_LOOKBACK); zero means queryWindow.
	eventLookback time.Duration
	// camerasWithData are the cameras that had data in the previous cycle,
	// and warnedCameras those warned about as having none within the lookback
	// since their data was last there, so each is warned about once.
	camerasWithData map[string]bool
	warnedCameras   map[string]bool
	// lateDataReadAt is when the cameras with data before the lookback were
	// last read, and lateDataReadFailed says that read failed, so a failure
	// is logged once until a read works again.
	lateDataReadAt     time.Time
	lateDataReadFailed bool
	processingReceipts bool
	// includeUntagged says that cameraID owns the untagged data, so it is
	// processed every cycle, even without data of its own.
	includeUntagged bool
	// recalcAttempts is each camera's latest baseline recalculation attempt.
	// Every forCamera copy shares it; cycles never overlap, so it needs no lock.
	recalcAttempts map[string]recalcAttempt
}

// New creates a Processor with timezone and buffer configuration that
// evaluates DefaultRules.
func New(reader repository.InfluxReader, writer repository.PostgresWriter, cameraID, tz string, bufferMinutes int16, trainingMonths int, demoStubs bool, logger *zap.Logger) *Processor {
	if cameraID == "" {
		cameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if tz == "" {
		tz = "Europe/Stockholm"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
		tz = "UTC"
	}
	if bufferMinutes <= 0 {
		bufferMinutes = 60
	}
	if trainingMonths < 1 || trainingMonths > 4 {
		trainingMonths = 4
	}
	return &Processor{
		reader:          reader,
		writer:          writer,
		cameraID:        cameraID,
		timezone:        tz,
		loc:             loc,
		bufferMinutes:   bufferMinutes,
		trainingMonths:  trainingMonths,
		recalcInterval:  DefaultBaselineRecalcInterval,
		recalcAttempts:  make(map[string]recalcAttempt),
		demoStubs:       demoStubs,
		handover:        defaultHandoverMatching,
		tailgating:      defaultTailgatingMatching,
		rules:           DefaultRules(),
		now:             time.Now,
		logger:          logger,
		includeUntagged: true,
	}
}

// SetUntaggedObservations says whether cameraID owns the data without a
// camera_id tag (INCLUDE_UNTAGGED_OBSERVATIONS). Without it, cameraID is
// processed only in cycles where it has data of its own.
func (p *Processor) SetUntaggedObservations(include bool) {
	p.includeUntagged = include
}

// Match local clock intervals around historical days of the target weekday.
// Adjacent days contribute when the buffer crosses midnight. End is exclusive.
// Requirement: U2-14-07
func (p *Processor) historicalContext(t time.Time, weekday, slot int16) bool {
	local := t.In(p.loc)
	minute := local.Hour()*60 + local.Minute()
	for _, dayOffset := range []int{-1, 0, 1} {
		anchor := local.AddDate(0, 0, dayOffset)
		relativeMinute := minute - dayOffset*24*60
		if ISOWeekday(anchor) == weekday &&
			relativeMinute >= int(slot)*30-int(p.bufferMinutes) &&
			relativeMinute < int(slot)*30+30+int(p.bufferMinutes) {
			return true
		}
	}
	return false
}

// baselineContexts lists the (weekday, time slot) contexts whose historical window, the slot
// plus the buffer on both sides, contains t. One observation trains every such baseline.
// Requirement: U2-14-06, U2-14-07, U2-14-08
func (p *Processor) baselineContexts(t time.Time) [][2]int16 {
	slotRadius := int((p.bufferMinutes+29)/30) + 1
	local := t.In(p.loc)
	obsSlot := int(TimeSlot(local))
	seen := make(map[[2]int16]struct{}, 8)
	var contexts [][2]int16
	for _, dayOffset := range []int{-1, 0, 1} {
		anchor := local.AddDate(0, 0, dayOffset)
		w := ISOWeekday(anchor)
		for ds := -slotRadius; ds <= slotRadius; ds++ {
			s := obsSlot - dayOffset*48 + ds
			if s < 0 || s >= 48 {
				continue
			}
			pair := [2]int16{w, int16(s)}
			if _, exists := seen[pair]; exists {
				continue
			}
			if p.historicalContext(t, w, int16(s)) {
				seen[pair] = struct{}{}
				contexts = append(contexts, pair)
			}
		}
	}
	return contexts
}

// dwellEventTypeID is exempt from the type suffix so ids written before
// rules were separated by event type stay valid.
const dwellEventTypeID int16 = 1

// postureChangeEventTypeID is the posture_change row seeded in migration 000025.
const postureChangeEventTypeID int16 = 17

// possibleFallEventTypeID is the possible_fall row seeded in migration 000028.
const possibleFallEventTypeID int16 = 22

// StableEventID is a deterministic UUID v5 over the observation identity
// and event type, so reruns deduplicate on conflict.
func StableEventID(cameraID, channelID, trackID string, obsTime time.Time, eventTypeID int16) string {
	raw := fmt.Sprintf("%s:%s:%s:%d", cameraID, channelID, trackID, obsTime.UTC().UnixNano())
	if eventTypeID != dwellEventTypeID {
		raw = fmt.Sprintf("%s:%d", raw, eventTypeID)
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(raw)).String()
}

func normalizedClass(class string) string {
	class = strings.ToLower(strings.TrimSpace(class))
	if class == "" {
		return "unknown"
	}
	return class
}

// StableAnomalyID identifies one operational alarm per observation, category and rule.
// Baseline versions are evidence, not identity: rebuilding them must not create another alarm.
func StableAnomalyID(eventID, anomalyType, ruleVersion string) string {
	raw := fmt.Sprintf("%s:%s:%s", eventID, anomalyType, ruleVersion)
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(raw)).String()
}

// TimeSlot divides each 24-hour day into 48 distinct 30-minute intervals (0..47).
// Requirement: U2-14-06
func TimeSlot(t time.Time) int16 {
	minutes := t.Hour()*60 + t.Minute()
	slot := int16(minutes / 30)
	if slot < 0 {
		return 0
	}
	if slot > 47 {
		return 47
	}
	return slot
}

// ISOWeekday returns the ISO 8601 day of week: Monday = 1 ... Sunday = 7.
// Requirement: U2-14-08
func ISOWeekday(t time.Time) int16 {
	w := t.Weekday()
	if w == time.Sunday {
		return 7
	}
	return int16(w)
}

// Run performs one processing cycle for every camera with data in the latest
// batch (the last EVENT_LOOKBACK), plus CAMERA_ID when it owns the untagged data. InfluxDB is
// read once per query window for all cameras; a failed read stops the cycle.
// Each camera then runs on its own rows: one camera's failure is logged and
// returned, but does not stop the other cameras. A cycle without cameras
// checks PostgreSQL instead, so that it fails while PostgreSQL is down.
// Requirement: U2-14-16, U2-14-17, U2-14-18, U2-14-19, U2-14-20
func (p *Processor) Run(ctx context.Context) error {
	p.logger.Info("processor run started")

	cycleID := uuid.NewString()
	end := p.now().UTC()
	observationStart := end.Add(-p.lookback())

	cycle := newCycleReader(p.reader, p.cameraID, p.includeUntagged)
	cameras, err := cycle.cameras(ctx, observationStart, end)
	if err != nil {
		return err
	}
	withData, err := cycle.camerasWithData(ctx, observationStart, end)
	if err != nil {
		return err
	}
	var errs []error
	for _, camera := range cameras {
		if err := p.forCamera(camera, cycle).runCamera(ctx, end, cycleID); err != nil {
			p.logger.Error("processing camera failed", zap.String("camera_id", camera), zap.Error(err))
			errs = append(errs, fmt.Errorf("camera %s: %w", camera, err))
		}
	}
	// Every camera reads PostgreSQL. Without one, the cycle checks it, so
	// that /ready does not report success through a PostgreSQL outage.
	if len(cameras) == 0 {
		if err := p.pingPostgres(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	// After the cameras, so its read never holds up their detection.
	p.warnCamerasWithoutData(ctx, observationStart, withData)
	return errors.Join(errs...)
}

// pingPostgres checks PostgreSQL within postgresPingTimeout.
func (p *Processor) pingPostgres(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, postgresPingTimeout)
	defer cancel()
	if err := p.writer.Ping(ctx); err != nil {
		return fmt.Errorf("postgres ping: %w", err)
	}
	return nil
}

// forCamera returns a copy of p that processes only camera's rows from cycle.
func (p *Processor) forCamera(camera string, cycle *cycleReader) *Processor {
	c := *p
	c.cameraID = camera
	c.reader = cycle.forCamera(camera)
	return &c
}

// SetEventLookback sets how far before each cycle's time it evaluates events
// (EVENT_LOOKBACK): an event whose timestamp is older than that when it
// reaches InfluxDB is never evaluated. The configuration checks the range; a
// value of zero or less keeps the default of one hour.
func (p *Processor) SetEventLookback(lookback time.Duration) {
	if lookback > 0 {
		p.eventLookback = lookback
	}
}

// EventLookback returns the lookback the processor evaluates events with.
func (p *Processor) EventLookback() time.Duration { return p.lookback() }

func (p *Processor) lookback() time.Duration {
	if p.eventLookback > 0 {
		return p.eventLookback
	}
	return queryWindow
}

// cameraIDReader lists the cameras with data in a range. The InfluxDB reader
// implements it; a reader without it gets the warning only for cameras whose
// data stops while Part 2 runs.
type cameraIDReader interface {
	QueryCameraIDs(ctx context.Context, start, stop time.Time) ([]string, error)
}

// warnCamerasWithoutData logs one warning for each camera that has no data
// within the lookback, which starts at start, but had data in the previous
// cycle or, read at most once a minute, in lateDataWindow before the
// lookback. That is what a camera looks like whose clock is more than the
// lookback behind or whose data is delayed: its events are never evaluated.
// The camera may also just be offline or see nothing. The warning is
// logged again only after the camera's data has come back, or after a
// restart. InfluxDB matches the window before the lookback by shard, so a
// camera whose data is only in the future, or older but in the same shard,
// is warned about too. That window is read for tagged data only, so the
// CAMERA_ID fallback camera is warned about only when its untagged data
// stops while Part 2 runs.
func (p *Processor) warnCamerasWithoutData(ctx context.Context, start time.Time, camerasWithData []string) {
	if p.warnedCameras == nil {
		p.warnedCameras = map[string]bool{}
	}
	now := make(map[string]bool, len(camerasWithData))
	for _, camera := range camerasWithData {
		now[camera] = true
		delete(p.warnedCameras, camera)
	}
	candidates := append(slices.Collect(maps.Keys(p.camerasWithData)), p.camerasWithDataBefore(ctx, start)...)
	for _, camera := range candidates {
		if now[camera] || p.warnedCameras[camera] {
			continue
		}
		p.warnedCameras[camera] = true
		p.logger.Warn("camera has no data within the event lookback; events that reach InfluxDB later than the lookback are never evaluated",
			zap.String("camera_id", camera),
			zap.Duration("event_lookback", p.lookback()),
			zap.String("possible_causes", "camera offline or seeing nothing, camera clock behind, or data delayed"),
			zap.String("setting", "EVENT_LOOKBACK"))
	}
	p.camerasWithData = now
}

// camerasWithDataBefore returns the cameras with data in lateDataWindow
// before start. It reads them at most once per lateDataCheckInterval, with
// lateDataReadTimeout, and returns none in between or when the read fails.
// A failure is logged once until a read works again.
func (p *Processor) camerasWithDataBefore(ctx context.Context, start time.Time) []string {
	reader, ok := p.reader.(cameraIDReader)
	now := p.now()
	if !ok || (!p.lateDataReadAt.IsZero() && now.Before(p.lateDataReadAt.Add(lateDataCheckInterval))) {
		return nil
	}
	p.lateDataReadAt = now
	ctx, cancel := context.WithTimeout(ctx, lateDataReadTimeout)
	defer cancel()
	cameras, err := reader.QueryCameraIDs(ctx, start.Add(-lateDataWindow), start)
	if err != nil {
		if !p.lateDataReadFailed {
			p.logger.Warn("read cameras with data before the event lookback; until it works, a camera whose data is all older than the lookback is not warned about",
				zap.Error(err), zap.Duration("retry_every", lateDataCheckInterval))
		}
		p.lateDataReadFailed = true
		return nil
	}
	p.lateDataReadFailed = false
	return cameras
}

// runCamera runs one camera's cycle: check the 14-day baseline recalculation
// schedule, evaluate the latest batch (the last EVENT_LOOKBACK) against stored
// PostgreSQL baselines, and evaluate boolean bag, zone and line rules.
func (p *Processor) runCamera(ctx context.Context, end time.Time, cycleID string) error {
	observationStart := end.Add(-p.lookback())

	due, viewChanged, err := p.recalculationDue(ctx, end)
	if err != nil {
		return err
	}
	if due && p.mayAttemptRecalculation(p.now(), viewChanged) {
		if err := p.recalculateBaselinesAt(ctx, end); err != nil {
			p.logger.Error("scheduled baseline recalculation failed; continuing with stored baselines", zap.Error(err))
		}
	}

	if err := p.evaluateEventsAt(ctx, end, cycleID); err != nil {
		return err
	}

	// Boolean bag events need no baseline, so they run beside the Rule loop.
	if err := p.runBagPickups(ctx, observationStart, end); err != nil {
		return fmt.Errorf("bag picked up: %w", err)
	}
	if err := p.runBagLefts(ctx, observationStart, end); err != nil {
		return fmt.Errorf("unattended item: %w", err)
	}
	if err := p.runBagHandovers(ctx, observationStart, end); err != nil {
		return fmt.Errorf("bag handover: %w", err)
	}
	// A suspected collision pairs two tracks, so it runs beside the Rule loop too (T2-04).
	if err := p.runCollisions(ctx, observationStart, end); err != nil {
		return fmt.Errorf("suspected collision: %w", err)
	}
	// Zone entries, exits and line crossings are boolean events too (T2-26 to T2-28).
	if err := p.runZoneCrossings(ctx, observationStart, end); err != nil {
		return fmt.Errorf("zone crossing: %w", err)
	}
	if err := p.runLineCrossings(ctx, observationStart, end); err != nil {
		return fmt.Errorf("line crossing: %w", err)
	}
	if err := p.runTailgating(ctx, observationStart, end); err != nil {
		return fmt.Errorf("tailgating: %w", err)
	}
	// Posture changes are boolean events too (T2-23).
	if err := p.runPostureChanges(ctx, observationStart, end); err != nil {
		return fmt.Errorf("posture change: %w", err)
	}
	// Possible falls are composite events (T2-07) combining posture_change, motion_stop, motion_start.
	if err := p.runPossibleFalls(ctx, observationStart, end); err != nil {
		return fmt.Errorf("possible fall: %w", err)
	}
	// So are sounds above the camera's threshold (T2-24).
	if err := p.runSoundLevels(ctx, observationStart, end); err != nil {
		return fmt.Errorf("unusual sound level: %w", err)
	}
	if err := p.runZoneObjectRules(ctx, observationStart, end); err != nil {
		return err
	}
	if p.processingReceipts {
		p.logger.Info("processing_cycle_completed", zap.String("cycle_id", cycleID), zap.String("camera_id", p.cameraID), zap.String("window_start", observationStart.Format(time.RFC3339Nano)), zap.String("window_end", end.Format(time.RFC3339Nano)))
	}
	return nil
}

func (p *Processor) runZoneObjectRules(ctx context.Context, start, end time.Time) error {
	if err := p.runUnexpectedClassesInZone(ctx, start, end); err != nil {
		return fmt.Errorf("unexpected class in zone: %w", err)
	}
	if err := p.runSuddenCrowdDisappearance(ctx, start, end); err != nil {
		return fmt.Errorf("sudden crowd disappearance: %w", err)
	}
	if err := p.runUnusualZoneOccupancy(ctx, start, end); err != nil {
		return fmt.Errorf("unusual zone occupancy: %w", err)
	}
	return nil
}

// runPostureChanges records one "posture_change" anomaly for every
// posture_change micro-event Part 1 emitted in [start, end).
// No baseline is used: the event itself is the anomaly (U2-23-01).
// Requirement: U2-23-01, U2-23-02, U2-23-03, U2-23-04
func (p *Processor) runPostureChanges(ctx context.Context, start, end time.Time) error {
	changes, err := p.reader.QueryPostureChanges(ctx, start, end)
	if err != nil {
		return err
	}
	zoneCache := make(map[string][]domain.ZoneVersion)
	for _, c := range changes {
		// Part 1 only emits posture_change on Human tracks; guard against other classes.
		if normalizedClass(c.ObjectType) != "human" {
			continue
		}
		const anomalyType, ruleVersion = "posture_change", "v1"
		eventID := StableEventID(p.cameraID, c.ChannelID, c.TrackID, c.Time, postureChangeEventTypeID)

		// Build attributes from the posture_change event
		attributes := map[string]any{
			"source_event_id":     c.EventID,
			"aspect_ratio":        c.AspectRatio,
			"aspect_ratio_before": c.AspectRatioBefore,
			"bounding_box_before": boundingBoxToMap(c.BoundingBoxBefore),
			"bounding_box_after":  boundingBoxToMap(c.BoundingBox),
			"human_track_id":      c.TrackID,
			"object_type":         "human",
		}
		if c.ClassScore != nil {
			attributes["class_score"] = *c.ClassScore
		}

		// Resolve zone using the ground point (bottom centre of bounding box).
		// U2-23-04: Only resolve zone when a ground point exists; store NULL when both box and Position are nil.
		var zoneVersionID *string
		zonePos := boundingBoxGroundPoint(c.BoundingBox)
		if zonePos == nil && c.Position != nil {
			zonePos = &geometry.Position{X: c.Position.X, Y: c.Position.Y}
		}
		// Store position in attributes for U2-23-03 (box centre) if available.
		if c.Position != nil {
			attributes["position"] = map[string]any{"x": c.Position.X, "y": c.Position.Y}
		}
		if zonePos != nil {
			zoneVersionID, err = p.resolveEventZone(ctx, c.ChannelID, start, end, c.Time,
				zonePos.X, zonePos.Y, zoneCache, attributes)
			if err != nil {
				return fmt.Errorf("resolve posture_change zone: %w", err)
			}
		}

		event := domain.EventRecord{
			EventID:       eventID,
			EventTypeID:   postureChangeEventTypeID,
			CameraID:      p.cameraID,
			ChannelID:     c.ChannelID,
			ZoneVersionID: zoneVersionID,
			ObjectType:    "human",
			TrackID:       c.TrackID,
			StartTime:     c.Time,
			EndTime:       &c.Time,
			Attributes:    attributes,
			AssociatedTracks: []domain.TrackAssociation{
				{SourceTrackID: c.TrackID, ObjectType: "human", Role: "subject"},
			},
			CreatedAt: c.Time,
		}
		anomaly := domain.AnomalyRecord{
			AnomalyID:     StableAnomalyID(eventID, anomalyType, ruleVersion),
			EventID:       eventID,
			BaselineID:    "", // stored as NULL: no baseline for boolean events
			ObjectType:    "human",
			AnomalyType:   anomalyType,
			ObservedValue: c.AspectRatio,
			Score:         1.0,
			ScoreMethod:   "rule_trigger",
			RuleVersion:   ruleVersion,
			Explanation: fmt.Sprintf("Posture change detected: aspect ratio changed from %.2f to %.2f for track %s",
				c.AspectRatioBefore, c.AspectRatio, strings.TrimSpace(c.TrackID)),
			DetectedAt: c.Time,
		}
		if err := p.writeBooleanEvent(ctx, event, anomaly); err != nil {
			return fmt.Errorf("write posture change anomaly: %w", err)
		}
	}
	return nil
}

// recalculationDue says whether the camera's baselines should be calculated again
// in the cycle at now, and returns the camera's latest zoom, zero when it was
// never zoomed.
func (p *Processor) recalculationDue(ctx context.Context, now time.Time) (bool, time.Time, error) {
	interval := p.recalcInterval
	if interval <= 0 {
		interval = DefaultBaselineRecalcInterval
	}
	lastAt, ok, err := p.writer.LastBaselineRecalculation(ctx, p.cameraID, p.timezone, p.bufferMinutes)
	if err != nil {
		return false, time.Time{}, fmt.Errorf("check last baseline recalculation: %w", err)
	}
	changed, hasChange, err := p.latestViewChange(ctx)
	if err != nil {
		return false, time.Time{}, err
	}
	if !ok {
		return true, changed, nil
	}
	if hasChange {
		// A zoom changed the picture after the baselines were learned:
		// learn them again from the new view at once (U1-21-09).
		if changed.After(lastAt) {
			return true, changed, nil
		}
		// Learned from less than a full interval of the new view: learn
		// again daily until they cover one.
		if lastAt.Sub(changed) < interval {
			relearn := ViewChangeRelearnInterval
			if interval < relearn {
				relearn = interval
			}
			return !now.Before(lastAt.Add(relearn)), changed, nil
		}
	}
	return !now.Before(lastAt.Add(interval)), changed, nil
}

// recalcAttempt is when a camera's baseline recalculation was last attempted and
// the camera's latest zoom at the time.
type recalcAttempt struct{ at, viewChanged time.Time }

// mayAttemptRecalculation says whether a due recalculation may start now, and
// notes the attempt when it may. A camera waits baselineAttemptInterval between
// attempts, however short PROCESSING_INTERVAL is. now is the time of the attempt
// itself, since a camera can be reached long after its cycle started. A zoom
// newer than the last attempt does not wait: until it is handled, the old view's
// baselines are applied to the new one (U1-21-09). A clock that was set back
// never blocks an attempt.
func (p *Processor) mayAttemptRecalculation(now, viewChanged time.Time) bool {
	if last, ok := p.recalcAttempts[p.cameraID]; ok && !viewChanged.After(last.viewChanged) {
		if since := now.Sub(last.at); since >= 0 && since < baselineAttemptInterval {
			return false
		}
	}
	p.recalcAttempts[p.cameraID] = recalcAttempt{at: now, viewChanged: viewChanged}
	return true
}

// baselineKey is one baseline row's identity: the observation context plus
// the zone, rule's event type and metric, so every rule and zone trains its own baseline.
// Requirement: U2-14-05, U2-14-09
type baselineKey struct {
	channel       string
	zoneVersionID string
	objectType    string
	eventType     int16
	metric        string
	weekday, slot int16
}

// resolveObservationZone maps an observation's position to an active zone version.
// If the position is invalid, out of bounds, or outside all active zones, it returns nil.
// If the position intersects multiple overlapping zones, it picks the most specific
// (smallest polygon area) zone, breaking ties by zone_id and then zone_version_id.
// Requirement: U2-14-09
func (p *Processor) resolveObservationZone(ctx context.Context, channelID string, windowStart, windowEnd, at time.Time, pos *geometry.Position, cache map[string][]domain.ZoneVersion) (*domain.ZoneVersion, error) {
	if pos == nil || math.IsNaN(pos.X) || math.IsNaN(pos.Y) || math.IsInf(pos.X, 0) || math.IsInf(pos.Y, 0) || pos.X < 0.0 || pos.X > 1.0 || pos.Y < 0.0 || pos.Y > 1.0 {
		return nil, nil
	}
	zones, ok := cache[channelID]
	if !ok {
		active, err := p.writer.ZoneVersionsInWindow(ctx, p.cameraID, channelID, windowStart, windowEnd)
		if err != nil {
			return nil, fmt.Errorf("query active zone versions for channel %s: %w", channelID, err)
		}
		zones = active
		cache[channelID] = zones
	}
	if len(zones) == 0 {
		return nil, nil
	}

	var matching []domain.ZoneVersion
	for _, zv := range zones {
		if zv.ActiveAt(at) && len(zv.Polygon) >= 3 && geometry.PointInPolygon(*pos, zv.Polygon) {
			matching = append(matching, zv)
		}
	}
	if len(matching) == 0 {
		return nil, nil
	}
	if len(matching) > 1 {
		slices.SortFunc(matching, compareZoneSpecificity)
	}
	res := matching[0]
	return &res, nil
}

func compareZoneSpecificity(a, b domain.ZoneVersion) int {
	areaA := geometry.PolygonArea(a.Polygon)
	areaB := geometry.PolygonArea(b.Polygon)
	if math.Abs(areaA-areaB) > 1e-12 {
		if areaA < areaB {
			return -1
		}
		return 1
	}
	if c := strings.Compare(a.ZoneID, b.ZoneID); c != 0 {
		return c
	}
	return strings.Compare(a.ZoneVersionID, b.ZoneVersionID)
}

// zoneVersionByID returns the version of zone zoneID that was active at at, or nil
// when PostgreSQL has none, for example a zone deleted before Part 2 ran.
// Requirement: U2-14-09
func (p *Processor) zoneVersionByID(ctx context.Context, channelID string, windowStart, windowEnd, at time.Time, zoneID string, cache map[string][]domain.ZoneVersion) (*domain.ZoneVersion, error) {
	zones, ok := cache[channelID]
	if !ok {
		active, err := p.writer.ZoneVersionsInWindow(ctx, p.cameraID, channelID, windowStart, windowEnd)
		if err != nil {
			return nil, fmt.Errorf("query zone versions for channel %s: %w", channelID, err)
		}
		zones = active
		cache[channelID] = zones
	}
	return zoneVersionAt(zones, zoneID, at), nil
}

// zoneVersionAt returns the version of zone zoneID in versions that was
// active at t (domain.ZoneVersion.ActiveAt), or nil. The exclusion constraint
// on zone_versions allows only one at a time, so the first match is the one.
func zoneVersionAt(versions []domain.ZoneVersion, zoneID string, t time.Time) *domain.ZoneVersion {
	for _, zv := range versions {
		if zv.ZoneID == zoneID && zv.ActiveAt(t) {
			return &zv
		}
	}
	return nil
}

// resolveEventZone resolves (x, y) at matchTime against active zones in
// [windowStart, windowEnd) and annotates attributes with zone_id and
// zone_version_id when a zone matches. Outside all zones or on invalid
// coordinates it returns nil so callers store zone_version_id as NULL.
// Requirement: U2-25-03, U2-25-04, U2-25-05
func (p *Processor) resolveEventZone(
	ctx context.Context,
	channelID string,
	windowStart, windowEnd, matchTime time.Time,
	x, y float64,
	zoneCache map[string][]domain.ZoneVersion,
	attributes map[string]any,
) (*string, error) {
	zv, err := p.resolveObservationZone(
		ctx, channelID, windowStart, windowEnd, matchTime,
		&geometry.Position{X: x, Y: y}, zoneCache,
	)
	if err != nil || zv == nil {
		return nil, err
	}
	attributes["zone_id"] = zv.ZoneID
	attributes["zone_version_id"] = zv.ZoneVersionID
	zvID := zv.ZoneVersionID
	return &zvID, nil
}

// observationEventID is StableEventID, extended with the zone for observations
// measured inside one zone so they never share an event with the whole-camera
// observation of the same track. Observations without ZoneID keep their IDs.
func (p *Processor) observationEventID(channelID string, o Observation, eventTypeID int16) string {
	id := StableEventID(p.cameraID, channelID, o.TrackID, o.Time, eventTypeID)
	if o.ZoneID == "" {
		return id
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(id+":zone:"+o.ZoneID)).String()
}

// RecalculateBaselines queries the configured camera's historical observations
// from InfluxDB across all configured rules and atomically persists new baseline rows in PostgreSQL for
// every covered (channel, object_type, event_type, metric, weekday, time_slot)
// context without overwriting previous records.
// Requirement: U2-14-16, U2-14-17
func (p *Processor) RecalculateBaselines(ctx context.Context) error {
	return p.forCamera(p.cameraID, newCycleReader(p.reader, p.cameraID, p.includeUntagged)).recalculateBaselinesAt(ctx, p.now().UTC())
}

func (p *Processor) recalculateBaselinesAt(ctx context.Context, recalcNow time.Time) error {
	recalcNow = recalcNow.UTC()
	trainingStart := recalcNow.AddDate(0, -p.trainingMonths, 0)
	trainingEnd := recalcNow.Add(-p.lookback())
	// Only data from the camera's current view describes it (U1-21-09).
	viewChanged, hasViewChange, err := p.latestViewChange(ctx)
	if err != nil {
		return err
	}
	clippedByZoom := hasViewChange && viewChanged.After(trainingStart)
	if clippedByZoom {
		trainingStart = viewChanged
	}

	type ruleHistory struct {
		rule Rule
		obs  []Observation
	}
	fetched := make([]ruleHistory, 0, len(p.rules))
	for _, rule := range p.rules {
		obs, err := rule.Observations(ctx, p.reader, trainingStart, trainingEnd)
		if err != nil {
			return fmt.Errorf("recalculate baselines %s: %w", rule.Name(), err)
		}
		fetched = append(fetched, ruleHistory{rule: rule, obs: obs})
	}

	buckets := make(map[baselineKey][]float64)
	units := make(map[baselineKey]string)
	suddenZoneObs := make(map[baselineKey][]suddenZoneObservation)
	trainedBy := make(map[baselineKey]Rule)
	zoneCache := make(map[string][]domain.ZoneVersion)

	for _, rh := range fetched {
		rule := rh.rule
		for _, o := range rh.obs {
			if o.Time.Before(trainingStart) || !o.Time.Before(trainingEnd) {
				continue
			}
			if strings.TrimSpace(o.ChannelID) == "" {
				p.logger.Warn("skipping historical observation with empty channel ID", zap.String("rule", rule.Name()))
				continue
			}
			if math.IsNaN(o.Value) || math.IsInf(o.Value, 0) {
				p.logger.Warn("skipping historical observation with non-finite value", zap.String("rule", rule.Name()))
				continue
			}
			objectType := normalizedClass(o.ObjectType)
			eventType := rule.EventTypeID(objectType)
			var zv *domain.ZoneVersion
			var err error
			if o.ZoneID != "" {
				zv, err = p.zoneVersionByID(ctx, o.ChannelID, trainingStart, trainingEnd, o.Time, o.ZoneID, zoneCache)
			} else {
				zv, err = p.resolveObservationZone(ctx, o.ChannelID, trainingStart, trainingEnd, o.Time, o.Position, zoneCache)
			}
			if err != nil {
				return err
			}
			// A time-in-zone value describes its zone only, so it never trains a
			// whole-camera baseline; without a known zone version it is dropped.
			if o.ZoneID != "" && zv == nil {
				continue
			}

			for _, pair := range p.baselineContexts(o.Time) {
				w, s := pair[0], pair[1]
				kCamera := baselineKey{
					channel:       o.ChannelID,
					zoneVersionID: "",
					objectType:    objectType,
					eventType:     eventType,
					metric:        rule.MetricName(),
					weekday:       w,
					slot:          s,
				}
				// A time in one zone trains that zone's baseline only.
				if o.ZoneID == "" {
					buckets[kCamera] = append(buckets[kCamera], o.Value)
					units[kCamera] = rule.Unit()
					trainedBy[kCamera] = rule
				}

				// If observation occurred inside an active zone, also add to zone baseline
				if zv != nil {
					kZone := kCamera
					kZone.zoneVersionID = zv.ZoneVersionID
					buckets[kZone] = append(buckets[kZone], o.Value)
					units[kZone] = rule.Unit()
					trainedBy[kZone] = rule
					if rule.Name() == "sudden_movement" && strings.TrimSpace(o.TrackID) != "" {
						suddenZoneObs[kZone] = append(suddenZoneObs[kZone], suddenZoneObservation{
							obs:           o,
							zoneID:        zv.ZoneID,
							zoneVersionID: zv.ZoneVersionID,
						})
					}
				}
			}
		}
	}

	if err := p.addZoneOccupancySamples(ctx, buckets, units, trainingStart, trainingEnd, clippedByZoom); err != nil {
		return err
	}

	keys := make([]baselineKey, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sortBaselineKeys(keys)

	accelP95ByContext := make(map[baselineKey]float64)
	recs := make([]domain.BaselineRecord, 0, len(keys))
	for _, k := range keys {
		vals := buckets[k]
		validIntervals := int64(1)
		stats := percentileStatistics(vals)
		if k.eventType == suddenMovementEventTypeID && k.zoneVersionID != "" {
			accelP95ByContext[k] = stats.P95
		}
		if model, ok := trainedBy[k].(BaselineModel); ok {
			stats = model.Statistics(vals)
		}
		var zoneVersionID *string
		if k.zoneVersionID != "" {
			zvID := k.zoneVersionID
			zoneVersionID = &zvID
		}
		threshold := defaultThreshold(trainedBy[k], k.objectType, stats)
		if k.eventType == zoneOccupancyEventTypeID {
			// The occupancy samples come from no Rule; their detector uses the P99.
			threshold = zoneOccupancyDefaultThreshold(stats)
		}
		recs = append(recs, domain.BaselineRecord{
			CameraID:           p.cameraID,
			ChannelID:          k.channel,
			ZoneVersionID:      zoneVersionID,
			ObjectType:         k.objectType,
			EventTypeID:        k.eventType,
			MetricName:         k.metric,
			Unit:               units[k],
			Weekday:            k.weekday,
			TimeSlot:           k.slot,
			Timezone:           p.timezone,
			BufferMinutes:      p.bufferMinutes,
			TrainingStart:      trainingStart,
			TrainingEnd:        trainingEnd,
			SampleCount:        int64(len(vals)),
			ValidIntervalCount: &validIntervals,
			Statistics:         stats,
			DefaultThreshold:   threshold,
			CalculationVersion: "v1",
			ComputedAt:         recalcNow,
			ValidFrom:          recalcNow,
		})
	}
	p.appendSuddenGroupBaselines(suddenZoneObs, accelP95ByContext, recalcNow, trainingStart, trainingEnd, &recs)
	if err := p.appendSuddenCrowdDisappearanceBaselines(ctx, recalcNow, trainingStart, trainingEnd, clippedByZoom, &recs); err != nil {
		return fmt.Errorf("append sudden crowd baselines: %w", err)
	}
	if err := p.appendBooleanRateBaselines(ctx, recalcNow, trainingStart, &recs); err != nil {
		return fmt.Errorf("append boolean rate baselines: %w", err)
	}

	if len(recs) == 0 && hasViewChange {
		lastAt, hasLast, err := p.writer.LastBaselineRecalculation(ctx, p.cameraID, p.timezone, p.bufferMinutes)
		if err != nil {
			return fmt.Errorf("check last baseline recalculation: %w", err)
		}
		if hasLast && viewChanged.After(lastAt) {
			return p.closeBaselinesAfterViewChange(ctx, recalcNow)
		}
	}
	return p.writer.WriteRecalculatedBaselines(ctx, p.cameraID, recalcNow, recs)
}

// EvaluateEvents evaluates the configured camera's observations in the latest batch (the last EVENT_LOOKBACK)
// against active PostgreSQL baselines without querying historical observations
// from InfluxDB or recalculating baselines.
// Requirement: U2-14-18, U2-14-19
func (p *Processor) EvaluateEvents(ctx context.Context) error {
	return p.forCamera(p.cameraID, newCycleReader(p.reader, p.cameraID, p.includeUntagged)).evaluateEventsAt(ctx, p.now().UTC(), "")
}

func (p *Processor) evaluateEventsAt(ctx context.Context, end time.Time, cycleID string) error {
	end = end.UTC()
	observationStart := end.Add(-p.lookback())
	for _, rule := range p.rules {
		// A training-only rule's baseline is read by another detector, not here.
		if _, ok := rule.(trainingOnlyRule); ok {
			continue
		}
		if err := p.evaluateRule(ctx, rule, observationStart, end, cycleID); err != nil {
			return fmt.Errorf("rule %s: %w", rule.Name(), err)
		}
	}
	if hasSuddenMovementRule(p.rules) {
		if err := p.runSuddenGroupMovement(ctx, observationStart, end); err != nil {
			return fmt.Errorf("sudden group movement: %w", err)
		}
	}
	return nil
}

// evaluateRule evaluates the latest batch of one rule's observations strictly
// against the active baseline rows already stored in PostgreSQL.
func (p *Processor) evaluateRule(ctx context.Context, rule Rule, observationStart, end time.Time, cycleID string) error {
	observations, err := rule.Observations(ctx, p.reader, observationStart, end)
	if err != nil {
		return err
	}

	now := end.In(p.loc)

	// If no data is available in the window, write a baseline stub to unblock
	// downstream integration tests (integration:flow) and initialize the walking skeleton.
	if len(observations) == 0 {
		if !p.demoStubs {
			return nil
		}
		p.logger.Info("no observations in window; ensuring baseline stubs", zap.String("rule", rule.Name()))
		return p.writeBaselineStubs(ctx, rule, now, TimeSlot(now), ISOWeekday(now))
	}

	// Map observations to active zone versions
	zoneCache := make(map[string][]domain.ZoneVersion)
	kept := observations[:0]
	for _, o := range observations {
		var zv *domain.ZoneVersion
		switch {
		case o.ZoneID != "":
			zv, err = p.zoneVersionByID(ctx, o.ChannelID, observationStart, end, o.Time, o.ZoneID, zoneCache)
			if err == nil && zv == nil {
				p.logger.Debug("skipping zone observation for a zone unknown to PostgreSQL",
					zap.String("rule", rule.Name()), zap.String("zone_id", o.ZoneID), zap.String("track_id", o.TrackID))
				continue
			}
		case o.Position != nil:
			zv, err = p.resolveObservationZone(ctx, o.ChannelID, observationStart, end, o.Time, o.Position, zoneCache)
		}
		if err != nil {
			return err
		}
		if zv != nil {
			o.ZoneVersionID = &zv.ZoneVersionID
			attributes := make(map[string]any, len(o.Attributes)+2)
			maps.Copy(attributes, o.Attributes)
			attributes["zone_id"] = zv.ZoneID
			attributes["zone_version_id"] = zv.ZoneVersionID
			o.Attributes = attributes
		}
		kept = append(kept, o)
	}
	observations = kept

	groups, err := groupObservations(observations, observationStart, end, p.loc, rule)
	if err != nil {
		return err
	}

	keys := make([]baselineKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sortBaselineKeys(keys)

	for _, k := range keys {
		if err := p.evaluateGroup(ctx, k, groups[k], observationStart, end, now, rule, cycleID); err != nil {
			return err
		}
	}
	return nil
}

// sortBaselineKeys orders keys deterministically by channel, zoneVersionID, objectType,
// eventType, metric, weekday, and slot.
func sortBaselineKeys(keys []baselineKey) {
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.channel != b.channel {
			return a.channel < b.channel
		}
		if a.zoneVersionID != b.zoneVersionID {
			return a.zoneVersionID < b.zoneVersionID
		}
		if a.objectType != b.objectType {
			return a.objectType < b.objectType
		}
		if a.eventType != b.eventType {
			return a.eventType < b.eventType
		}
		if a.metric != b.metric {
			return a.metric < b.metric
		}
		if a.weekday != b.weekday {
			return a.weekday < b.weekday
		}
		return a.slot < b.slot
	})
}

// groupObservations classifies each in-window observation by its baseline context key.
// It returns an error if any observation has an empty channel ID.
func groupObservations(observations []Observation, observationStart, end time.Time, loc *time.Location, rule Rule) (map[baselineKey][]Observation, error) {
	groups := make(map[baselineKey][]Observation)
	for _, o := range observations {
		if o.Time.Before(observationStart) || !o.Time.Before(end) {
			continue
		}
		if strings.TrimSpace(o.ChannelID) == "" {
			return nil, fmt.Errorf("observation has empty channel ID")
		}
		o.ObjectType = normalizedClass(o.ObjectType)
		local := o.Time.In(loc)
		var zvID string
		if o.ZoneVersionID != nil {
			zvID = *o.ZoneVersionID
		}
		k := baselineKey{
			channel:       o.ChannelID,
			zoneVersionID: zvID,
			objectType:    o.ObjectType,
			eventType:     rule.EventTypeID(o.ObjectType),
			metric:        rule.MetricName(),
			weekday:       ISOWeekday(local),
			slot:          TimeSlot(local),
		}
		groups[k] = append(groups[k], o)
	}
	return groups, nil
}

// evaluateGroup retrieves the active PostgreSQL baseline for k and emits anomalies
// for observations in batch that exceed the threshold.
// Requirement: U2-14-18, U2-14-19, U2-14-09
func (p *Processor) evaluateGroup(ctx context.Context, k baselineKey, batch []Observation, observationStart, end, now time.Time, rule Rule, cycleID string) error {
	var zoneVersionID *string
	if k.zoneVersionID != "" {
		zvID := k.zoneVersionID
		zoneVersionID = &zvID
	}
	lookup := repository.BaselineLookup{
		CameraID:      p.cameraID,
		ChannelID:     k.channel,
		ZoneVersionID: zoneVersionID,
		ObjectType:    k.objectType,
		EventTypeID:   k.eventType,
		MetricName:    k.metric,
		Weekday:       k.weekday,
		TimeSlot:      k.slot,
		Timezone:      p.timezone,
		BufferMinutes: p.bufferMinutes,
		IncludeStubs:  p.demoStubs,
	}
	stored, found, err := p.writer.LatestBaseline(ctx, lookup)
	if err != nil {
		return fmt.Errorf("read baseline: %w", err)
	}

	var baselineID string
	var stats domain.BaselineStatistics
	if found {
		baselineID = stored.BaselineID
		stats = stored.Statistics
	} else {
		if !p.demoStubs {
			// A user's own limit applies before a baseline exists (T3-31).
			if limited, err := p.evaluateWithoutBaseline(ctx, k, batch, rule); err != nil || limited {
				return err
			}
			p.logger.Debug("no active PostgreSQL baseline for observation context; recording events without baseline",
				zap.String("channel", k.channel), zap.String("zone", k.zoneVersionID), zap.Int16("slot", k.slot))
			return p.writeNormalGroupEvents(ctx, k, batch, nil, rule)
		}
		// Fall back to class-appropriate cold-start defaults when DEMO_BASELINE_STUBS=true
		// and no learned baseline exists for this context.
		baselineID, stats, err = p.writeColdStartBaseline(ctx, k, rule, observationStart, end, now)
		if err != nil {
			return err
		}
	}

	// The rule decides the threshold and category for this class (U2-14-15);
	// dwell uses P99 for every class (U2-05-02, U2-05-04).
	anomalyThreshold, anomalyType, ok := rule.ThresholdFor(k.objectType, stats)
	if !ok {
		return p.writeNormalGroupEvents(ctx, k, batch, []string{baselineID}, rule)
	}
	if found {
		p.recordDefaultThreshold(ctx, stored, anomalyThreshold)
	}

	// A user's rule for this context replaces the threshold or turns the
	// flagging off (T3-24). A rule is valid from the moment it was saved until
	// it was removed, which can be inside the group's half-hour slot, so each
	// observation gets the rule valid at its own time, whatever the order of
	// the batch. All rules are read before anything is written.
	thresholds := make([]observationThreshold, len(batch))
	for i, o := range batch {
		threshold, origin, flag, err := p.userThreshold(ctx, k, o.Time, anomalyThreshold, stats)
		if err != nil {
			return err
		}
		thresholds[i] = observationThreshold{threshold: threshold, origin: origin, flag: flag}
	}
	model, measures := rule.(BaselineModel)
	for i, o := range batch {
		t := thresholds[i]
		if !t.flag {
			if err := p.writeNormalGroupEvents(ctx, k, []Observation{o}, []string{baselineID}, rule); err != nil {
				return err
			}
			continue
		}
		// A rule with its own baseline model turns each raw value into the measure
		// that the threshold applies to, such as the deviation from a mean direction.
		if measures {
			o = model.Measure(o, stats, t.threshold)
		}
		if err := p.writeGroupAnomalies(ctx, k, []Observation{o}, baselineID, t.threshold, anomalyType, stats, rule, t.origin); err != nil {
			return err
		}
	}
	// Receipts prove to the CI verifier that the demo's zone visits were
	// evaluated against the right baseline (scripts/verify_staging.py).
	if p.processingReceipts && cycleID != "" && rule.Name() == (ZoneDwellRule{}).Name() {
		if !found {
			// WriteBaseline may reuse a persisted stub. Read its actual metadata.
			stored, found, err = p.writer.LatestBaseline(ctx, lookup)
			if err != nil {
				return fmt.Errorf("read receipt baseline: %w", err)
			}
			if !found || stored.BaselineID != baselineID {
				return fmt.Errorf("receipt baseline not found or changed")
			}
		}
		p.logger.Info("processing_group", zap.String("cycle_id", cycleID), zap.String("rule", rule.Name()),
			zap.String("window_start", observationStart.Format(time.RFC3339Nano)), zap.String("window_end", end.Format(time.RFC3339Nano)),
			zap.Any("baseline", stored), zap.Any("tracks", batch))
	}
	return nil
}

// writeColdStartBaseline writes the demo-stub baseline of rule's cold-start
// statistics for context k (DEMO_BASELINE_STUBS only) and returns its ID and
// statistics. WriteBaseline reuses a stub that already exists.
func (p *Processor) writeColdStartBaseline(ctx context.Context, k baselineKey, rule Rule, observationStart, end, now time.Time) (string, domain.BaselineStatistics, error) {
	var zoneVersionID *string
	if k.zoneVersionID != "" {
		zvID := k.zoneVersionID
		zoneVersionID = &zvID
	}
	stats := rule.ColdStart(k.objectType)
	validIntervals := int64(1)
	stub := domain.BaselineRecord{
		CameraID:           p.cameraID,
		ChannelID:          k.channel,
		ZoneVersionID:      zoneVersionID,
		ObjectType:         k.objectType,
		EventTypeID:        k.eventType,
		MetricName:         k.metric,
		Unit:               rule.Unit(),
		Weekday:            k.weekday,
		TimeSlot:           k.slot,
		Timezone:           p.timezone,
		BufferMinutes:      p.bufferMinutes,
		TrainingStart:      end.AddDate(0, -p.trainingMonths, 0),
		TrainingEnd:        observationStart,
		SampleCount:        0,
		ValidIntervalCount: &validIntervals,
		Statistics:         stats,
		DefaultThreshold:   defaultThreshold(rule, k.objectType, stats),
		CalculationVersion: "demo-stub-v1",
		ComputedAt:         now.UTC(),
		ValidFrom:          now.UTC(),
	}
	baselineID, err := p.writer.WriteBaseline(ctx, stub)
	if err != nil {
		return "", stats, fmt.Errorf("write baseline: %w", err)
	}
	return baselineID, stats, nil
}

func (p *Processor) buildEventRecord(k baselineKey, o Observation, eventID string, isAnomaly bool, baselineIDs []string, rule Rule) domain.EventRecord {
	return domain.EventRecord{
		EventID:       eventID,
		EventTypeID:   k.eventType,
		CameraID:      p.cameraID,
		ChannelID:     k.channel,
		ZoneVersionID: o.ZoneVersionID,
		ObjectType:    k.objectType,
		TrackID:       o.TrackID,
		StartTime:     o.Start,
		EndTime:       &o.Time,
		Attributes:    rule.EventAttributes(o),
		Metrics:       o.Metrics,
		CreatedAt:     o.Time,
		IsAnomaly:     isAnomaly,
		BaselineIDs:   baselineIDs,
	}
}

func (p *Processor) writeNormalGroupEvents(ctx context.Context, k baselineKey, batch []Observation, baselineIDs []string, rule Rule) error {
	for _, o := range batch {
		eventID := p.observationEventID(k.channel, o, k.eventType)
		event := p.buildEventRecord(k, o, eventID, false, baselineIDs, rule)
		if err := p.writer.WriteEvent(ctx, event); err != nil {
			return fmt.Errorf("write event: %w", err)
		}
	}
	return nil
}

// writeGroupAnomalies emits event and anomaly records for all observations in
// the batch.
// Requirements: U2-19-01, U2-19-02, U2-19-03, U2-19-04, U2-19-06
// origin says where the threshold came from: it is stored with the anomaly, and
// the explanation mentions a threshold that a user's rule set.
func (p *Processor) writeGroupAnomalies(ctx context.Context, k baselineKey, batch []Observation, baselineID string, anomalyThreshold float64, anomalyType string, stats domain.BaselineStatistics, rule Rule, origin thresholdOrigin) error {
	for _, o := range batch {
		eventID := p.observationEventID(k.channel, o, k.eventType)

		if o.Value <= anomalyThreshold {
			// Normal observation event: store in events with is_anomaly=false and link baseline (U2-19-01, U2-19-03, U2-19-04)
			event := p.buildEventRecord(k, o, eventID, false, []string{baselineID}, rule)
			if err := p.writer.WriteEvent(ctx, event); err != nil {
				return fmt.Errorf("write event: %w", err)
			}
			continue
		}

		// Anomalous observation event: store in events with is_anomaly=true, link baseline, and record anomaly (U2-19-01, U2-19-02, U2-19-04, U2-19-06)
		score := rule.Score(o.Value, anomalyThreshold, &stats)
		explanation := rule.Explain(k.objectType, o.Value, anomalyThreshold, stats, k.slot)
		if origin.userRule() {
			// The rules' own texts name their percentile, which is not what
			// the threshold is now.
			explanation = userThresholdExplanation(k.objectType, o.Value, anomalyThreshold, rule.Unit(), stats)
		}
		anomalyID := StableAnomalyID(eventID, anomalyType, rule.RuleVersion())

		event := p.buildEventRecord(k, o, eventID, true, []string{baselineID}, rule)

		anomaly := domain.AnomalyRecord{
			AnomalyID:        anomalyID,
			EventID:          event.EventID,
			BaselineID:       baselineID,
			ObjectType:       k.objectType,
			AnomalyType:      anomalyType,
			ObservedValue:    o.Value,
			ThresholdValue:   &anomalyThreshold,
			BaselineP95:      stats.P95,
			Score:            score,
			ScoreMethod:      "percentile",
			ThresholdSource:  origin.source,
			DefaultThreshold: origin.learned,
			RuleVersion:      rule.RuleVersion(),
			Explanation:      explanation,
			DetectedAt:       o.Time,
		}

		inserted, err := p.writer.WriteAnomaly(ctx, event, anomaly)
		if err != nil {
			return fmt.Errorf("write anomaly: %w", err)
		}
		if inserted {
			p.logger.Info("anomaly detected and written",
				zap.String("rule", rule.Name()),
				zap.String("channel", k.channel),
				zap.String("object", k.objectType),
				zap.String("track_id", o.TrackID),
				zap.Float64("value", o.Value),
				zap.Float64("threshold", anomalyThreshold),
				zap.Float64("score", score),
			)
		}
	}
	return nil
}

// writeBaselineStubs writes default baselines for cold start so integration tests
// and UI dashboards immediately receive valid data when no active baseline exists.
func (p *Processor) writeBaselineStubs(ctx context.Context, rule Rule, now time.Time, slot, weekday int16) error {
	classes := []string{"human", "vehicle"}
	for _, class := range classes {
		eventType := rule.EventTypeID(class)
		_, found, err := p.writer.LatestBaseline(ctx, repository.BaselineLookup{
			CameraID:      p.cameraID,
			ChannelID:     "1",
			ObjectType:    class,
			EventTypeID:   eventType,
			MetricName:    rule.MetricName(),
			Weekday:       weekday,
			TimeSlot:      slot,
			Timezone:      p.timezone,
			BufferMinutes: p.bufferMinutes,
			IncludeStubs:  true,
		})
		if err != nil {
			return fmt.Errorf("read demo baseline: %w", err)
		}
		if found {
			continue
		}

		stub := domain.BaselineRecord{
			CameraID:           p.cameraID,
			ChannelID:          "1",
			ObjectType:         class,
			EventTypeID:        eventType,
			MetricName:         rule.MetricName(),
			Unit:               rule.Unit(),
			Weekday:            weekday,
			TimeSlot:           slot,
			Timezone:           p.timezone,
			BufferMinutes:      p.bufferMinutes,
			TrainingStart:      now.AddDate(0, -p.trainingMonths, 0),
			TrainingEnd:        now.Add(-p.lookback()),
			SampleCount:        0,
			Statistics:         rule.ColdStart(class),
			DefaultThreshold:   defaultThreshold(rule, class, rule.ColdStart(class)),
			CalculationVersion: "demo-stub-v1",
			ComputedAt:         now.UTC(),
			ValidFrom:          now.UTC(),
		}

		if _, err := p.writer.WriteBaseline(ctx, stub); err != nil {
			return fmt.Errorf("write demo baseline: %w", err)
		}
	}
	return nil
}

// percentileStatistics describes values by their mean, quantiles and range.
func percentileStatistics(vals []float64) domain.BaselineStatistics {
	return domain.BaselineStatistics{
		Avg: mean(vals),
		P50: percentile(vals, 50),
		P95: percentile(vals, 95),
		P99: percentile(vals, 99),
		Min: min(vals),
		Max: max(vals),
	}
}

func mean(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}

// percentile calculates the given percentile (0-100) using linear interpolation.
// Requirement: U2-14-15
func percentile(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sorted := slices.Clone(vals)
	sort.Float64s(sorted)

	idx := (p / 100.0) * float64(len(sorted)-1)
	lower := int(idx)
	upper := lower + 1
	weight := idx - float64(lower)

	if upper >= len(sorted) {
		return sorted[lower]
	}
	return sorted[lower]*(1-weight) + sorted[upper]*weight
}

func min(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	m := vals[0]
	for _, v := range vals {
		if v < m {
			m = v
		}
	}
	return m
}

func max(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	m := vals[0]
	for _, v := range vals {
		if v > m {
			m = v
		}
	}
	return m
}

// boundingBoxToMap converts a BoundingBox to a map for JSON attributes.
func boundingBoxToMap(b *repository.BoundingBox) map[string]any {
	if b == nil {
		return nil
	}
	return map[string]any{
		"top": b.Top, "bottom": b.Bottom, "left": b.Left, "right": b.Right,
	}
}

// SetProcessingReceipts enables structured evaluation evidence (off by default).
func (p *Processor) SetProcessingReceipts(enabled bool) {
	p.processingReceipts = enabled
}
