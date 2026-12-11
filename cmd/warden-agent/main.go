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

func main() {
	if err := runWithTracing(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "warden-agent: %v\n", err)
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
		return errors.New("usage: warden-agent <run|once|enroll|doctor|status|sync|version>")
	}
	switch args[0] {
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
		fmt.Printf("warden-agent %s\n", version)
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runWithConfig(name string, args []string) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	_ = fs.String("config", "/etc/certwarden/agent.yaml", "path to agent.yaml")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return errs.ErrNotImplemented
}
