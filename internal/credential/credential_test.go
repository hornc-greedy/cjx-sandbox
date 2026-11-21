package credential

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestKeyring(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()

	if _, ok, err := Get("tok"); ok || err != nil {
		t.Fatalf("Get before Set = %v, %v", ok, err)
	}
	where, err := Set("tok", "sk-123")
	if err != nil {
		t.Fatal(err)
	}
	if where != "the system keyring" {
		t.Errorf("stored in %q", where)
	}
	if _, err := os.Stat(Path("tok")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a keyring secret also landed in a file: %v", err)
	}
	if v, ok, err := Get("tok"); v != "sk-123" || !ok || err != nil {
		t.Errorf("Get = %q, %v, %v", v, ok, err)
	}
	if err := Delete("tok"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := Get("tok"); ok {
		t.Error("Delete left the secret behind")
	}
}

// Without a keyring the secret goes to a file only the user can read.
func TestFileFallback(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInitWithError(errors.New("no secret service"))

	where, err := Set("tok", "sk-123")
	if err != nil {
		t.Fatal(err)
	}
	if where != Path("tok") {
		t.Errorf("stored in %q, want %q", where, Path("tok"))
	}
	for path, want := range map[string]os.FileMode{
		Path("tok"): 0o600, filepath.Dir(Path("tok")): 0o700,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", path, got, want)
		}
	}
	if v, ok, err := Get("tok"); v != "sk-123" || !ok || err != nil {
		t.Errorf("Get = %q, %v, %v", v, ok, err)
	}
	if err := Delete("tok"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := Get("tok"); ok {
		t.Error("Delete left the file behind")
	}
}

// A keyring that answers again takes over, and the old file copy goes, so a
// later Delete cannot leave it behind.
func TestKeyringReplacesTheFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInitWithError(errors.New("no secret service"))
	if _, err := Set("tok", "old"); err != nil {
		t.Fatal(err)
	}
	keyring.MockInit()
	if _, err := Set("tok", "new"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(Path("tok")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file copy survived: %v", err)
	}
}

func TestValidate(t *testing.T) {
	if err := Validate("sk-ant-oat01-AbC_123.x"); err != nil {
		t.Errorf("a real token shape was rejected: %v", err)
	}
	for _, v := range []string{"", `a"b`, `a\b`, "a%b", "a b", "a\nb", "a\tb", "a\x00b"} {
		if Validate(v) == nil {
			t.Errorf("%q was accepted", v)
		}
	}
}
