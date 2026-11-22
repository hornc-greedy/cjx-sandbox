package main

import (
	"encoding/base64"
	"fmt"
	"slices"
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

// modeCredentials is every credential some mode names, once each, in order.
func modeCredentials(agents []config.Agent) []config.Credential {
	var out []config.Credential
	for _, a := range agents {
		for _, m := range a.Modes {
			for _, c := range m.Credentials {
				if !slices.ContainsFunc(out, func(o config.Credential) bool { return o.Name == c.Name }) {
					out = append(out, c)
				}
			}
		}
	}
	return out
}

func credentialsMenu(creds []config.Credential) error {
	labels := make([]string, 0, len(creds))
	for _, c := range creds {
		state := "not stored"
		if _, ok, err := credential.Get(c.Name); err != nil {
			return err
		} else if ok {
			state = "stored"
		}
		labels = append(labels, fmt.Sprintf("%s (%s) - %s", c.Name, state,
			strings.Join(c.Hosts, ", ")))
	}
	idx, err := ui.Pick("Credentials", labels)
	if err != nil {
		return err
	}
	c := creds[idx]
	act, err := ui.Pick(c.Name, []string{"Enter a new value", "Remove", "Back"})
	if err != nil {
		return err
	}
	switch act {
	case 0:
		_, err = askCredential(c)
		return err
	case 1:
		ok, err := ui.Confirm("Remove " + c.Name + "?")
		if err != nil || !ok {
			return err
		}
		if err := credential.Delete(c.Name); err != nil {
			return err
		}
		fmt.Printf("Removed %s\n", c.Name)
	}
	return nil
}

// netrcSecrets turns every login of the netrc file into an HTTP Basic
// authorization the firewall adds on the way to its host.
func netrcSecrets() ([]firewall.Secret, error) {
	logins, shared, err := config.Logins()
	if err != nil {
		return nil, err
	}
	if shared {
		ui.Warnf("warning: other users can read %s; chmod 600 it\n", config.NetrcPath())
	}
	secrets := make([]firewall.Secret, 0, len(logins))
	for _, l := range logins {
		secrets = append(secrets, firewall.Secret{
			Credential: config.Credential{
				Name: "netrc " + l.Host, Hosts: []string{l.Host},
				Header: "Authorization", Format: "Basic %s",
			},
			Value: base64.StdEncoding.EncodeToString([]byte(l.User + ":" + l.Password)),
		})
	}
	return secrets, nil
}
