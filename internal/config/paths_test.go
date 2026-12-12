package config

import (
	"path/filepath"
	"testing"
)

func TestDefaultAgentPathsAreAbsolute(t *testing.T) {
	for name, path := range map[string]string{
		"config": DefaultAgentConfigPath(),
		"state":  DefaultAgentStateDir(),
		"output": DefaultAgentOutputDir(),
	} {
		if !filepath.IsAbs(path) {
			t.Errorf("default %s path %q is not absolute on this platform", name, path)
		}
	}
}
