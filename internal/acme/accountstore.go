package acme

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

// PersistedAccountStore is the server-backed AccountStore. Account private
// keys are encrypted with the master key and written below
// <data_dir>/acme/accounts; the database only stores metadata and the file
// path. The account key is bound to the account ID with the same AES-GCM
// envelope used for certificate keys.
type PersistedAccountStore struct {
	store   store.Store
	master  *cryptox.MasterKey
	dir     string
	now     func() time.Time
	keyWrap string
}

// NewPersistedAccountStore constructs an AccountStore rooted at dataDir.
func NewPersistedAccountStore(s store.Store, master *cryptox.MasterKey, dataDir string) (*PersistedAccountStore, error) {
	if s == nil {
		return nil, errors.New("acme: account store requires a database")
	}
	if master == nil {
		return nil, errors.New("acme: account store requires a master key")
	}
	if dataDir == "" {
		return nil, errors.New("acme: account store requires a data directory")
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("acme: resolve data directory: %w", err)
	}
	return &PersistedAccountStore{
		store:   s,
		master:  master,
		dir:     filepath.Join(abs, "acme", "accounts"),
		now:     time.Now,
		keyWrap: cryptox.KeyWrapAESGCM,
	}, nil
}

// Get implements AccountStore.
func (p *PersistedAccountStore) Get(ctx context.Context, id string) (*StoredAccount, error) {
	row, err := p.store.GetAccount(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, fmt.Errorf("acme: load account %s: %w", id, err)
	}
	return p.decrypt(ctx, row)
}

// FindByCAEmail implements AccountStore.
func (p *PersistedAccountStore) FindByCAEmail(ctx context.Context, caName, email string) (*StoredAccount, error) {
	row, err := p.store.FindAccountByCAEmail(ctx, caName, email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, fmt.Errorf("acme: find account %s/%s: %w", caName, email, err)
	}
	return p.decrypt(ctx, row)
}

// Save implements AccountStore. It creates or updates the metadata row and
// atomically replaces the encrypted key file.
func (p *PersistedAccountStore) Save(ctx context.Context, account *StoredAccount) error {
	if account == nil || account.ID == "" {
		return errors.New("acme: account requires an id")
	}
	if len(account.PrivateKeyPEM) == 0 {
		return fmt.Errorf("acme: account %s has no private key", account.ID)
	}
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return fmt.Errorf("acme: create account key directory: %w", err)
	}
	envelope, err := p.master.Encrypt(account.ID, 1, account.PrivateKeyPEM)
	if err != nil {
		return fmt.Errorf("acme: encrypt account key: %w", err)
	}
	path := filepath.Join(p.dir, account.ID+".key")
	if err := writeFileAtomic(path, envelope, 0o600); err != nil {
		return fmt.Errorf("acme: write account key: %w", err)
	}
	now := p.now().UTC()
	if account.CreatedAt.IsZero() {
		account.CreatedAt = now
	}
	account.UpdatedAt = now
	row := &model.ACMEAccount{
		ID:                account.ID,
		CAName:            account.CAName,
		DirectoryURL:      account.DirectoryURL,
		Email:             account.Email,
		AccountKeyEncPath: path,
		KID:               account.KID,
		Status:            "active",
		CreatedAt:         account.CreatedAt,
	}
	if _, err := p.store.GetAccount(ctx, account.ID); err == nil {
		if err := p.store.UpdateAccount(ctx, row); err != nil {
			return fmt.Errorf("acme: update account %s: %w", account.ID, err)
		}
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("acme: inspect account %s: %w", account.ID, err)
	}
	if err := p.store.CreateAccount(ctx, row); err != nil {
		return fmt.Errorf("acme: create account %s: %w", account.ID, err)
	}
	return nil
}

func (p *PersistedAccountStore) decrypt(ctx context.Context, row *model.ACMEAccount) (*StoredAccount, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if row.AccountKeyEncPath == "" {
		return nil, fmt.Errorf("acme: account %s has no key path", row.ID)
	}
	envelope, err := os.ReadFile(row.AccountKeyEncPath)
	if err != nil {
		return nil, fmt.Errorf("acme: read account key %s: %w", row.AccountKeyEncPath, err)
	}
	pem, err := p.master.Decrypt(row.ID, 1, envelope)
	if err != nil {
		return nil, fmt.Errorf("acme: decrypt account key %s: %w", row.ID, err)
	}
	return &StoredAccount{
		ID:            row.ID,
		CAName:        row.CAName,
		DirectoryURL:  row.DirectoryURL,
		Email:         row.Email,
		KID:           row.KID,
		PrivateKeyPEM: pem,
		CreatedAt:     row.CreatedAt,
		UpdatedAt:     row.CreatedAt,
	}, nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	// #nosec G304 -- path is an operator-configured or server-managed location
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
