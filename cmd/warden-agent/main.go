// Command warden-agent is the certwarden distribution client.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/medivhc/certwarden/internal/errs"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "warden-agent: %v\n", err)
		os.Exit(1)
	}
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
