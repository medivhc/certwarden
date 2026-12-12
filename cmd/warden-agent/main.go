// Command warden-agent is the certwarden distribution client.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/medivhc/certwarden/internal/cliui"
	"github.com/medivhc/certwarden/internal/config"
	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/tracing"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

const prog = "warden-agent"

// stdout and stderr are variables so tests can capture command output without
// spawning a subprocess.
var (
	stdout io.Writer = os.Stdout
	stderr io.Writer = os.Stderr
)

// usageError marks command-line mistakes so main can exit 2 instead of 1.
type usageError struct {
	err  error
	hint string
}

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }
func (e *usageError) Hint() string  { return e.hint }

func wrapUsage(err error) error { return &usageError{err: err} }

func usageErr(format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...)}
}

func usageErrHint(hint, format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...), hint: hint}
}

// commandError attaches an actionable hint to a runtime failure.
type commandError struct {
	err  error
	hint string
}

func (e *commandError) Error() string { return e.err.Error() }
func (e *commandError) Unwrap() error { return e.err }
func (e *commandError) Hint() string  { return e.hint }

func withHint(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	return &commandError{err: err, hint: fmt.Sprintf(format, args...)}
}

type hintProvider interface {
	Hint() string
}

func hintOf(err error) string {
	var hinted hintProvider
	if errors.As(err, &hinted) {
		return hinted.Hint()
	}
	return ""
}

func defaultUI() *cliui.UI { return cliui.New(stdout, stderr) }

func envFlag(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func main() {
	if handled, err := maybeRunAsService(); handled {
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: service: %v\n", prog, err)
			os.Exit(1)
		}
		return
	}
	ui := defaultUI()
	if err := runWithTracingUI(ui, os.Args[1:]); err != nil {
		os.Exit(reportError(ui, err))
	}
}

func reportError(ui *cliui.UI, err error) int {
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	ui.Errorf("%v", err)
	hint := hintOf(err)
	if hint != "" {
		ui.Hintf("%s", hint)
	}
	var usage *usageError
	if errors.As(err, &usage) {
		if hint == "" {
			ui.Hintf("run '%s help' for the command list or '%s help <command>' for details", prog, prog)
		}
		return 2
	}
	if errors.Is(err, errs.ErrNotImplemented) {
		ui.Hintf("this command is a skeleton; see docs/CLI.md and docs/DESIGN.md §7")
	}
	return 1
}

func runWithTracing(args []string) error {
	return runWithTracingUI(defaultUI(), args)
}

func runWithTracingUI(ui *cliui.UI, args []string) error {
	rt, err := tracing.InitFromEnv()
	if err != nil {
		return err
	}
	defer rt.Close()
	ctx, _ := tracing.Start(context.Background(), "process")
	defer tracing.End(ctx)
	tracing.Emit(ctx, tracing.LevelInfo, "process.start",
		tracing.Str("role", "warden-agent"),
		tracing.Int("pid", int64(os.Getpid())),
	)
	defer tracing.Emit(ctx, tracing.LevelInfo, "process.stop", tracing.Str("role", "warden-agent"))
	return runUI(ui, args)
}

func run(args []string) error {
	return runUI(defaultUI(), args)
}

func runUI(ui *cliui.UI, args []string) error {
	args, err := ui.ParseGlobals(args)
	if err != nil {
		return usageErrHint("run '"+prog+" help' for usage", "%v", err)
	}
	if len(args) == 0 {
		ui.WithOut(ui.Err).RenderRoot(agentRootHelp(version))
		return usageErrHint("run '"+prog+" help' for the command list", "missing command")
	}
	switch args[0] {
	case "help", "-h", "--help":
		return runHelp(ui, args[1:])
	case "version", "--version", "-V":
		return runVersion(ui, args[1:])
	case "run", "once", "enroll", "doctor", "status", "sync", "service":
		return runWithConfigUI(ui, args[0], args[1:])
	default:
		return unknownCommand(args[0])
	}
}

func runHelp(ui *cliui.UI, args []string) error {
	args, err := ui.ParseGlobals(args)
	if err != nil {
		return usageErrHint("run '"+prog+" help' for usage", "%v", err)
	}
	switch {
	case len(args) == 0, len(args) == 1 && (args[0] == "-h" || args[0] == "--help"):
		ui.RenderRoot(agentRootHelp(version))
		return nil
	case len(args) > 1:
		return usageErrHint("run '"+prog+" help <command>'", "help: expected at most one command name, got %d", len(args))
	}
	name := args[0]
	if name == "help" {
		ui.RenderRoot(agentRootHelp(version))
		return nil
	}
	if !isKnownCommand(name) {
		return unknownCommand(name)
	}
	err = runUI(ui, []string{name, "-h"})
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func runVersion(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "version")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("version", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("version", fs.Args())
	}
	ui.Printf("%s %s\n", prog, version)
	return nil
}

func runWithConfig(name string, args []string) error {
	return runWithConfigUI(defaultUI(), name, args)
}

func runWithConfigUI(ui *cliui.UI, name string, args []string) error {
	fs := newFlagSet(ui, name)
	configPath := fs.String("config", config.DefaultAgentConfigPath(), "path to agent.yaml")
	token := fs.String("token", "", "one-time enrollment token (enroll only)")
	var noHooks *bool
	switch name {
	case "run", "once", "sync":
		noHooks = fs.Bool("no-hooks", false, "skip validate/reload hooks (also honors CERTWARDEN_NO_HOOKS=1)")
	}
	serviceAction := ""
	if name == "service" {
		// The flag package stops at the first positional argument, but
		// "service install --config X" puts the action before the flag.
		serviceAction, args = splitServiceArgs(args)
	}
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError(name, err)
	}
	if name == "service" {
		return runServiceCommand(ui, *configPath, []string{serviceAction})
	}
	cfg, err := config.LoadAgent(*configPath)
	if err != nil {
		return withHint(err, "check --config and its YAML fields; see deploy/examples/agent.yaml and docs/CLI.md")
	}
	if fs.NArg() > 0 {
		return unexpectedArgs(name, fs.Args())
	}
	if noHooks != nil && (*noHooks || envFlag("CERTWARDEN_NO_HOOKS")) {
		cfg.HooksDisabled = true
	}
	switch name {
	case "enroll":
		return runEnroll(cfg, *token)
	case "run":
		return runLoop(cfg)
	case "once", "sync":
		return runOnce(cfg)
	case "doctor":
		return runDoctor(cfg)
	case "status":
		return runStatus(cfg)
	}
	return usageErr("unknown command %q", name)
}

// splitServiceArgs separates the service action from flags so both
// "service install --config X" and "service --config X install" parse.
func splitServiceArgs(args []string) (string, []string) {
	action := ""
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		isConfig := arg == "--config" || arg == "-config"
		if isConfig {
			rest = append(rest, arg)
			if i+1 < len(args) {
				rest = append(rest, args[i+1])
				i++
			}
			continue
		}
		if strings.HasPrefix(arg, "--config=") || strings.HasPrefix(arg, "-config=") {
			rest = append(rest, arg)
			continue
		}
		if action == "" && !strings.HasPrefix(arg, "-") {
			action = arg
			continue
		}
		rest = append(rest, arg)
	}
	return action, rest
}

func newFlagSet(ui *cliui.UI, name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {
		ui.RenderCommand(agentCommandHelp(name, fs))
	}
	ui.BindFlags(fs)
	return fs
}

func commandParseError(name string, err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	return usageErrHint(
		fmt.Sprintf("run '%s help %s' for flags and examples", prog, name),
		"%s: %v", name, err,
	)
}

func unexpectedArgs(name string, args []string) error {
	return usageErrHint(
		fmt.Sprintf("run '%s help %s' for the accepted arguments", prog, name),
		"%s: unexpected arguments: %v", name, args,
	)
}

func unknownCommand(name string) error {
	message := fmt.Sprintf("unknown command %q", name)
	suggestions := cliui.Suggest(name, agentCommandNames())
	switch len(suggestions) {
	case 1:
		message += fmt.Sprintf("; did you mean %q?", suggestions[0])
	case 2:
		message += fmt.Sprintf("; did you mean %q or %q?", suggestions[0], suggestions[1])
	default:
		if len(suggestions) > 2 {
			message += fmt.Sprintf("; did you mean %q, %q, or %q?", suggestions[0], suggestions[1], suggestions[2])
		}
	}
	return usageErrHint(fmt.Sprintf("run '%s help' to list commands", prog), "%s", message)
}
