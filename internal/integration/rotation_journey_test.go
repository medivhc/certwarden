package integration

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/medivhc/certwarden/internal/agent"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/renewal"
	"github.com/medivhc/certwarden/pkg/protocol"
)

type recordingHooks struct {
	events []protocol.HookEvent
}

func (h *recordingHooks) Run(_ context.Context, event protocol.HookEvent) error {
	h.events = append(h.events, event)
	return nil
}

func (h *recordingHooks) types() []string {
	var out []string
	for _, event := range h.events {
		if event.Type != "validate" {
			out = append(out, event.Type)
		}
	}
	return out
}

// TestCertificateRotationJourney covers the complete product path for one
// certificate: initial agent install, scheduler-triggered renewal near expiry,
// a new immutable certificate version, distribution of the new bundle, agent
// reinstallation with the "renewed" hook, and an unchanged ETag on the next
// pass. It uses real SQLite, the real certificate repository, the real
// distribution API, and the real agent runner/installer; only the ACME issuer
// is replaced.
func TestCertificateRotationJourney(t *testing.T) {
	env := newDistributionEnv(t)
	defer env.close()
	// Keep distribution and renewal timestamps aligned with the fixture so the
	// agent-triggered renewal is immediately due.
	env.dist.SetClock(func() time.Time { return env.fixture.now })

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	client, keys, enrolled := enrollAgent(t, env, "rotation-node", []string{"example.com", "*.example.com"})
	certID := env.fixture.cert.ID
	stateDir := t.TempDir()
	outputDir := t.TempDir()
	state := agent.NewStateStore(filepath.Join(stateDir, "state.json"))
	if err := state.Save(&agent.State{AgentID: enrolled.AgentID, RefreshToken: enrolled.RefreshToken}); err != nil {
		t.Fatalf("Save state: %v", err)
	}
	cfg := config.AgentConfig{
		ServerURL:     env.api.URL,
		AgentName:     "rotation-node",
		StateDir:      stateDir,
		OutputDir:     outputDir,
		CheckInterval: "1h",
		Jitter:        "0s",
		RenewBefore:   "720h",
		HTTPTimeout:   "5s",
		Files:         config.FilesConfig{KeyMode: "0600", CertMode: "0644", KeepVersions: 2},
	}
	hooks := &recordingHooks{}
	installer := agent.NewInstallerWithKey(cfg, keys.Encryption)
	runner := agent.NewRunner(cfg, client, installer, hooks, state)
	runner.SetKeys(keys)

	// 1. Initial install: version 1 lands on disk and is reported.
	if err := runner.Once(ctx); err != nil {
		t.Fatalf("initial Once: %v", err)
	}
	saved, err := state.Load()
	if err != nil {
		t.Fatalf("initial state: %v", err)
	}
	if got := saved.Certificates[certID]; got.Version != 1 || !got.ReloadOK {
		t.Fatalf("initial certificate state = %+v", got)
	}
	if types := hooks.types(); len(types) != 1 || types[0] != "issued" {
		t.Fatalf("initial hook events = %v, want [issued]", types)
	}
	certsBefore, err := client.ListCertificates(ctx, "")
	if err != nil || len(certsBefore) != 1 {
		t.Fatalf("ListCertificates before rotation = %+v, %v", certsBefore, err)
	}
	v1ETag := certsBefore[0].BundleETag
	v1Fingerprint := env.fixture.cert.FingerprintSHA256

	// 2. Scheduler sees the 10-day certificate in the 30-day window and renews.
	issuer := &fakeIssuer{}
	scheduler := renewal.NewSchedulerWithOptions(env.fixture.store, issuer, renewal.Options{
		Before:        30 * 24 * time.Hour,
		CheckInterval: time.Minute,
		RetryBackoff:  []time.Duration{time.Minute},
		Saver:         env.fixture.repo,
		GC:            env.fixture.repo,
		Now:           func() time.Time { return env.fixture.now },
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := scheduler.Tick(ctx, env.fixture.now); err != nil {
		t.Fatalf("scheduler Tick: %v", err)
	}
	if err := scheduler.ProcessDue(ctx, env.fixture.now); err != nil {
		t.Fatalf("scheduler ProcessDue: %v", err)
	}
	if issuer.count() != 1 {
		t.Fatalf("issuer calls = %d, want 1", issuer.count())
	}
	renewed, err := env.fixture.store.GetCertificate(ctx, certID)
	if err != nil {
		t.Fatalf("renewed certificate: %v", err)
	}
	if renewed.CurrentVersion != 2 {
		t.Fatalf("current version = %d, want 2", renewed.CurrentVersion)
	}
	if renewed.FingerprintSHA256 == "" || renewed.FingerprintSHA256 == v1Fingerprint {
		t.Fatalf("fingerprint did not change: %q -> %q", v1Fingerprint, renewed.FingerprintSHA256)
	}
	if !renewed.NotAfter.After(env.fixture.now.Add(80 * 24 * time.Hour)) {
		t.Fatalf("renewed not_after = %s, want ~90 days", renewed.NotAfter)
	}
	versions, err := env.fixture.store.ListVersions(ctx, certID)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 2 || versions[0].Version != 2 || !versions[0].IsCurrent || versions[1].Version != 1 || versions[1].IsCurrent {
		t.Fatalf("versions after renewal = %+v", versions)
	}
	history, err := env.fixture.store.ListRenewals(ctx, certID)
	if err != nil {
		t.Fatalf("ListRenewals: %v", err)
	}
	if len(history) == 0 || history[0].Status != model.RenewalSucceeded {
		t.Fatalf("renewal history = %+v", history)
	}

	// 3. The agent fetches the new bundle, reinstalls atomically, runs the
	// renewal hook, and reports version 2.
	if err := runner.Once(ctx); err != nil {
		t.Fatalf("rotation Once: %v", err)
	}
	if types := hooks.types(); len(types) != 2 || types[0] != "issued" || types[1] != "renewed" {
		t.Fatalf("hook events after rotation = %v, want [issued renewed]", types)
	}
	saved, err = state.Load()
	if err != nil {
		t.Fatalf("rotated state: %v", err)
	}
	rotated := saved.Certificates[certID]
	if rotated.Version != 2 || !rotated.ReloadOK {
		t.Fatalf("rotated certificate state = %+v", rotated)
	}
	if rotated.Fingerprint != renewed.FingerprintSHA256 {
		t.Fatalf("state fingerprint = %q, want %q", rotated.Fingerprint, renewed.FingerprintSHA256)
	}

	metaPath := filepath.Join(outputDir, certID, "current", "meta.json")
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("read current meta: %v", err)
	}
	var meta struct {
		Version     int    `json:"version"`
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		t.Fatalf("decode current meta: %v", err)
	}
	if meta.Version != 2 || meta.Fingerprint != renewed.FingerprintSHA256 {
		t.Fatalf("current meta = %+v, want version 2 fingerprint %s", meta, renewed.FingerprintSHA256)
	}
	for _, version := range []string{"1", "2"} {
		if _, err := os.Stat(filepath.Join(outputDir, certID, version, "fullchain.pem")); err != nil {
			t.Fatalf("retained version %s: %v", version, err)
		}
	}

	reports, err := env.fixture.store.ListReports(ctx, certID)
	if err != nil {
		t.Fatalf("ListReports: %v", err)
	}
	if len(reports) != 1 {
		t.Fatalf("reports = %+v, want one upserted report", reports)
	}
	if reports[0].Version != 2 || reports[0].ReloadStatus != "ok" || reports[0].FingerprintSHA256 != renewed.FingerprintSHA256 {
		t.Fatalf("rotated report = %+v", reports[0])
	}

	// The distribution metadata must expose the new version/ETag as well.
	certsAfter, err := client.ListCertificates(ctx, "")
	if err != nil || len(certsAfter) != 1 {
		t.Fatalf("ListCertificates after rotation = %+v, %v", certsAfter, err)
	}
	if certsAfter[0].BundleETag == "" || certsAfter[0].BundleETag == v1ETag {
		t.Fatalf("bundle etag did not change: %q", certsAfter[0].BundleETag)
	}
	if certsAfter[0].CurrentVersion != 2 || certsAfter[0].FingerprintSHA256 != renewed.FingerprintSHA256 {
		t.Fatalf("distribution metadata after rotation = %+v", certsAfter[0])
	}
	bundle, _, err := client.FetchBundle(ctx, certID, "")
	if err != nil {
		t.Fatalf("FetchBundle after rotation: %v", err)
	}
	if bundle.Version != 2 || bundle.FingerprintSHA256 != renewed.FingerprintSHA256 {
		t.Fatalf("rotated bundle = version %d fingerprint %q", bundle.Version, bundle.FingerprintSHA256)
	}

	// 4. A further pass is a no-op: same ETag, no reinstall, no new report.
	before, err := os.Stat(filepath.Join(outputDir, certID, "current", "fullchain.pem"))
	if err != nil {
		t.Fatalf("stat current fullchain: %v", err)
	}
	if err := runner.Once(ctx); err != nil {
		t.Fatalf("steady-state Once: %v", err)
	}
	after, err := os.Stat(filepath.Join(outputDir, certID, "current", "fullchain.pem"))
	if err != nil {
		t.Fatalf("stat current fullchain after steady pass: %v", err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("steady-state pass reinstalled an unchanged certificate")
	}
	if types := hooks.types(); len(types) != 2 {
		t.Fatalf("steady-state pass emitted extra hooks: %v", types)
	}
}
