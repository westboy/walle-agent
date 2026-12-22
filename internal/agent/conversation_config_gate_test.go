package agent

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestConversationConfigGateSerializesPerConversation(t *testing.T) {
	gate := NewConversationConfigGate()
	releaseFirst, err := gate.Lock(context.Background(), "conversation-a")
	if err != nil {
		t.Fatal(err)
	}

	secondAcquired := make(chan struct{})
	allowSecondRelease := make(chan struct{})
	secondDone := make(chan error, 1)
	go func() {
		release, err := gate.Lock(context.Background(), "conversation-a")
		if err != nil {
			secondDone <- err
			return
		}
		close(secondAcquired)
		<-allowSecondRelease
		release()
		secondDone <- nil
	}()

	select {
	case <-secondAcquired:
		t.Fatal("same conversation acquired the config gate before the first holder released it")
	case <-time.After(30 * time.Millisecond):
	}

	otherDone := make(chan error, 1)
	go func() {
		release, err := gate.Lock(context.Background(), "conversation-b")
		if err == nil {
			release()
		}
		otherDone <- err
	}()
	select {
	case err := <-otherDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("different conversation was blocked by the config gate")
	}

	releaseFirst()
	select {
	case <-secondAcquired:
	case <-time.After(time.Second):
		t.Fatal("same conversation did not acquire the config gate after release")
	}
	close(allowSecondRelease)
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}

	gate.mu.Lock()
	defer gate.mu.Unlock()
	if len(gate.entries) != 0 {
		t.Fatalf("config gate retained %d idle conversation entries", len(gate.entries))
	}
}

func TestConversationConfigGateRejectsCanceledContext(t *testing.T) {
	gate := NewConversationConfigGate()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := gate.Lock(ctx, "conversation"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Lock error = %v, want context.Canceled", err)
	}
}
