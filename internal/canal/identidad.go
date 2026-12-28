// Package channel is our own connection between machines (ADR 0001): TLS 1.3 with one
// certificate per machine and the other one's key pinned. There are no authorities, names or
// passwords.
package channel

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

// Identity is the machine's own key. The private one never leaves it (R-8).
type Identity struct {
	Key  string // the public one, which is how the others know it
	cert tls.Certificate
}

// Identify reads the key from path or creates it the first time.
func Identify(path string) (*Identity, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if b, err = create(path); errors.Is(err, os.ErrExist) {
			b, err = os.ReadFile(path) // another process has just created it
		}
	}
	if err != nil {
		return nil, err
	}
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, fmt.Errorf("%s no contiene una clave", path)
	}
	k, err := x509.ParsePKCS8PrivateKey(p.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	priv, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s no es una clave Ed25519", path)
	}
	// Without a name or meaningful dates: whoever is not linked must not learn anything from it,
	// and two clocks that differ must not prevent the connection.
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, priv.Public(), priv)
	if err != nil {
		return nil, err
	}
	return &Identity{Key: giveName(priv.Public().(ed25519.PublicKey)), cert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}}, nil
}

func create(path string) ([]byte, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	b := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// It is written apart and linked: either it exists whole or it does not exist, and it never
	// overwrites another.
	t, err := os.CreateTemp(filepath.Dir(path), ".clave.*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(t.Name())
	_, err = t.Write(b)
	if e := t.Sync(); err == nil {
		err = e
	}
	if e := t.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Link(t.Name(), path)
	}
	return b, err
}

func giveName(k ed25519.PublicKey) string { return base64.RawURLEncoding.EncodeToString(k) }

// keyOf gets the other one's key from the handshake. TLS has already checked that it has it.
func keyOf(cs tls.ConnectionState) (string, error) {
	if len(cs.PeerCertificates) == 0 {
		return "", errors.New("no presenta ninguna clave")
	}
	k, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return "", errors.New("su clave no es de trun")
	}
	return giveName(k), nil
}
