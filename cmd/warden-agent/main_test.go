package main

import (
	"errors"
	"flag"
	"testing"
)

func TestRunHelpAndVersion(t *testing.T) {
	if err := run([]string{"help"}); err != nil {
		t.Fatalf("run help: %v", err)
	}
	if err := run([]string{"-h"}); err != nil {
		t.Fatalf("run -h: %v", err)
	}
	if err := run([]string{"version"}); err != nil {
		t.Fatalf("run version: %v", err)
	}
}

func TestRunCommandHelpExitsCleanly(t *testing.T) {
	err := run([]string{"run", "-h"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("run -h = %v, want flag.ErrHelp", err)
	}
	err = run([]string{"version", "-h"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("version -h = %v, want flag.ErrHelp", err)
	}
}

func TestRunUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"unknown"},
		{"version", "extra"},
	} {
		err := run(args)
		var usage *usageError
		if !errors.As(err, &usage) {
			t.Fatalf("run(%v) = %v, want usageError", args, err)
		}
	}
}
