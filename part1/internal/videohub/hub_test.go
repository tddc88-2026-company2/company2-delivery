package videohub

import (
	"sync"
	"testing"
	"time"

	part1videoservice "gitlab.liu.se/tddc88-2026/company2/proto/part1-video_service"
)

func TestHub_PublishAndSubscribe(t *testing.T) {
	hub := New(5)
	defer hub.Close()

	ch, unsub := hub.Subscribe("cam1")
	defer unsub()

	chunk := &part1videoservice.VideoChunk{
		CameraId:       "cam1",
		TimestampMs:    123456789,
		Payload:        []byte("test-payload"),
		SequenceNumber: 1,
		Codec:          "h264",
	}

	hub.Publish(chunk)

	select {
	case received := <-ch:
		if received.CameraId != "cam1" {
			t.Fatalf("expected cam1, got %s", received.CameraId)
		}
		if string(received.Payload) != "test-payload" {
			t.Fatalf("expected test-payload, got %s", string(received.Payload))
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for chunk")
	}
}

func TestHub_RecentBufferPrefill(t *testing.T) {
	hub := New(3)
	defer hub.Close()

	for i := 1; i <= 5; i++ {
		hub.Publish(&part1videoservice.VideoChunk{
			CameraId:       "cam1",
			SequenceNumber: int64(i),
		})
	}

	ch, unsub := hub.Subscribe("cam1")
	defer unsub()

	// Should receive the 3 most recent chunks (3, 4, 5)
	for expectedSeq := int64(3); expectedSeq <= 5; expectedSeq++ {
		select {
		case chunk := <-ch:
			if chunk.SequenceNumber != expectedSeq {
				t.Fatalf("expected sequence %d, got %d", expectedSeq, chunk.SequenceNumber)
			}
		case <-time.After(1 * time.Second):
			t.Fatalf("timed out waiting for chunk seq %d", expectedSeq)
		}
	}
}

func TestHub_Unsubscribe(t *testing.T) {
	hub := New(5)
	defer hub.Close()

	ch, unsub := hub.Subscribe("cam1")
	unsub()

	hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam1", SequenceNumber: 1})

	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("expected channel to be closed or empty after unsubscribe")
		}
	case <-time.After(100 * time.Millisecond):
		// Success: didn't receive anything
	}
}

func TestHub_MultipleSubscribersAndIsolation(t *testing.T) {
	hub := New(5)
	defer hub.Close()

	ch1, unsub1 := hub.Subscribe("cam1")
	defer unsub1()

	ch2, unsub2 := hub.Subscribe("cam2")
	defer unsub2()

	hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam1", SequenceNumber: 100})

	select {
	case chunk := <-ch1:
		if chunk.CameraId != "cam1" {
			t.Fatalf("ch1 expected cam1 chunk, got %s", chunk.CameraId)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("ch1 timed out")
	}

	// ch2 should not have received anything
	select {
	case chunk := <-ch2:
		t.Fatalf("ch2 should not receive cam1 chunks, got %+v", chunk)
	case <-time.After(100 * time.Millisecond):
		// OK
	}
}

func TestHub_SlowSubscriberDoesNotBlock(t *testing.T) {
	hub := New(5)
	defer hub.Close()

	// Slow subscriber has a small buffer (DefaultChannelBufferSize=32),
	// publish 100 items rapidly without reading — shouldn't deadlock or block
	_, unsub := hub.Subscribe("cam1")
	defer unsub()

	done := make(chan struct{})
	go func() {
		for i := 1; i <= 100; i++ {
			hub.Publish(&part1videoservice.VideoChunk{
				CameraId:       "cam1",
				SequenceNumber: int64(i),
			})
		}
		close(done)
	}()

	select {
	case <-done:
		// Succeeded without blocking
	case <-time.After(2 * time.Second):
		t.Fatal("hub blocked on slow subscriber")
	}
}

func TestHub_ConcurrentPublishAndSubscribe(t *testing.T) {
	hub := New(10)
	defer hub.Close()

	var wg sync.WaitGroup
	const cameraCount = 10
	const chunksPerCamera = 50

	// Concurrent publishers
	for c := 0; c < cameraCount; c++ {
		camID := string(rune('a' + c))
		for seq := 0; seq < chunksPerCamera; seq++ {
			wg.Add(1)
			go func(camera string, s int) {
				defer wg.Done()
				hub.Publish(&part1videoservice.VideoChunk{
					CameraId:       camera,
					SequenceNumber: int64(s),
				})
			}(camID, seq)
		}
	}

	// Concurrent subscribers
	for c := 0; c < cameraCount; c++ {
		camID := string(rune('a' + c))
		wg.Add(1)
		go func(camera string) {
			defer wg.Done()
			ch, unsub := hub.Subscribe(camera)
			defer unsub()
			// Drain anything available briefly
			timeout := time.After(50 * time.Millisecond)
			for {
				select {
				case <-ch:
				case <-timeout:
					return
				}
			}
		}(camID)
	}

	wg.Wait()
}

func TestHub_TTLEviction(t *testing.T) {
	hub := NewWithConfig(Config{
		RecentCapacity:  5,
		MaxCameras:      10,
		CameraTTL:       50 * time.Millisecond,
		JanitorInterval: 15 * time.Millisecond,
	})
	defer hub.Close()

	hub.Publish(&part1videoservice.VideoChunk{
		CameraId:       "cam-ttl",
		SequenceNumber: 1,
	})

	if !hub.HasCamera("cam-ttl") {
		t.Fatal("expected camera to be present right after publish")
	}

	// Wait past TTL + janitor tick
	time.Sleep(120 * time.Millisecond)

	if hub.HasCamera("cam-ttl") {
		t.Fatal("expected inactive camera to be evicted by TTL janitor")
	}
	if hub.CameraCount() != 0 {
		t.Fatalf("expected 0 cameras, got %d", hub.CameraCount())
	}
}

func TestHub_TTLEviction_PreservesActiveSubscribers(t *testing.T) {
	hub := NewWithConfig(Config{
		RecentCapacity:  5,
		MaxCameras:      10,
		CameraTTL:       50 * time.Millisecond,
		JanitorInterval: 15 * time.Millisecond,
	})
	defer hub.Close()

	_, unsub := hub.Subscribe("cam-active")

	hub.Publish(&part1videoservice.VideoChunk{
		CameraId:       "cam-active",
		SequenceNumber: 1,
	})

	// Wait past TTL
	time.Sleep(100 * time.Millisecond)

	if !hub.HasCamera("cam-active") {
		t.Fatal("camera with active subscriber should not be evicted")
	}

	// Unsubscribe and wait again
	unsub()
	time.Sleep(100 * time.Millisecond)

	if hub.HasCamera("cam-active") {
		t.Fatal("camera should be evicted after unsubscribe and TTL expiry")
	}
}

func TestHub_MaxCamerasLRUEviction(t *testing.T) {
	hub := NewWithConfig(Config{
		RecentCapacity:  5,
		MaxCameras:      2,
		CameraTTL:       10 * time.Minute,
		JanitorInterval: 1 * time.Minute,
	})
	defer hub.Close()

	hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam1", SequenceNumber: 1})
	time.Sleep(10 * time.Millisecond)
	hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam2", SequenceNumber: 1})

	if hub.CameraCount() != 2 {
		t.Fatalf("expected 2 cameras, got %d", hub.CameraCount())
	}

	// Publish cam3: cam1 (oldest publish without subscribers) should be evicted
	time.Sleep(10 * time.Millisecond)
	hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam3", SequenceNumber: 1})

	if hub.CameraCount() != 2 {
		t.Fatalf("expected 2 cameras after eviction, got %d", hub.CameraCount())
	}
	if hub.HasCamera("cam1") {
		t.Fatal("expected cam1 to be LRU evicted")
	}
	if !hub.HasCamera("cam2") || !hub.HasCamera("cam3") {
		t.Fatal("expected cam2 and cam3 to remain")
	}

	// Protect cam2 with an active subscriber
	_, unsubCam2 := hub.Subscribe("cam2")
	defer unsubCam2()

	// Publish cam4: cam3 should be evicted since cam2 has an active subscriber
	time.Sleep(10 * time.Millisecond)
	hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam4", SequenceNumber: 1})

	if hub.HasCamera("cam3") {
		t.Fatal("expected cam3 to be evicted instead of subscribed cam2")
	}
	if !hub.HasCamera("cam2") || !hub.HasCamera("cam4") {
		t.Fatal("expected cam2 and cam4 to remain")
	}
}

func TestHub_AdmissionRejectedWhenAtCapacityAndNoEvictableCamera(t *testing.T) {
	hub := NewWithConfig(Config{
		RecentCapacity:  5,
		MaxCameras:      1,
		CameraTTL:       10 * time.Minute,
		JanitorInterval: 1 * time.Minute,
	})
	defer hub.Close()

	// Fill capacity (MaxCameras=1) with cam1
	admitted := hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam1", SequenceNumber: 1})
	if !admitted {
		t.Fatal("expected cam1 to be admitted")
	}

	// Add an active subscriber to cam1 so it cannot be evicted
	_, unsubCam1 := hub.Subscribe("cam1")

	// Try to publish cam2. Since cam1 has active subscribers and maxCameras=1,
	// cam2 cannot evict cam1 and must be rejected to enforce the camera bound.
	admitted = hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam2", SequenceNumber: 1})
	if admitted {
		t.Fatal("expected cam2 admission to be rejected when capacity is full and all cameras have subscribers")
	}

	if hub.CameraCount() != 1 {
		t.Fatalf("expected strictly 1 camera, got %d", hub.CameraCount())
	}
	if !hub.HasCamera("cam1") {
		t.Fatal("expected cam1 to remain")
	}
	if hub.HasCamera("cam2") {
		t.Fatal("expected cam2 not to be retained in hub")
	}

	// Now unsubscribe cam1
	unsubCam1()

	// Publishing cam2 now should evict unsubscribed cam1 and succeed
	admitted = hub.Publish(&part1videoservice.VideoChunk{CameraId: "cam2", SequenceNumber: 1})
	if !admitted {
		t.Fatal("expected cam2 to be admitted after cam1 unsubscribed")
	}
	if hub.CameraCount() != 1 {
		t.Fatalf("expected 1 camera, got %d", hub.CameraCount())
	}
	if hub.HasCamera("cam1") {
		t.Fatal("expected cam1 to be evicted")
	}
	if !hub.HasCamera("cam2") {
		t.Fatal("expected cam2 to be retained")
	}
}

func TestHub_DropCounting(t *testing.T) {
	hub := NewWithConfig(Config{
		ChannelBufferSize: 2,
	})
	defer hub.Close()

	_, unsub := hub.Subscribe("cam1")
	defer unsub()

	for i := 1; i <= 5; i++ {
		hub.Publish(&part1videoservice.VideoChunk{
			CameraId:       "cam1",
			SequenceNumber: int64(i),
		})
	}

	if hub.DroppedTotal() != 3 {
		t.Fatalf("expected 3 dropped chunks, got %d", hub.DroppedTotal())
	}
}
