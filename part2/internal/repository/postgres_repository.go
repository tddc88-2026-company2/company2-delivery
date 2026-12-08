// Package repository provides the PostgreSQL write repository for Part 2.
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-migrate/migrate/v4"
	pgxmigrate "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"go.uber.org/zap"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/geometry"
	"gitlab.liu.se/tddc88-2026/company2/part2/migrations"
)

// BaselineLookup identifies the context and configuration parameters used to look up
// the active statistical baseline row in PostgreSQL.
// Requirement: U2-14-18, U2-14-09
type BaselineLookup struct {
	CameraID      string
	ChannelID     string
	ZoneVersionID *string
	ObjectType    string
	EventTypeID   int16
	MetricName    string
	Weekday       int16
	TimeSlot      int16
	Timezone      string
	BufferMinutes int16
	IncludeStubs  bool
}

// SuddenCrowdUpdate specifies parameters to update an existing sudden crowd disappearance anomaly
// to reflect the peak count decrease of an ongoing departure episode.
// Requirement: U2-21-04, U2-21-05
type SuddenCrowdUpdate struct {
	EventTypeID      int16
	CameraID         string
	ChannelID        string
	ZoneVersionID    string
	ObjectType       string
	WindowStart      time.Time
	WindowEnd        time.Time
	PeakDecrease     int
	HighestCount     int
	LatestCount      int
	Score            float64
	Explanation      string
	ThresholdValue   *float64
	ThresholdSource  *string
	DefaultThreshold *float64
	BaselineID       *string
	ScoreMethod      string
	BaselineP95      float64
}

// SuddenCrowdUpdateResult reports whether an active anomaly existed in the rolling window
// and whether it was updated to a higher peak count decrease.
type SuddenCrowdUpdateResult struct {
	Found   bool
	Updated bool
}

// PostgresWriter defines the write and lookup interface for baselines and anomalies.
type PostgresWriter interface {
	WriteBaseline(ctx context.Context, rec domain.BaselineRecord) (string, error)
	WriteRecalculatedBaselines(ctx context.Context, cameraID string, recalcNow time.Time, recs []domain.BaselineRecord) error
	LatestBaseline(ctx context.Context, q BaselineLookup) (domain.BaselineRecord, bool, error)
	LastBaselineRecalculation(ctx context.Context, cameraID, timezone string, bufferMinutes int16) (time.Time, bool, error)
	WriteAnomaly(ctx context.Context, event domain.EventRecord, anomaly domain.AnomalyRecord) (inserted bool, err error)
	WriteEvent(ctx context.Context, event domain.EventRecord) error
	UpdateSuddenCrowdAnomaly(ctx context.Context, update SuddenCrowdUpdate) (SuddenCrowdUpdateResult, error)
	ActiveZoneVersions(ctx context.Context, cameraID, channelID string, at time.Time) ([]domain.ZoneVersion, error)
	ZoneVersionsInWindow(ctx context.Context, cameraID, channelID string, start, end time.Time) ([]domain.ZoneVersion, error)
	Ping(ctx context.Context) error
	Close()
}

// DBTx captures the minimal database transaction interface needed by PostgresRepository.
type DBTx interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, arguments ...any) pgx.Row
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

// DBPool captures the minimal database operations needed by PostgresRepository.
type DBPool interface {
	Begin(ctx context.Context) (DBTx, error)
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, arguments ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, arguments ...any) pgx.Row
	Ping(ctx context.Context) error
	Close()
}

type pgxPoolAdapter struct {
	pool *pgxpool.Pool
}

func (a *pgxPoolAdapter) Begin(ctx context.Context) (DBTx, error) {
	return a.pool.Begin(ctx)
}

func (a *pgxPoolAdapter) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	return a.pool.Exec(ctx, sql, arguments...)
}

func (a *pgxPoolAdapter) Query(ctx context.Context, sql string, arguments ...any) (pgx.Rows, error) {
	return a.pool.Query(ctx, sql, arguments...)
}

func (a *pgxPoolAdapter) QueryRow(ctx context.Context, sql string, arguments ...any) pgx.Row {
	return a.pool.QueryRow(ctx, sql, arguments...)
}

func (a *pgxPoolAdapter) Ping(ctx context.Context) error {
	return a.pool.Ping(ctx)
}

func (a *pgxPoolAdapter) Close() {
	a.pool.Close()
}

// DefaultBaselineMaxAge bounds how long an unchanged baseline row stays open before
// it is rewritten anyway, so every context is refreshed at least every other week.
// It is also the largest age the configuration accepts.
// Requirement: U2-14-02
const DefaultBaselineMaxAge = 14 * 24 * time.Hour

// statisticsTolerance absorbs float formatting differences between the Go value and
// the JSONB value read back from PostgreSQL.
const statisticsTolerance = 1e-9

// OpenBaseline is the open baseline row for one context.
type OpenBaseline struct {
	BaselineID         string
	Statistics         domain.BaselineStatistics
	SampleCount        int64
	TrainingStart      time.Time
	TrainingEnd        time.Time
	ValidFrom          time.Time
	CalculationVersion string
	Unit               string
	Timezone           string
	BufferMinutes      int16
	ZoneVersionID      *string
}

// BaselineUnchanged reports whether rec describes the same baseline as the open row,
// so that no new row is needed. Statistics, sample count, calculation version and the
// fields that give the statistics their meaning (unit, timezone, buffer minutes) must
// match; the training window is not compared because the processor slides it on every
// run. An open row older than maxAge is always considered changed (forced refresh).
func BaselineUnchanged(open OpenBaseline, rec domain.BaselineRecord, maxAge time.Duration) bool {
	if maxAge <= 0 || maxAge > DefaultBaselineMaxAge {
		maxAge = DefaultBaselineMaxAge
	}
	if rec.ValidFrom.Sub(open.ValidFrom) >= maxAge {
		return false
	}
	if (open.ZoneVersionID == nil) != (rec.ZoneVersionID == nil) {
		return false
	}
	if open.ZoneVersionID != nil && rec.ZoneVersionID != nil && *open.ZoneVersionID != *rec.ZoneVersionID {
		return false
	}
	if open.CalculationVersion != rec.CalculationVersion || open.SampleCount != rec.SampleCount {
		return false
	}
	if open.Unit != rec.Unit || open.Timezone != rec.Timezone || open.BufferMinutes != rec.BufferMinutes {
		return false
	}
	a, b := open.Statistics, rec.Statistics
	if (a.P90 == nil) != (b.P90 == nil) {
		return false
	}
	if a.P90 != nil && !approxEqual(*a.P90, *b.P90) {
		return false
	}
	if (a.MeanDirection == nil) != (b.MeanDirection == nil) {
		return false
	}
	if a.MeanDirection != nil && !sameDirection(*a.MeanDirection, *b.MeanDirection) {
		return false
	}
	if (a.ResultantLength == nil) != (b.ResultantLength == nil) {
		return false
	}
	if a.ResultantLength != nil && !approxEqual(*a.ResultantLength, *b.ResultantLength) {
		return false
	}
	return approxEqual(a.Avg, b.Avg) && approxEqual(a.P50, b.P50) && approxEqual(a.P95, b.P95) &&
		approxEqual(a.P99, b.P99) && approxEqual(a.Min, b.Min) && approxEqual(a.Max, b.Max)
}

func approxEqual(a, b float64) bool {
	scale := math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
	return math.Abs(a-b) <= statisticsTolerance*scale
}

// sameDirection compares two directions in degrees by the angle between them, so
// that 359.9999999999 and 0.0000000001 are the same direction.
func sameDirection(a, b float64) bool {
	d := math.Mod(math.Abs(a-b), 360)
	if d > 180 {
		d = 360 - d
	}
	return d <= statisticsTolerance*360
}

// DefaultCameraTimezone is the timezone EnsureCameraChannel stores for a camera it
// registers until SetCameraTimezone sets another one. It is the default of Part 2's
// TIMEZONE setting.
const DefaultCameraTimezone = "Europe/Stockholm"

// PostgresRepository persists baseline and anomaly records to PostgreSQL.
type PostgresRepository struct {
	pool           DBPool
	logger         *zap.Logger
	channelCache   sync.Map
	baselineMaxAge time.Duration
	cameraTimezone string
}

// NewPostgresRepository runs schema migrations and opens a pgx connection pool.
// Both connect with the same parsed DSN, so they accept the same DSN forms and
// use the same TLS settings.
func NewPostgresRepository(ctx context.Context, databaseURL string, logger *zap.Logger) (*PostgresRepository, error) {
	poolConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	if err := runMigrations(*poolConfig.ConnConfig); err != nil {
		return nil, fmt.Errorf("migrations: %w", err)
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("pgxpool.New: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("postgres ping: %w", err)
	}
	logger.Info("connected to PostgreSQL")
	return NewPostgresRepositoryWithPool(&pgxPoolAdapter{pool: pool}, logger), nil
}

// NewPostgresRepositoryWithPool creates a repository with an existing DBPool, useful for testing.
func NewPostgresRepositoryWithPool(pool DBPool, logger *zap.Logger) *PostgresRepository {
	return &PostgresRepository{
		pool:           pool,
		logger:         logger,
		baselineMaxAge: DefaultBaselineMaxAge,
		cameraTimezone: DefaultCameraTimezone,
	}
}

// SetBaselineMaxAge sets how old an unchanged open baseline row may become before
// WriteBaseline rewrites it anyway. Non-positive values restore the default.
func (r *PostgresRepository) SetBaselineMaxAge(maxAge time.Duration) {
	if maxAge <= 0 || maxAge > DefaultBaselineMaxAge {
		maxAge = DefaultBaselineMaxAge
	}
	r.baselineMaxAge = maxAge
}

// SetCameraTimezone sets the timezone EnsureCameraChannel stores for a camera it
// registers, Part 2's configured TIMEZONE. An empty value restores the
// default. Call it before the repository is used.
func (r *PostgresRepository) SetCameraTimezone(timezone string) {
	if strings.TrimSpace(timezone) == "" {
		timezone = DefaultCameraTimezone
	}
	r.cameraTimezone = timezone
}

// runMigrations executes schema migrations over connConfig, the pool's own
// connection settings.
func runMigrations(connConfig pgx.ConnConfig) error {
	sourceDriver, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return err
	}

	db := stdlib.OpenDB(connConfig)
	defer func() { _ = db.Close() }()

	dbDriver, err := pgxmigrate.WithInstance(db, &pgxmigrate.Config{})
	if err != nil {
		return err
	}

	m, err := migrate.NewWithInstance("iofs", sourceDriver, "pgx5", dbDriver)
	if err != nil {
		return err
	}

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}

	return nil
}

// EnsureCameraChannel ensures dynamic camera/channel registry rows exist.
func (r *PostgresRepository) EnsureCameraChannel(ctx context.Context, cameraID, channelID string) error {
	if strings.TrimSpace(channelID) == "" {
		return fmt.Errorf("channel ID must not be empty")
	}
	if cameraID == "" {
		cameraID = "00000000-0000-0000-0000-0000000000c1"
	}

	cacheKey := cameraID + ":" + channelID
	if _, ok := r.channelCache.Load(cacheKey); ok {
		return nil
	}

	// 1. Ensure camera exists. Part 2 knows neither the name nor the location of a
	// camera it has not seen before: the name is a placeholder that Part 3 shows as
	// no name, the location stays NULL, and the timezone is Part 2's TIMEZONE.
	// A camera that is already registered keeps its row.
	_, err := r.pool.Exec(ctx, `
		INSERT INTO cameras (camera_id, name, location, timezone, created_at)
		VALUES ($1::uuid, 'Camera ' || $1, NULL, $2, now())
		ON CONFLICT (camera_id) DO NOTHING`,
		cameraID, r.cameraTimezone,
	)
	if err != nil {
		return fmt.Errorf("ensure camera: %w", err)
	}

	// 2. Ensure camera_channels exists
	_, err = r.pool.Exec(ctx, `
		INSERT INTO camera_channels (camera_id, channel_id)
		VALUES ($1::uuid, $2)
		ON CONFLICT (camera_id, channel_id) DO NOTHING`,
		cameraID, channelID,
	)
	if err != nil {
		return fmt.Errorf("ensure camera_channel: %w", err)
	}

	r.channelCache.Store(cacheKey, true)
	return nil
}

// openBaselineSQL selects the newest row still open at rec.ValidFrom, matching the UPDATE below.
const openBaselineSQL = `
		SELECT baseline_id::text, statistics::text, sample_count, training_start, training_end,
		       valid_from, calculation_version, unit, timezone, buffer_minutes, zone_version_id::text
		FROM baselines
		WHERE camera_id = $1::uuid AND channel_id = $2 AND object_type = $3
		  AND event_type_id = $4 AND metric_name = $5 AND weekday = $6 AND time_slot = $7
		  AND ($9::uuid IS NULL AND zone_version_id IS NULL OR zone_version_id = $9::uuid)
		  AND (valid_to IS NULL OR valid_to > $8)
		ORDER BY valid_from DESC
		LIMIT 1`

// OpenBaseline returns the open baseline row for rec's context, or
// found=false when no row covers rec.ValidFrom.
func (r *PostgresRepository) OpenBaseline(ctx context.Context, rec domain.BaselineRecord) (OpenBaseline, bool, error) {
	var open OpenBaseline
	var statsJSON string
	var zoneVersionID *string
	err := r.pool.QueryRow(ctx, openBaselineSQL,
		rec.CameraID, rec.ChannelID, rec.ObjectType, rec.EventTypeID,
		rec.MetricName, rec.Weekday, rec.TimeSlot, rec.ValidFrom, rec.ZoneVersionID,
	).Scan(&open.BaselineID, &statsJSON, &open.SampleCount, &open.TrainingStart, &open.TrainingEnd,
		&open.ValidFrom, &open.CalculationVersion, &open.Unit, &open.Timezone, &open.BufferMinutes, &zoneVersionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return OpenBaseline{}, false, nil
	}
	if err != nil {
		return OpenBaseline{}, false, fmt.Errorf("read open baseline: %w", err)
	}
	open.ZoneVersionID = zoneVersionID
	if err := json.Unmarshal([]byte(statsJSON), &open.Statistics); err != nil {
		return OpenBaseline{}, false, fmt.Errorf("decode open baseline statistics: %w", err)
	}
	return open, true, nil
}

const latestBaselineSQL = `
		SELECT baseline_id::text, camera_id::text, channel_id, object_type, event_type_id,
		       metric_name, unit, weekday, time_slot, timezone, buffer_minutes,
		       training_start, training_end, sample_count, valid_interval_count,
		       statistics::text, calculation_version, computed_at, valid_from, valid_to,
		       zone_version_id::text, default_threshold
		FROM baselines
		WHERE camera_id = $1::uuid
		  AND channel_id = $2
		  AND ($11::uuid IS NULL AND zone_version_id IS NULL OR zone_version_id = $11::uuid)
		  AND object_type = $3
		  AND event_type_id = $4
		  AND metric_name = $5
		  AND weekday = $6
		  AND time_slot = $7
		  AND timezone = $8
		  AND buffer_minutes = $9
		  AND valid_to IS NULL
		  AND ($10 OR calculation_version <> 'demo-stub-v1')
		ORDER BY valid_from DESC, computed_at DESC
		LIMIT 1`

// LatestBaseline retrieves the active (valid_to IS NULL) baseline row matching q from PostgreSQL.
// Requirement: U2-14-18, U2-14-09
func (r *PostgresRepository) LatestBaseline(ctx context.Context, q BaselineLookup) (domain.BaselineRecord, bool, error) {
	if q.CameraID == "" {
		q.CameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if q.EventTypeID <= 0 {
		q.EventTypeID = 1
	}
	if q.Timezone == "" {
		q.Timezone = "Europe/Stockholm"
	}
	if q.BufferMinutes <= 0 {
		q.BufferMinutes = 60
	}

	var rec domain.BaselineRecord
	var statsJSON string
	err := r.pool.QueryRow(ctx, latestBaselineSQL,
		q.CameraID, q.ChannelID, q.ObjectType, q.EventTypeID,
		q.MetricName, q.Weekday, q.TimeSlot, q.Timezone, q.BufferMinutes, q.IncludeStubs, q.ZoneVersionID,
	).Scan(
		&rec.BaselineID, &rec.CameraID, &rec.ChannelID, &rec.ObjectType, &rec.EventTypeID,
		&rec.MetricName, &rec.Unit, &rec.Weekday, &rec.TimeSlot, &rec.Timezone, &rec.BufferMinutes,
		&rec.TrainingStart, &rec.TrainingEnd, &rec.SampleCount, &rec.ValidIntervalCount,
		&statsJSON, &rec.CalculationVersion, &rec.ComputedAt, &rec.ValidFrom, &rec.ValidTo,
		&rec.ZoneVersionID, &rec.DefaultThreshold,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BaselineRecord{}, false, nil
	}
	if err != nil {
		return domain.BaselineRecord{}, false, fmt.Errorf("read latest baseline: %w", err)
	}
	if err := json.Unmarshal([]byte(statsJSON), &rec.Statistics); err != nil {
		return domain.BaselineRecord{}, false, fmt.Errorf("decode latest baseline statistics: %w", err)
	}
	return rec, true, nil
}

// OverrideLookup is one context whose threshold rule Part 2 asks for: an
// observation's camera, channel, zone version (nil outside every zone), object
// type, event type, metric, weekday and slot, at the observation's time.
type OverrideLookup struct {
	CameraID      string
	ChannelID     string
	ZoneVersionID *string
	ObjectType    string
	EventTypeID   int16
	MetricName    string
	Weekday       int16
	TimeSlot      int16
	At            time.Time
}

// threshold_override_for (migration 000023) picks the rule, so Part 3 shows the
// same one that Part 2 applies.
const thresholdOverrideSQL = `
		SELECT override_id::text, mode, value, COALESCE(severity, '')
		FROM threshold_override_for($1::smallint, $2::uuid, $3, $4::uuid, $5, $6,
		                            $7::smallint, $8::smallint, $9)`

// ThresholdOverride returns the user's threshold rule that applies to q, if any
// (T3-24, design decision AD-16).
// Requirement: U3-24-02, U3-24-03, U3-24-05
func (r *PostgresRepository) ThresholdOverride(ctx context.Context, q OverrideLookup) (domain.ThresholdOverride, bool, error) {
	var o domain.ThresholdOverride
	err := r.pool.QueryRow(ctx, thresholdOverrideSQL,
		q.EventTypeID, q.CameraID, q.ChannelID, q.ZoneVersionID, q.ObjectType,
		q.MetricName, q.Weekday, q.TimeSlot, q.At,
	).Scan(&o.OverrideID, &o.Mode, &o.Value, &o.Severity)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ThresholdOverride{}, false, nil
	}
	if err != nil {
		return domain.ThresholdOverride{}, false, fmt.Errorf("read threshold rule: %w", err)
	}
	return o, true, nil
}

// SetDefaultThreshold stores the rule's own threshold on a baseline written
// before Part 2 stored it, so the dashboard can show it. A baseline that
// already has the value is not written again.
func (r *PostgresRepository) SetDefaultThreshold(ctx context.Context, baselineID string, threshold float64) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE baselines SET default_threshold = $2
		WHERE baseline_id = $1::uuid AND default_threshold IS DISTINCT FROM $2`,
		baselineID, threshold)
	if err != nil {
		return fmt.Errorf("store default threshold: %w", err)
	}
	return nil
}

const lastBaselineRecalcSQL = `
		SELECT MAX(computed_at)
		FROM baselines
		WHERE camera_id = $1::uuid
		  AND timezone = $2
		  AND buffer_minutes = $3
		  AND calculation_version <> 'demo-stub-v1'
		  AND valid_to IS NULL`

// LastBaselineRecalculation returns the most recent computed_at timestamp among active
// non-stub baselines matching cameraID, timezone, and bufferMinutes.
// Requirement: U2-14-20
func (r *PostgresRepository) LastBaselineRecalculation(ctx context.Context, cameraID, timezone string, bufferMinutes int16) (time.Time, bool, error) {
	if cameraID == "" {
		cameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if timezone == "" {
		timezone = "Europe/Stockholm"
	}
	if bufferMinutes <= 0 {
		bufferMinutes = 60
	}

	var last sql.NullTime
	err := r.pool.QueryRow(ctx, lastBaselineRecalcSQL, cameraID, timezone, bufferMinutes).Scan(&last)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read last baseline recalculation: %w", err)
	}
	if !last.Valid {
		return time.Time{}, false, nil
	}
	return last.Time.UTC(), true, nil
}

const latestViewChangeSQL = `
		SELECT MAX(changed_at)
		FROM camera_view_changes
		WHERE camera_id = $1::uuid`

// LatestViewChange returns when the camera's zoom was last changed from the
// dashboard (T1-21), or false when it never was. Part 3 writes the changes.
// Requirement: U1-21-09
func (r *PostgresRepository) LatestViewChange(ctx context.Context, cameraID string) (time.Time, bool, error) {
	var last sql.NullTime
	err := r.pool.QueryRow(ctx, latestViewChangeSQL, cameraID).Scan(&last)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read latest camera view change: %w", err)
	}
	if !last.Valid {
		return time.Time{}, false, nil
	}
	return last.Time.UTC(), true, nil
}

// CloseBaselines closes every open baseline of the camera at the given time,
// keeping the rows as history, as a recalculation does for the ones it
// replaces. It is used when the camera's zoom changed and no data from the new
// view exists yet (T1-21).
// Requirement: U1-21-09
func (r *PostgresRepository) CloseBaselines(ctx context.Context, cameraID string, at time.Time) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE baselines
		SET valid_to = GREATEST($2, valid_from)
		WHERE camera_id = $1::uuid
		  AND (valid_to IS NULL OR valid_to > $2)`,
		cameraID, at.UTC(),
	)
	if err != nil {
		return fmt.Errorf("close baselines after view change: %w", err)
	}
	return nil
}

// fillBaselineDefaults populates missing identifier and configuration defaults.
func fillBaselineDefaults(rec domain.BaselineRecord) domain.BaselineRecord {
	if rec.CameraID == "" {
		rec.CameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if rec.EventTypeID <= 0 {
		rec.EventTypeID = 1
	}
	if rec.Timezone == "" {
		rec.Timezone = "Europe/Stockholm"
	}
	if rec.BufferMinutes <= 0 {
		rec.BufferMinutes = 60
	}
	if rec.CalculationVersion == "" {
		rec.CalculationVersion = "v1"
	}
	if rec.BaselineID == "" {
		rec.BaselineID = uuid.New().String()
	}
	return rec
}

// WriteBaseline makes rec the open baseline for its context and returns the open
// baseline ID. When the open row already carries the same statistics, sample count,
// calculation version, unit, timezone and buffer minutes and is younger than the
// configured max age, nothing is written and the existing ID is returned. Otherwise the
// open row is closed and rec is inserted in one transaction. The age check runs here,
// so an expired row is replaced on the next calculation for its context, not by a
// separate schedule.
func (r *PostgresRepository) WriteBaseline(ctx context.Context, rec domain.BaselineRecord) (string, error) {
	rec = fillBaselineDefaults(rec)
	if rec.ComputedAt.IsZero() {
		rec.ComputedAt = time.Now().UTC()
	}
	if rec.ValidFrom.IsZero() {
		rec.ValidFrom = rec.ComputedAt
	}

	if err := r.EnsureCameraChannel(ctx, rec.CameraID, rec.ChannelID); err != nil {
		return "", err
	}

	open, found, err := r.OpenBaseline(ctx, rec)
	if err != nil {
		return "", err
	}
	if found && BaselineUnchanged(open, rec, r.baselineMaxAge) {
		r.logger.Debug("baseline unchanged; keeping open row",
			zap.String("baseline_id", open.BaselineID),
			zap.String("channel", rec.ChannelID),
			zap.String("object", rec.ObjectType),
			zap.Int16("weekday", rec.Weekday),
			zap.Int16("slot", rec.TimeSlot),
		)
		return open.BaselineID, nil
	}

	statsJSON, err := json.Marshal(rec.Statistics)
	if err != nil {
		return "", fmt.Errorf("marshal statistics: %w", err)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Close validity interval on any existing baseline for this exact context to satisfy EXCLUDE constraint
	_, err = tx.Exec(ctx, `
		UPDATE baselines
		SET valid_to = GREATEST($8, valid_from)
		WHERE camera_id = $1::uuid AND channel_id = $2 AND object_type = $3 
		  AND event_type_id = $4 AND metric_name = $5 AND weekday = $6 AND time_slot = $7
		  AND ($9::uuid IS NULL AND zone_version_id IS NULL OR zone_version_id = $9::uuid)
		  AND (valid_to IS NULL OR valid_to > $8)`,
		rec.CameraID, rec.ChannelID, rec.ObjectType, rec.EventTypeID,
		rec.MetricName, rec.Weekday, rec.TimeSlot, rec.ValidFrom, rec.ZoneVersionID,
	)
	if err != nil {
		return "", fmt.Errorf("close previous baseline interval: %w", err)
	}

	// 2. Insert new baseline in the same transaction
	if err := insertBaselineTx(ctx, tx, rec, string(statsJSON)); err != nil {
		return "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit baseline transaction: %w", err)
	}

	return rec.BaselineID, nil
}

func insertBaselineTx(ctx context.Context, tx DBTx, rec domain.BaselineRecord, statsJSON string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO baselines (
			baseline_id, camera_id, channel_id, object_type, event_type_id,
			metric_name, unit, weekday, time_slot, timezone, buffer_minutes,
			training_start, training_end, sample_count, valid_interval_count,
			statistics, calculation_version, computed_at, valid_from, valid_to,
			avg_duration, p95_duration, max_duration, window_start, window_end,
			zone_version_id, default_threshold
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16::jsonb, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26::uuid, $27)`,
		rec.BaselineID, rec.CameraID, rec.ChannelID, rec.ObjectType, rec.EventTypeID,
		rec.MetricName, rec.Unit, rec.Weekday, rec.TimeSlot, rec.Timezone, rec.BufferMinutes,
		rec.TrainingStart, rec.TrainingEnd, rec.SampleCount, rec.ValidIntervalCount,
		statsJSON, rec.CalculationVersion, rec.ComputedAt, rec.ValidFrom, rec.ValidTo,
		rec.Statistics.Avg, rec.Statistics.P95, rec.Statistics.Max, rec.TrainingStart, rec.TrainingEnd,
		rec.ZoneVersionID, rec.DefaultThreshold,
	)
	if err != nil {
		return fmt.Errorf("insert baseline: %w", err)
	}
	return nil
}

// WriteRecalculatedBaselines atomically closes prior open baselines for cameraID at recalcNow
// (retiring aged-out 0-sample contexts without deleting history) and inserts all newly
// recalculated baseline records as open rows in a single PostgreSQL transaction.
// Requirement: U2-14-17
func (r *PostgresRepository) WriteRecalculatedBaselines(ctx context.Context, cameraID string, recalcNow time.Time, recs []domain.BaselineRecord) error {
	if cameraID == "" {
		cameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if recalcNow.IsZero() {
		recalcNow = time.Now().UTC()
	} else {
		recalcNow = recalcNow.UTC()
	}

	type preparedBaseline struct {
		rec       domain.BaselineRecord
		statsJSON string
	}
	prepared := make([]preparedBaseline, 0, len(recs))
	for _, rec := range recs {
		rec.CameraID = cameraID
		rec = fillBaselineDefaults(rec)
		rec.ComputedAt = recalcNow
		rec.ValidFrom = recalcNow
		rec.ValidTo = nil

		if err := r.EnsureCameraChannel(ctx, rec.CameraID, rec.ChannelID); err != nil {
			return err
		}
		statsBytes, err := json.Marshal(rec.Statistics)
		if err != nil {
			return fmt.Errorf("marshal statistics: %w", err)
		}
		prepared = append(prepared, preparedBaseline{rec: rec, statsJSON: string(statsBytes)})
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if len(prepared) > 0 {
		_, err = tx.Exec(ctx, `
			UPDATE baselines
			SET valid_to = GREATEST($2, valid_from)
			WHERE camera_id = $1::uuid
			  AND (valid_to IS NULL OR valid_to > $2)`,
			cameraID, recalcNow,
		)
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE baselines
			SET valid_to = GREATEST($2, valid_from)
			WHERE camera_id = $1::uuid
			  AND calculation_version <> 'demo-stub-v1'
			  AND (valid_to IS NULL OR valid_to > $2)`,
			cameraID, recalcNow,
		)
	}
	if err != nil {
		return fmt.Errorf("close previous baselines: %w", err)
	}

	for _, item := range prepared {
		if err := insertBaselineTx(ctx, tx, item.rec, item.statsJSON); err != nil {
			return err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit recalculated baselines transaction: %w", err)
	}
	return nil
}

// WriteEvent persists a system event and its tracks, metrics, and baseline links without creating an anomaly record.
// Requirement: U2-19-01, U2-19-03, U2-19-04, U2-19-05
func (r *PostgresRepository) WriteEvent(ctx context.Context, event domain.EventRecord) error {
	if event.CameraID == "" {
		event.CameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if event.EventTypeID <= 0 {
		event.EventTypeID = 1
	}
	if event.EventID == "" {
		event.EventID = uuid.New().String()
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	if event.StartTime.IsZero() {
		event.StartTime = event.CreatedAt
	}
	if event.ObjectType == "" {
		event.ObjectType = "unknown"
	}

	if err := r.EnsureCameraChannel(ctx, event.CameraID, event.ChannelID); err != nil {
		return err
	}

	attrJSON := []byte("{}")
	if len(event.Attributes) > 0 {
		var err error
		attrJSON, err = json.Marshal(event.Attributes)
		if err != nil {
			return fmt.Errorf("marshal event attributes: %w", err)
		}
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin event transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := r.writeEventRows(ctx, tx, event, event.IsAnomaly, attrJSON); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit event transaction: %w", err)
	}

	return nil
}

// WriteAnomaly inserts an event (if not present), updates track links, associates baselines, and writes the anomaly record.
// Requirement: U2-19-01, U2-19-02, U2-19-04, U2-19-06, U2-19-07
func (r *PostgresRepository) WriteAnomaly(ctx context.Context, event domain.EventRecord, anomaly domain.AnomalyRecord) (bool, error) {
	if event.CameraID == "" {
		event.CameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if event.EventTypeID <= 0 {
		event.EventTypeID = 1
	}
	if event.EventID == "" {
		event.EventID = uuid.New().String()
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	if event.StartTime.IsZero() {
		event.StartTime = event.CreatedAt
	}
	if event.ObjectType == "" {
		event.ObjectType = "unknown"
	}
	if anomaly.AnomalyID == "" {
		anomaly.AnomalyID = uuid.New().String()
	}
	if anomaly.DetectedAt.IsZero() {
		anomaly.DetectedAt = time.Now().UTC()
	}
	if anomaly.RuleVersion == "" {
		anomaly.RuleVersion = "v1"
	}
	if anomaly.ScoreMethod == "" {
		anomaly.ScoreMethod = "percentile"
	}
	// A percentile anomaly whose rule takes no user's rule has the rule's own
	// threshold.
	if anomaly.ThresholdSource == "" && anomaly.ScoreMethod == "percentile" && anomaly.ThresholdValue != nil {
		anomaly.ThresholdSource = domain.OverrideDefault
		if anomaly.DefaultThreshold == nil {
			anomaly.DefaultThreshold = anomaly.ThresholdValue
		}
	}
	if anomaly.ObjectType == "" {
		anomaly.ObjectType = event.ObjectType
	}

	if err := r.EnsureCameraChannel(ctx, event.CameraID, event.ChannelID); err != nil {
		return false, err
	}

	attrJSON := []byte("{}")
	if len(event.Attributes) > 0 {
		var err error
		attrJSON, err = json.Marshal(event.Attributes)
		if err != nil {
			return false, fmt.Errorf("marshal event attributes: %w", err)
		}
	}

	// Link anomaly baseline in event_baselines if non-empty and not already present
	if strings.TrimSpace(anomaly.BaselineID) != "" && !slices.Contains(event.BaselineIDs, anomaly.BaselineID) {
		event.BaselineIDs = append(event.BaselineIDs, anomaly.BaselineID)
	}

	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin anomaly transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := r.writeEventRows(ctx, tx, event, true, attrJSON); err != nil {
		return false, err
	}

	// 3. Insert the first operational alarm; retries retain its original baseline/score.
	// Migration 000003 enforces event/category/rule uniqueness across baseline versions.
	// Migration 000006 allows nullable baseline_id for rule-based / boolean events without a baseline.
	tag, err := tx.Exec(ctx, `
		INSERT INTO anomalies (
			anomaly_id, event_id, baseline_id, anomaly_type,
			observed_value, threshold_value, score, score_method,
			rule_version, explanation, detected_at,
			channel_id, object_type, track_id, observed_duration, baseline_p95,
			threshold_source, default_threshold, severity
		)
		VALUES ($1::uuid, $2::uuid, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, NULLIF($17, ''), $18, NULLIF($19, ''))
		ON CONFLICT DO NOTHING`,
		anomaly.AnomalyID, event.EventID, anomaly.BaselineID, anomaly.AnomalyType,
		anomaly.ObservedValue, anomaly.ThresholdValue, anomaly.Score, anomaly.ScoreMethod,
		anomaly.RuleVersion, anomaly.Explanation, anomaly.DetectedAt,
		event.ChannelID, anomaly.ObjectType, event.TrackID, anomaly.ObservedValue, anomaly.BaselineP95,
		anomaly.ThresholdSource, anomaly.DefaultThreshold, anomaly.Severity,
	)
	if err != nil {
		return false, fmt.Errorf("insert anomaly: %w", err)
	}
	inserted := tag.RowsAffected() > 0
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit anomaly transaction: %w", err)
	}

	return inserted, nil
}

// UpdateSuddenCrowdAnomaly updates an existing sudden_crowd_disappearance anomaly (and its parent
// event's end_time, attributes, and metrics) within the active rolling 20-second window when the
// count decrease continues to grow. DetectedAt on the anomaly stays fixed at initial detection so
// frontend timeline grouping remains stable, while Found vs Updated distinguishes missing episodes
// (e.g. slot-boundary transitions) from idempotent replays.
// Requirement: U2-21-04, U2-21-05
func (r *PostgresRepository) UpdateSuddenCrowdAnomaly(ctx context.Context, update SuddenCrowdUpdate) (SuddenCrowdUpdateResult, error) {
	update = fillSuddenCrowdUpdateDefaults(update)
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return SuddenCrowdUpdateResult{}, fmt.Errorf("begin sudden crowd update transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	anomalyID, eventID, currentVal, found, err := findActiveSuddenCrowdAnomaly(ctx, tx, update)
	if err != nil || !found {
		return SuddenCrowdUpdateResult{Found: found}, err
	}
	if currentVal >= float64(update.PeakDecrease) {
		return SuddenCrowdUpdateResult{Found: true, Updated: false}, nil
	}

	if err := applySuddenCrowdUpdatesTx(ctx, tx, anomalyID, eventID, update); err != nil {
		return SuddenCrowdUpdateResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SuddenCrowdUpdateResult{}, fmt.Errorf("commit sudden crowd update transaction: %w", err)
	}
	return SuddenCrowdUpdateResult{Found: true, Updated: true}, nil
}

func fillSuddenCrowdUpdateDefaults(update SuddenCrowdUpdate) SuddenCrowdUpdate {
	if update.EventTypeID <= 0 {
		update.EventTypeID = 14
	}
	if update.CameraID == "" {
		update.CameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if update.ObjectType == "" {
		update.ObjectType = "unknown"
	}
	if update.WindowEnd.IsZero() {
		update.WindowEnd = time.Now().UTC()
	}
	return update
}

func findActiveSuddenCrowdAnomaly(ctx context.Context, tx DBTx, update SuddenCrowdUpdate) (string, string, float64, bool, error) {
	var anomalyID, eventID string
	var observedValue float64
	err := tx.QueryRow(ctx, `
		SELECT a.anomaly_id::text, a.event_id::text, a.observed_value
		FROM anomalies a
		JOIN events e ON e.event_id = a.event_id
		WHERE e.event_type_id = $1
		  AND a.anomaly_type = 'sudden_crowd_disappearance'
		  AND e.camera_id = $2::uuid
		  AND e.channel_id = $3
		  AND e.zone_version_id = $4::uuid
		  AND a.object_type = $5
		  AND COALESCE(e.end_time, e.created_at) >= $6
		  AND a.detected_at <= $7
		ORDER BY COALESCE(e.end_time, e.created_at) DESC
		LIMIT 1
		FOR UPDATE OF a`,
		update.EventTypeID, update.CameraID, update.ChannelID, update.ZoneVersionID,
		update.ObjectType, update.WindowStart, update.WindowEnd,
	).Scan(&anomalyID, &eventID, &observedValue)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", 0, false, nil
	}
	if err != nil {
		return "", "", 0, false, fmt.Errorf("find active sudden crowd anomaly: %w", err)
	}
	return anomalyID, eventID, observedValue, true, nil
}

func applySuddenCrowdUpdatesTx(ctx context.Context, tx DBTx, anomalyID, eventID string, update SuddenCrowdUpdate) error {
	// Keep anomalies.detected_at at the initial detection time so frontend hour grouping/sorting stays stable.
	_, err := tx.Exec(ctx, `
		UPDATE anomalies
		SET observed_value = $2,
		    observed_duration = $2,
		    score = $3,
		    explanation = $4,
		    threshold_value = COALESCE($5, threshold_value),
		    threshold_source = COALESCE($6, threshold_source),
		    default_threshold = $7,
		    baseline_id = NULLIF($8, '')::uuid,
		    score_method = COALESCE(NULLIF($9, ''), score_method),
		    baseline_p95 = $10
		WHERE anomaly_id = $1::uuid`,
		anomalyID, float64(update.PeakDecrease), update.Score, update.Explanation,
		update.ThresholdValue, update.ThresholdSource, update.DefaultThreshold, update.BaselineID,
		update.ScoreMethod, update.BaselineP95,
	)
	if err != nil {
		return fmt.Errorf("update sudden crowd anomaly: %w", err)
	}
	return updateSuddenCrowdEventAndMetrics(ctx, tx, eventID, update)
}

func updateSuddenCrowdEventAndMetrics(ctx context.Context, tx DBTx, eventID string, update SuddenCrowdUpdate) error {
	patch := map[string]any{
		"count_decrease": update.PeakDecrease,
		"highest_count":  update.HighestCount,
		"latest_count":   update.LatestCount,
		"window_end":     update.WindowEnd.Format(time.RFC3339Nano),
	}
	if update.DefaultThreshold != nil {
		patch["p99_threshold"] = *update.DefaultThreshold
	}
	attrPatch, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("marshal attribute patch: %w", err)
	}

	if update.DefaultThreshold != nil {
		_, err = tx.Exec(ctx, `
			UPDATE events
			SET end_time = GREATEST(end_time, $2),
			    attributes = attributes || $3::jsonb
			WHERE event_id = $1::uuid`,
			eventID, update.WindowEnd, string(attrPatch),
		)
	} else {
		_, err = tx.Exec(ctx, `
			UPDATE events
			SET end_time = GREATEST(end_time, $2),
			    attributes = (attributes || $3::jsonb) - 'p99_threshold'
			WHERE event_id = $1::uuid`,
			eventID, update.WindowEnd, string(attrPatch),
		)
	}
	if err != nil {
		return fmt.Errorf("update sudden crowd event: %w", err)
	}

	for _, m := range []struct {
		name  string
		value float64
	}{
		{"count_decrease", float64(update.PeakDecrease)},
		{"highest_count", float64(update.HighestCount)},
		{"latest_count", float64(update.LatestCount)},
	} {
		_, err = tx.Exec(ctx, `
			UPDATE event_metrics
			SET value = $2
			WHERE event_id = $1::uuid AND metric_name = $3`,
			eventID, m.value, m.name,
		)
		if err != nil {
			return fmt.Errorf("update sudden crowd %s metric: %w", m.name, err)
		}
	}

	if update.DefaultThreshold != nil {
		_, err = tx.Exec(ctx, `
			INSERT INTO event_metrics (event_id, metric_name, value, unit)
			VALUES ($1::uuid, 'p99_threshold', $2, 'objects')
			ON CONFLICT (event_id, metric_name) DO UPDATE SET value = EXCLUDED.value`,
			eventID, *update.DefaultThreshold,
		)
		if err != nil {
			return fmt.Errorf("upsert sudden crowd p99_threshold metric: %w", err)
		}
	} else {
		_, err = tx.Exec(ctx, `
			DELETE FROM event_metrics
			WHERE event_id = $1::uuid AND metric_name = 'p99_threshold'`,
			eventID,
		)
		if err != nil {
			return fmt.Errorf("delete sudden crowd p99_threshold metric: %w", err)
		}
	}

	if update.BaselineID != nil && *update.BaselineID != "" {
		_, err = tx.Exec(ctx, `
			INSERT INTO event_baselines (event_id, baseline_id)
			VALUES ($1::uuid, $2::uuid)
			ON CONFLICT DO NOTHING`,
			eventID, *update.BaselineID,
		)
		if err != nil {
			return fmt.Errorf("insert sudden crowd event baseline: %w", err)
		}
	}
	return nil
}

func (r *PostgresRepository) writeEventRows(ctx context.Context, tx DBTx, event domain.EventRecord, isAnomaly bool, attrJSON []byte) error {
	// 1. Insert Event
	var eventTag pgconn.CommandTag
	var err error
	// The zone, and a line crossing's line, are added only when set.
	columns := "event_id, event_type_id, camera_id, channel_id, start_time, end_time, attributes, created_at, is_anomaly"
	values := "$1::uuid, $2, $3::uuid, $4, $5, $6, $7::jsonb, $8, $9"
	args := []any{
		event.EventID, event.EventTypeID, event.CameraID, event.ChannelID,
		event.StartTime, event.EndTime, string(attrJSON), event.CreatedAt, isAnomaly,
	}
	for _, place := range []struct {
		column string
		id     *string
	}{{"zone_version_id", event.ZoneVersionID}, {"line_version_id", event.LineVersionID}} {
		if place.id == nil {
			continue
		}
		args = append(args, *place.id)
		columns += ", " + place.column
		values += fmt.Sprintf(", $%d::uuid", len(args))
	}
	eventTag, err = tx.Exec(ctx, `
		INSERT INTO events (`+columns+`)
		VALUES (`+values+`)
		ON CONFLICT (event_id) DO NOTHING`, args...)
	if err != nil {
		return fmt.Errorf("insert event: %w", err)
	}
	// An existing event keeps the metrics and tracks of its first write; relinking
	// would attach e.g. a second receiver to a handover whose attributes name the first.
	newEvent := eventTag.RowsAffected() > 0
	if !newEvent && isAnomaly {
		_, err := tx.Exec(ctx, `
			UPDATE events SET is_anomaly = TRUE WHERE event_id = $1::uuid AND is_anomaly = FALSE`,
			event.EventID,
		)
		if err != nil {
			return fmt.Errorf("update event anomaly status: %w", err)
		}
	}
	if newEvent {
		if err := insertEventMetrics(ctx, tx, event.EventID, event.Metrics); err != nil {
			return err
		}
	}

	// 2. Link observation track(s). A track can have several events written in any
	// order, so its row only ever widens to cover them.
	if newEvent && len(event.AssociatedTracks) > 0 {
		for _, assoc := range event.AssociatedTracks {
			if strings.TrimSpace(assoc.SourceTrackID) == "" {
				continue
			}
			var trackUUID string
			err = tx.QueryRow(ctx, `
				INSERT INTO tracks (
					track_id, source_track_id, camera_id, channel_id,
					object_type, start_time, end_time
				)
				VALUES (gen_random_uuid(), $1, $2::uuid, $3, $4, $5, $6)
				ON CONFLICT (camera_id, channel_id, source_track_id)
				DO UPDATE SET start_time = LEAST(tracks.start_time, EXCLUDED.start_time),
					end_time = GREATEST(tracks.end_time, EXCLUDED.end_time)
				RETURNING track_id::text`,
				assoc.SourceTrackID, event.CameraID, event.ChannelID,
				assoc.ObjectType, event.StartTime, event.EndTime,
			).Scan(&trackUUID)
			if err != nil {
				return fmt.Errorf("write associated track %q: %w", assoc.SourceTrackID, err)
			}

			role := assoc.Role
			if role == "" {
				role = "subject"
			}
			_, err = tx.Exec(ctx, `
				INSERT INTO event_tracks (event_id, track_id, role)
				VALUES ($1::uuid, $2::uuid, $3)
				ON CONFLICT (event_id, track_id) DO NOTHING`,
				event.EventID, trackUUID, role,
			)
			if err != nil {
				return fmt.Errorf("link event track (%s): %w", role, err)
			}
		}
	} else if newEvent && event.TrackID != "" {
		var trackUUID string
		err = tx.QueryRow(ctx, `
			INSERT INTO tracks (
				track_id, source_track_id, camera_id, channel_id,
				object_type, start_time, end_time
			)
			VALUES (gen_random_uuid(), $1, $2::uuid, $3, $4, $5, $6)
			ON CONFLICT (camera_id, channel_id, source_track_id)
			DO UPDATE SET start_time = LEAST(tracks.start_time, EXCLUDED.start_time),
				end_time = GREATEST(tracks.end_time, EXCLUDED.end_time)
			RETURNING track_id::text`,
			event.TrackID, event.CameraID, event.ChannelID,
			event.ObjectType, event.StartTime, event.EndTime,
		).Scan(&trackUUID)

		if err != nil {
			return fmt.Errorf("write track: %w", err)
		}
		_, err = tx.Exec(ctx, `
				INSERT INTO event_tracks (event_id, track_id, role)
				VALUES ($1::uuid, $2::uuid, 'subject')
				ON CONFLICT (event_id, track_id) DO NOTHING`,
			event.EventID, trackUUID,
		)
		if err != nil {
			return fmt.Errorf("link event track: %w", err)
		}
	}

	// 3. Link statistical baselines in event_baselines (U2-19-04, U2-19-05).
	return insertEventBaselines(ctx, tx, event.EventID, event.BaselineIDs)
}

// insertEventBaselines associates an event with the statistical baselines used to evaluate it.
// Requirement: U2-19-04, U2-19-05
func insertEventBaselines(ctx context.Context, tx DBTx, eventID string, baselineIDs []string) error {
	seen := make(map[string]bool, len(baselineIDs))
	for _, id := range baselineIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		_, err := tx.Exec(ctx, `
			INSERT INTO event_baselines (event_id, baseline_id)
			VALUES ($1::uuid, $2::uuid)
			ON CONFLICT (event_id, baseline_id) DO NOTHING`,
			eventID, trimmed,
		)
		if err != nil {
			return fmt.Errorf("link event baseline %q: %w", trimmed, err)
		}
	}
	return nil
}

// insertEventMetrics persists measured metric rows for an event. Retries keep
// the first written values via ON CONFLICT DO NOTHING.
func insertEventMetrics(ctx context.Context, tx DBTx, eventID string, metrics []domain.EventMetric) error {
	for _, metric := range metrics {
		if math.IsNaN(metric.Value) || math.IsInf(metric.Value, 0) {
			return fmt.Errorf("invalid non-finite event metric %q: %v", metric.Name, metric.Value)
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO event_metrics (event_id, metric_name, value, unit)
			VALUES ($1::uuid, $2, $3, $4)
			ON CONFLICT (event_id, metric_name) DO NOTHING`,
			eventID, metric.Name, metric.Value, metric.Unit,
		)
		if err != nil {
			return fmt.Errorf("insert event metric %q: %w", metric.Name, err)
		}
	}
	return nil
}

// EnsureZone creates or finds a zone by camera_id, channel_id, and name.
// Requirement: U2-14-09
func (r *PostgresRepository) EnsureZone(ctx context.Context, cameraID, channelID, name string) (string, error) {
	if cameraID == "" {
		cameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	if err := r.EnsureCameraChannel(ctx, cameraID, channelID); err != nil {
		return "", err
	}

	var zoneID string
	err := r.pool.QueryRow(ctx, `
		SELECT zone_id::text FROM zones
		WHERE camera_id = $1::uuid AND channel_id = $2 AND name = $3
		LIMIT 1`,
		cameraID, channelID, name,
	).Scan(&zoneID)
	if err == nil {
		return zoneID, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("check existing zone: %w", err)
	}

	err = r.pool.QueryRow(ctx, `
		INSERT INTO zones (camera_id, channel_id, name)
		VALUES ($1::uuid, $2, $3)
		RETURNING zone_id::text`,
		cameraID, channelID, name,
	).Scan(&zoneID)
	if err != nil {
		return "", fmt.Errorf("insert zone: %w", err)
	}
	return zoneID, nil
}

// CreateZoneVersion creates a new versioned polygonal boundary for a zone.
// Requirement: U2-14-09
func (r *PostgresRepository) CreateZoneVersion(ctx context.Context, zoneID string, version int, polygon []geometry.Position, validFrom time.Time, validTo *time.Time) (string, error) {
	if validFrom.IsZero() {
		validFrom = time.Now().UTC()
	} else {
		validFrom = validFrom.UTC()
	}
	if validTo != nil {
		t := validTo.UTC()
		validTo = &t
	}
	polyBytes, err := json.Marshal(polygon)
	if err != nil {
		return "", fmt.Errorf("marshal polygon: %w", err)
	}

	var versionID string
	err = r.pool.QueryRow(ctx, `
		INSERT INTO zone_versions (zone_id, version_number, polygon, valid_from, valid_to)
		VALUES ($1::uuid, $2, $3::jsonb, $4, $5)
		RETURNING zone_version_id::text`,
		zoneID, version, string(polyBytes), validFrom, validTo,
	).Scan(&versionID)
	if err != nil {
		return "", fmt.Errorf("create zone version: %w", err)
	}
	return versionID, nil
}

// ActiveZoneVersions retrieves all active zone versions for cameraID and channelID at timestamp `at`.
// Requirement: U2-14-09
func (r *PostgresRepository) ActiveZoneVersions(ctx context.Context, cameraID, channelID string, at time.Time) ([]domain.ZoneVersion, error) {
	if at.IsZero() {
		at = time.Now().UTC()
	} else {
		at = at.UTC()
	}
	return r.queryZoneVersions(ctx, cameraID, channelID, `
		SELECT zv.zone_version_id::text, zv.zone_id::text, zv.version_number,
		       zv.polygon::text, zv.origin, zv.created_at, zv.confirmed_at,
		       zv.valid_from, zv.valid_to
		FROM zone_versions zv
		JOIN zones z ON z.zone_id = zv.zone_id
		WHERE z.camera_id = $1::uuid
		  AND z.channel_id = $2
		  AND zv.valid_from <= $3
		  AND (zv.valid_to IS NULL OR zv.valid_to > $3)
		ORDER BY zv.version_number DESC`, at)
}

// ZoneVersionsInWindow retrieves all zone versions for cameraID and channelID whose validity
// interval overlaps [start, end).
// Requirement: U2-14-09
func (r *PostgresRepository) ZoneVersionsInWindow(ctx context.Context, cameraID, channelID string, start, end time.Time) ([]domain.ZoneVersion, error) {
	return r.queryZoneVersions(ctx, cameraID, channelID, `
		SELECT zv.zone_version_id::text, zv.zone_id::text, zv.version_number,
		       zv.polygon::text, zv.origin, zv.created_at, zv.confirmed_at,
		       zv.valid_from, zv.valid_to
		FROM zone_versions zv
		JOIN zones z ON z.zone_id = zv.zone_id
		WHERE z.camera_id = $1::uuid
		  AND z.channel_id = $2
		  AND zv.valid_from < $4
		  AND (zv.valid_to IS NULL OR zv.valid_to > $3)
		ORDER BY zv.version_number DESC`, start.UTC(), end.UTC())
}

func (r *PostgresRepository) queryZoneVersions(ctx context.Context, cameraID, channelID, query string, timeArgs ...any) ([]domain.ZoneVersion, error) {
	if cameraID == "" {
		cameraID = "00000000-0000-0000-0000-0000000000c1"
	}
	args := make([]any, 0, 2+len(timeArgs))
	args = append(args, cameraID, channelID)
	args = append(args, timeArgs...)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query active zone versions: %w", err)
	}
	defer rows.Close()

	var versions []domain.ZoneVersion
	for rows.Next() {
		var zv domain.ZoneVersion
		var polyStr string
		if err := rows.Scan(
			&zv.ZoneVersionID, &zv.ZoneID, &zv.VersionNumber,
			&polyStr, &zv.Origin, &zv.CreatedAt, &zv.ConfirmedAt,
			&zv.ValidFrom, &zv.ValidTo,
		); err != nil {
			return nil, fmt.Errorf("scan active zone version: %w", err)
		}
		if err := json.Unmarshal([]byte(polyStr), &zv.Polygon); err != nil {
			return nil, fmt.Errorf("unmarshal zone version polygon: %w", err)
		}
		versions = append(versions, zv)
	}
	return versions, rows.Err()
}

// LineVersionsInWindow returns the line versions of cameraID and channelID whose
// validity overlaps [start, end), for line crossings (T2-28).
// Requirement: U2-28-02
func (r *PostgresRepository) LineVersionsInWindow(ctx context.Context, cameraID, channelID string, start, end time.Time) ([]domain.LineVersion, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT lv.line_version_id::text, lv.line_id::text, lv.version_number,
		       lv.points::text, lv.origin, lv.created_at, lv.confirmed_at,
		       lv.valid_from, lv.valid_to, l.tailgating_enabled
		FROM line_versions lv
		JOIN lines l ON l.line_id = lv.line_id
		WHERE l.camera_id = $1::uuid
		  AND l.channel_id = $2
		  AND lv.valid_from < $4
		  AND (lv.valid_to IS NULL OR lv.valid_to > $3)
		ORDER BY lv.version_number DESC`, cameraID, channelID, start.UTC(), end.UTC())
	if err != nil {
		return nil, fmt.Errorf("query line versions: %w", err)
	}
	defer rows.Close()
	var versions []domain.LineVersion
	for rows.Next() {
		var lv domain.LineVersion
		var points string
		if err := rows.Scan(
			&lv.LineVersionID, &lv.LineID, &lv.VersionNumber,
			&points, &lv.Origin, &lv.CreatedAt, &lv.ConfirmedAt,
			&lv.ValidFrom, &lv.ValidTo, &lv.TailgatingEnabled,
		); err != nil {
			return nil, fmt.Errorf("scan line version: %w", err)
		}
		if err := json.Unmarshal([]byte(points), &lv.Points); err != nil {
			return nil, fmt.Errorf("unmarshal line version points: %w", err)
		}
		versions = append(versions, lv)
	}
	return versions, rows.Err()
}

// Ping checks that PostgreSQL answers on a connection from the pool.
func (r *PostgresRepository) Ping(ctx context.Context) error {
	return r.pool.Ping(ctx)
}

// Close releases the connection pool.
func (r *PostgresRepository) Close() {
	r.pool.Close()
}
