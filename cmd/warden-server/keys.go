package main

import (
	"flag"
	"path/filepath"
	"strings"
	"time"

	"github.com/medivhc/certwarden/internal/auth"
	"github.com/medivhc/certwarden/internal/cliui"
)

type keyRow struct {
	KID        string    `json:"kid"`
	Active     bool      `json:"active"`
	ModifiedAt time.Time `json:"modified_at"`
	Path       string    `json:"path"`
}

type keysListReport struct {
	DataDir   string   `json:"data_dir"`
	KeyDir    string   `json:"key_dir"`
	ActiveKID string   `json:"active_kid"`
	Count     int      `json:"count"`
	Keys      []keyRow `json:"keys"`
}

type keyRotateReport struct {
	KID           string `json:"kid"`
	Path          string `json:"path"`
	RestartNeeded bool   `json:"restart_needed"`
	Message       string `json:"message"`
}

func runKeysUI(ui *cliui.UI, args []string) error {
	if len(args) == 0 {
		ui.RenderCommand(serverCommandHelp("keys", nil))
		return usageErrHint("run '"+prog+" help keys' for subcommands", "keys: missing subcommand")
	}
	switch args[0] {
	case "list":
		return runKeysListUI(ui, args[1:])
	case "rotate-token":
		return runKeysRotateTokenUI(ui, args[1:])
	case "help", "-h", "--help":
		ui.RenderCommand(serverCommandHelp("keys", nil))
		return nil
	default:
		return usageErrHint("run '"+prog+" help keys' for subcommands", "keys: unknown subcommand %q", args[0])
	}
}

func bindKeysDataDir(fs *flag.FlagSet) *string {
	return fs.String("data-dir", defaultAdminDataDir, "certwarden data directory containing token-signing/")
}

func runKeysListUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "keys")
	dataDir := bindKeysDataDir(fs)
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("keys", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("keys list", fs.Args())
	}
	dataDirValue := strings.TrimSpace(*dataDir)
	if dataDirValue == "" {
		return usageErrHint("pass --data-dir with the certwarden data directory", "keys list: --data-dir is required")
	}
	dir := filepath.Join(dataDirValue, "token-signing")
	keys, err := auth.ListSigningKeys(dir)
	if err != nil {
		return withHint(err, "check permissions on %s and that every *.key file is a valid signing key", dir)
	}
	report := keysListReport{DataDir: dataDirValue, KeyDir: dir, Keys: make([]keyRow, 0, len(keys))}
	for _, key := range keys {
		report.Keys = append(report.Keys, keyRow{
			KID:        key.KID,
			Active:     key.Active,
			ModifiedAt: key.ModTime,
			Path:       key.Path,
		})
		if key.Active {
			report.ActiveKID = key.KID
		}
	}
	report.Count = len(report.Keys)
	if *jsonOut {
		return writeJSON(ui.Out, report)
	}
	ui.Printf("token signing keys: %d\n", report.Count)
	ui.Printf("  key dir: %s\n", report.KeyDir)
	for _, key := range report.Keys {
		marker := " "
		if key.Active {
			marker = "*"
		}
		ui.Printf("  %s %-20s %s  %s\n", marker, key.KID, key.ModifiedAt.Format(time.RFC3339), key.Path)
	}
	if report.Count == 0 {
		ui.Notef("no token signing keys exist yet; serve creates one on first start, or run '%s keys rotate-token'", prog)
	}
	return nil
}

func runKeysRotateTokenUI(ui *cliui.UI, args []string) error {
	fs := newFlagSet(ui, "keys")
	dataDir := bindKeysDataDir(fs)
	jsonOut := fs.Bool("json", false, "write a machine-readable JSON report")
	if err := cliui.Parse(fs, args); err != nil {
		return commandParseError("keys", err)
	}
	if fs.NArg() > 0 {
		return unexpectedArgs("keys rotate-token", fs.Args())
	}
	dataDirValue := strings.TrimSpace(*dataDir)
	if dataDirValue == "" {
		return usageErrHint("pass --data-dir with the certwarden data directory", "keys rotate-token: --data-dir is required")
	}
	dir := filepath.Join(dataDirValue, "token-signing")
	key, path, err := auth.RotateSigningKey(dir)
	if err != nil {
		return withHint(err, "check that %s is writable by the current user", dir)
	}
	report := keyRotateReport{
		KID:           key.KID,
		Path:          path,
		RestartNeeded: true,
		Message:       "the new signing key becomes active for issuance after 'warden-server serve' restarts; existing keys remain valid for verification",
	}
	if *jsonOut {
		return writeJSON(ui.Out, report)
	}
	ui.Printf("rotated token signing key: %s\n", report.KID)
	ui.Printf("  path: %s\n", report.Path)
	ui.Notef("%s", report.Message)
	return nil
}
