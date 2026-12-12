package alerts

import (
	"context"
	"errors"
	"log/slog"
	"sync"
)

// Channel is a Notifier with an explicit shutdown hook. Every production
// notification backend (webhook, SMTP) implements Channel so serve can drain
// queued events before exit.
type Channel interface {
	Notifier
	Close(ctx context.Context) error
}

// Async wraps a synchronous Notifier with a bounded queue and a background
// worker. It keeps network-bound channels such as SMTP off the renewal and
// HTTP request paths.
type Async struct {
	inner  Notifier
	logger *slog.Logger

	queue chan Event
	wg    sync.WaitGroup

	mu     sync.Mutex
	closed bool
}

// NewAsync starts a background worker for inner. queueSize <= 0 uses 128.
func NewAsync(inner Notifier, queueSize int, logger *slog.Logger) *Async {
	if queueSize <= 0 {
		queueSize = 128
	}
	if logger == nil {
		logger = slog.Default()
	}
	a := &Async{
		inner:  inner,
		logger: logger,
		queue:  make(chan Event, queueSize),
	}
	a.wg.Add(1)
	go a.run()
	return a
}

// Notify enqueues one event. It never blocks: a saturated queue returns
// ErrQueueFull so the caller can log and continue.
func (a *Async) Notify(ctx context.Context, event Event) error {
	if a == nil || a.inner == nil {
		return errors.New("alerts: async notifier has no target")
	}
	if err := ctxError(ctx); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	select {
	case a.queue <- event:
		return nil
	default:
		return ErrQueueFull
	}
}

// Close stops accepting events, drains the queue, and waits for the worker.
func (a *Async) Close(ctx context.Context) error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		close(a.queue)
	}
	a.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *Async) run() {
	defer a.wg.Done()
	for event := range a.queue {
		if err := a.inner.Notify(context.Background(), event); err != nil {
			a.logger.Warn("alerts: channel delivery failed",
				"event", event.Type,
				"cert_id", event.CertificateID,
				"error", err,
			)
		}
	}
}

// Fanout delivers each event to every configured channel. Channel Notify
// implementations are expected to be non-blocking; delivery errors are joined
// so a broken channel never hides a working one.
type Fanout struct {
	channels []Channel
	logger   *slog.Logger
}

// NewFanout combines channels into one Notifier. Nil channels are ignored.
func NewFanout(channels ...Channel) *Fanout {
	filtered := make([]Channel, 0, len(channels))
	for _, channel := range channels {
		if channel != nil {
			filtered = append(filtered, channel)
		}
	}
	return &Fanout{channels: filtered, logger: slog.Default()}
}

// SetLogger replaces the diagnostic logger.
func (f *Fanout) SetLogger(logger *slog.Logger) {
	if logger != nil {
		f.logger = logger
	}
}

// Notify implements Notifier.
func (f *Fanout) Notify(ctx context.Context, event Event) error {
	if f == nil {
		return errors.New("alerts: nil fanout")
	}
	var errs []error
	for _, channel := range f.channels {
		if err := channel.Notify(ctx, event); err != nil {
			errs = append(errs, err)
			f.logger.Warn("alerts: fanout channel failed", "event", event.Type, "error", err)
		}
	}
	return errors.Join(errs...)
}

// Close drains every channel, returning the first context error if the
// deadline expires while waiting.
func (f *Fanout) Close(ctx context.Context) error {
	if f == nil {
		return nil
	}
	var errs []error
	for _, channel := range f.channels {
		if err := channel.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Len reports how many channels are configured.
func (f *Fanout) Len() int {
	if f == nil {
		return 0
	}
	return len(f.channels)
}
