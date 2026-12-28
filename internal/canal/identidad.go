// Package canal es la conexión propia entre equipos (ADR 0001): TLS 1.3 con un
// certificado por equipo y la clave del otro fijada. No hay autoridades, ni nombres,
// ni contraseñas.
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

// Identidad es la clave propia del equipo. La privada no sale de él (R-8).
type Identity struct {
	Key  string // la pública, que es como lo conocen los demás
	cert tls.Certificate
}

// Identificar lee la clave de ruta o la crea la primera vez.
func Identify(path string) (*Identity, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if b, err = create(path); errors.Is(err, os.ErrExist) {
			b, err = os.ReadFile(path) // otro proceso la acaba de crear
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
	// Sin nombre ni fechas con sentido: quien no esté vinculado no debe aprender nada
	// de él, y dos relojes distintos no pueden impedir la conexión.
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
	// Se escribe aparte y se enlaza: o existe entera o no existe, y nunca se pisa otra.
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

// claveDe saca la clave del otro del saludo. TLS ya ha comprobado que la tiene.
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
