package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/alerts"
	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/model"
	"github.com/medivhc/certwarden/internal/store"
)

// check is the on-call inspection counterpart to doctor. doctor validates an
// installation (permissions, master key, backups); check summarizes the live
// data plane from SQLite and flags the conditions that page operators:
// expired/soon-to-expire certificates, renewal failures, stuck renewals,
// stale agents, and low disk. It is read-only and needs no running serve.
const (
	checkPass = "pass"
	checkWarn = "warn"
	checkFail = "fail"

	defaultCheckWarnDays       = 14
	defaultCheckCriticalDays   = 3
	defaultCheckRenewalWindow  = 24 * time.Hour
	defaultCheckStaleAgent     = 15 * time.Minute
	defaultCheckOverdueGrace   = time.Hour
	defaultCheckRepeatedFailed = 3
	defaultCheckBackupMaxAge   = 48 * time.Hour
)

type checkItem struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type checkCertificateSummary struct {
	Total            int `json:"total"`
	Active           int `json:"active"`
	Revoked          int `json:"revoked"`
	Expired          int `json:"expired"`
	ExpiringWarn     int `json:"expiring_warn"`
	ExpiringCritical int `json:"expiring_critical"`
	Overdue          int `json:"overdue"`
}

type checkRenewalSummary struct {
	Window        string `json:"window"`
	Total         int    `json:"total"`
	Succeeded     int    `json:"succeeded"`
	Failed        int    `json:"failed"`
	Scheduled     int    `json:"scheduled"`
	Running       int    `json:"running"`
	Overdue       int    `json:"overdue"`
	LastFailureAt string `json:"last_failure_at,omitempty"`
}

type checkAgentSummary struct {
	Total   int `json:"total"`
	Active  int `json:"active"`
	Stale   int `json:"stale"`
	Revoked int `json:"revoked"`
}

type checkBackupSummary struct {
	Directory  string `json:"directory"`
	Archives   int    `json:"archives"`
	LatestFile string `json:"latest_file,omitempty"`
	LatestAt   string `json:"latest_at,omitempty"`
	AgeSeconds int64  `json:"age_seconds,omitempty"`
	MaxAge     string `json:"max_age"`
	Fresh      bool   `json:"fresh"`
}

type checkSummary struct {
	Certificates checkCertificateSummary `json:"certificates"`
	Renewals     checkRenewalSummary     `json:"renewals"`
	Agents       checkAgentSummary       `json:"agents"`
	Backup       *checkBackupSummary     `json:"backup,omitempty"`
}

type checkReport struct {
	OK          bool         `json:"ok"`
	GeneratedAt string       `json:"generated_at"`
	Database    string       `json:"database"`
	Checks      []checkItem  `json:"checks"`
	Summary     checkSummary `json:"summary"`
}

type checkOptions struct {
	DataDir         string
	DBPath          string
	WarnDays        int
	CriticalDays    int
	RenewalWindow   time.Duration
	StaleAgentAfter time.Duration
	OverdueGrace    time.Duration
	DiskMinFree     uint64
	DiskWarnFree    uint64
	BackupDir       string
	BackupMaxAge    time.Duration
	Now             func() time.Time
}

func runCheckUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "check")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	dbPath := fs.String("db", "", "explicit database path (default: <data-dir>/certwarden.db)")
	warnDays := fs.Int("warn-days", defaultCheckWarnDays, "warn when an active certificate expires within this many days")
	criticalDays := fs.Int("critical-days", defaultCheckCriticalDays, "fail when an active certificate expires within this many days")
	rulesFile := fs.String("rules-file", "", "load expiry thresholds from an alerts rule YAML (same format as alerts.rules_file)")
	renewalWindow := fs.Duration("renewal-window", defaultCheckRenewalWindow, "lookback window for renewal outcomes")
	staleAgent := fs.Duration("stale-agent", defaultCheckStaleAgent, "warn when an active agent has not reported for this long")
	overdueGrace := fs.Duration("overdue-grace", defaultCheckOverdueGrace, "grace period before a due renewal is reported as overdue")
	diskMinFree := fs.String("disk-min-free", "512MiB", "free disk space below this size causes FAIL (e.g. 512MiB)")
	diskWarnFree := fs.String("disk-warn-free", "2GiB", "free disk space below this size causes WARN (e.g. 2GiB)")
	backupDir := fs.String("backup-dir", "", "optional backup directory to check for recent .tar.gz/.tar.gz.age archives")
	backupMaxAge := fs.Duration("backup-max-age", defaultCheckBackupMaxAge, "warn when the newest backup archive is older than this duration")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("check", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("check", fs.Args())
	}
	visited := make(map[string]bool)
	fs.Visit(func(flag *flag.Flag) { visited[flag.Name] = true })
	resolvedWarn, resolvedCritical, err := resolveCheckThresholds(*rulesFile, *warnDays, *criticalDays, visited["warn-days"], visited["critical-days"])
	if err != nil {
		return usageErrHint("point --rules-file at the same YAML used by alerts.rules_file", "%v", err)
	}
	*warnDays, *criticalDays = resolvedWarn, resolvedCritical
	if *warnDays < 1 || *criticalDays < 1 {
		return usageErrHint("use positive day counts, for example --warn-days 14 --critical-days 3",
			"check: --warn-days and --critical-days must be at least 1")
	}
	if *criticalDays > *warnDays {
		return usageErrHint("keep the critical window at or below the warning window",
			"check: --critical-days (%d) must not exceed --warn-days (%d)", *criticalDays, *warnDays)
	}
	if *renewalWindow < 0 || *staleAgent < 0 || *overdueGrace < 0 {
		return usageErrHint("durations must not be negative",
			"check: --renewal-window, --stale-agent and --overdue-grace must be >= 0")
	}
	if *backupMaxAge <= 0 {
		return usageErrHint("use a positive duration, for example --backup-max-age 24h",
			"check: --backup-max-age must be > 0")
	}
	minFree, err := parseByteSize(*diskMinFree)
	if err != nil {
		return usageErrHint("use sizes like 512MiB or 2GiB", "check: invalid --disk-min-free %q: %v", *diskMinFree, err)
	}
	warnFree, err := parseByteSize(*diskWarnFree)
	if err != nil {
		return usageErrHint("use sizes like 512MiB or 2GiB", "check: invalid --disk-warn-free %q: %v", *diskWarnFree, err)
	}

	if !*jsonOut {
		ui.Stepf("check: inspecting data under %s", *dataDir)
	}
	report := collectCheck(checkOptions{
		DataDir:         *dataDir,
		DBPath:          *dbPath,
		WarnDays:        *warnDays,
		CriticalDays:    *criticalDays,
		RenewalWindow:   *renewalWindow,
		StaleAgentAfter: *staleAgent,
		OverdueGrace:    *overdueGrace,
		DiskMinFree:     minFree,
		DiskWarnFree:    warnFree,
		BackupDir:       strings.TrimSpace(*backupDir),
		BackupMaxAge:    *backupMaxAge,
	})
	if *jsonOut {
		if err := writeJSON(ui.Out, report); err != nil {
			return err
		}
	} else {
		printCheckReport(ui, report)
	}
	if !report.OK {
		return withHint(errors.New("check: one or more checks failed"),
			"fix the [FAIL] rows above; [WARN] rows are advisory")
	}
	return nil
}

// resolveCheckThresholds turns the shared alerts rule ladder into check's
// two-level warn/critical thresholds. Explicit --warn-days/--critical-days
// flags win per field, so operators can use the reviewed alert file as the
// default and still tighten one tier for a release freeze.
func resolveCheckThresholds(rulesFile string, warnDays, criticalDays int, warnSet, criticalSet bool) (int, int, error) {
	if strings.TrimSpace(rulesFile) == "" {
		return warnDays, criticalDays, nil
	}
	rules, err := alerts.LoadRulesFile(rulesFile)
	if err != nil {
		return 0, 0, fmt.Errorf("check: --rules-file: %w", err)
	}
	derivedWarn, derivedCritical, err := checkThresholdsFromRules(rules)
	if err != nil {
		return 0, 0, err
	}
	if !warnSet {
		warnDays = derivedWarn
	}
	if !criticalSet {
		criticalDays = derivedCritical
	}
	return warnDays, criticalDays, nil
}

// checkThresholdsFromRules maps an expiry ladder onto check's two buckets:
// the widest critical tier is the FAIL boundary, and the widest info/warning
// tier above it is the WARN boundary. A ladder without a non-critical tier
// falls back to the widest threshold for both, which keeps check usable for a
// minimal one-rule configuration.
func checkThresholdsFromRules(rules []alerts.Rule) (int, int, error) {
	if len(rules) == 0 {
		return 0, 0, errors.New("check: --rules-file contains no rules")
	}
	widest := 0
	critical := 0
	warn := 0
	for _, rule := range rules {
		if rule.DaysBefore > widest {
			widest = rule.DaysBefore
		}
		if rule.Severity == alerts.SeverityCritical {
			if rule.DaysBefore > critical {
				critical = rule.DaysBefore
			}
			continue
		}
		if rule.DaysBefore > warn {
			warn = rule.DaysBefore
		}
	}
	if critical < 1 {
		return 0, 0, errors.New("check: --rules-file needs at least one critical rule with days_before >= 1")
	}
	if warn < critical {
		warn = widest
	}
	if warn < critical {
		warn = critical
	}
	return warn, critical, nil
}

func collectCheck(opts checkOptions) *checkReport {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	if opts.WarnDays <= 0 {
		opts.WarnDays = defaultCheckWarnDays
	}
	if opts.CriticalDays <= 0 {
		opts.CriticalDays = defaultCheckCriticalDays
	}
	if opts.RenewalWindow == 0 {
		opts.RenewalWindow = defaultCheckRenewalWindow
	}
	if opts.StaleAgentAfter == 0 {
		opts.StaleAgentAfter = defaultCheckStaleAgent
	}
	if opts.OverdueGrace == 0 {
		opts.OverdueGrace = defaultCheckOverdueGrace
	}
	if opts.DiskMinFree == 0 {
		opts.DiskMinFree = defaultDiskMinFree
	}
	if opts.DiskWarnFree == 0 {
		opts.DiskWarnFree = defaultDiskWarnFree
	}
	if opts.BackupMaxAge == 0 {
		opts.BackupMaxAge = defaultCheckBackupMaxAge
	}

	path := strings.TrimSpace(opts.DBPath)
	if path == "" {
		path = filepath.Join(opts.DataDir, "certwarden.db")
	}
	report := &checkReport{
		OK:          true,
		GeneratedAt: now.Format(time.RFC3339),
		Database:    path,
		Summary: checkSummary{
			Renewals: checkRenewalSummary{Window: opts.RenewalWindow.String()},
		},
	}

	checkDisk := func() {
		if opts.DataDir == "" {
			return
		}
		free, err := freeDisk(opts.DataDir)
		if err != nil {
			report.warn("disk", "无法读取磁盘空间: %v", err)
			return
		}
		switch {
		case free < opts.DiskMinFree:
			report.fail("disk", "可用空间仅 %s，低于 %s", humanBytes(free), humanBytes(opts.DiskMinFree))
		case free < opts.DiskWarnFree:
			report.warn("disk", "可用空间 %s，建议至少 %s", humanBytes(free), humanBytes(opts.DiskWarnFree))
		default:
			report.pass("disk", "可用空间 %s", humanBytes(free))
		}
	}

	checkBackup := func() {
		if opts.BackupDir == "" {
			return
		}
		report.checkBackupHealth(opts.BackupDir, opts.BackupMaxAge, now)
	}
	finishAux := func() {
		checkDisk()
		checkBackup()
	}

	if path != ":memory:" {
		if _, err := os.Stat(path); err != nil {
			report.fail("database", "未找到 %s；先运行 warden-server migrate 或 install.sh install", path)
			finishAux()
			return report
		}
	}
	st, err := store.Open(path)
	if err != nil {
		report.fail("database", "无法打开 %s: %v", path, err)
		finishAux()
		return report
	}
	defer func() { _ = st.Close() }()

	if err := st.Ping(context.Background()); err != nil {
		report.fail("database", "连接失败: %v", err)
		finishAux()
		return report
	}
	if err := st.IntegrityCheck(context.Background()); err != nil {
		report.fail("database", "%v", err)
		finishAux()
		return report
	}
	schema, err := st.SchemaVersion(context.Background())
	if err != nil {
		report.fail("database", "读取 schema 版本失败: %v", err)
		finishAux()
		return report
	}
	report.pass("database", "schema %d，integrity ok", schema)

	certs, err := loadCheckCertificates(st)
	if err != nil {
		report.fail("certificates", "%v", err)
	} else {
		report.Summary.Certificates = summarizeCertificates(certs, now, opts.WarnDays, opts.CriticalDays)
		report.checkCertificateHealth(opts)
	}

	renewals, err := st.ListRenewals(context.Background(), "")
	if err != nil {
		report.fail("renewals", "%v", err)
	} else {
		report.Summary.Renewals.Total, report.Summary.Renewals.Succeeded, report.Summary.Renewals.Failed,
			report.Summary.Renewals.Scheduled, report.Summary.Renewals.Running,
			report.Summary.Renewals.Overdue, report.Summary.Renewals.LastFailureAt =
			summarizeRenewals(renewals, now, opts.RenewalWindow, opts.OverdueGrace)
		report.checkRenewalHealth()
	}

	agents, err := st.ListAgents(context.Background())
	if err != nil {
		report.fail("agents", "%v", err)
	} else {
		report.Summary.Agents = summarizeAgents(agents, now, opts.StaleAgentAfter)
		report.checkAgentHealth()
	}

	finishAux()
	return report
}

func loadCheckCertificates(st *store.SQLiteStore) ([]*model.Certificate, error) {
	certs, err := st.ListCertificates(context.Background())
	if err != nil {
		return nil, fmt.Errorf("读取证书失败: %w", err)
	}
	return certs, nil
}

func summarizeCertificates(certs []*model.Certificate, now time.Time, warnDays, criticalDays int) checkCertificateSummary {
	var summary checkCertificateSummary
	warnAfter := now.Add(time.Duration(warnDays) * 24 * time.Hour)
	criticalAfter := now.Add(time.Duration(criticalDays) * 24 * time.Hour)
	summary.Total = len(certs)
	for _, cert := range certs {
		switch cert.Status {
		case model.CertificateActive:
			summary.Active++
		case model.CertificateRevoked:
			summary.Revoked++
		case model.CertificateExpired:
			summary.Expired++
		}
		if cert.Status != model.CertificateActive || cert.NotAfter.IsZero() {
			continue
		}
		switch {
		case !cert.NotAfter.After(now):
			summary.Overdue++
		case cert.NotAfter.Before(criticalAfter):
			summary.ExpiringCritical++
		case cert.NotAfter.Before(warnAfter):
			summary.ExpiringWarn++
		}
	}
	return summary
}

func summarizeRenewals(renewals []*model.Renewal, now time.Time, window, grace time.Duration) (total, succeeded, failed, scheduled, running, overdue int, lastFailure string) {
	cutoff := now.Add(-window)
	overdueBefore := now.Add(-grace)
	var lastFailureAt time.Time
	for _, renewal := range renewals {
		inWindow := !renewal.CreatedAt.IsZero() && !renewal.CreatedAt.Before(cutoff)
		switch renewal.Status {
		case model.RenewalSucceeded:
			if inWindow {
				succeeded++
			}
		case model.RenewalFailed:
			if inWindow {
				failed++
				at := renewal.CreatedAt
				if renewal.FinishedAt != nil {
					at = *renewal.FinishedAt
				}
				if lastFailureAt.IsZero() || at.After(lastFailureAt) {
					lastFailureAt = at
				}
			}
		case model.RenewalScheduled:
			scheduled++
			if !renewal.ScheduledAt.IsZero() && renewal.ScheduledAt.Before(overdueBefore) {
				overdue++
			}
		case model.RenewalRunning:
			running++
			if renewal.StartedAt != nil && renewal.StartedAt.Before(overdueBefore) {
				overdue++
			}
		}
		if inWindow {
			total++
		}
	}
	if !lastFailureAt.IsZero() {
		lastFailure = lastFailureAt.UTC().Format(time.RFC3339)
	}
	return total, succeeded, failed, scheduled, running, overdue, lastFailure
}

func summarizeAgents(agents []*model.Agent, now time.Time, staleAfter time.Duration) checkAgentSummary {
	var summary checkAgentSummary
	cutoff := now.Add(-staleAfter)
	summary.Total = len(agents)
	for _, agent := range agents {
		if agent.Status == model.AgentRevoked {
			summary.Revoked++
			continue
		}
		summary.Active++
		if agent.LastSeenAt == nil || agent.LastSeenAt.Before(cutoff) {
			summary.Stale++
		}
	}
	return summary
}

func (r *checkReport) checkCertificateHealth(opts checkOptions) {
	s := r.Summary.Certificates
	switch {
	case s.Total == 0:
		r.warn("certificates", "尚无证书；签发/续期链路尚未验证")
	case s.Overdue > 0:
		r.fail("certificates", "%d 张 active 证书已过期；检查续期失败与分发状态", s.Overdue)
	case s.ExpiringCritical > 0:
		r.fail("certificates", "%d 张 active 证书将在 %d 天内到期（active=%d, %d 天内=%d）",
			s.ExpiringCritical, opts.CriticalDays, s.Active, opts.WarnDays, s.ExpiringWarn)
	case s.ExpiringWarn > 0:
		r.warn("certificates", "%d 张 active 证书将在 %d 天内到期（active=%d）",
			s.ExpiringWarn, opts.WarnDays, s.Active)
	default:
		r.pass("certificates", "active=%d revoked=%d expired=%d，无临期证书", s.Active, s.Revoked, s.Expired)
	}
}

func (r *checkReport) checkRenewalHealth() {
	s := r.Summary.Renewals
	switch {
	case s.Failed >= defaultCheckRepeatedFailed:
		r.fail("renewals", "%s 内 %d 次续期失败（窗口内 %d 次尝试）；检查 ACME、DNS 与出站网络",
			s.Window, s.Failed, s.Total)
	case s.Failed > 0:
		r.warn("renewals", "%s 内 %d 次续期失败；最近失败 %s", s.Window, s.Failed, s.LastFailureAt)
	case s.Overdue > 0:
		r.warn("renewals", "%d 个续期已超过调度时间仍未完成（scheduled=%d running=%d）",
			s.Overdue, s.Scheduled, s.Running)
	default:
		r.pass("renewals", "%s 内成功 %d 次，失败 0 次，待执行 %d 个",
			s.Window, s.Succeeded, s.Scheduled+s.Running)
	}
}

func (r *checkReport) checkAgentHealth() {
	s := r.Summary.Agents
	switch {
	case s.Stale > 0:
		r.warn("agents", "%d/%d 个 active agent 超过上报窗口未更新（revoked=%d）", s.Stale, s.Active, s.Revoked)
	case s.Active == 0 && s.Revoked == 0:
		r.pass("agents", "尚未注册 agent")
	default:
		r.pass("agents", "active=%d revoked=%d，全部在线上报", s.Active, s.Revoked)
	}
}

// checkBackupHealth reports the age of the newest backup archive. It mirrors
// doctor's backup recency rule but is opt-in in check so the read-only triage
// command stays usable without access to the backup directory. Missing or
// stale archives are advisory WARNs rather than FAILs, matching doctor.
func (r *checkReport) checkBackupHealth(dir string, maxAge time.Duration, now time.Time) {
	summary := &checkBackupSummary{Directory: dir, MaxAge: maxAge.String()}
	r.Summary.Backup = summary
	entries, err := os.ReadDir(dir)
	if err != nil {
		r.warn("backups", "无法读取 %s: %v", dir, err)
		return
	}
	var newest time.Time
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tar.gz.age") {
			continue
		}
		summary.Archives++
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().After(newest) || (info.ModTime().Equal(newest) && (summary.LatestFile == "" || name > summary.LatestFile)) {
			newest = info.ModTime().UTC()
			summary.LatestFile = name
		}
	}
	if summary.Archives == 0 || summary.LatestFile == "" {
		r.warn("backups", "%s 中没有备份归档；确认 certwarden-backup.timer 已启用", dir)
		return
	}
	age := now.Sub(newest)
	if age < 0 {
		age = 0
	}
	summary.LatestAt = newest.Format(time.RFC3339)
	summary.AgeSeconds = int64(age / time.Second)
	summary.Fresh = age <= maxAge
	if !summary.Fresh {
		r.warn("backups", "最新归档 %s 为 %s 前（%d 份，阈值 %s）；检查备份 timer",
			summary.LatestFile, roundDuration(age), summary.Archives, maxAge)
		return
	}
	r.pass("backups", "%d 份归档，最新 %s（%s 前）", summary.Archives, summary.LatestFile, roundDuration(age))
}

func (r *checkReport) pass(name, format string, args ...any) {
	r.Checks = append(r.Checks, checkItem{Name: name, Status: checkPass, Detail: fmt.Sprintf(format, args...)})
}

func (r *checkReport) warn(name, format string, args ...any) {
	r.Checks = append(r.Checks, checkItem{Name: name, Status: checkWarn, Detail: fmt.Sprintf(format, args...)})
}

func (r *checkReport) fail(name, format string, args ...any) {
	r.OK = false
	r.Checks = append(r.Checks, checkItem{Name: name, Status: checkFail, Detail: fmt.Sprintf(format, args...)})
}

func printCheckReport(ui *cliui.UI, report *checkReport) {
	ui.Printf("warden-server check %s\n", version)
	passed, warned, failed := 0, 0, 0
	for _, check := range report.Checks {
		switch check.Status {
		case checkPass:
			passed++
			ui.Checkf(cliui.StatusPass, check.Name, "%s", check.Detail)
		case checkWarn:
			warned++
			ui.Checkf(cliui.StatusWarn, check.Name, "%s", check.Detail)
		case checkFail:
			failed++
			ui.Checkf(cliui.StatusFail, check.Name, "%s", check.Detail)
		default:
			ui.Checkf(cliui.StatusInfo, check.Name, "%s", check.Detail)
		}
	}
	certs := report.Summary.Certificates
	renewals := report.Summary.Renewals
	agents := report.Summary.Agents
	ui.Printf("  summary: %d active / %d total certificates, %d failed renewals (%s), %d/%d agents stale\n",
		certs.Active, certs.Total, renewals.Failed, renewals.Window, agents.Stale, agents.Active)
	summary := fmt.Sprintf("%d passed", passed)
	if warned > 0 {
		summary += fmt.Sprintf(", %d %s", warned, cliui.Plural(warned, "warning", "warnings"))
	}
	if failed > 0 {
		summary += fmt.Sprintf(", %d failed", failed)
	}
	if report.OK {
		ui.Printf("check: %s (%s)\n", ui.Green("OK"), summary)
		return
	}
	ui.Printf("check: %s (%s)\n", ui.Red("FAILED"), summary)
}
