package cloudkit

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

// ServerKeyType is the CKDBSecretType of a server-to-server key.
const ServerKeyType = "PUBLIC_KEY"

// CreateServerKey registers publicKey, the base64 DER of a P-256 public key,
// as a server-to-server key named name and returns Apple's CKDBSecret.
func (c *ConsoleClient) CreateServerKey(ctx context.Context, secretsPath, name, publicKey string) (Secret, error) {
	raw, err := c.Post(ctx, secretsPath, nil, map[string]string{"type": ServerKeyType, "name": name, "value": publicKey})
	if err != nil {
		return Secret{}, err
	}
	var body struct {
		Secret Secret `json:"secret"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return Secret{}, fmt.Errorf("decode CloudKit key: %w", err)
	}
	return body.Secret, nil
}

// ServerKeyPublicValue returns the value CloudKit Console takes for a
// server-to-server key: the base64 DER of the P-256 public key in pemData,
// which holds a PUBLIC KEY or a P-256 private key.
func ServerKeyPublicValue(pemData []byte) (string, error) {
	block, _ := pem.Decode(pemData)
	if block == nil {
		return "", errors.New("no PEM key found")
	}
	var public *ecdsa.PublicKey
	if block.Type == "PUBLIC KEY" {
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return "", fmt.Errorf("parse public key: %w", err)
		}
		ec, ok := key.(*ecdsa.PublicKey)
		if !ok || ec.Curve != elliptic.P256() {
			return "", errors.New("public key must use the P-256 curve")
		}
		public = ec
	} else {
		key, err := auth.LoadPrivateKeyFromPEM(pemData)
		if err != nil {
			return "", err
		}
		public = &key.PublicKey
	}
	return encodePublicKey(public)
}

func encodePublicKey(public *ecdsa.PublicKey) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		return "", fmt.Errorf("encode public key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

// GenerateServerKey returns a new P-256 private key as an EC PRIVATE KEY PEM,
// the form CloudKit's documentation creates with openssl, and its public
// value for CloudKit Console.
func GenerateServerKey() (privatePEM []byte, publicValue string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", fmt.Errorf("generate key: %w", err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, "", fmt.Errorf("encode key: %w", err)
	}
	privatePEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	publicValue, err = encodePublicKey(&key.PublicKey)
	return privatePEM, publicValue, err
}
