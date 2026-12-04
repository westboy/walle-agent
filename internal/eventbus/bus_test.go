package eventbus

import (
	"sync"
	"testing"
	"time"
)

func TestBusPublishSubscribe(t *testing.T) {
	bus := New(8)
	ch, unsub := bus.Subscribe("test")

	bus.Publish("test", "hello")

	select {
	case got := <-ch:
		if got != "hello" {
			t.Fatalf("unexpected payload: %v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}

	unsub()
	unsub() // 幂等

	bus.Publish("test", "after-unsub")
	select {
	case v, ok := <-ch:
		if ok {
			t.Fatalf("channel should be closed after unsubscribe, got %v", v)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected closed channel")
	}
}

func TestBusDropsForSlowSubscriber(t *testing.T) {
	bus := New(1) // 极小缓冲
	_, unsub := bus.Subscribe("drop")
	defer unsub()

	for i := 0; i < 10; i++ {
		bus.Publish("drop", i)
	}
	// 发布不应阻塞；丢弃被计数
	time.Sleep(50 * time.Millisecond)
	if bus.Dropped("drop") == 0 {
		t.Fatal("expected some events to be dropped and counted")
	}
}

func TestBusConcurrent(t *testing.T) {
	bus := New(64)
	ch, unsub := bus.Subscribe("conc")
	defer unsub()

	var wg sync.WaitGroup
	received := make(chan int, 1)
	go func() {
		n := 0
		for range ch {
			n++
		}
		received <- n
	}()
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				bus.Publish("conc", n*100+j)
			}
		}(i)
	}
	wg.Wait()
	unsub() // 关闭通道，结束接收 goroutine

	got := <-received
	// 小缓冲下允许丢弃，但接收 + 丢弃必须守恒
	if got+int(bus.Dropped("conc")) != 1000 {
		t.Fatalf("event count mismatch: received %d + dropped %d != 1000", got, bus.Dropped("conc"))
	}
}

func TestBusConcurrentUnsubscribe(t *testing.T) {
	bus := New(16)
	var publishing sync.WaitGroup
	start := make(chan struct{})
	for range 4 {
		publishing.Add(1)
		go func() {
			defer publishing.Done()
			<-start
			for range 100 {
				bus.Publish("events", "delta")
			}
		}()
	}
	_, unsubscribe := bus.Subscribe("events")
	close(start)
	unsubscribe()
	for range 100 {
		_, stop := bus.Subscribe("events")
		stop()
	}
	publishing.Wait()
}
