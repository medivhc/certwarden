package dashboard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DirPublisher atomically writes dashboard files into a local directory.
type DirPublisher struct {
	dir string
}

// NewDirPublisher constructs a local-directory publisher.
func NewDirPublisher(dir string) *DirPublisher {
	return &DirPublisher{dir: dir}
}

// Publish implements Publisher. Each file is written to a temporary file in the
// target directory and renamed into place, so readers never observe a partial
// document. status.json is renamed last: a page refresh can therefore only see
// a snapshot that matches the assets already on disk.
func (p *DirPublisher) Publish(ctx context.Context, files map[string][]byte) error {
	if p == nil || strings.TrimSpace(p.dir) == "" {
		return errors.New("dashboard: publish directory is not configured")
	}
	if len(files) == 0 {
		return errors.New("dashboard: no files to publish")
	}
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return fmt.Errorf("dashboard: create publish directory %s: %w", p.dir, err)
	}
	names := make([]string, 0, len(files))
	for name := range files {
		if err := validateFileName(name); err != nil {
			return err
		}
		names = append(names, name)
	}
	sort.Strings(names)
	// Publish the JSON document last so a reader that reloads after seeing a new
	// status.json always has the matching HTML/CSS/JS.
	sort.SliceStable(names, func(i, j int) bool {
		if names[i] == "status.json" {
			return false
		}
		if names[j] == "status.json" {
			return true
		}
		return names[i] < names[j]
	})
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := writeFileAtomic(p.dir, name, files[name]); err != nil {
			return err
		}
	}
	return nil
}

func validateFileName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("dashboard: invalid file name %q", name)
	}
	if name != filepath.Base(name) || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("dashboard: file name %q escapes the publish directory", name)
	}
	return nil
}

func writeFileAtomic(dir, name string, data []byte) (err error) {
	tmp, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return fmt.Errorf("dashboard: create temporary file for %s: %w", name, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("dashboard: chmod %s: %w", name, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("dashboard: write %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("dashboard: sync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("dashboard: close %s: %w", name, err)
	}
	target := filepath.Join(dir, name)
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("dashboard: rename %s: %w", name, err)
	}
	return nil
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
	if commitTimeout <= 0 {
		commitTimeout = 30 * time.Second
	}
	return &NexusPageDirPublisher{
		dir:           dir,
		anchor:        anchor,
		commitCommand: append([]string(nil), commitCommand...),
		commitTimeout: commitTimeout,
	}
}

// Publish implements Publisher.
func (p *NexusPageDirPublisher) Publish(ctx context.Context, files map[string][]byte) error {
	if p == nil || strings.TrimSpace(p.dir) == "" {
		return errors.New("dashboard: nexus page directory is not configured")
	}
	target, err := p.targetDir()
	if err != nil {
		return err
	}
	if err := NewDirPublisher(target).Publish(ctx, files); err != nil {
		return err
	}
	return p.commit(ctx)
}

func (p *NexusPageDirPublisher) targetDir() (string, error) {
	if strings.TrimSpace(p.anchor) == "" {
		return p.dir, nil
	}
	anchor := filepath.Clean(p.anchor)
	if filepath.IsAbs(anchor) || anchor == ".." || strings.HasPrefix(anchor, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("dashboard: anchor %q escapes the page directory", p.anchor)
	}
	return filepath.Join(p.dir, anchor), nil
}

func (p *NexusPageDirPublisher) commit(ctx context.Context) error {
	if len(p.commitCommand) == 0 {
		return nil
	}
	timeout := p.commitTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	commitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(commitCtx, p.commitCommand[0], p.commitCommand[1:]...)
	cmd.Dir = p.dir
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(output.String())
		if len(detail) > 300 {
			detail = detail[:300] + "…"
		}
		if commitCtx.Err() != nil {
			return fmt.Errorf("dashboard: commit command timed out: %w", commitCtx.Err())
		}
		if detail != "" {
			return fmt.Errorf("dashboard: commit command failed: %w: %s", err, detail)
		}
		return fmt.Errorf("dashboard: commit command failed: %w", err)
	}
	return nil
}

// MultiPublisher fans out to every configured publisher.
type MultiPublisher struct {
	publishers []Publisher
}

// NewMultiPublisher constructs a fan-out publisher.
func NewMultiPublisher(publishers ...Publisher) *MultiPublisher {
	return &MultiPublisher{publishers: append([]Publisher(nil), publishers...)}
}

// Publish implements Publisher. Every target is attempted even if an earlier
// one fails, so a broken mirror cannot stop the primary page from updating.
func (p *MultiPublisher) Publish(ctx context.Context, files map[string][]byte) error {
	if p == nil || len(p.publishers) == 0 {
		return errors.New("dashboard: no publishers are configured")
	}
	var errs []error
	for _, publisher := range p.publishers {
		if publisher == nil {
			continue
		}
		if err := publisher.Publish(ctx, files); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
