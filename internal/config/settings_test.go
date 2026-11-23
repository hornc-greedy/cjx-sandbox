package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSettings writes content as settings.toml under a fresh HOME.
func writeSettings(t *testing.T, content string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Path(), SettingsFile), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDefaultsWithoutFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	got, err := LoadDefaults()
	want := Defaults{Limits: Limits{CPUs: 2, Memory: "4g", PIDs: 512, ShmSize: "512m", TmpSize: "512m"}}
	if err != nil || got != want {
		t.Errorf("LoadDefaults() without settings.toml = %+v, %v, want %+v", got, err, want)
	}
}

// A key the file leaves out keeps its built-in value.
func TestLoadDefaultsReadsTheFile(t *testing.T) {
	writeSettings(t, "vm = true\ncpus = 4\nmemory = \"8g\"\ntmp_size = \"2g\"\n")
	got, err := LoadDefaults()
	want := Defaults{VM: true, Limits: Limits{CPUs: 4, Memory: "8g", PIDs: 512, ShmSize: "512m", TmpSize: "2g"}}
	if err != nil || got != want {
		t.Errorf("LoadDefaults() = %+v, %v, want %+v", got, err, want)
	}
}

// The path comes back clean, so a comparison with another path holds.
func TestLoadDefaultsReadsTheEnforcedPlugin(t *testing.T) {
	writeSettings(t, "enforced_plugin = \"/home/me//agent-rules/\"\n")
	got, err := LoadDefaults()
	if want := "/home/me/agent-rules"; err != nil || got.EnforcedPlugin != want {
		t.Errorf("LoadDefaults().EnforcedPlugin = %q, %v, want %q", got.EnforcedPlugin, err, want)
	}
}

func TestLoadDefaultsRefuses(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		wantErr string
	}{
		{"unknown key", "cpu = 4\n", "unknown key(s): cpu"},
		{"no cpus", "cpus = 0\n", "cpus = 0"},
		{"unlimited pids", "pids = -1\n", "pids = -1"},
		{"memory without unit", "memory = \"4096\"\n", `memory = "4096"`},
		{"shm size in gigabytes", "shm_size = \"1GB\"\n", `shm_size = "1GB"`},
		{"empty tmp size", "tmp_size = \"\"\n", `tmp_size = ""`},
		{"relative plugin", "enforced_plugin = \"skills\"\n", `enforced_plugin = "skills"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeSettings(t, tc.content)
			if _, err := LoadDefaults(); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("LoadDefaults() with %q = %v, want an error with %q", tc.content, err, tc.wantErr)
			}
		})
	}
}
