package config

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestLogins(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if got, _, err := Logins(); got != nil || err != nil {
		t.Errorf("without a file: %v, %v", got, err)
	}
	if err := os.MkdirAll(Path(), 0o700); err != nil {
		t.Fatal(err)
	}
	const netrc = `machine npm.example.com login me password s3cret
machine *.review.example.com login rev password other
machine git.example.com
  login build
  password other`
	if err := os.WriteFile(NetrcPath(), []byte(netrc), 0o600); err != nil {
		t.Fatal(err)
	}
	got, shared, err := Logins()
	if err != nil {
		t.Fatal(err)
	}
	want := []Login{
		{Host: "npm.example.com", User: "me", Password: "s3cret"},
		{Host: "*.review.example.com", User: "rev", Password: "other"},
		{Host: "git.example.com", User: "build", Password: "other"},
	}
	if !slices.Equal(got, want) || shared {
		t.Errorf("Logins = %+v, shared %v", got, shared)
	}
	if err := os.Chmod(NetrcPath(), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, shared, _ := Logins(); !shared {
		t.Error("a file others can read was not reported")
	}
}

// A password with a space puts its second half where a keyword belongs, and the
// error must not show it.
func TestParseNetrcHidesStrayWords(t *testing.T) {
	_, err := parseNetrc("machine a.de login me password my s3cret")
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("parseNetrc = %v", err)
	}
	_, err = parseNetrc("machine a.de login me password my s3cret x")
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("parseNetrc = %v", err)
	}
}

func TestParseNetrcRefuses(t *testing.T) {
	for netrc, want := range map[string]string{
		"machine *.de login a password b": "not a host",
		"default login a password b":      "not machine",
		"machine a.de machine a.de":       "overlaps",
		"machine *.a.de machine x.a.de":   "overlaps",
		"machine a.com login a":           "needs a login and a password",
		"login a password b":              "before any machine",
		"machine":                         "no value",
	} {
		if _, err := parseNetrc(netrc); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", netrc, err, want)
		}
	}
}
