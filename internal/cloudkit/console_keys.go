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
	"net/http"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

// ServerKeyType is the CKDBSecretType of a server-to-server key.
const ServerKeyType = "PUBLIC_KEY"

// ServerKey is the part of Apple's CKDBSecret that describes a
// server-to-server key. SecretID is the key ID requests are signed with.
type ServerKey struct {
	SecretID string `json:"secretId"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Value    string `json:"value"`
	Active   bool   `json:"active"`
	Comment  string `json:"comment,omitempty"`
}

// ServerKeys is the body of GET .../environments/{E}/secrets.
type ServerKeys struct {
	Secrets []ServerKey `json:"secrets"`
}

// Keys returns the secrets of the type server-to-server keys use.
func (s ServerKeys) Keys() []ServerKey {
	keys := []ServerKey{}
	for _, secret := range s.Secrets {
		if secret.Type == ServerKeyType {
			keys = append(keys, secret)
		}
	}
	return keys
}

// CreateServerKey registers publicKey, the base64 DER of a P-256 public key,
// as a server-to-server key named name and returns Apple's CKDBSecret.
func (c *ConsoleClient) CreateServerKey(ctx context.Context, secretsPath, name, publicKey string) (ServerKey, error) {
	raw, err := c.Post(ctx, secretsPath, nil, map[string]string{"type": ServerKeyType, "name": name, "value": publicKey})
	if err != nil {
		return ServerKey{}, err
	}
	var body struct {
		Secret ServerKey `json:"secret"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ServerKey{}, fmt.Errorf("decode CloudKit key: %w", err)
	}
	return body.Secret, nil
}

// RevokeServerKey deletes the secret keyID.
func (c *ConsoleClient) RevokeServerKey(ctx context.Context, secretsPath, keyID string) error {
	id, err := PathSegment("key-id", keyID)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodDelete, secretsPath+"/"+id, nil, nil)
	return err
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
	publicValue, err = ServerKeyPublicValue(privatePEM)
	return privatePEM, publicValue, err
}
