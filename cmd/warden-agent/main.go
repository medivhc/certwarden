// Command warden-agent is the certwarden distribution client.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/medivhc/certwarden/internal/errs"
	"github.com/medivhc/certwarden/internal/tracing"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: warden-agent <command> [options]

commands:
  run            run the agent loop (skeleton)
  once           perform one sync cycle (skeleton)
  enroll         enroll this node with the server (skeleton)
  doctor         check local agent configuration and permissions (skeleton)
  status         print local agent status (skeleton)
  sync           fetch and apply certificates once (skeleton)
  version        print the build version
  help           show this help

Run 'warden-agent <command> -h' for command-specific flags.`

// usageError marks command-line mistakes so main can exit 2 instead of 1.
type usageError struct{ err error }

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

func wrapUsage(err error) error { return &usageError{err: err} }

func usageErr(format string, args ...any) error {
	return wrapUsage(fmt.Errorf(format, args...))
}

func main() {
	if err := runWithTracing(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "warden-agent: %v\n", err)
		var usage *usageError
		if errors.As(err, &usage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func runWithTracing(args []string) error {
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
	return run(args)
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return usageErr("missing command")
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprintln(os.Stdout, usage)
		return nil
	case "run":
		return runWithConfig("run", args[1:])
	case "once":
		return runWithConfig("once", args[1:])
	case "enroll":
		return runWithConfig("enroll", args[1:])
	case "doctor":
		return runWithConfig("doctor", args[1:])
	case "status":
		return runWithConfig("status", args[1:])
	case "sync":
		return runWithConfig("sync", args[1:])
	case "version":
		fs := flag.NewFlagSet("version", flag.ContinueOnError)
		if err := fs.Parse(args[1:]); err != nil {
			return wrapUsage(err)
		}
		if fs.NArg() > 0 {
			return usageErr("version: unexpected arguments: %v", fs.Args())
		}
		fmt.Printf("warden-agent %s\n", version)
		return nil
	default:
		return usageErr("unknown command %q (run 'warden-agent help')", args[0])
	}
}

func runWithConfig(name string, args []string) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	_ = fs.String("config", "/etc/certwarden/agent.yaml", "path to agent.yaml")
	if err := fs.Parse(args); err != nil {
		return wrapUsage(err)
	}
	return errs.ErrNotImplemented
}
