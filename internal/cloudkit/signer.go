package cloudkit

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

// ServerKeyCredentials holds a CloudKit Server-to-Server ECDSA P-256 key.
type ServerKeyCredentials struct {
	KeyID          string
	PrivateKeyPath string
	PrivateKeyPEM  string
	Profile        string
}

// ValidateServerKeyCredentials checks that credentials are complete and the
// referenced ECDSA P-256 private key parses cleanly.
func ValidateServerKeyCredentials(creds ServerKeyCredentials) error {
	creds = normalizeServerKeyCredentials(creds)
	if creds.KeyID == "" {
		return fmt.Errorf("key ID is required")
	}
	if creds.PrivateKeyPath == "" && creds.PrivateKeyPEM == "" {
		return fmt.Errorf("private key is required")
	}
	_, err := LoadECDSAPrivateKey(creds)
	return err
}

// LoadECDSAPrivateKey loads and validates an ECDSA P-256 private key from PEM
// material or file path.
func LoadECDSAPrivateKey(creds ServerKeyCredentials) (*ecdsa.PrivateKey, error) {
	creds = normalizeServerKeyCredentials(creds)
	var (
		key *ecdsa.PrivateKey
		err error
	)
	if creds.PrivateKeyPEM != "" {
		key, err = auth.LoadPrivateKeyFromPEM([]byte(creds.PrivateKeyPEM))
	} else if creds.PrivateKeyPath != "" {
		key, err = auth.LoadPrivateKey(creds.PrivateKeyPath)
	} else {
		return nil, fmt.Errorf("private key is required")
	}
	if err != nil {
		return nil, fmt.Errorf("load CloudKit server-to-server private key: %w", err)
	}
	if key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("CloudKit server-to-server private key must use the P-256 curve")
	}
	return key, nil
}

// FormatRequestDate formats a timestamp in the ISO 8601 UTC format without
// fractional seconds required by CloudKit Server-to-Server request signing.
func FormatRequestDate(now time.Time) string {
	return now.UTC().Format("2006-01-02T15:04:05Z")
}

// SignRequest computes CloudKit Server-to-Server authentication headers for
// subpath and body: [ISO8601Date]:[base64(SHA256(body))]:[subpath].
func SignRequest(key *ecdsa.PrivateKey, keyID string, now time.Time, subpath string, body []byte) (http.Header, error) {
	if key == nil {
		return nil, fmt.Errorf("CloudKit private key is required")
	}
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return nil, fmt.Errorf("CloudKit key ID is required")
	}
	if !strings.HasPrefix(subpath, "/") {
		subpath = "/" + subpath
	}
	dateHeader := FormatRequestDate(now)
	bodyDigest := sha256.Sum256(body)
	bodyHash := base64.StdEncoding.EncodeToString(bodyDigest[:])
	message := dateHeader + ":" + bodyHash + ":" + subpath
	msgDigest := sha256.Sum256([]byte(message))

	sig, err := ecdsa.SignASN1(rand.Reader, key, msgDigest[:])
	if err != nil {
		return nil, fmt.Errorf("sign CloudKit request: %w", err)
	}

	headers := make(http.Header)
	headers.Set("X-Apple-CloudKit-Request-KeyID", keyID)
	headers.Set("X-Apple-CloudKit-Request-ISO8601Date", dateHeader)
	headers.Set("X-Apple-CloudKit-Request-SignatureV1", base64.StdEncoding.EncodeToString(sig))
	return headers, nil
}

func normalizeServerKeyCredentials(creds ServerKeyCredentials) ServerKeyCredentials {
	creds.KeyID = strings.TrimSpace(creds.KeyID)
	creds.PrivateKeyPath = strings.TrimSpace(creds.PrivateKeyPath)
	creds.PrivateKeyPEM = strings.TrimSpace(creds.PrivateKeyPEM)
	creds.Profile = strings.TrimSpace(creds.Profile)
	return creds
}
