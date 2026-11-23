package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/BurntSushi/toml"
)

// SettingsFile holds the user's defaults for every run.
const SettingsFile = "settings.toml"

// Defaults are what a run does when neither a flag, its mode nor its agent
// says otherwise. settings.toml overrides the built-in values.
type Defaults struct {
	VM    bool `toml:"vm"`
	Clone bool `toml:"clone"`
	// EnforcedPlugin is the host directory of a Claude Code plugin whose
	// hooks a Claude session runs as managed hooks, empty for none.
	EnforcedPlugin string `toml:"enforced_plugin"`
	Limits
}

// size is a number with a unit, as podman run takes it for --memory and
// --shm-size: b, k, m or g.
var size = regexp.MustCompile(`^[1-9][0-9]*[bkmg]$`)

// LoadDefaults reads settings.toml over the built-in defaults. No file leaves
// the built-in defaults.
func LoadDefaults() (Defaults, error) {
	d := Defaults{Limits: Limits{CPUs: 2, Memory: "4g", PIDs: 512, ShmSize: "512m", TmpSize: "512m"}}
	path := Path(SettingsFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return Defaults{}, err
	}
	md, err := toml.Decode(string(data), &d)
	if err != nil {
		return Defaults{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := refuseUnknownKeys(path, md); err != nil {
		return Defaults{}, err
	}
	if err := d.Validate(); err != nil {
		return Defaults{}, fmt.Errorf("%s: %w", path, err)
	}
	// A relative path would depend on the directory cjx starts in.
	if d.EnforcedPlugin != "" && !filepath.IsAbs(d.EnforcedPlugin) {
		return Defaults{}, fmt.Errorf("%s: enforced_plugin = %q, want an absolute path",
			path, d.EnforcedPlugin)
	}
	if d.EnforcedPlugin != "" {
		d.EnforcedPlugin = filepath.Clean(d.EnforcedPlugin)
	}
	return d, nil
}

// Validate refuses a value that would remove a limit instead of setting one.
func (l Limits) Validate() error {
	if l.CPUs < 1 {
		return fmt.Errorf("cpus = %d, want 1 or more", l.CPUs)
	}
	if l.PIDs < 1 {
		return fmt.Errorf("pids = %d, want 1 or more", l.PIDs)
	}
	for _, s := range []struct{ key, value string }{
		{"memory", l.Memory}, {"shm_size", l.ShmSize}, {"tmp_size", l.TmpSize},
	} {
		if !size.MatchString(s.value) {
			return fmt.Errorf("%s = %q, want a number with b, k, m or g, such as 4g", s.key, s.value)
		}
	}
	return nil
}
