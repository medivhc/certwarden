// Package cliui provides the shared command-line presentation layer for the
// certwarden binaries.
//
// Results and JSON documents go to UI.Out so they can be piped or parsed.
// Progress, warnings, errors, and hints go to UI.Err so a machine-readable
// report on stdout is never contaminated by human-oriented chatter.
package cliui

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
)

// Status is the outcome of a check or lifecycle step.
type Status int

const (
	StatusPass Status = iota
	StatusWarn
	StatusFail
	StatusInfo
	StatusSkip
)

// Label returns the fixed-width uppercase label used by doctor and verify
// reports.
func (s Status) Label() string {
	switch s {
	case StatusPass:
		return "PASS"
	case StatusWarn:
		return "WARN"
	case StatusFail:
		return "FAIL"
	case StatusInfo:
		return "INFO"
	case StatusSkip:
		return "SKIP"
	default:
		return "INFO"
	}
}

// Short returns the lowercase word used for progress lines.
func (s Status) Short() string {
	switch s {
	case StatusPass:
		return "ok"
	case StatusWarn:
		return "warn"
	case StatusFail:
		return "fail"
	case StatusInfo:
		return "info"
	case StatusSkip:
		return "skip"
	default:
		return "info"
	}
}

// VerifyStatus maps the recovery report status strings to a Status.
func VerifyStatus(status string) Status {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ok", "pass":
		return StatusPass
	case "warning", "warn":
		return StatusWarn
	case "failed", "fail", "error":
		return StatusFail
	default:
		return StatusInfo
	}
}

// UI writes consistent human-readable command output.
type UI struct {
	Out io.Writer
	Err io.Writer

	quiet bool
	color bool
}

// New returns a UI that writes results to out and diagnostics to errOut.
// Color is enabled only for a terminal unless CERTWARDEN_COLOR overrides it.
func New(out, errOut io.Writer) *UI {
	if out == nil {
		out = io.Discard
	}
	if errOut == nil {
		errOut = io.Discard
	}
	ui := &UI{Out: out, Err: errOut}
	ui.color = colorEnabled(errOut, os.Getenv("CERTWARDEN_COLOR"))
	return ui
}

// SetQuiet enables or disables progress output. Warnings and errors are never
// suppressed.
func (u *UI) SetQuiet(v bool) { u.quiet = v }

// Quiet reports whether progress output is suppressed.
func (u *UI) Quiet() bool { return u.quiet }

// WithOut returns a shallow copy that writes results to out. It is used when a
// caller wants the same styling and settings on a different stream, such as
// printing a usage summary to stderr after a command-line mistake.
func (u *UI) WithOut(out io.Writer) *UI {
	copy := *u
	copy.Out = out
	return &copy
}

// SetColor forces color output on or off.
func (u *UI) SetColor(v bool) { u.color = v }

// ColorEnabled reports whether ANSI colors will be written.
func (u *UI) ColorEnabled() bool { return u.color }

// SetColorMode applies auto, always, or never.
func (u *UI) SetColorMode(mode string) error {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "auto":
		u.color = colorEnabled(u.Err, os.Getenv("CERTWARDEN_COLOR"))
		return nil
	case "always", "on", "yes", "true":
		u.color = true
		return nil
	case "never", "off", "no", "false":
		u.color = false
		return nil
	default:
		return fmt.Errorf("color mode %q is not one of auto, always, never", mode)
	}
}

// BindFlags registers presentation flags on a command flag set. The flags are
// available after the command name, for example:
//
//	warden-server backup --quiet --no-color --out FILE
func (u *UI) BindFlags(fs *flag.FlagSet) {
	fs.BoolFunc("quiet", "suppress progress messages on stderr", u.setQuietFlag)
	fs.BoolFunc("q", "shorthand for --quiet", u.setQuietFlag)
	fs.Func("color", "colorize output: auto, always, or never", u.SetColorMode)
	fs.BoolFunc("no-color", "disable color output (also honors NO_COLOR)", u.setNoColorFlag)
}

func (u *UI) setQuietFlag(value string) error {
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("--quiet expects a boolean, got %q", value)
	}
	u.quiet = parsed
	return nil
}

func (u *UI) setNoColorFlag(value string) error {
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("--no-color expects a boolean, got %q", value)
	}
	if parsed {
		u.color = false
		return nil
	}
	return u.SetColorMode("auto")
}

// ParseGlobals consumes presentation flags that appear before the command
// name. Command flag sets also accept the same flags after the command.
func (u *UI) ParseGlobals(args []string) ([]string, error) {
	for len(args) > 0 {
		arg := args[0]
		switch {
		case arg == "-q" || arg == "--quiet":
			u.quiet = true
			args = args[1:]
		case strings.HasPrefix(arg, "--quiet="):
			if err := u.setQuietFlag(strings.TrimPrefix(arg, "--quiet=")); err != nil {
				return nil, err
			}
			args = args[1:]
		case arg == "--no-color":
			u.color = false
			args = args[1:]
		case strings.HasPrefix(arg, "--no-color="):
			if err := u.setNoColorFlag(strings.TrimPrefix(arg, "--no-color=")); err != nil {
				return nil, err
			}
			args = args[1:]
		case arg == "--color":
			if len(args) < 2 {
				return nil, fmt.Errorf("--color requires auto, always, or never")
			}
			if err := u.SetColorMode(args[1]); err != nil {
				return nil, err
			}
			args = args[2:]
		case strings.HasPrefix(arg, "--color="):
			if err := u.SetColorMode(strings.TrimPrefix(arg, "--color=")); err != nil {
				return nil, err
			}
			args = args[1:]
		default:
			return args, nil
		}
	}
	return args, nil
}

// Parse parses command flags while keeping stdout reserved for results.
//
// The flag package calls Usage for both an explicit -h and a parse error. That
// is undesirable: help requested by -h belongs on stdout, while a typo should
// produce one concise error and an actionable hint. Parse detects an explicit
// help flag first, suppresses the implicit usage dump on parse errors, and
// returns flag.ErrHelp for -h just like flag.Parse.
func Parse(fs *flag.FlagSet, args []string) error {
	usage := fs.Usage
	if hasHelpArg(args) {
		if usage != nil {
			usage()
		}
		return flag.ErrHelp
	}
	if usage != nil {
		fs.Usage = func() {}
	}
	err := fs.Parse(args)
	if usage != nil {
		fs.Usage = usage
	}
	return err
}

func hasHelpArg(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		switch arg {
		case "-h", "-help", "--help":
			return true
		}
	}
	return false
}

// Printf writes a result line to stdout.
func (u *UI) Printf(format string, args ...any) {
	fmt.Fprintf(u.Out, format, args...)
}

// Println writes a result line to stdout.
func (u *UI) Println(args ...any) {
	fmt.Fprintln(u.Out, args...)
}

// Stepf writes an aligned progress line to stderr. It is suppressed by
// --quiet and is intended for long-running commands.
func (u *UI) Stepf(format string, args ...any) {
	if u.quiet {
		return
	}
	fmt.Fprintf(u.Err, "%s %s\n", u.paint(ansiCyan, "==>"), fmt.Sprintf(format, args...))
}

// Progressf writes one completed lifecycle step to stderr.
func (u *UI) Progressf(status Status, name string, durationMS int64, detail string) {
	if u.quiet {
		return
	}
	label := fmt.Sprintf("[%s]", status.Short())
	label = u.paint(statusColor(status), label)
	line := fmt.Sprintf("  %s %-14s", label, name)
	if durationMS >= 0 {
		line += fmt.Sprintf(" %5dms", durationMS)
	}
	if detail != "" {
		line += "  " + detail
	}
	fmt.Fprintln(u.Err, line)
}

// Notef writes a neutral note to stderr.
func (u *UI) Notef(format string, args ...any) {
	fmt.Fprintf(u.Err, "%s %s\n", u.paint(ansiCyan, "note:"), fmt.Sprintf(format, args...))
}

// Warnf writes a warning to stderr.
func (u *UI) Warnf(format string, args ...any) {
	fmt.Fprintf(u.Err, "%s %s\n", u.paint(ansiYellow, "warning:"), fmt.Sprintf(format, args...))
}

// SubWarnf writes an indented warning to stderr, used inside reports.
func (u *UI) SubWarnf(format string, args ...any) {
	fmt.Fprintf(u.Err, "  %s %s\n", u.paint(ansiYellow, "warning:"), fmt.Sprintf(format, args...))
}

// Errorf writes an error to stderr.
func (u *UI) Errorf(format string, args ...any) {
	fmt.Fprintf(u.Err, "%s %s\n", u.paint(ansiRed, "error:"), fmt.Sprintf(format, args...))
}

// SubErrorf writes an indented error to stderr, used inside reports.
func (u *UI) SubErrorf(format string, args ...any) {
	fmt.Fprintf(u.Err, "  %s %s\n", u.paint(ansiRed, "error:"), fmt.Sprintf(format, args...))
}

// Hintf writes an actionable hint to stderr.
func (u *UI) Hintf(format string, args ...any) {
	fmt.Fprintf(u.Err, "%s %s\n", u.paint(ansiDim, "hint:"), fmt.Sprintf(format, args...))
}

// Checkf writes one aligned check result to stdout. The format matches the
// long-standing doctor output: "  [PASS] name: detail".
func (u *UI) Checkf(status Status, name, format string, args ...any) {
	label := u.paint(statusColor(status), "["+status.Label()+"]")
	detail := fmt.Sprintf(format, args...)
	if detail == "" {
		fmt.Fprintf(u.Out, "  %s %s\n", label, name)
		return
	}
	fmt.Fprintf(u.Out, "  %s %s: %s\n", label, name, detail)
}

func (u *UI) paint(code, text string) string {
	if text == "" || !u.color {
		return text
	}
	return code + text + ansiReset
}

// Bold returns text styled as bold when color is enabled.
func (u *UI) Bold(text string) string { return u.paint(ansiBold, text) }

// Dim returns text styled as dim when color is enabled.
func (u *UI) Dim(text string) string { return u.paint(ansiDim, text) }

// Cyan returns text styled as cyan when color is enabled.
func (u *UI) Cyan(text string) string { return u.paint(ansiCyan, text) }

// Green returns text styled as green when color is enabled.
func (u *UI) Green(text string) string { return u.paint(ansiGreen, text) }

// Yellow returns text styled as yellow when color is enabled.
func (u *UI) Yellow(text string) string { return u.paint(ansiYellow, text) }

// Red returns text styled as red when color is enabled.
func (u *UI) Red(text string) string { return u.paint(ansiRed, text) }

func statusColor(status Status) string {
	switch status {
	case StatusPass:
		return ansiGreen
	case StatusWarn:
		return ansiYellow
	case StatusFail:
		return ansiRed
	case StatusSkip:
		return ansiDim
	default:
		return ansiCyan
	}
}

func colorEnabled(w io.Writer, mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "always", "on", "yes", "true":
		return true
	case "never", "off", "no", "false":
		return false
	}
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	return IsTerminal(w)
}

// IsTerminal reports whether w is a character device, which is the portable
// signal that ANSI color is safe to use.
func IsTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// HumanBytes formats a byte count using binary units.
func HumanBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for value := n / unit; value >= unit; value /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// Plural returns singular for one and plural otherwise.
func Plural(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}
