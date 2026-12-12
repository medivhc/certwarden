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

func TestSplitServiceArgs(t *testing.T) {
	cases := []struct {
		args       []string
		wantAction string
		wantRest   []string
	}{
		{[]string{"install", "--config", "C:\\agent.yaml"}, "install", []string{"--config", "C:\\agent.yaml"}},
		{[]string{"--config", "C:\\agent.yaml", "status"}, "status", []string{"--config", "C:\\agent.yaml"}},
		{[]string{"--config=C:\\agent.yaml", "start"}, "start", []string{"--config=C:\\agent.yaml"}},
		{[]string{"stop"}, "stop", nil},
		{[]string{}, "", nil},
	}
	for _, tc := range cases {
		action, rest := splitServiceArgs(tc.args)
		if action != tc.wantAction {
			t.Errorf("splitServiceArgs(%v) action = %q, want %q", tc.args, action, tc.wantAction)
		}
		if len(rest) != len(tc.wantRest) {
			t.Fatalf("splitServiceArgs(%v) rest = %v, want %v", tc.args, rest, tc.wantRest)
		}
		for i := range rest {
			if rest[i] != tc.wantRest[i] {
				t.Errorf("splitServiceArgs(%v) rest = %v, want %v", tc.args, rest, tc.wantRest)
			}
		}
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
