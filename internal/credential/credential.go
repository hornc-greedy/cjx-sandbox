// Package credential keeps the secrets the firewall adds to an agent's API
// requests. It keeps them in the system keyring where one answers, else in a file
// only the user can read.
package credential

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"unicode"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"

	"github.com/zalando/go-keyring"
)

// service is the keyring entry every cjx secret is filed under.
const service = "cjx"

// Path is the file a secret falls back to when no keyring answers.
func Path(name string) string { return config.Path("credentials", name) }

// Get returns the stored secret, with ok false when there is none.
func Get(name string) (value string, ok bool, err error) {
	if v, err := keyring.Get(service, name); err == nil {
		return v, true, nil
	}
	b, err := os.ReadFile(Path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(b), true, nil
}

// Set stores value and reports where it went, the system keyring or the file.
func Set(name, value string) (where string, err error) {
	if err := Validate(value); err != nil {
		return "", err
	}
	if keyring.Set(service, name, value) == nil {
		// A copy left over from a time without keyring would outlive a Delete.
		if err := os.Remove(Path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		return "the system keyring", nil
	}
	p := Path(name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(value), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// Delete removes the secret from the keyring and from the fallback file.
func Delete(name string) error {
	// A missing entry, or no keyring at all, leaves nothing to delete there.
	_ = keyring.Delete(service, name)
	if err := os.Remove(Path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Validate rejects a value the firewall could not put into a header.
func Validate(value string) error {
	if value == "" {
		return errors.New("empty")
	}
	for i, r := range value {
		// Squid reads % as the start of a format code in the header value.
		if r == '"' || r == '\\' || r == '%' || unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("holds %q at byte %d; a token has no quotes, "+
				"backslashes, percent signs, spaces or control characters", r, i)
		}
	}
	return nil
}
