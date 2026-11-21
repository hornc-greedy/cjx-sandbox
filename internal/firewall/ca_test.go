package firewall

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureCA(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	certPEM, keyPEM, err := EnsureCA()
	if err != nil {
		t.Fatal(err)
	}

	block, _ := pem.Decode(certPEM)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !cert.IsCA || !cert.MaxPathLenZero || cert.KeyUsage&x509.KeyUsageCertSign == 0 {
		t.Errorf("not a CA that signs leaves only: %+v", cert)
	}
	block, _ = pem.Decode(keyPEM)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !key.(*rsa.PrivateKey).PublicKey.Equal(cert.PublicKey) {
		t.Error("key and certificate do not belong together")
	}

	for path, want := range map[string]os.FileMode{
		caKeyPath(): 0o600, filepath.Dir(caKeyPath()): 0o700, CACertPath(): 0o644,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", path, got, want)
		}
	}

	again, _, err := EnsureCA()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, certPEM) {
		t.Error("a second call made a new CA, so the agent's trust would go stale")
	}
}

// A certificate without its key is useless, so the pair is made again.
func TestEnsureCARemakesAHalfPair(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	first, _, err := EnsureCA()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(caKeyPath()); err != nil {
		t.Fatal(err)
	}
	second, key, err := EnsureCA()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) || len(key) == 0 {
		t.Error("the CA was not made again")
	}
}
