package acme

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// ErrAccountNotFound is returned when an account lookup misses.
var ErrAccountNotFound = errors.New("acme: account not found")

// StoredAccount is the persisted account material needed to rebuild a lego
// user. PrivateKeyPEM is sensitive and must be encrypted by the caller's store.
type StoredAccount struct {
	ID            string
	CAName        string
	DirectoryURL  string
	Email         string
	KID           string
	PrivateKeyPEM []byte
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// AccountStore persists ACME account keys and registration URLs. The server
// will provide a SQLite-backed implementation; MemoryAccountStore is suitable
// for tests and single-process tools.
type AccountStore interface {
	Get(ctx context.Context, id string) (*StoredAccount, error)
	FindByCAEmail(ctx context.Context, caName, email string) (*StoredAccount, error)
	Save(ctx context.Context, account *StoredAccount) error
}

// MemoryAccountStore is a concurrency-safe in-memory AccountStore.
type MemoryAccountStore struct {
	mu        sync.RWMutex
	byID      map[string]*StoredAccount
	byCAEmail map[string]string
}

// NewMemoryAccountStore constructs an empty in-memory account store.
func NewMemoryAccountStore() *MemoryAccountStore {
	return &MemoryAccountStore{
		byID:      make(map[string]*StoredAccount),
		byCAEmail: make(map[string]string),
	}
}

// Get implements AccountStore.
func (s *MemoryAccountStore) Get(_ context.Context, id string) (*StoredAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	account, ok := s.byID[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return cloneAccount(account), nil
}

// FindByCAEmail implements AccountStore.
func (s *MemoryAccountStore) FindByCAEmail(_ context.Context, caName, email string) (*StoredAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id, ok := s.byCAEmail[caEmailKey(caName, email)]
	if !ok {
		return nil, ErrAccountNotFound
	}
	account, ok := s.byID[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	return cloneAccount(account), nil
}

// Save implements AccountStore.
func (s *MemoryAccountStore) Save(_ context.Context, account *StoredAccount) error {
	if account == nil || account.ID == "" {
		return ErrAccountNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byID[account.ID] = cloneAccount(account)
	if account.CAName != "" || account.Email != "" {
		s.byCAEmail[caEmailKey(account.CAName, account.Email)] = account.ID
	}
	return nil
}

func caEmailKey(caName, email string) string {
	return caName + "\x00" + email
}

func cloneAccount(account *StoredAccount) *StoredAccount {
	if account == nil {
		return nil
	}
	clone := *account
	clone.PrivateKeyPEM = append([]byte(nil), account.PrivateKeyPEM...)
	return &clone
}

func newAccountID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "acct_" + hex.EncodeToString(b[:]), nil
}
