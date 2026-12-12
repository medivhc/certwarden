package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/cryptox"
	"github.com/medivhc/certwarden/internal/recovery"
)

// doctor status values are stable for scripts and JSON consumers.
const (
	doctorPass = "pass"
	doctorWarn = "warn"
	doctorFail = "fail"
)

// Default disk thresholds. The fail threshold is intentionally conservative
// for production installs; tests and small CI hosts can override them via
// doctorOptions or --disk-min-free/--disk-warn-free.
const (
	defaultDiskMinFree  uint64 = 512 << 20 // 512 MiB
	defaultDiskWarnFree uint64 = 2 << 30   // 2 GiB
)

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type doctorReport struct {
	OK     bool          `json:"ok"`
	Checks []doctorCheck `json:"checks"`
}

type doctorOptions struct {
	DataDir      string
	MasterKey    string
	Config       string
	BackupDir    string
	AllowExpired bool
	Now          func() time.Time
	// DiskMinFree and DiskWarnFree override the default 512 MiB / 2 GiB
	// thresholds. Zero values fall back to the defaults.
	DiskMinFree  uint64
	DiskWarnFree uint64
}

func (r *doctorReport) add(name, status, detail string) {
	r.Checks = append(r.Checks, doctorCheck{Name: name, Status: status, Detail: detail})
	if status == doctorFail {
		r.OK = false
	}
}

func (r *doctorReport) pass(name, format string, args ...any) {
	r.add(name, doctorPass, fmt.Sprintf(format, args...))
}

func (r *doctorReport) warn(name, format string, args ...any) {
	r.add(name, doctorWarn, fmt.Sprintf(format, args...))
}

func (r *doctorReport) fail(name, format string, args ...any) {
	r.add(name, doctorFail, fmt.Sprintf(format, args...))
}

// runDoctor checks a live installation: permissions, master key, database
// integrity, certificate usability, configuration sanity, and backup recency.
// It exits non-zero when any check fails so it can gate upgrades and CI smoke
// tests.
func runDoctor(args []string) error {
	return runDoctorUI(defaultUI(), args)
}

func runDoctorUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "doctor")
	dataDir := fs.String("data-dir", "/var/lib/certwarden", "certwarden data directory")
	masterKey := fs.String("master-key", "/etc/certwarden/master.key", "master key file used to decrypt certificate private keys")
	configPath := fs.String("config", "", "optional server.yaml to inspect")
	backupDir := fs.String("backup-dir", "/var/backups/certwarden", "backup directory to inspect (empty string disables the check)")
	allowExpired := fs.Bool("allow-expired", false, "treat expired certificates as warnings")
	diskMinFree := fs.String("disk-min-free", "512MiB", "free disk space below this size causes FAIL (e.g. 512MiB)")
	diskWarnFree := fs.String("disk-warn-free", "2GiB", "free disk space below this size causes WARN (e.g. 2GiB)")
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("doctor", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("doctor", fs.Args())
	}
	minFree, err := parseByteSize(*diskMinFree)
	if err != nil {
		return usageErrHint("use sizes like 512MiB or 2GiB", "doctor: invalid --disk-min-free %q: %v", *diskMinFree, err)
	}
	warnFree, err := parseByteSize(*diskWarnFree)
	if err != nil {
		return usageErrHint("use sizes like 512MiB or 2GiB", "doctor: invalid --disk-warn-free %q: %v", *diskWarnFree, err)
	}

	if !*jsonOut {
		ui.Stepf("doctor: checking installation under %s", *dataDir)
	}
	report := collectDoctor(doctorOptions{
		DataDir:      *dataDir,
		MasterKey:    *masterKey,
		Config:       *configPath,
		BackupDir:    *backupDir,
		AllowExpired: *allowExpired,
		DiskMinFree:  minFree,
		DiskWarnFree: warnFree,
	})
	if *jsonOut {
		if err := writeJSON(ui.Out, report); err != nil {
			return err
		}
	} else {
		printDoctorReport(ui, report)
	}
	if !report.OK {
		return withHint(errors.New("doctor: one or more checks failed"), "fix the [FAIL] rows above; [WARN] rows are advisory")
	}
	return nil
}

func collectDoctor(opts doctorOptions) *doctorReport {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()
	report := &doctorReport{OK: true}

	var master *cryptox.MasterKey
	if opts.MasterKey == "" {
		report.fail("master-key", "未指定 master key；使用 --master-key 指向密钥文件")
	} else if info, err := os.Stat(opts.MasterKey); err != nil {
		report.fail("master-key", "无法读取 %s: %v", opts.MasterKey, err)
	} else {
		perm := info.Mode().Perm()
		if perm&0o077 != 0 {
			report.warn("master-key", "%s 权限为 %04o，建议 0600（仅 root 可读）", opts.MasterKey, perm)
		}
		key, err := cryptox.LoadMasterKey(opts.MasterKey)
		if err != nil {
			report.fail("master-key", "解析失败: %v", err)
		} else {
			master = key
			report.pass("master-key", "已加载 %s（%s）", opts.MasterKey, key.ID)
		}
	}

	checkDir(report, "data-dir", opts.DataDir, true)
	checkDir(report, "backup-dir", opts.BackupDir, false)

	if opts.Config != "" {
		checkServerConfig(report, opts.Config)
	}

	dbPath := filepath.Join(opts.DataDir, "certwarden.db")
	if _, err := os.Stat(dbPath); err != nil {
		report.fail("database", "未找到 %s；先运行 warden-server migrate 或 install.sh install", dbPath)
	} else {
		verifyOpts := recovery.VerifyOptions{
			MasterKey:             master,
			AllowMissingMasterKey: master == nil,
			AllowExpired:          opts.AllowExpired,
			Now:                   nowFn,
		}
		verifyReport, err := recovery.Verify(context.Background(), opts.DataDir, verifyOpts)
		switch {
		case err != nil:
			report.fail("recovery", "%v", err)
		case !verifyReport.OK:
			report.fail("recovery", "恢复校验失败: %s", firstOr(verifyReport.Errors, "unknown error"))
		default:
			report.pass("recovery", "数据库 schema %d，证书 %d 个，签名密钥 %d 个",
				verifyReport.SchemaVersion, len(verifyReport.Certificates), verifyReport.SigningKeys)
			if len(verifyReport.Certificates) == 0 {
				report.warn("certificates", "尚无证书；签发/续期链路尚未验证")
			}
			for _, warning := range verifyReport.Warnings {
				report.warn("recovery", "%s", warning)
			}
		}
	}

	if opts.BackupDir != "" {
		checkBackups(report, opts.BackupDir, now)
	}

	minFree := opts.DiskMinFree
	if minFree == 0 {
		minFree = defaultDiskMinFree
	}
	warnFree := opts.DiskWarnFree
	if warnFree == 0 {
		warnFree = defaultDiskWarnFree
	}
	if free, err := freeDisk(opts.DataDir); err == nil {
		switch {
		case free < minFree:
			report.fail("disk", "可用空间仅 %s，低于 %s", humanBytes(free), humanBytes(minFree))
		case free < warnFree:
			report.warn("disk", "可用空间 %s，建议至少 %s", humanBytes(free), humanBytes(warnFree))
		default:
			report.pass("disk", "可用空间 %s", humanBytes(free))
		}
	} else {
		report.warn("disk", "无法读取磁盘空间: %v", err)
	}

	report.pass("version", "warden-server %s", version)
	return report
}

func checkDir(report *doctorReport, name, path string, required bool) {
	if path == "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		if required {
			report.fail(name, "目录不可用 %s: %v", path, err)
		} else {
			report.warn(name, "目录不可用 %s: %v", path, err)
		}
		return
	}
	if !info.IsDir() {
		report.fail(name, "%s 不是目录", path)
		return
	}
	perm := info.Mode().Perm()
	if perm&0o002 != 0 {
		report.fail(name, "%s 权限 %04o 允许任意用户写入", path, perm)
		return
	}
	if perm&0o020 != 0 {
		report.warn(name, "%s 权限 %04o 允许组写入", path, perm)
		return
	}
	report.pass(name, "%s（%04o）", path, perm)
}

func checkServerConfig(report *doctorReport, path string) {
	info, err := os.Stat(path)
	if err != nil {
		report.fail("config", "无法读取 %s: %v", path, err)
		return
	}
	perm := info.Mode().Perm()
	if perm&0o004 != 0 {
		report.warn("config", "%s 权限 %04o 允许其他用户读取", path, perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		report.fail("config", "读取失败: %v", err)
		return
	}
	text := string(raw)
	if strings.Contains(text, "PRIVATE KEY") {
		report.fail("config", "配置文件中出现私钥材料；凭据必须通过文件或 systemd credential 注入")
		return
	}
	// Parse with the same loader and validation serve uses, so doctor cannot
	// report OK for a file that serve would reject (unknown fields, bad
	// durations, unsafe URLs, malformed ACME/DNS settings, ...).
	if _, err := config.LoadServer(path); err != nil {
		report.fail("config", "%v", err)
		return
	}
	if v, ok := scalarValue(text, "public_url"); !ok || v == "" {
		report.warn("config", "未设置 public_url")
	}
	if _, ok := scalarValue(text, "listen"); !ok {
		report.warn("config", "未设置 listen")
	}
	report.pass("config", "%s 可由 serve 加载（与 serve 使用同一严格校验器）", path)

	if v, ok := scalarValue(text, "webhook_url"); !ok || v == "" {
		report.warn("alerts", "未配置 webhook_url；续期失败不会通知")
	} else {
		report.pass("alerts", "webhook 已配置")
	}
}

// scalarValue extracts a top-level-ish `key: value` scalar. It is deliberately
// small: the real YAML parser is not implemented yet, and doctor only needs to
// flag empty critical fields.
func scalarValue(text, key string) (string, bool) {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, key+":") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(trimmed, key+":"))
		if idx := strings.Index(value, " #"); idx >= 0 {
			value = strings.TrimSpace(value[:idx])
		}
		return strings.Trim(value, `"'`), true
	}
	return "", false
}

func checkBackups(report *doctorReport, dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		report.warn("backups", "无法读取 %s: %v", dir, err)
		return
	}
	var newest time.Time
	count := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tar.gz.age") {
			continue
		}
		count++
		if info, err := entry.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	if count == 0 {
		report.warn("backups", "%s 中没有备份归档；确认 certwarden-backup.timer 已启用", dir)
		return
	}
	age := now.Sub(newest.UTC())
	if age > 48*time.Hour {
		report.warn("backups", "最新归档为 %s 前（%d 份）；检查备份 timer", roundDuration(age), count)
		return
	}
	report.pass("backups", "%d 份归档，最新 %s 前", count, roundDuration(age))
}

func roundDuration(d time.Duration) string {
	if d < time.Minute {
		return d.Round(time.Second).String()
	}
	if d < time.Hour {
		return d.Round(time.Minute).String()
	}
	return d.Round(time.Hour).String()
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// parseByteSize accepts a positive integer with an optional binary (KiB/MiB/
// GiB/TiB) or decimal (KB/MB/GB/TB) suffix, plus a bare byte count. It is used
// by doctor's disk thresholds so operators can write --disk-min-free 512MiB
// instead of a raw byte count.
func parseByteSize(raw string) (uint64, error) {
	s := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(raw), " ", ""))
	if s == "" {
		return 0, errors.New("empty size")
	}
	units := []struct {
		suffix string
		size   uint64
	}{
		{"TIB", 1 << 40},
		{"GIB", 1 << 30},
		{"MIB", 1 << 20},
		{"KIB", 1 << 10},
		{"TB", 1_000_000_000_000},
		{"GB", 1_000_000_000},
		{"MB", 1_000_000},
		{"KB", 1_000},
		{"B", 1},
	}
	multiplier := uint64(1)
	number := s
	for _, unit := range units {
		if strings.HasSuffix(s, unit.suffix) {
			multiplier = unit.size
			number = strings.TrimSuffix(s, unit.suffix)
			break
		}
	}
	n, err := strconv.ParseUint(number, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %q: %w", number, err)
	}
	if n == 0 {
		return 0, errors.New("size must be greater than zero")
	}
	if n > ^uint64(0)/multiplier {
		return 0, errors.New("size is too large")
	}
	return n * multiplier, nil
}

func firstOr(values []string, fallback string) string {
	if len(values) > 0 {
		return values[0]
	}
	return fallback
}

func printDoctorReport(ui *cliui.UI, report *doctorReport) {
	ui.Printf("warden-server doctor %s\n", version)
	passed, warned, failed := 0, 0, 0
	for _, check := range report.Checks {
		switch check.Status {
		case doctorPass:
			passed++
			ui.Checkf(cliui.StatusPass, check.Name, "%s", check.Detail)
		case doctorWarn:
			warned++
			ui.Checkf(cliui.StatusWarn, check.Name, "%s", check.Detail)
		case doctorFail:
			failed++
			ui.Checkf(cliui.StatusFail, check.Name, "%s", check.Detail)
		default:
			ui.Checkf(cliui.StatusInfo, check.Name, "%s", check.Detail)
		}
	}
	summary := fmt.Sprintf("%d passed", passed)
	if warned > 0 {
		summary += fmt.Sprintf(", %d %s", warned, cliui.Plural(warned, "warning", "warnings"))
	}
	if failed > 0 {
		summary += fmt.Sprintf(", %d failed", failed)
	}
	if report.OK {
		ui.Printf("doctor: %s (%s)\n", ui.Green("OK"), summary)
		return
	}
	ui.Printf("doctor: %s (%s)\n", ui.Red("FAILED"), summary)
}
