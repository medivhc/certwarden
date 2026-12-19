package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
)

func TestAuditAppendAndFilters(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	base := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	entries := []*model.AuditEntry{
		{At: base, Actor: "admin", Action: "agent.create", Target: "agt_1", DetailJSON: `{"name":"web-1"}`},
		{At: base.Add(time.Hour), Actor: "alice", Action: "agent.grants", Target: "agt_1", RequestID: "req-2"},
		{At: base.Add(2 * time.Hour), Actor: "admin", Action: "agent.revoke", Target: "agt_2"},
	}
	for _, entry := range entries {
		if err := s.RecordAudit(ctx, entry); err != nil {
			t.Fatalf("RecordAudit: %v", err)
		}
		if entry.ID == 0 {
			t.Fatal("RecordAudit did not assign an id")
		}
	}
	if entries[2].DetailJSON != "{}" {
		t.Fatalf("empty detail = %q, want {}", entries[2].DetailJSON)
	}

	all, err := s.ListAudit(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("entries = %d, want 3", len(all))
	}
	if all[0].Target != "agt_2" || all[2].Target != "agt_1" {
		t.Fatalf("unexpected order: %+v", all)
	}

	window, err := s.ListAudit(ctx, AuditFilter{Since: base.Add(30 * time.Minute), Until: base.Add(90 * time.Minute)})
	if err != nil {
		t.Fatalf("ListAudit window: %v", err)
	}
	if len(window) != 1 || window[0].Action != "agent.grants" {
		t.Fatalf("window = %+v", window)
	}

	byActor, err := s.ListAudit(ctx, AuditFilter{Actor: "admin"})
	if err != nil {
		t.Fatalf("ListAudit actor: %v", err)
	}
	if len(byActor) != 2 {
		t.Fatalf("admin entries = %d, want 2", len(byActor))
	}

	byAction, err := s.ListAudit(ctx, AuditFilter{Action: "agent.revoke"})
	if err != nil {
		t.Fatalf("ListAudit action: %v", err)
	}
	if len(byAction) != 1 || byAction[0].Target != "agt_2" {
		t.Fatalf("action filter = %+v", byAction)
	}

	limited, err := s.ListAudit(ctx, AuditFilter{Target: "agt_1", Limit: 1})
	if err != nil {
		t.Fatalf("ListAudit limit: %v", err)
	}
	if len(limited) != 1 || limited[0].Action != "agent.grants" {
		t.Fatalf("limited = %+v", limited)
	}
}

func TestAuditDefaultsAndValidation(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	entry := &model.AuditEntry{Action: "backup.create"}
	before := time.Now().UTC().Add(-time.Second)
	if err := s.RecordAudit(ctx, entry); err != nil {
		t.Fatalf("RecordAudit: %v", err)
	}
	if entry.At.Before(before) {
		t.Fatalf("At was not defaulted: %v", entry.At)
	}
	got, err := s.ListAudit(ctx, AuditFilter{Action: "backup.create"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(got) != 1 || got[0].DetailJSON != "{}" || got[0].Actor != "" {
		t.Fatalf("stored entry = %+v", got)
	}
	if err := s.RecordAudit(ctx, nil); err == nil {
		t.Fatal("nil audit entry was accepted")
	}
	if err := s.RecordAudit(ctx, &model.AuditEntry{Actor: "admin"}); err == nil {
		t.Fatal("audit entry without action was accepted")
	}
}

func TestAuditExportStreamsMatchingEntriesChronologically(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	base := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	for _, entry := range []*model.AuditEntry{
		{At: base.Add(-time.Hour), Actor: "admin", Action: "agent.create", Target: "agt_old"},
		{At: base.Add(2 * time.Hour), Actor: "admin", Action: "agent.grants", Target: "agt_new"},
		{At: base, Actor: "admin", Action: "agent.create", Target: "agt_first"},
		{At: base.Add(time.Hour), Actor: "alice", Action: "agent.revoke", Target: "agt_alice"},
	} {
		if err := s.RecordAudit(ctx, entry); err != nil {
			t.Fatalf("RecordAudit: %v", err)
		}
	}

	filter := AuditFilter{
		Since: base,
		Until: base.Add(3 * time.Hour),
		Actor: "admin",
		Limit: 1, // ExportAudit must ignore the list limit and stream every match.
	}
	var got []*model.AuditEntry
	if err := s.ExportAudit(ctx, filter, func(entry *model.AuditEntry) error {
		got = append(got, entry)
		return nil
	}); err != nil {
		t.Fatalf("ExportAudit: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("exported %d entries, want 2: %+v", len(got), got)
	}
	if got[0].Target != "agt_first" || got[1].Target != "agt_new" {
		t.Fatalf("export order = [%s, %s], want oldest first", got[0].Target, got[1].Target)
	}

	stop := errors.New("stop export")
	calls := 0
	err := s.ExportAudit(ctx, AuditFilter{}, func(*model.AuditEntry) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("ExportAudit callback error = %v, want %v", err, stop)
	}
	if calls != 1 {
		t.Fatalf("callback invoked %d times after error, want 1", calls)
	}
}

func TestAuditPruneRemovesOnlyEntriesOlderThanCutoff(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	cutoff := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	for _, entry := range []*model.AuditEntry{
		{At: cutoff.Add(-time.Hour), Action: "agent.create", Target: "old"},
		{At: cutoff, Action: "agent.create", Target: "exact"},
		{At: cutoff.Add(time.Hour), Action: "agent.create", Target: "new"},
	} {
		if err := s.RecordAudit(ctx, entry); err != nil {
			t.Fatalf("RecordAudit: %v", err)
		}
	}

	count, err := s.CountAuditBefore(ctx, cutoff)
	if err != nil {
		t.Fatalf("CountAuditBefore: %v", err)
	}
	if count != 1 {
		t.Fatalf("CountAuditBefore = %d, want 1", count)
	}
	deleted, err := s.PruneAudit(ctx, cutoff)
	if err != nil {
		t.Fatalf("PruneAudit: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("PruneAudit deleted %d, want 1", deleted)
	}
	remaining, err := s.ListAudit(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("ListAudit after prune: %v", err)
	}
	if len(remaining) != 2 {
		t.Fatalf("remaining = %d, want 2: %+v", len(remaining), remaining)
	}
	kept := map[string]bool{}
	for _, entry := range remaining {
		kept[entry.Target] = true
	}
	if kept["old"] {
		t.Fatalf("entry before cutoff was not pruned: %+v", remaining)
	}
	if !kept["exact"] || !kept["new"] {
		t.Fatalf("remaining = %+v, want exact and new (cutoff is exclusive)", remaining)
	}
	count, err = s.CountAuditBefore(ctx, cutoff)
	if err != nil {
		t.Fatalf("CountAuditBefore after prune: %v", err)
	}
	if count != 0 {
		t.Fatalf("CountAuditBefore after prune = %d, want 0", count)
	}
	deleted, err = s.PruneAudit(ctx, cutoff)
	if err != nil {
		t.Fatalf("second PruneAudit: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("second PruneAudit deleted %d, want 0", deleted)
	}
}

func TestAuditPruneRejectsZeroCutoff(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if _, err := s.CountAuditBefore(ctx, time.Time{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("CountAuditBefore(zero) = %v, want ErrInvalid", err)
	}
	if _, err := s.PruneAudit(ctx, time.Time{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PruneAudit(zero) = %v, want ErrInvalid", err)
	}
}
