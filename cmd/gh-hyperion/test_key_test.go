package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// testAppKeyPEM generates the App key that the tests of this package share, on first use.
// Generating one costs far more CPU than the tests that only need some valid key.
var testAppKeyPEM = sync.OnceValues(func() ([]byte, error) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), nil
})

// writeTestAppKey writes the shared App key to path.
func writeTestAppKey(t *testing.T, path string) {
	t.Helper()
	b, err := testAppKeyPEM()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// makeTestAppKey writes the shared App key to a new temporary file and returns its path.
func makeTestAppKey(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "app.pem")
	writeTestAppKey(t, p)
	return p
}
