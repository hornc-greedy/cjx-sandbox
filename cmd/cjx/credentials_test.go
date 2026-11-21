package main

import (
	"testing"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"
	"github.com/hornc-greedy/cjx-sandbox/internal/credential"

	"github.com/zalando/go-keyring"
)

func TestModeSecretsReadsTheStore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	if _, err := credential.Set("tok", "sk-1"); err != nil {
		t.Fatal(err)
	}
	m := config.Mode{Credentials: []config.Credential{{Name: "tok", Header: "Authorization"}}}
	got, err := modeSecrets(m)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Value != "sk-1" || got[0].Header != "Authorization" {
		t.Errorf("modeSecrets = %+v", got)
	}
}
