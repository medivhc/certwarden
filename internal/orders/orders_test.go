package orders

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/acme"
	"github.com/medivhc/certwarden/internal/certrepo"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type fakeIssuer struct {
	mu       sync.Mutex
	calls    int
	requests []acme.IssueRequest
	err      error
}

func (f *fakeIssuer) Issue(_ context.Context, req acme.IssueRequest) (*acme.IssueResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.requests = append(f.requests, req)
	if f.err != nil {
		return nil, f.err
	}
	return &acme.IssueResult{
		CertPEM:       []byte("cert"),
		FullchainPEM:  []byte("fullchain"),
		PrivateKeyPEM: []byte("key"),
		NotBefore:     time.Now().Add(-time.Minute),
		NotAfter:      time.Now().Add(90 * 24 * time.Hour),
		ACMEOrderURL:  "https://ca.example/order/1",
	}, nil
}

func (f *fakeIssuer) Revoke(context.Context, *model.Certificate, acme.RevocationReason) error {
	return nil
}

func (f *fakeIssuer) snapshot() (int, []acme.IssueRequest) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, append([]acme.IssueRequest(nil), f.requests...)
}

type fakeSaver struct {
	mu   sync.Mutex
	meta []certrepo.IssueMeta
}

func (s *fakeSaver) SaveIssued(_ context.Context, _ *acme.IssueResult, meta certrepo.IssueMeta) (*model.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meta = append(s.meta, meta)
	return &model.Certificate{ID: "cert_created", CurrentVersion: 1, FingerprintSHA256: "fp"}, nil
}

func (s *fakeSaver) lastMeta() certrepo.IssueMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.meta) == 0 {
		return certrepo.IssueMeta{}
	}
	return s.meta[len(s.meta)-1]
}

type fakeMetrics struct {
	mu      sync.Mutex
	results []string
}

func (m *fakeMetrics) ObserveOrder(status, challenge string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.results = append(m.results, status+"/"+challenge)
}

func orderTestStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "certwarden.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := st.CreateAccount(ctx, &model.ACMEAccount{
		ID:           "acct_test",
		CAName:       "pebble",
		DirectoryURL: "https://ca.example/dir",
		Email:        "ops@example.com",
		KID:          "https://ca.example/acct/1",
		Status:       "active",
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	return st
}

func newOrderWorker(t *testing.T, st *store.SQLiteStore, issuer acme.Issuer, saver CertificateSaver, opts Options) *Worker {
	t.Helper()
	opts.AccountID = "acct_test"
	opts.Saver = saver
	opts.KeyType = protocol.KeyTypeECDSAP256
	opts.Challenge = protocol.ChallengeHTTP01
	opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewWorkerWithOptions(st, issuer, nil, opts)
}

func TestOrderCreateAndProcessSavesCertificate(t *testing.T) {
	st := orderTestStore(t)
	issuer := &fakeIssuer{}
	saver := &fakeSaver{}
	metrics := &fakeMetrics{}
	worker := newOrderWorker(t, st, issuer, saver, Options{Metrics: metrics})

	order, err := worker.Create(context.Background(), CreateRequest{
		Names:          []string{"Example.COM", "www.example.com", "example.com."},
		ChallengeType:  protocol.ChallengeHTTP01,
		IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(order.Domains) != 2 || order.Domains[0] != "example.com" {
		t.Fatalf("normalized domains = %v", order.Domains)
	}
	if order.Status != model.OrderQueued {
		t.Fatalf("status = %s", order.Status)
	}
	if err := worker.Process(context.Background(), order.ID); err != nil {
		t.Fatalf("Process: %v", err)
	}
	loaded, err := st.GetOrder(context.Background(), order.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if loaded.Status != model.OrderValid || loaded.ACMEOrderURL == "" {
		t.Fatalf("order = %+v", loaded)
	}
	meta := saver.lastMeta()
	if meta.PrimaryDomain != "example.com" || len(meta.Names) != 2 || meta.OrderID != order.ID {
		t.Fatalf("saved meta = %+v", meta)
	}
	calls, requests := issuer.snapshot()
	if calls != 1 || len(requests) != 1 || requests[0].Challenge != protocol.ChallengeHTTP01 {
		t.Fatalf("issuer calls=%d requests=%+v", calls, requests)
	}
	if len(metrics.results) == 0 || metrics.results[len(metrics.results)-1] != "valid/http-01" {
		t.Fatalf("metrics = %v", metrics.results)
	}
}

func TestOrderRetriesThenFails(t *testing.T) {
	st := orderTestStore(t)
	issuer := &fakeIssuer{err: errors.New("CA unavailable")}
	worker := newOrderWorker(t, st, issuer, &fakeSaver{}, Options{MaxAttempts: 2})

	order, err := worker.Create(context.Background(), CreateRequest{Names: []string{"retry.example"}})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := worker.Process(context.Background(), order.ID); err == nil {
		t.Fatal("first attempt returned nil error")
	}
	loaded, err := st.GetOrder(context.Background(), order.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if loaded.Status != model.OrderQueued || loaded.Attempts != 1 {
		t.Fatalf("after first failure = %+v, want queued attempt 1", loaded)
	}
	if err := worker.Process(context.Background(), order.ID); err == nil {
		t.Fatal("second attempt returned nil error")
	}
	loaded, err = st.GetOrder(context.Background(), order.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if loaded.Status != model.OrderInvalid || loaded.Attempts != 2 {
		t.Fatalf("after second failure = %+v, want invalid attempt 2", loaded)
	}
}

func TestOrderRetryBackoff(t *testing.T) {
	worker := NewWorkerWithOptions(nil, nil, nil, Options{RetryBackoff: []time.Duration{time.Minute, 5 * time.Minute}})
	now := time.Now().UTC()
	order := &model.Order{Attempts: 1, UpdatedAt: now.Add(-30 * time.Second)}
	if worker.retryReady(order, now) {
		t.Fatal("retryReady before the first backoff elapsed")
	}
	order.UpdatedAt = now.Add(-2 * time.Minute)
	if !worker.retryReady(order, now) {
		t.Fatal("retryReady after the first backoff elapsed")
	}
	order.Attempts = 10
	order.UpdatedAt = now.Add(-4 * time.Minute)
	if worker.retryReady(order, now) {
		t.Fatal("retryReady should reuse the last backoff for later attempts")
	}
}

func TestOrderIdempotencyAndCancel(t *testing.T) {
	st := orderTestStore(t)
	worker := newOrderWorker(t, st, &fakeIssuer{}, &fakeSaver{}, Options{})
	req := CreateRequest{Names: []string{"idem.example"}, IdempotencyKey: "same-key"}
	order, err := worker.Create(context.Background(), req)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := worker.Create(context.Background(), req); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate Create = %v, want ErrConflict", err)
	}
	if err := worker.Cancel(context.Background(), order.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	loaded, err := st.GetOrder(context.Background(), order.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if loaded.Status != model.OrderCanceled {
		t.Fatalf("status = %s, want canceled", loaded.Status)
	}
	if err := worker.Process(context.Background(), order.ID); err != nil {
		t.Fatalf("Process canceled: %v", err)
	}
}
