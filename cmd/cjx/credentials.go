package main

import (
	"fmt"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/credential"
	"github.com/hornc-greedy/cjx-sandbox/internal/firewall"
)

// modeSecrets reads the stored value of every credential the mode names.
func modeSecrets(m config.Mode) ([]firewall.Secret, error) {
	secrets := make([]firewall.Secret, 0, len(m.Credentials))
	for _, c := range m.Credentials {
		v, ok, err := credential.Get(c.Name)
		if err != nil {
			return nil, fmt.Errorf("credential %s: %w", c.Name, err)
		}
		if !ok {
			return nil, fmt.Errorf("credential %s is not stored yet", c.Name)
		}
		// A fallback file edited by hand never went through a check.
		if err := credential.Validate(v); err != nil {
			return nil, fmt.Errorf("credential %s: %w", c.Name, err)
		}
		secrets = append(secrets, firewall.Secret{Credential: c, Value: v})
	}
	return secrets, nil
}
