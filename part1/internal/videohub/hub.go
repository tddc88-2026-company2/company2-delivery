// Package videohub manages in-memory video stream subscription and forwarding.
package videohub

import (
	"sync"
	"time"

	part1videoservice "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
	"go.uber.org/zap"
)

const (
	// DefaultChannelBufferSize is the per-subscriber buffer length.
	DefaultChannelBufferSize = 128
	// DefaultRecentBufferSize is the number of recent chunks preserved per camera.
	DefaultRecentBufferSize = 10
	// DefaultMaxCameras is the maximum number of distinct cameras retained in memory.
	DefaultMaxCameras = 100
	// DefaultCameraTTL is the duration after which inactive cameras (no subscribers and no publish) are evicted.
	DefaultCameraTTL = 5 * time.Minute
	// DefaultJanitorInterval is the default interval for the cleanup janitor ticker.
	DefaultJanitorInterval = 1 * time.Minute
)

// Hub manages pub/sub distribution of video chunks keyed by camera ID.
type Hub struct {
	mu                sync.RWMutex
	subscribers       map[string]map[uint64]chan *part1videoservice.VideoChunk
	recentChunks      map[string][]*part1videoservice.VideoChunk
	lastPublish       map[string]time.Time
	nextSubID         uint64
	recentCapacity    int
	maxCameras        int
	cameraTTL         time.Duration
	channelBufferSize int
	janitorStop       chan struct{}
	closed            bool
	logger            *zap.Logger
	droppedTotal      uint64
	lastDropLog       time.Time
	droppedSinceLog   uint64
}

// Config holds initialization parameters for Hub.
type Config struct {
	RecentCapacity    int
	MaxCameras        int
	CameraTTL         time.Duration
	JanitorInterval   time.Duration
	ChannelBufferSize int
	Logger            *zap.Logger
}

// New creates an initialized Hub with default capacity, camera limits, and TTL janitor.
func New(recentCapacity int) *Hub {
	return NewWithConfig(Config{
		RecentCapacity: recentCapacity,
	})
}

// NewWithConfig creates an initialized Hub with the specified configuration.
func NewWithConfig(cfg Config) *Hub {
	if cfg.RecentCapacity <= 0 {
		cfg.RecentCapacity = DefaultRecentBufferSize
	}
	if cfg.MaxCameras <= 0 {
		cfg.MaxCameras = DefaultMaxCameras
	}
	if cfg.CameraTTL <= 0 {
		cfg.CameraTTL = DefaultCameraTTL
	}
	if cfg.JanitorInterval <= 0 {
		cfg.JanitorInterval = cfg.CameraTTL / 2
		if cfg.JanitorInterval > DefaultJanitorInterval {
			cfg.JanitorInterval = DefaultJanitorInterval
		}
		if cfg.JanitorInterval <= 0 {
			cfg.JanitorInterval = 100 * time.Millisecond
		}
	}

	bufSize := cfg.ChannelBufferSize
	if bufSize <= 0 {
		bufSize = DefaultChannelBufferSize
	}

	h := &Hub{
		subscribers:       make(map[string]map[uint64]chan *part1videoservice.VideoChunk),
		recentChunks:      make(map[string][]*part1videoservice.VideoChunk),
		lastPublish:       make(map[string]time.Time),
		recentCapacity:    cfg.RecentCapacity,
		maxCameras:        cfg.MaxCameras,
		cameraTTL:         cfg.CameraTTL,
		channelBufferSize: bufSize,
		janitorStop:       make(chan struct{}),
		logger:            cfg.Logger,
	}

	h.startJanitor(cfg.JanitorInterval)
	return h
}

func (h *Hub) startJanitor(interval time.Duration) {
	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-h.janitorStop:
				return
			case now := <-ticker.C:
				h.cleanupExpired(now)
			}
		}
	}()
}

func (h *Hub) cleanupExpired(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return
	}

	for cameraID, lastTime := range h.lastPublish {
		if len(h.subscribers[cameraID]) == 0 && now.Sub(lastTime) > h.cameraTTL {
			h.evictCameraLocked(cameraID)
		}
	}

	for cameraID := range h.recentChunks {
		if len(h.subscribers[cameraID]) == 0 {
			if lastTime, ok := h.lastPublish[cameraID]; !ok || now.Sub(lastTime) > h.cameraTTL {
				h.evictCameraLocked(cameraID)
			}
		}
	}
}

func (h *Hub) evictCameraLocked(cameraID string) {
	delete(h.recentChunks, cameraID)
	delete(h.lastPublish, cameraID)
	delete(h.subscribers, cameraID)
}

func (h *Hub) evictLRULocked() bool {
	var oldestCam string
	var oldestTime time.Time
	found := false

	for cam := range h.recentChunks {
		if len(h.subscribers[cam]) > 0 {
			continue
		}
		t := h.lastPublish[cam]
		if !found || t.Before(oldestTime) {
			oldestCam = cam
			oldestTime = t
			found = true
		}
	}

	if found {
		h.evictCameraLocked(oldestCam)
		return true
	}
	return false
}

// CameraCount returns the number of active cameras tracked in the hub.
func (h *Hub) CameraCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.recentChunks)
}

// HasCamera checks if a camera is currently retained in the hub.
func (h *Hub) HasCamera(cameraID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, exists := h.recentChunks[cameraID]
	return exists
}

// Publish distributes a chunk to all active subscribers for the camera
// and stores it in the recent buffer. It returns true if the chunk was admitted
// and published, or false if rejected (hub closed or maxCameras capacity reached).
func (h *Hub) Publish(chunk *part1videoservice.VideoChunk) bool {
	if chunk == nil || chunk.CameraId == "" {
		return false
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return false
	}

	cameraID := chunk.CameraId
	if !h.admitLocked(cameraID) {
		return false
	}
	h.lastPublish[cameraID] = time.Now()
	h.storeRecentLocked(cameraID, chunk)
	h.broadcastLocked(cameraID, chunk)
	return true
}

// admitLocked reports whether the hub can take chunks from cameraID. A new
// camera is admitted when there is room for it, or when the least recently
// used camera without subscribers can be evicted. h.mu must be held.
func (h *Hub) admitLocked(cameraID string) bool {
	if _, exists := h.recentChunks[cameraID]; exists {
		return true
	}
	// Admit when there is room or an idle camera can be evicted; otherwise
	// reject to keep the maxCameras bound.
	return len(h.recentChunks) < h.maxCameras || h.evictLRULocked()
}

// storeRecentLocked adds chunk to the camera's buffer of recent chunks,
// dropping the oldest one when the buffer is full. h.mu must be held.
func (h *Hub) storeRecentLocked(cameraID string, chunk *part1videoservice.VideoChunk) {
	buf := h.recentChunks[cameraID]
	if len(buf) >= h.recentCapacity {
		copy(buf, buf[1:])
		buf[len(buf)-1] = chunk
	} else {
		buf = append(buf, chunk)
	}
	h.recentChunks[cameraID] = buf
}

// broadcastLocked sends chunk to every subscriber of the camera without
// blocking, and counts the chunk as dropped for a subscriber whose buffer
// is full. h.mu must be held.
func (h *Hub) broadcastLocked(cameraID string, chunk *part1videoservice.VideoChunk) {
	for _, ch := range h.subscribers[cameraID] {
		select {
		case ch <- chunk:
		default:
			h.noteDropLocked(cameraID)
		}
	}
}

// noteDropLocked counts one dropped chunk and logs the drops at most once
// every five seconds. h.mu must be held.
func (h *Hub) noteDropLocked(cameraID string) {
	h.droppedTotal++
	h.droppedSinceLog++
	now := time.Now()
	if now.Sub(h.lastDropLog) < 5*time.Second {
		return
	}
	if h.logger != nil {
		h.logger.Warn("videohub: dropped video chunk due to slow subscriber",
			zap.String("camera_id", cameraID),
			zap.Uint64("dropped_recent", h.droppedSinceLog),
			zap.Uint64("dropped_total", h.droppedTotal),
		)
	}
	h.lastDropLog = now
	h.droppedSinceLog = 0
}

// DroppedTotal returns the total number of chunks dropped across all subscribers due to full buffers.
func (h *Hub) DroppedTotal() uint64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.droppedTotal
}

// Subscribe registers a new subscriber for a given camera ID.
// It returns a channel for receiving VideoChunks and an unsubscribe function.
func (h *Hub) Subscribe(cameraID string) (<-chan *part1videoservice.VideoChunk, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()

	ch := make(chan *part1videoservice.VideoChunk, h.channelBufferSize)
	if h.closed {
		close(ch)
		return ch, func() {}
	}

	h.nextSubID++
	subID := h.nextSubID

	if _, ok := h.subscribers[cameraID]; !ok {
		h.subscribers[cameraID] = make(map[uint64]chan *part1videoservice.VideoChunk)
	}
	h.subscribers[cameraID][subID] = ch

	// Pre-fill with recent chunks if available
	for _, recent := range h.recentChunks[cameraID] {
		select {
		case ch <- recent:
		default:
		}
	}

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.closed {
				return
			}
			if subs, ok := h.subscribers[cameraID]; ok {
				if subChan, exists := subs[subID]; exists {
					close(subChan)
					delete(subs, subID)
				}
				if len(subs) == 0 {
					delete(h.subscribers, cameraID)
				}
			}
		})
	}

	return ch, unsubscribe
}

// Close closes the hub and all open subscriber channels.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return
	}
	h.closed = true
	close(h.janitorStop)

	for _, subs := range h.subscribers {
		for _, ch := range subs {
			close(ch)
		}
	}
	h.subscribers = make(map[string]map[uint64]chan *part1videoservice.VideoChunk)
	h.recentChunks = make(map[string][]*part1videoservice.VideoChunk)
	h.lastPublish = make(map[string]time.Time)
}
