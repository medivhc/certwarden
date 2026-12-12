package store

import (
	"context"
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
