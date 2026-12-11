// Command warden-server is the certwarden central server.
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
		fmt.Fprintf(os.Stderr, "warden-server: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: warden-server <serve|migrate|verify|backup|keys|dns|domain|agent|issue|order|cert|dashboard|audit>")
	}
	switch args[0] {
	case "serve":
		return runServe(args[1:])
	case "migrate", "verify", "backup", "keys", "dns", "domain", "agent", "issue", "order", "cert", "dashboard", "audit":
		return errs.ErrNotImplemented
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	_ = fs.String("config", "/etc/certwarden/server.yaml", "path to server.yaml")
	if err := fs.Parse(args); err != nil {
		return err
	}
	return errs.ErrNotImplemented
}
