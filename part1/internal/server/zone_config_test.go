package server

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"gitlab.liu.se/tddc88-2026/company2/part1/internal/domain"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/processor"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/videohub"
	"gitlab.liu.se/tddc88-2026/company2/part1/internal/zoneconfig"
	ingestionv1 "gitlab.liu.se/tddc88-2026/company2/proto/ingestion"
	part1_part3 "gitlab.liu.se/tddc88-2026/company2/proto/part1-part3"
)

const zoneCamera = "00000000-0000-0000-0000-0000000000c1"

// eventRepo is a repository.TrackRepository that keeps the events written.
type eventRepo struct {
	mu     sync.Mutex
	events []domain.EventRecord
}

func (r *eventRepo) Write(context.Context, domain.TrackObservation) error { return nil }
func (r *eventRepo) WriteFeature(context.Context, domain.TrackFeature) error {
	return nil
}
func (r *eventRepo) Close() {}

func (r *eventRepo) WriteEvent(_ context.Context, e domain.EventRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}

func (r *eventRepo) zonesOf(eventType string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var zones []string
	for _, e := range r.events {
		if e.EventType == eventType {
			zones = append(zones, e.ZoneID)
		}
	}
	return zones
}

// zoneTestServer is Part 1's gRPC server with a real processor and zone
// store, and clients for Part 3 and ingestion.
type zoneTestServer struct {
	zones     part1_part3.ZoneConfigServiceClient
	ingestion ingestionv1.IngestionServiceClient
	store     *zoneconfig.Store
	repo      *eventRepo
}

func setupZoneTestServer(t *testing.T) *zoneTestServer {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	repo := &eventRepo{}
	proc := processor.New(repo, zap.NewNop(), processor.MotionConfig{
		Window:            500 * time.Millisecond,
		MicroEventClasses: map[string]bool{"human": true},
		LostTrackTimeout:  time.Second,
	})
	store := zoneconfig.New()
	proc.SetZoneSource(store)
	srv := New("0", proc, videohub.New(0), store, nil, zap.NewNop())
	go func() {
		_ = srv.server.Serve(lis)
	}()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		srv.Stop()
		t.Fatalf("failed to dial: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		srv.Stop()
	})
	return &zoneTestServer{
		zones:     part1_part3.NewZoneConfigServiceClient(conn),
		ingestion: ingestionv1.NewIngestionServiceClient(conn),
		store:     store,
		repo:      repo,
	}
}

// squareZone is a square in the middle of the image of zoneCamera, channel 1.
func squareZone(id string) *part1_part3.Zone {
	return &part1_part3.Zone{
		ZoneId:    id,
		CameraId:  zoneCamera,
		ChannelId: "1",
		Polygon: []*part1_part3.Point{
			{X: 0.25, Y: 0.25}, {X: 0.75, Y: 0.25}, {X: 0.75, Y: 0.75}, {X: 0.25, Y: 0.75},
		},
	}
}

func replace(t *testing.T, s *zoneTestServer, cfg *part1_part3.ZoneConfig) *part1_part3.ReplaceZoneConfigResponse {
	t.Helper()
	resp, err := s.zones.ReplaceZoneConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("ReplaceZoneConfig: %v", err)
	}
	return resp
}

func heldZoneIDs(s *zoneTestServer) []string {
	var ids []string
	for _, z := range s.store.Zones(zoneCamera, "1", time.Time{}) {
		ids = append(ids, z.ZoneID)
	}
	return ids
}

func TestU1_04_04_ReplaceZoneConfigReplacesTheZones(t *testing.T) {
	// Arrange
	s := setupZoneTestServer(t)
	replace(t, s, &part1_part3.ZoneConfig{Zones: []*part1_part3.Zone{squareZone("old")}, Version: 1})

	// Act
	resp := replace(t, s, &part1_part3.ZoneConfig{
		Zones: []*part1_part3.Zone{squareZone("new")},
		Lines: []*part1_part3.Line{{
			LineId: "line", CameraId: zoneCamera, ChannelId: "1",
			Start: &part1_part3.Point{X: 0.25, Y: 0.5}, End: &part1_part3.Point{X: 0.75, Y: 0.5},
		}},
		Version: 2,
	})

	// Assert
	if resp.GetAppliedVersion() != 2 {
		t.Errorf("applied_version = %d, want 2", resp.GetAppliedVersion())
	}
	if got := heldZoneIDs(s); len(got) != 1 || got[0] != "new" {
		t.Errorf("zones = %v, want [new]", got)
	}
	want := domain.Line{
		LineID: "line",
		Start:  domain.Position{X: 0.25, Y: 0.5}, End: domain.Position{X: 0.75, Y: 0.5},
	}
	if got := s.store.Lines(zoneCamera, "1", time.Time{}); len(got) != 1 || got[0] != want {
		t.Errorf("lines = %+v, want [%+v]", got, want)
	}
}

func TestU1_05_03_OlderZoneConfigReturnsTheHeldVersion(t *testing.T) {
	// Arrange
	s := setupZoneTestServer(t)
	replace(t, s, &part1_part3.ZoneConfig{Zones: []*part1_part3.Zone{squareZone("newer")}, Version: 200})

	// Act
	resp := replace(t, s, &part1_part3.ZoneConfig{Zones: []*part1_part3.Zone{squareZone("older")}, Version: 100})

	// Assert
	if resp.GetAppliedVersion() != 200 {
		t.Errorf("applied_version = %d, want the held 200", resp.GetAppliedVersion())
	}
	if got := heldZoneIDs(s); len(got) != 1 || got[0] != "newer" {
		t.Errorf("zones = %v, want [newer]", got)
	}
}

func TestU1_18_06_InvalidZoneConfigGivesInvalidArgument(t *testing.T) {
	missingEnd := &part1_part3.Line{
		LineId: "line", CameraId: zoneCamera, ChannelId: "1",
		Start: &part1_part3.Point{X: 0.25, Y: 0.5},
	}
	twoPoints := squareZone("bad")
	twoPoints.Polygon = twoPoints.Polygon[:2]
	tests := []struct {
		name     string
		cfg      *part1_part3.ZoneConfig
		wantName string
	}{
		{"zone with two points", &part1_part3.ZoneConfig{Zones: []*part1_part3.Zone{twoPoints}}, `"bad"`},
		{"line without end", &part1_part3.ZoneConfig{Lines: []*part1_part3.Line{missingEnd}}, `"line"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Arrange
			s := setupZoneTestServer(t)
			replace(t, s, &part1_part3.ZoneConfig{Zones: []*part1_part3.Zone{squareZone("kept")}, Version: 1})
			tt.cfg.Version = 2

			// Act
			_, err := s.zones.ReplaceZoneConfig(context.Background(), tt.cfg)

			// Assert
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("code = %v, want InvalidArgument (err %v)", status.Code(err), err)
			}
			if !strings.Contains(status.Convert(err).Message(), tt.wantName) {
				t.Errorf("message = %q, want it to name %s", status.Convert(err).Message(), tt.wantName)
			}
			if got := heldZoneIDs(s); len(got) != 1 || got[0] != "kept" {
				t.Errorf("zones = %v, want the old [kept]", got)
			}
		})
	}
}

// observation is one frame from zoneCamera with a person whose ground point,
// the bottom centre of the box, is at (x, bottom).
func observation(n int, x, bottom float32) *ingestionv1.TrackObservation {
	return &ingestionv1.TrackObservation{
		CameraId:  zoneCamera,
		ChannelId: "1",
		Timestamp: time.Date(2026, 11, 17, 10, 0, 0, n*int(100*time.Millisecond), time.UTC).Format(time.RFC3339Nano),
		Detections: []*ingestionv1.Detection{{
			ObjectTrackId:     "person",
			ClassType:         "Human",
			ClassScore:        0.9,
			BoundingBoxTop:    bottom - 0.125,
			BoundingBoxBottom: bottom,
			BoundingBoxLeft:   x - 0.0625,
			BoundingBoxRight:  x + 0.0625,
		}},
	}
}

func send(t *testing.T, s *zoneTestServer, obs *ingestionv1.TrackObservation) {
	t.Helper()
	resp, err := s.ingestion.SendTrackObservation(context.Background(), obs)
	if err != nil || !resp.GetSuccess() {
		t.Fatalf("SendTrackObservation: %v, %v", resp, err)
	}
}

func TestU1_04_04_FramesAfterReplaceZoneConfigReturnsUseTheNewZones(t *testing.T) {
	// Arrange: no zones yet, and the person stands in the middle of the image
	s := setupZoneTestServer(t)
	send(t, s, observation(0, 0.5, 0.5))

	// Act
	replace(t, s, &part1_part3.ZoneConfig{Zones: []*part1_part3.Zone{squareZone("entrance")}, Version: 1})
	send(t, s, observation(1, 0.5, 0.5))

	// Assert
	if got := s.repo.zonesOf("entered_zone"); len(got) != 1 || got[0] != "entrance" {
		t.Errorf("entered_zone = %v, want one for entrance", got)
	}
}
