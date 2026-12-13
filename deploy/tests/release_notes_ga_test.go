package tests

import (
	"strings"
	"testing"
)

// TestGAReleaseNotesCoverLifecycle keeps the GA release notes tied to the
// operational commands they document. The notes are the upgrade-facing summary,
// so a missing ack/silence/recovery example is a release blocker even when the
// code and CHANGELOG are correct.
func TestGAReleaseNotesCoverLifecycle(t *testing.T) {
	notes := readFile(t, "docs/RELEASE-NOTES-GA.md")
	for _, want := range []string{
		"# certwarden GA 发布说明",
		"VERSION",
		"ack",
		"silence",
		"recovery",
		"warden-server alerts ack",
		"warden-server alerts silence",
		"warden-server alerts resolve",
		"certificate.recovered",
		"renewal.recovered",
		"已知限制",
		"回滚",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("docs/RELEASE-NOTES-GA.md is missing %q", want)
		}
	}
}

func TestGAReleaseNotesAreLinked(t *testing.T) {
	for _, file := range []string{
		"README.md",
		"docs/RELEASE.md",
		"RELEASE-CHECKLIST.md",
		"CHANGELOG.md",
	} {
		if !strings.Contains(readFile(t, file), "RELEASE-NOTES-GA.md") {
			t.Errorf("%s does not link to the GA release notes", file)
		}
	}
}
