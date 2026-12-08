package subscriber

import (
	"context"
	"io"
	"sync"
	"time"

	part1pb "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
	"gitlab.liu.se/tddc88-2026/company2/video-service/internal/buffer"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Part1Client interface abstracts the gRPC stream client for testing.
type Part1Client interface {
	SubscribeVideoStream(ctx context.Context, in *part1pb.VideoStreamRequest, opts ...grpc.CallOption) (part1pb.Part1VideoService_SubscribeVideoStreamClient, error)
}

// Subscriber connects to Part 1 and streams raw video chunks into the Buffer.
type Subscriber struct {
	addr           string
	buf            *buffer.Buffer
	logger         *zap.Logger
	client         Part1Client
	conn           *grpc.ClientConn
	initialBackoff time.Duration
	maxBackoff     time.Duration
	activeMu       sync.Mutex
	activeCams     map[string]context.CancelFunc
	stopCh         chan struct{}
	wg             sync.WaitGroup
}

// New creates a new Part 1 Subscriber.
func New(addr string, buf *buffer.Buffer, logger *zap.Logger) *Subscriber {
	return &Subscriber{
		addr:           addr,
		buf:            buf,
		logger:         logger,
		initialBackoff: defaultInitialBackoff,
		maxBackoff:     defaultMaxBackoff,
		activeCams:     make(map[string]context.CancelFunc),
		stopCh:         make(chan struct{}),
	}
}

// WithClient injects a mock Part1Client for testing.
func (s *Subscriber) WithClient(client Part1Client) *Subscriber {
	s.client = client
	return s
}

// Start begins subscribing to the configured camera IDs.
func (s *Subscriber) Start(ctx context.Context, cameras []string) error {
	if s.client == nil {
		conn, err := grpc.NewClient(s.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return err
		}
		s.conn = conn
		s.client = part1pb.NewPart1VideoServiceClient(conn)
	}

	for _, cam := range cameras {
		s.subscribeCamera(ctx, cam)
	}

	return nil
}

// SubscribeCamera starts a background streaming loop for a given camera ID.
func (s *Subscriber) SubscribeCamera(cameraID string) {
	s.subscribeCamera(context.Background(), cameraID)
}

func (s *Subscriber) subscribeCamera(parentCtx context.Context, cameraID string) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	s.activeMu.Lock()
	defer s.activeMu.Unlock()

	if _, exists := s.activeCams[cameraID]; exists {
		return
	}

	camCtx, cancel := context.WithCancel(parentCtx)
	s.activeCams[cameraID] = cancel

	s.wg.Add(1)
	go s.streamLoop(camCtx, cameraID)
}

const (
	defaultInitialBackoff = 500 * time.Millisecond
	defaultMaxBackoff     = 10 * time.Second
)

func (s *Subscriber) streamLoop(ctx context.Context, cameraID string) {
	defer s.wg.Done()

	backoff := s.initialBackoff

	for {
		if s.stopped(ctx) {
			return
		}

		s.logger.Info("Subscribing to Part 1 video stream", zap.String("camera_id", cameraID))
		stream, err := s.client.SubscribeVideoStream(ctx, &part1pb.VideoStreamRequest{CameraId: cameraID})
		if err != nil {
			s.logger.Warn("Failed to initiate video stream subscription from Part 1, retrying",
				zap.String("camera_id", cameraID), zap.Error(err), zap.Duration("backoff", backoff))
			var stop bool
			backoff, stop = s.waitBackoff(ctx, backoff)
			if stop {
				return
			}
			continue
		}

		receivedChunk := false
		for {
			chunk, err := stream.Recv()
			if err != nil {
				if err != io.EOF && ctx.Err() == nil {
					s.logger.Warn("Video stream receive error from Part 1",
						zap.String("camera_id", cameraID), zap.Error(err))
				}
				break
			}
			if !receivedChunk {
				receivedChunk = true
				backoff = s.initialBackoff
			}

			if err := s.buf.WriteChunk(chunk); err != nil {
				s.logger.Error("Failed to buffer video chunk", zap.String("camera_id", cameraID), zap.Error(err))
			}
		}

		// Apply backoff even when SubscribeVideoStream succeeded if Recv fails immediately,
		// preventing tight reconnect loops against incompatible or rejecting servers.
		var stop bool
		backoff, stop = s.waitBackoff(ctx, backoff)
		if stop {
			return
		}
	}
}

func (s *Subscriber) stopped(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	case <-s.stopCh:
		return true
	default:
		return false
	}
}

func (s *Subscriber) waitBackoff(ctx context.Context, backoff time.Duration) (time.Duration, bool) {
	timer := time.NewTimer(backoff)
	defer timer.Stop()

	select {
	case <-timer.C:
		next := backoff * 2
		if next > s.maxBackoff {
			next = s.maxBackoff
		}
		return next, false
	case <-ctx.Done():
		return backoff, true
	case <-s.stopCh:
		return backoff, true
	}
}

// Close disconnects and cancels all running subscription streams.
func (s *Subscriber) Close() error {
	s.activeMu.Lock()
	close(s.stopCh)
	for _, cancel := range s.activeCams {
		cancel()
	}
	s.activeMu.Unlock()

	s.wg.Wait()

	if s.conn != nil {
		return s.conn.Close()
	}
	return nil
}
