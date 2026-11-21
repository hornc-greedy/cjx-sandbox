package firewall

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"time"

	"github.com/hornc-greedy/cjx-sandbox/internal/config"

	"github.com/gofrs/flock"
)

// CACertPath is the certificate the agent trusts for the hosts whose requests
// the firewall opens to add a credential.
func CACertPath() string { return config.Path("ca", "cert.pem") }

func caKeyPath() string { return config.Path("ca", "key.pem") }

// EnsureCA returns the PEM certificate and key the firewall signs its host
// certificates with, and creates them on first use.
func EnsureCA() (cert, key []byte, err error) {
	if err := os.MkdirAll(config.Path("ca"), 0o700); err != nil {
		return nil, nil, err
	}
	// Two first runs at once would otherwise each leave half of their pair.
	lock := flock.New(config.Path("ca", "lock"))
	if err := lock.Lock(); err != nil {
		return nil, nil, err
	}
	defer func() { _ = lock.Close() }()

	cert, certErr := os.ReadFile(CACertPath())
	key, keyErr := os.ReadFile(caKeyPath())
	if certErr == nil && keyErr == nil {
		return cert, key, nil
	}
	for _, err := range []error{certErr, keyErr} {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, err
		}
	}
	cert, key, err = newCA(time.Now())
	if err != nil {
		return nil, nil, err
	}
	// The key goes first, so a certificate on disk always has its key beside it.
	if err := writeWhole(caKeyPath(), key, 0o600); err != nil {
		return nil, nil, err
	}
	if err := writeWhole(CACertPath(), cert, 0o644); err != nil {
		return nil, nil, err
	}
	return cert, key, nil
}

// writeWhole writes beside path and renames, so a crash never leaves half a
// file that a later run would take for the whole one.
func writeWhole(path string, data []byte, perm fs.FileMode) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, perm); err != nil { //nolint:gosec // the certificate is public
		return err
	}
	return os.Rename(tmp, path)
}

// newCA makes a self-signed CA that may sign leaf certificates and nothing
// below them.
func newCA(now time.Time) (cert, key []byte, err error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "cjx sandbox CA", Organization: []string{"cjx"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), nil
}
