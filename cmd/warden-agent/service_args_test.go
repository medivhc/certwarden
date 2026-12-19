package main

import (
	"testing"

	"github.com/medivhc/certwarden/internal/config"
)

func TestServiceConfigPath(t *testing.T) {
	defaultPath := config.DefaultAgentConfigPath()
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "space separated flag",
			args: []string{"run", "--config", `C:\ProgramData\certwarden\agent.yaml`},
			want: `C:\ProgramData\certwarden\agent.yaml`,
		},
		{
			name: "equals flag",
			args: []string{"run", `--config=C:\ProgramData\certwarden\agent.yaml`},
			want: `C:\ProgramData\certwarden\agent.yaml`,
		},
		{
			name: "missing value falls through to default",
			args: []string{"run", "--config"},
			want: defaultPath,
		},
		{
			name: "no flag uses default",
			args: []string{"run"},
			want: defaultPath,
		},
		{
			name: "equal flag with empty value",
			args: []string{"run", "--config="},
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := serviceConfigPath(tc.args); got != tc.want {
				t.Fatalf("serviceConfigPath(%v) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}

func TestHasFlagExactToken(t *testing.T) {
	if !hasFlag([]string{"run", "--config", "x", "--no-hooks"}, "--no-hooks") {
		t.Fatal("hasFlag did not find exact --no-hooks token")
	}
	if hasFlag([]string{"--no-hooks=true"}, "--no-hooks") {
		t.Fatal("hasFlag matched a prefix/value variant")
	}
	if hasFlag([]string{"--config", "--no-hooks"}, "missing") {
		t.Fatal("hasFlag matched unrelated flag")
	}
}
