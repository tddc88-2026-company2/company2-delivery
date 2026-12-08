package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"
)

// ZoneObjectCount is one T1-18 zone_object_count event: the new number of objects of
// a class inside a zone. It describes a zone, so it has no track ID.
type ZoneObjectCount struct {
	CameraID   string
	EventID    string
	ChannelID  string
	ZoneID     string
	ObjectType string
	Count      int
	Time       time.Time
	// Reason is ZoneCountReasonStreamLost when Part 1 wrote the count because
	// the camera channel stopped sending and its tracks were ended, and
	// empty for a count from a frame. QueryLatestZoneObjectCounts leaves it
	// empty.
	Reason string
}

// ZoneCountReasonStreamLost is the reason field of a zone_object_count that
// Part 1 wrote after the camera channel sent nothing for a while: the
// objects were not seen to leave, the stream stopped.
const ZoneCountReasonStreamLost = "stream_lost"

// QueryZoneObjectCounts retrieves the zone_object_count events within the given window.
// Events without a zone ID or a non-negative numeric count are skipped.
// Requirements: U2-21-01, U2-22-01
func (r *InfluxDBReader) QueryZoneObjectCounts(ctx context.Context, start, stop time.Time) ([]ZoneObjectCount, error) {
	events, err := r.queryEvents(ctx, eventFilter{
		EventType: "zone_object_count",
		Fields:    []string{"zone_id", "object_count", "event_id", "reason"},
		Start:     start,
		Stop:      stop,
	})
	if err != nil {
		return nil, err
	}
	var counts []ZoneObjectCount
	for _, event := range events {
		zoneID, _ := event.Fields["zone_id"].(string)
		n, ok := zoneObjectCount(zoneID, event.Fields["object_count"])
		if !ok {
			continue
		}
		eventID, _ := event.Fields["event_id"].(string)
		reason, _ := event.Fields["reason"].(string)
		counts = append(counts, ZoneObjectCount{
			CameraID:   event.CameraID,
			EventID:    eventID,
			ChannelID:  event.ChannelID,
			ZoneID:     zoneID,
			ObjectType: event.ObjectType,
			Count:      n,
			Time:       event.Time,
			Reason:     reason,
		})
	}
	return counts, nil
}

// zoneObjectCount returns the count of a zone_object_count row. ok is false
// for a row without a zone ID or whose count is not a non-negative number.
func zoneObjectCount(zoneID string, value any) (n int, ok bool) {
	switch v := value.(type) {
	case int64:
		n = int(v)
	case float64:
		n = int(v)
	default:
		return 0, false
	}
	return n, strings.TrimSpace(zoneID) != "" && n >= 0
}

// QueryLatestZoneObjectCounts returns the last zone_object_count event of each
// series in [from, before): one per camera, channel, zone and class, which are
// all tags. The zone count rules take the count each zone and class had before
// their short raw read from it, instead of reading every count of the day
// before. The query reads only object_count and reason and ends in
// last(), which InfluxDB runs in its storage engine, so it returns one row per
// series and field however many counts the range holds.
//
// Part 1 writes reason only on a count marked ZoneCountReasonStreamLost, so a
// series whose last reason has the time of its last count ends in such a
// count. For it the marked count is returned with Reason set, after the
// last count before it. Those are read with one last() per such series, all
// in one more query, so an outage of many cameras costs one query. The rules
// then see what they would see in the raw read: the rise rules pass over the
// marked count and compare with the one before it, and the crowd rule sees the
// marked 0 between the count before the outage and the counts after it.
// Part 1 writes a marked count only after a drop, so two marked counts never
// follow each other.
//
// Rows are skipped like in QueryZoneObjectCounts, so a series whose last count
// is invalid gives no row. The rows have no EventID.
// Requirements: U2-20-01, U2-21-01, U2-22-01
func (r *InfluxDBReader) QueryLatestZoneObjectCounts(ctx context.Context, from, before time.Time) ([]ZoneObjectCount, error) {
	// OSS InfluxDB 2.7 has no query parameters, so the bucket placed in the
	// Flux text must be a literal identifier.
	if !safeBucket.MatchString(r.bucket) {
		return nil, fmt.Errorf("invalid InfluxDB bucket name")
	}
	if from.IsZero() || !before.After(from) {
		return nil, fmt.Errorf("query requires a nonempty start/stop interval")
	}
	rows, err := r.lastZoneCountRows(ctx, r.lastZoneCountQuery(from, before, nil, `r._field == "object_count" or r._field == "reason"`))
	if err != nil {
		return nil, err
	}

	type last struct {
		count, reason *zoneCountRow
	}
	var order []zoneCountSeries
	bySeries := make(map[zoneCountSeries]*last)
	for i := range rows {
		row := &rows[i]
		l := bySeries[row.series]
		if l == nil {
			l = &last{}
			bySeries[row.series] = l
			order = append(order, row.series)
		}
		if row.field == "reason" {
			l.reason = row
		} else {
			l.count = row
		}
	}

	// The series that end in a marked count, and the time of that count.
	marked := make(map[zoneCountSeries]time.Time)
	var markedOrder []zoneCountSeries
	for _, series := range order {
		l := bySeries[series]
		if l.count == nil || l.reason == nil {
			continue
		}
		if reason, _ := l.reason.value.(string); reason == ZoneCountReasonStreamLost && l.reason.time.Equal(l.count.time) {
			marked[series] = l.count.time
			markedOrder = append(markedOrder, series)
		}
	}
	// The count before each marked count, all in one query, so an outage of
	// many cameras costs one more query rather than one per series.
	prior := make(map[zoneCountSeries]zoneCountRow)
	if len(markedOrder) > 0 {
		var flux strings.Builder
		for i, series := range markedOrder {
			flux.WriteString(r.lastZoneCountQuery(from, marked[series], &series, `r._field == "object_count"`))
			fmt.Fprintf(&flux, "  |> yield(name: \"prior%d\")\n", i)
		}
		rows, err := r.lastZoneCountRows(ctx, flux.String())
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if _, ok := marked[row.series]; ok && row.field == "object_count" {
				prior[row.series] = row
			}
		}
	}

	var counts []ZoneObjectCount
	for _, series := range order {
		l := bySeries[series]
		if l.count == nil {
			continue
		}
		count, ok := r.zoneCountFromRow(*l.count)
		if !ok {
			continue
		}
		if _, ok := marked[series]; ok {
			count.Reason = ZoneCountReasonStreamLost
			if row, ok := prior[series]; ok {
				if before, ok := r.zoneCountFromRow(row); ok {
					counts = append(counts, before)
				}
			}
		}
		counts = append(counts, count)
	}
	return counts, nil
}

// zoneCountSeries is the tags of one zone_object_count series, as stored.
type zoneCountSeries struct {
	camera, channel, zone, class string
}

// zoneCountRow is one row of a last() over zone_object_count.
type zoneCountRow struct {
	series zoneCountSeries
	field  string
	value  any
	time   time.Time
}

// lastZoneCountQuery is a last() of the fields that match fieldFilter over
// zone_object_count in [from, before), for every series or only for series.
func (r *InfluxDBReader) lastZoneCountQuery(from, before time.Time, series *zoneCountSeries, fieldFilter string) string {
	var flux strings.Builder
	fmt.Fprintf(&flux, "from(bucket: %q)\n", r.bucket)
	fmt.Fprintf(&flux, "  |> range(start: time(v: %q), stop: time(v: %q))\n",
		from.UTC().Format(time.RFC3339Nano), before.UTC().Format(time.RFC3339Nano))
	flux.WriteString("  |> filter(fn: (r) => r._measurement == \"track_events\")\n")
	flux.WriteString("  |> filter(fn: (r) => r.event_type == \"zone_object_count\")\n")
	flux.WriteString(r.cameraFilter())
	if series != nil {
		fmt.Fprintf(&flux, "  |> filter(fn: (r) => r.channel_id == %q and r.zone_id == %q and r.object_type == %q)\n",
			series.channel, series.zone, series.class)
		if series.camera == "" {
			flux.WriteString("  |> filter(fn: (r) => not exists r.camera_id)\n")
		} else {
			fmt.Fprintf(&flux, "  |> filter(fn: (r) => r.camera_id == %q)\n", series.camera)
		}
	}
	fmt.Fprintf(&flux, "  |> filter(fn: (r) => %s)\n", fieldFilter)
	flux.WriteString("  |> last()\n")
	return flux.String()
}

// lastZoneCountRows runs a lastZoneCountQuery.
func (r *InfluxDBReader) lastZoneCountRows(ctx context.Context, flux string) ([]zoneCountRow, error) {
	result, err := r.queryAPI.Query(ctx, flux)
	if err != nil {
		return nil, fmt.Errorf("influxdb query: %w", err)
	}
	defer func() {
		if err := result.Close(); err != nil {
			r.logger.Warn("close InfluxDB query result", zap.Error(err))
		}
	}()
	var rows []zoneCountRow
	for result.Next() {
		record := result.Record()
		tag := func(key string) string {
			v, _ := record.ValueByKey(key).(string)
			return v
		}
		rows = append(rows, zoneCountRow{
			series: zoneCountSeries{camera: tag("camera_id"), channel: tag("channel_id"), zone: tag("zone_id"), class: tag("object_type")},
			field:  record.Field(),
			value:  record.Value(),
			time:   record.Time(),
		})
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("influxdb result iteration: %w", err)
	}
	return rows, nil
}

// zoneCountFromRow is an object_count row as a ZoneObjectCount. ok is false for
// a row skipped like in QueryZoneObjectCounts.
func (r *InfluxDBReader) zoneCountFromRow(row zoneCountRow) (ZoneObjectCount, bool) {
	channel := strings.TrimSpace(row.series.channel)
	if channel == "" {
		r.logger.Warn("skipping event with missing or empty channel ID",
			zap.String("event_type", "zone_object_count"), zap.Time("time", row.time))
		return ZoneObjectCount{}, false
	}
	n, ok := zoneObjectCount(row.series.zone, row.value)
	if !ok {
		return ZoneObjectCount{}, false
	}
	camera, ok := r.rowCamera(row.series.camera)
	if !ok {
		return ZoneObjectCount{}, false
	}
	return ZoneObjectCount{
		CameraID:   camera,
		ChannelID:  channel,
		ZoneID:     row.series.zone,
		ObjectType: row.series.class,
		Count:      n,
		Time:       row.time,
	}, true
}
