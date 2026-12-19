package hooks

import (
	"reflect"
	"testing"
)

func TestWindowsCommandSpec(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		wantName string
		wantArgs []string
	}{
		{
			name:     "exe runs directly",
			argv:     []string{`C:\nginx\nginx.exe`, "-t"},
			wantName: `C:\nginx\nginx.exe`,
			wantArgs: []string{"-t"},
		},
		{
			name:     "batch file uses cmd.exe",
			argv:     []string{`C:\certwarden\reload.BAT`, "/quiet"},
			wantName: "cmd.exe",
			wantArgs: []string{"/D", "/C", `C:\certwarden\reload.BAT`, "/quiet"},
		},
		{
			name:     "cmd file uses cmd.exe",
			argv:     []string{`C:\certwarden\reload.cmd`, "arg with space"},
			wantName: "cmd.exe",
			wantArgs: []string{"/D", "/C", `C:\certwarden\reload.cmd`, "arg with space"},
		},
		{
			name:     "powershell file uses non-interactive profile",
			argv:     []string{`C:\certwarden\reload-iis.ps1`, "-Site", "Default Web Site"},
			wantName: "powershell.exe",
			wantArgs: []string{
				"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
				"-File", `C:\certwarden\reload-iis.ps1`,
				"-Site", "Default Web Site",
			},
		},
		{
			name:     "case-insensitive extension with dotted directory",
			argv:     []string{`C:\tools\v1.2\reload.PS1`, "-Check"},
			wantName: "powershell.exe",
			wantArgs: []string{
				"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
				"-File", `C:\tools\v1.2\reload.PS1`,
				"-Check",
			},
		},
		{
			name:     "forward slashes accepted",
			argv:     []string{"C:/certwarden/reload.ps1"},
			wantName: "powershell.exe",
			wantArgs: []string{
				"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
				"-File", "C:/certwarden/reload.ps1",
			},
		},
		{
			name:     "no extension runs directly",
			argv:     []string{`C:\tools\reload`, "--once"},
			wantName: `C:\tools\reload`,
			wantArgs: []string{"--once"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, args := windowsCommandSpec(tc.argv)
			if name != tc.wantName {
				t.Fatalf("name = %q, want %q", name, tc.wantName)
			}
			if !reflect.DeepEqual(args, tc.wantArgs) {
				t.Fatalf("args = %#v, want %#v", args, tc.wantArgs)
			}
		})
	}
}

func TestWindowsCommandSpecEmptyArgv(t *testing.T) {
	name, args := windowsCommandSpec(nil)
	if name != "" || len(args) != 0 {
		t.Fatalf("empty argv = (%q, %#v), want empty", name, args)
	}
}
