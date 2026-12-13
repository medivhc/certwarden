// Package tests contains repository-level release/acceptance contract tests.
//
// This file keeps the quickstart and FAQ honest: every command and flag shown
// in their shell blocks must exist in the built CLI, claimed output lines must
// appear in the implementation, and version/doc links must not drift.
package tests

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
)

const (
	quickstartDoc = "docs/QUICKSTART.md"
	faqDoc        = "docs/FAQ.md"
)

func TestQuickstartDocsExistAndAreLinked(t *testing.T) {
	quickstart := readFile(t, quickstartDoc)
	faq := readFile(t, faqDoc)
	readme := readFile(t, "README.md")

	if !strings.Contains(readme, "docs/QUICKSTART.md") {
		t.Errorf("README.md does not link to %s", quickstartDoc)
	}
	if !strings.Contains(readme, "docs/FAQ.md") {
		t.Errorf("README.md does not link to %s", faqDoc)
	}
	if !strings.Contains(readme, "5 分钟") {
		t.Error("README.md does not advertise the 5-minute quickstart")
	}
	for _, want := range []string{"FAQ.md", "RUNBOOK.md", "CLI.md", "DEPLOY.md", "MONITORING.md"} {
		if !strings.Contains(quickstart, want) {
			t.Errorf("%s does not link to %s", quickstartDoc, want)
		}
	}
	for _, want := range []string{"QUICKSTART.md", "RUNBOOK.md", "CLI.md", "DEPLOY.md", "MONITORING.md"} {
		if !strings.Contains(faq, want) {
			t.Errorf("%s does not link to %s", faqDoc, want)
		}
	}
}

func TestQuickstartCoversTheFiveMinutePath(t *testing.T) {
	quickstart := readFile(t, quickstartDoc)
	for _, want := range []string{
		"五分钟路线图",
		"前置条件",
		"构建并确认版本",
		"一条命令跑通证书全链路",
		"校验演练产物",
		"启动分发 API",
		"清理",
		"下一步",
		"不需要 root",
		"certwarden drill: OK",
		"enrolled agent",
		"warden-agent once",
	} {
		if !strings.Contains(quickstart, want) {
			t.Errorf("%s is missing %q", quickstartDoc, want)
		}
	}

	faq := readFile(t, faqDoc)
	for _, want := range []string{
		"快速回答（FAQ）",
		"常见故障排查表",
		"收集诊断信息",
		"no space left on device",
		"badNonce",
		"ca_unavailable",
		"domain_not_granted",
		"no active session",
		"invalid master key",
		"address already in use",
	} {
		if !strings.Contains(faq, want) {
			t.Errorf("%s is missing %q", faqDoc, want)
		}
	}
}

// buildCLI builds both binaries so the contract test checks the real command
// surface instead of a hard-coded list that could drift from the parser.
func buildCLI(t *testing.T) (server, agent string) {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		// Fall back to an explicitly configured GOROOT. Do not derive it from
		// runtime.GOROOT: that path is not meaningful when the test binary is
		// copied to another machine.
		if root := os.Getenv("GOROOT"); root != "" {
			candidate := filepath.Join(root, "bin", "go")
			if _, statErr := os.Stat(candidate); statErr == nil {
				goTool = candidate
				err = nil
			}
		}
	}
	if err != nil {
		t.Fatalf("find go tool: %v", err)
	}
	dir := t.TempDir()
	outputs := make(map[string]string, 2)
	for _, name := range []string{"warden-server", "warden-agent"} {
		out := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			out += ".exe"
		}
		cmd := exec.Command(goTool, "build", "-trimpath", "-o", out, "./cmd/"+name)
		cmd.Dir = repoRoot
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, output)
		}
		outputs[name] = out
	}
	return outputs["warden-server"], outputs["warden-agent"]
}

type commandRef struct {
	binary  string
	command string
	flags   map[string]bool
}

var (
	cliCommandPattern = regexp.MustCompile(`\b(warden-server|warden-agent)\s+([a-z][a-z0-9-]*)`)
	cliFlagPattern    = regexp.MustCompile(`--([a-z][a-z0-9-]*)`)
)

// collectDocCommands parses fenced shell blocks. Commands start at column 0;
// indented lines such as "  --flag value" continue the previous command.
func collectDocCommands(doc string) map[string]*commandRef {
	refs := make(map[string]*commandRef)
	var current string
	inFence := false
	for _, line := range strings.Split(doc, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if inFence {
				inFence = false
			} else {
				lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				inFence = lang == "bash" || lang == "sh" || lang == "shell"
			}
			current = ""
			continue
		}
		if !inFence || trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		code := line
		if i := strings.Index(code, " #"); i >= 0 {
			code = code[:i]
		}
		if match := cliCommandPattern.FindStringSubmatch(code); match != nil {
			key := match[1] + " " + match[2]
			if refs[key] == nil {
				refs[key] = &commandRef{binary: match[1], command: match[2], flags: map[string]bool{}}
			}
			current = key
		} else if line[0] != ' ' && line[0] != '\t' {
			// A new shell statement (curl, TOKEN=..., journalctl) ends the
			// previous command; its flags must not be attributed to it.
			current = ""
		}
		if current == "" {
			continue
		}
		for _, flag := range cliFlagPattern.FindAllStringSubmatch(code, -1) {
			refs[current].flags[flag[1]] = true
		}
	}
	return refs
}

func helpOutput(t *testing.T, binary, command string) (string, bool) {
	t.Helper()
	cmd := exec.Command(binary, "help", command)
	output, err := cmd.CombinedOutput()
	if err == nil {
		return string(output), true
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return string(output), false
	}
	t.Fatalf("run %s help %s: %v", binary, command, err)
	return "", false
}

func TestQuickstartCommandsAndFlagsExist(t *testing.T) {
	docs := readFile(t, quickstartDoc) + "\n" + readFile(t, faqDoc)
	refs := collectDocCommands(docs)
	if len(refs) < 8 {
		t.Fatalf("parsed only %d command references from the quickstart docs", len(refs))
	}

	server, agent := buildCLI(t)
	binaries := map[string]string{"warden-server": server, "warden-agent": agent}

	keys := make([]string, 0, len(refs))
	for key := range refs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		ref := refs[key]
		binary := binaries[ref.binary]
		help, ok := helpOutput(t, binary, ref.command)
		if !ok {
			t.Errorf("docs reference unknown command %q: %s", key, strings.TrimSpace(help))
			continue
		}
		if strings.Contains(help, "reserved command (not implemented)") {
			t.Errorf("docs present reserved command %q as runnable", key)
		}
		flags := make([]string, 0, len(ref.flags))
		for flag := range ref.flags {
			flags = append(flags, flag)
		}
		sort.Strings(flags)
		for _, flag := range flags {
			if !strings.Contains(help, "-"+flag) {
				t.Errorf("docs use --%s with %q but `%s help %s` does not define it",
					flag, key, ref.binary, ref.command)
			}
		}
	}
}

func TestQuickstartOutputClaimsMatchImplementation(t *testing.T) {
	docs := readFile(t, quickstartDoc) + "\n" + readFile(t, faqDoc)
	claims := []struct {
		doc      string
		source   string
		sourceIn string
	}{
		{"certwarden drill: OK", "cmd/warden-server/drill.go", "certwarden drill: %s"},
		{"1 round(s), simulated", "internal/drill/drill.go", "%d round(s), simulated %s"},
		{"recovery check: OK", "cmd/warden-server/recovery.go", "recovery check: %s"},
		{"enrolled agent ", "cmd/warden-agent/run.go", "enrolled agent %s"},
		{"agent doctor: ok", "cmd/warden-agent/run.go", "agent doctor: ok (server %s, output %s)"},
		{"doctor: one or more checks failed", "cmd/warden-server/doctor.go", "doctor: one or more checks failed"},
		{"verify: recovery checks failed", "cmd/warden-server/recovery.go", "verify: recovery checks failed"},
		{"agent: no active session; enroll first", "internal/agent/client.go", "agent: no active session; enroll first"},
		{"domain_not_granted", "pkg/protocol/protocol.go", "domain_not_granted"},
	}
	for _, claim := range claims {
		if !strings.Contains(docs, claim.doc) {
			t.Errorf("quickstart/FAQ no longer mention %q", claim.doc)
		}
		if !strings.Contains(readFile(t, claim.source), claim.sourceIn) {
			t.Errorf("docs claim %q but %s no longer emits it", claim.doc, claim.source)
		}
	}
}

func TestQuickstartVersionMatchesVERSION(t *testing.T) {
	version := canonicalVersion(t)
	quickstart := readFile(t, quickstartDoc)
	if !strings.Contains(quickstart, version) {
		t.Fatalf("%s does not show the canonical version %s", quickstartDoc, version)
	}
	semver := regexp.MustCompile(`v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?`)
	for _, literal := range semver.FindAllString(quickstart, -1) {
		if literal != version {
			t.Errorf("%s contains stale version %q (VERSION is %s)", quickstartDoc, literal, version)
		}
	}
}
