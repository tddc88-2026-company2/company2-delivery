package processor

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"gitlab.liu.se/tddc88-2026/company2/part2/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part2/internal/repository"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type receiptWriter struct {
	mockWriter
	fail string
}

func (w *receiptWriter) WriteAnomaly(ctx context.Context, e domain.EventRecord, a domain.AnomalyRecord) (bool, error) {
	if w.fail == "anomaly" {
		return false, fmt.Errorf("anomaly failed")
	}
	return w.mockWriter.WriteAnomaly(ctx, e, a)
}

func (w *receiptWriter) ThresholdOverride(context.Context, repository.OverrideLookup) (domain.ThresholdOverride, bool, error) {
	return domain.ThresholdOverride{OverrideID: "ignore", Mode: domain.OverrideIgnore}, w.fail == "ignore", nil
}

type receiptReader struct {
	mockReader
	failLate     bool
	failHandover bool
}

// QueryBagPickups fails the bag stages, which a cycle reads once for all
// cameras: the pickup and handover stages share this read.
func (r *receiptReader) QueryBagPickups(ctx context.Context, start, end time.Time) ([]repository.BagPickup, error) {
	if r.failHandover {
		return nil, fmt.Errorf("handover stage failed")
	}
	return r.mockReader.QueryBagPickups(ctx, start, end)
}

func (r *receiptReader) QueryBagLefts(ctx context.Context, start, end time.Time) ([]repository.BagLeft, error) {
	if r.failLate {
		return nil, fmt.Errorf("late stage failed")
	}
	return r.mockReader.QueryBagLefts(ctx, start, end)
}

func TestProcessingReceipts(t *testing.T) {
	for _, mode := range []string{"disabled", "normal", "ignore", "stub", "baseline", "anomaly", "late", "handover"} {
		t.Run(mode, func(t *testing.T) {
			now := time.Date(2026, 11, 9, 12, 1, 0, 0, time.UTC)
			// Receipts follow zone dwell: one track inside zone A for its whole life.
			duration := 2.0
			if mode == "anomaly" {
				duration = 100
			}
			end := now.Add(-time.Minute)
			start := end.Add(-time.Duration(duration * float64(time.Second)))
			reader := &receiptReader{mockReader: mockReader{
				durations:  []repository.TrackDuration{{ChannelID: "1", ObjectType: "human", TrackID: "run-normal", Duration: duration, Time: end}},
				zoneEvents: []repository.ZoneEvent{zoneEvent("run-normal", testZoneA, true, start)},
			}, failLate: mode == "late", failHandover: mode == "handover"}
			writer := &receiptWriter{fail: mode}
			writer.zoneVersions = testZoneVersions(now.AddDate(0, -1, 0))
			zoneVersion := testZoneAVersion
			// Recalculation persisted this learned baseline before evaluation.
			// Its timestamps/statistics must survive unchanged in the receipt.
			local := now.In(mustReceiptLocation(t))
			validIntervals := int64(3)
			baseline := domain.BaselineRecord{
				CameraID: "camera", ChannelID: "1", ObjectType: "human", ZoneVersionID: &zoneVersion,
				EventTypeID: dwellEventTypeID, MetricName: "zone_dwell_duration", Unit: "seconds",
				Weekday: ISOWeekday(local), TimeSlot: TimeSlot(local),
				Timezone: "Europe/Stockholm", BufferMinutes: 60,
				TrainingStart: now.AddDate(0, -4, 0), TrainingEnd: now.Add(-3 * time.Hour),
				SampleCount: 12, ValidIntervalCount: &validIntervals,
				Statistics:         domain.BaselineStatistics{Avg: 30, P50: 20, P95: 40, P99: 50, Min: 10, Max: 60},
				CalculationVersion: "v1", ComputedAt: now.Add(-2 * time.Hour), ValidFrom: now.Add(-2 * time.Hour),
			}
			if mode != "stub" {
				if err := writer.WriteRecalculatedBaselines(context.Background(), "camera", baseline.ComputedAt, []domain.BaselineRecord{baseline}); err != nil {
					t.Fatal(err)
				}
				baseline = writer.baselines[0]
			}
			if mode == "baseline" {
				writer.latestErr = fmt.Errorf("baseline read failed")
			}
			core, logs := observer.New(zap.InfoLevel)
			p := New(reader, writer, "camera", "Europe/Stockholm", 60, 4, true, zap.New(core))
			p.rules = []Rule{ZoneDwellRule{}}
			p.now = func() time.Time { return now }
			p.SetProcessingReceipts(mode != "disabled")
			err := p.Run(context.Background())
			failed := mode == "baseline" || mode == "anomaly" || mode == "late" || mode == "handover"
			if (err != nil) != failed {
				t.Fatalf("error=%v", err)
			}
			completed := logs.FilterMessage("processing_cycle_completed").All()
			groups := logs.FilterMessage("processing_group").All()
			if failed || mode == "disabled" {
				if len(completed) != 0 {
					t.Fatal("unsuccessful/disabled cycle emitted completion")
				}
				// A cycle reads InfluxDB before it evaluates, so a failed
				// read leaves no group evidence.
				if (mode == "late" || mode == "handover") && len(groups) != 0 {
					t.Fatal("group evidence from a cycle whose read failed")
				}
				return
			}
			if len(completed) != 1 || len(groups) != 1 {
				t.Fatalf("missing receipts: %+v", logs.All())
			}
			if mode == "stub" {
				baseline = writer.baselines[0]
			}
			first := groups[0].ContextMap()
			b := first["baseline"].(domain.BaselineRecord)
			if !reflect.DeepEqual(b, baseline) || first["cycle_id"] != completed[0].ContextMap()["cycle_id"] {
				t.Fatal("wrong baseline or cycle link")
			}
			if len(writer.baselines) != 1 {
				t.Fatal("evaluation wrote another baseline")
			}
			// The zone entry itself is flagged by its own rule (rule_trigger).
			for _, a := range writer.anomalies {
				if a.AnomalyType != "entered_zone" {
					t.Fatalf("normal track generated anomaly: %+v", a)
				}
			}
			now = now.Add(time.Second)
			if err := p.Run(context.Background()); err != nil {
				t.Fatal(err)
			}
			groups = logs.FilterMessage("processing_group").All()
			second := groups[1].ContextMap()
			if first["cycle_id"] == second["cycle_id"] {
				t.Fatal("cycle ID reused")
			}
			if !reflect.DeepEqual(second["baseline"].(domain.BaselineRecord), baseline) || len(writer.baselines) != 1 {
				t.Fatal("unchanged baseline was not reused")
			}
		})
	}
}

// Production's zap.Time encoder uses epoch seconds. Receipt timestamps must
// instead preserve nanosecond RFC3339 strings for the independent verifier.
func TestReceiptWindowTimestampFormat(t *testing.T) {
	now := time.Date(2026, 11, 9, 12, 0, 0, 123456789, time.UTC)
	core, logs := observer.New(zap.InfoLevel)
	p := New(&mockReader{}, &mockWriter{}, "camera", "UTC", 60, 4, false, zap.New(core))
	p.now = func() time.Time { return now }
	p.SetProcessingReceipts(true)
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	fields := logs.FilterMessage("processing_cycle_completed").All()[0].ContextMap()
	for _, key := range []string{"window_start", "window_end"} {
		value, ok := fields[key].(string)
		if !ok {
			t.Fatalf("%s is not a timestamp string: %v", key, fields[key])
		}
		if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
			t.Fatal(err)
		}
	}
}

func mustReceiptLocation(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}
