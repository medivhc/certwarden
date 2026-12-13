package dashboard

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/medivhc/certwarden/pkg/protocol"
)

// PublisherMetrics receives one observation per publication attempt.
type PublisherMetrics interface {
	ObserveDashboardPublish(result string)
}

// Refresher builds, renders, and publishes a snapshot on demand and on a fixed
// interval. It is the runtime counterpart of the Builder/Publisher split: serve
// starts Run, while the admin endpoint can trigger Publish immediately.
type Refresher struct {
	Builder   Builder
	Publisher Publisher
	Metrics   PublisherMetrics
	Logger    *slog.Logger
	Interval  time.Duration
	Now       func() time.Time
}

// NewRefresher constructs a dashboard refresher.
func NewRefresher(builder Builder, publisher Publisher) *Refresher {
	return &Refresher{
		Builder:   builder,
		Publisher: publisher,
		Interval:  DefaultRefresh,
		Now:       time.Now,
	}
}

// Publish performs one build/render/publish cycle and returns the rendered
// snapshot. Publication is all-or-nothing per target: a failed publisher is
// reported to the caller and recorded in the metric.
func (r *Refresher) Publish(ctx context.Context) (*protocol.Snapshot, error) {
	if r == nil || r.Builder == nil {
		return nil, errors.New("dashboard: builder is not configured")
	}
	if r.Publisher == nil {
		return nil, errors.New("dashboard: publisher is not configured")
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	snapshot, err := r.Builder.Build(ctx, now().UTC())
	if err != nil {
		r.observe("error")
		return nil, err
	}
	files, err := r.Builder.Render(ctx, snapshot)
	if err != nil {
		r.observe("error")
		return nil, err
	}
	if err := r.Publisher.Publish(ctx, files); err != nil {
		r.observe("error")
		return snapshot, err
	}
	r.observe("ok")
	return snapshot, nil
}

// Run publishes once immediately, then on every interval tick until ctx is
// canceled. Failures are logged and retried on the next tick; they never stop
// the server or the scheduler.
func (r *Refresher) Run(ctx context.Context) {
	if r == nil {
		return
	}
	interval := r.Interval
	if interval <= 0 {
		interval = DefaultRefresh
	}
	logger := r.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	publish := func() {
		if _, err := r.Publish(ctx); err != nil {
			logger.Warn("dashboard: publish failed", "error", err)
		}
	}
	publish()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			publish()
		}
	}
}

func (r *Refresher) observe(result string) {
	if r != nil && r.Metrics != nil {
		r.Metrics.ObserveDashboardPublish(result)
	}
}
