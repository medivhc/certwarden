package alerts

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeChannel struct {
	mu     sync.Mutex
	events []Event
	closed int
	err    error
}

func (f *fakeChannel) Notify(_ context.Context, event Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, event)
	return f.err
}

func (f *fakeChannel) Close(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed++
	return nil
}

func (f *fakeChannel) snapshot() ([]Event, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Event(nil), f.events...), f.closed
}

func TestAsyncDrainsQueueAndCloses(t *testing.T) {
	target := &fakeChannel{}
	async := NewAsync(target, 4, nil)
	for _, typ := range []string{EventRenewalFailed, EventExpiryWarning} {
		if err := async.Notify(context.Background(), Event{Type: typ}); err != nil {
			t.Fatalf("Notify(%s): %v", typ, err)
		}
	}
	if err := async.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	events, _ := target.snapshot()
	if len(events) != 2 {
		t.Fatalf("delivered %d events, want 2", len(events))
	}
	if err := async.Notify(context.Background(), Event{Type: EventRenewalFailed}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Notify after Close = %v, want ErrClosed", err)
	}
}

func TestAsyncReportsFullQueueWithoutBlocking(t *testing.T) {
	release := make(chan struct{})
	blocking := notifierFunc(func(context.Context, Event) error {
		<-release
		return nil
	})
	async := NewAsync(blocking, 1, nil)
	if err := async.Notify(context.Background(), Event{Type: EventRenewalFailed}); err != nil {
		t.Fatalf("first Notify: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		if err := async.Notify(context.Background(), Event{Type: EventRenewalFailed}); errors.Is(err, ErrQueueFull) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queue never reported full")
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	if err := async.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestFanoutDeliversToEveryChannelAndCloses(t *testing.T) {
	first := &fakeChannel{}
	second := &fakeChannel{}
	fanout := NewFanout(first, second, nil)
	if fanout.Len() != 2 {
		t.Fatalf("Len = %d, want 2", fanout.Len())
	}
	if err := fanout.Notify(context.Background(), Event{Type: EventExpiryWarning}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	for i, channel := range []*fakeChannel{first, second} {
		events, _ := channel.snapshot()
		if len(events) != 1 {
			t.Fatalf("channel %d got %d events, want 1", i, len(events))
		}
	}
	if err := fanout.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	for i, channel := range []*fakeChannel{first, second} {
		_, closed := channel.snapshot()
		if closed != 1 {
			t.Fatalf("channel %d closed %d times, want 1", i, closed)
		}
	}
}

func TestFanoutContinuesAfterChannelError(t *testing.T) {
	broken := &fakeChannel{err: errors.New("smtp down")}
	working := &fakeChannel{}
	fanout := NewFanout(broken, working)
	err := fanout.Notify(context.Background(), Event{Type: EventExpiryWarning})
	if err == nil {
		t.Fatal("Notify returned nil, want aggregated error")
	}
	events, _ := working.snapshot()
	if len(events) != 1 {
		t.Fatalf("working channel got %d events, want 1", len(events))
	}
}

type notifierFunc func(context.Context, Event) error

func (f notifierFunc) Notify(ctx context.Context, event Event) error { return f(ctx, event) }
