package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"

	"github.com/BurntSushi/toml"
)

// SettingsFile holds the user's defaults for every run.
const SettingsFile = "settings.toml"

// Defaults are what a run does when neither a flag, its mode nor its agent
// says otherwise. settings.toml overrides the built-in values.
type Defaults struct {
	VM      bool   `toml:"vm"`
	Clone   bool   `toml:"clone"`
	CPUs    int    `toml:"cpus"`
	Memory  string `toml:"memory"`
	PIDs    int    `toml:"pids"`
	ShmSize string `toml:"shm_size"`
	TmpSize string `toml:"tmp_size"`
}

// size is a number with a unit, as podman run takes it for --memory and
// --shm-size: b, k, m or g.
var size = regexp.MustCompile(`^[1-9][0-9]*[bkmg]$`)

// LoadDefaults reads settings.toml over the built-in defaults. No file leaves
// the built-in defaults.
func LoadDefaults() (Defaults, error) {
	d := Defaults{CPUs: 2, Memory: "4g", PIDs: 512, ShmSize: "512m", TmpSize: "512m"}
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
	if err := d.validate(); err != nil {
		return Defaults{}, fmt.Errorf("%s: %w", path, err)
	}
	return d, nil
}

// validate refuses a value that would remove a limit instead of setting one.
func (d Defaults) validate() error {
	if d.CPUs < 1 {
		return fmt.Errorf("cpus = %d, want 1 or more", d.CPUs)
	}
	if d.PIDs < 1 {
		return fmt.Errorf("pids = %d, want 1 or more", d.PIDs)
	}
	for _, s := range []struct{ key, value string }{
		{"memory", d.Memory}, {"shm_size", d.ShmSize}, {"tmp_size", d.TmpSize},
	} {
		if !size.MatchString(s.value) {
			return fmt.Errorf("%s = %q, want a number with b, k, m or g, such as 4g", s.key, s.value)
		}
	}
	return nil
}
