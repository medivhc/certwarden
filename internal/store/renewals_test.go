package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/model"
)

func seedCertificate(t *testing.T, s *SQLiteStore) *model.Certificate {
	t.Helper()
	cert, err := s.SaveCertificateVersion(context.Background(), certVersionInput(
		"cert_0123456789abcdefghij", 1, "fp-renewal-test", []string{"example.com", "www.example.com"},
	))
	if err != nil {
		t.Fatalf("SaveCertificateVersion: %v", err)
	}
	return cert
}

func TestRenewalLifecycleAndDeduplication(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	cert := seedCertificate(t, s)
	now := time.Now().UTC().Truncate(time.Second)

	first := &model.Renewal{
		CertificateID: cert.ID,
		Trigger:       model.RenewalTriggerScheduler,
		Status:        model.RenewalScheduled,
		ScheduledAt:   now,
		CreatedAt:     now,
	}
	if err := s.CreateRenewal(ctx, first); err != nil {
		t.Fatalf("CreateRenewal: %v", err)
	}
	if first.ID == "" {
		t.Fatal("CreateRenewal did not assign an id")
	}

	active, err := s.GetActiveRenewal(ctx, cert.ID)
	if err != nil {
		t.Fatalf("GetActiveRenewal: %v", err)
	}
	if active.ID != first.ID || active.Status != model.RenewalScheduled {
		t.Fatalf("active = %+v, want %s scheduled", active, first.ID)
	}

	duplicate := &model.Renewal{
		CertificateID: cert.ID,
		Trigger:       model.RenewalTriggerAgent,
		Status:        model.RenewalScheduled,
		ScheduledAt:   now,
		CreatedAt:     now,
	}
	if err := s.CreateRenewal(ctx, duplicate); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateRenewal error = %v, want ErrConflict", err)
	}

	due, err := s.ListDueRenewals(ctx, now.Add(time.Second), 10)
	if err != nil {
		t.Fatalf("ListDueRenewals: %v", err)
	}
	if len(due) != 1 || due[0].ID != first.ID {
		t.Fatalf("due = %+v, want first renewal", due)
	}

	started := now.Add(10 * time.Second)
	first.Status = model.RenewalRunning
	first.StartedAt = &started
	if err := s.UpdateRenewal(ctx, first); err != nil {
		t.Fatalf("UpdateRenewal running: %v", err)
	}
	loaded, err := s.GetRenewal(ctx, first.ID)
	if err != nil {
		t.Fatalf("GetRenewal: %v", err)
	}
	if loaded.Status != model.RenewalRunning || loaded.StartedAt == nil {
		t.Fatalf("loaded = %+v, want running with started_at", loaded)
	}

	finished := now.Add(20 * time.Second)
	first.Status = model.RenewalFailed
	first.FinishedAt = &finished
	first.Error = "boom"
	if err := s.UpdateRenewal(ctx, first); err != nil {
		t.Fatalf("UpdateRenewal failed: %v", err)
	}
	if _, err := s.GetActiveRenewal(ctx, cert.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetActiveRenewal after failure = %v, want ErrNotFound", err)
	}

	retry := &model.Renewal{
		CertificateID: cert.ID,
		Trigger:       model.RenewalTriggerScheduler,
		Status:        model.RenewalScheduled,
		ScheduledAt:   now.Add(15 * time.Minute),
		CreatedAt:     now.Add(time.Minute),
	}
	if err := s.CreateRenewal(ctx, retry); err != nil {
		t.Fatalf("CreateRenewal retry: %v", err)
	}
	history, err := s.ListRenewals(ctx, cert.ID)
	if err != nil {
		t.Fatalf("ListRenewals: %v", err)
	}
	if len(history) != 2 || history[0].ID != retry.ID || history[1].ID != first.ID {
		t.Fatalf("history = %+v, want retry then failed", history)
	}
}

func TestListingsAndPing(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	cert := seedCertificate(t, s)
	now := time.Now().UTC()

	certs, err := s.ListCertificates(ctx)
	if err != nil {
		t.Fatalf("ListCertificates: %v", err)
	}
	if len(certs) != 1 || certs[0].ID != cert.ID {
		t.Fatalf("certificates = %+v", certs)
	}

	agent := &model.Agent{
		ID:                  "agt_0123456789abcdefghij",
		Name:                "edge-1",
		SigningPublicKey:    "sign",
		EncryptionPublicKey: "enc",
		Status:              model.AgentActive,
		Version:             "v1",
		CreatedAt:           now,
	}
	if err := s.CreateAgent(ctx, agent); err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	agents, err := s.ListAgents(ctx)
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}
	if len(agents) != 1 || agents[0].ID != agent.ID {
		t.Fatalf("agents = %+v", agents)
	}

	report := &model.AgentReport{
		AgentID:           agent.ID,
		CertificateID:     cert.ID,
		Version:           1,
		FingerprintSHA256: cert.FingerprintSHA256,
		InstalledAt:       now,
		LastSeenAt:        now,
		ReloadStatus:      "ok",
	}
	if err := s.RecordReport(ctx, report); err != nil {
		t.Fatalf("RecordReport: %v", err)
	}
	reports, err := s.ListReports(ctx, cert.ID)
	if err != nil {
		t.Fatalf("ListReports: %v", err)
	}
	if len(reports) != 1 || reports[0].AgentID != agent.ID || reports[0].ReloadStatus != "ok" {
		t.Fatalf("reports = %+v", reports)
	}
	if all, err := s.ListReports(ctx, ""); err != nil || len(all) != 1 {
		t.Fatalf("ListReports all = %+v, %v", all, err)
	}
}
