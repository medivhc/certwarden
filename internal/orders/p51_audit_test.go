package orders

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/medivhc/certwarden/internal/certutil"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

func TestCreateRejectsUnsafeNames(t *testing.T) {
	st := orderTestStore(t)
	worker := newOrderWorker(t, st, &fakeIssuer{}, &fakeSaver{}, Options{})

	many := make([]string, certutil.MaxNames+1)
	for i := range many {
		many[i] = fmt.Sprintf("host%03d.example.com", i)
	}
	tests := []struct {
		name  string
		names []string
	}{
		{"empty", nil},
		{"empty entry", []string{""}},
		{"nul byte", []string{"exa\x00mple.com"}},
		{"control char", []string{"example.com\x1f"}},
		{"space", []string{"exa mple.com"}},
		{"path separator", []string{"example.com/../../etc/passwd"}},
		{"underscore", []string{"_acme-challenge.example.com"}},
		{"leading hyphen", []string{"-bad.example.com"}},
		{"overlong label", []string{strings.Repeat("a", certutil.MaxLabelLength+1) + ".example.com"}},
		{"ip literal", []string{"192.0.2.1"}},
		{"bad wildcard", []string{"*.*.example.com"}},
		{"double dot", []string{"a..b"}},
		{"too many", many},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := worker.Create(context.Background(), CreateRequest{Names: tc.names})
			if err == nil {
				t.Fatalf("Create(%v) accepted unsafe names", tc.names)
			}
			if !errors.Is(err, ErrInvalidOrder) {
				t.Fatalf("error = %v, want ErrInvalidOrder", err)
			}
			if !errors.Is(err, certutil.ErrInvalid) {
				t.Fatalf("error = %v, want certutil.ErrInvalid", err)
			}
		})
	}
}

// blockingOrderStore blocks inside CreateOrder so the test can prove the
// in-flight guard rejects duplicate concurrent creations deterministically.
type blockingOrderStore struct {
	store.Store
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func newBlockingOrderStore() *blockingOrderStore {
	return &blockingOrderStore{entered: make(chan struct{}), release: make(chan struct{})}
}

func (b *blockingOrderStore) CreateOrder(context.Context, *model.Order) error {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return nil
}

func TestCreateRejectsConcurrentDuplicateOrder(t *testing.T) {
	bs := newBlockingOrderStore()
	worker := NewWorkerWithOptions(bs, nil, nil, Options{
		AccountID: "acct_test",
		Challenge: "dns-01",
	})
	req := CreateRequest{Names: []string{"duplicate.example"}}

	first := make(chan error, 1)
	go func() {
		_, err := worker.Create(context.Background(), req)
		first <- err
	}()
	<-bs.entered

	if _, err := worker.Create(context.Background(), req); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("concurrent duplicate error = %v, want store.ErrConflict", err)
	}

	close(bs.release)
	if err := <-first; err != nil {
		t.Fatalf("first Create: %v", err)
	}
	// Once the in-flight creation finishes the guard is released; operators may
	// intentionally re-issue the same names later (idempotency_key is the
	// cross-request dedupe mechanism).
	if _, err := worker.Create(context.Background(), req); err != nil {
		t.Fatalf("Create after completion: %v", err)
	}
}
