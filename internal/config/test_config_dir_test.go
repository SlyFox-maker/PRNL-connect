package config

import "testing"

func setTestUserConfigDir(t *testing.T) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	t.Setenv("APPDATA", configDir)
}
