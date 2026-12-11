package dashboard

import (
	"context"
	"time"

	"github.com/medivhc/certwarden/internal/errs"
)

// DirPublisher atomically writes dashboard files into a local directory.
type DirPublisher struct {
	dir string
}

// NewDirPublisher constructs a local-directory publisher.
func NewDirPublisher(dir string) *DirPublisher {
	return &DirPublisher{dir: dir}
}

// Publish implements Publisher.
func (p *DirPublisher) Publish(ctx context.Context, files map[string][]byte) error {
	return errs.ErrNotImplemented
}

// NexusPageDirPublisher publishes under <dir>/<anchor> and optionally commits
// the Nexus workspace.
type NexusPageDirPublisher struct {
	dir           string
	anchor        string
	commitCommand []string
	commitTimeout time.Duration
}

// NewNexusPageDirPublisher constructs a Nexus page-dir publisher.
func NewNexusPageDirPublisher(dir, anchor string, commitCommand []string, commitTimeout time.Duration) *NexusPageDirPublisher {
	return &NexusPageDirPublisher{
		dir:           dir,
		anchor:        anchor,
		commitCommand: commitCommand,
		commitTimeout: commitTimeout,
	}
}

// Publish implements Publisher.
func (p *NexusPageDirPublisher) Publish(ctx context.Context, files map[string][]byte) error {
	return errs.ErrNotImplemented
}

// MultiPublisher fans out to every configured publisher.
type MultiPublisher struct {
	publishers []Publisher
}

// NewMultiPublisher constructs a fan-out publisher.
func NewMultiPublisher(publishers ...Publisher) *MultiPublisher {
	return &MultiPublisher{publishers: publishers}
}

// Publish implements Publisher.
func (p *MultiPublisher) Publish(ctx context.Context, files map[string][]byte) error {
	return errs.ErrNotImplemented
}
