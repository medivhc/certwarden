package hooks

import "strings"

// windowsCommandSpec translates an argv-only hook command into the process and
// arguments Windows should execute. It is a pure helper so the adapter rules can
// be unit-tested on every host:
//   - .exe (and unknown extensions) run directly;
//   - .bat/.cmd go through cmd.exe with /D /C, never by concatenating a command
//     string;
//   - .ps1 goes through powershell.exe with a non-interactive profile.
func windowsCommandSpec(argv []string) (string, []string) {
	if len(argv) == 0 {
		return "", nil
	}
	switch windowsLowerExt(argv[0]) {
	case ".bat", ".cmd":
		args := append([]string{"/D", "/C", argv[0]}, argv[1:]...)
		return "cmd.exe", args
	case ".ps1":
		args := append([]string{
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-File", argv[0],
		}, argv[1:]...)
		return "powershell.exe", args
	default:
		return argv[0], append([]string(nil), argv[1:]...)
	}
}

// windowsLowerExt returns the lowercase extension of the final path element,
// accepting both Windows backslashes and forward slashes regardless of host OS.
func windowsLowerExt(program string) string {
	base := program
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	dot := strings.LastIndexByte(base, '.')
	if dot < 0 {
		return ""
	}
	return strings.ToLower(base[dot:])
}
