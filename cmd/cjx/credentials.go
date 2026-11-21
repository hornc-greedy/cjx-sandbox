package main

import (
	"fmt"
	"strings"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/credential"
	"github.com/hornc-greedy/cjx-sandbox/internal/firewall"
	"github.com/hornc-greedy/cjx-sandbox/internal/ui"
)

// modeSecrets reads the stored value of every credential the mode names, and
// asks for one that is not stored yet.
func modeSecrets(m config.Mode) ([]firewall.Secret, error) {
	secrets := make([]firewall.Secret, 0, len(m.Credentials))
	for _, c := range m.Credentials {
		v, ok, err := credential.Get(c.Name)
		if err != nil {
			return nil, fmt.Errorf("credential %s: %w", c.Name, err)
		}
		if !ok {
			if v, err = askCredential(c); err != nil {
				return nil, err
			}
		}
		// A fallback file edited by hand never went through the prompt's check.
		if err := credential.Validate(v); err != nil {
			return nil, fmt.Errorf("credential %s: %w", c.Name, err)
		}
		secrets = append(secrets, firewall.Secret{Credential: c, Value: v})
	}
	return secrets, nil
}

// askCredential prompts for a credential and stores it.
func askCredential(c config.Credential) (string, error) {
	if !ui.Interactive() {
		return "", fmt.Errorf("credential %s is not stored yet, "+
			"run cjx on a terminal to enter it", c.Name)
	}
	v, err := ui.AskSecret("Enter "+c.Name,
		"The firewall sends it to "+strings.Join(c.Hosts, ", ")+
			". The agent only ever sees a placeholder.", credential.Validate)
	if err != nil {
		return "", err
	}
	where, err := credential.Set(c.Name, v)
	if err != nil {
		return "", fmt.Errorf("store %s: %w", c.Name, err)
	}
	fmt.Printf("Stored %s in %s\n", c.Name, where)
	return v, nil
}
