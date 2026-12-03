package cloudkit

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"testing"
	"time"
)

func generateTestP256PEM(t *testing.T, sec1 bool) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	var block *pem.Block
	if sec1 {
		der, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatalf("MarshalECPrivateKey() error: %v", err)
		}
		block = &pem.Block{Type: "EC PRIVATE KEY", Bytes: der}
	} else {
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
		}
		block = &pem.Block{Type: "PRIVATE KEY", Bytes: der}
	}
	return key, string(pem.EncodeToMemory(block))
}

func TestSignRequestVerifiesAgainstP256PublicKey(t *testing.T) {
	now := time.Date(2026, 12, 3, 15, 4, 5, 123456789, time.FixedZone("IST", 5*3600+1800))
	subpath := "/database/1/iCloud.com.example.app/development/public/records/modify"
	body := []byte(`{"operations":[{"operationType":"create"}]}`)

	for _, tc := range []struct {
		name string
		sec1 bool
	}{
		{name: "PKCS8", sec1: false},
		{name: "SEC1", sec1: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			priv, pemText := generateTestP256PEM(t, tc.sec1)
			loaded, err := LoadECDSAPrivateKey(ServerKeyCredentials{
				KeyID:         "key-123",
				PrivateKeyPEM: pemText,
			})
			if err != nil {
				t.Fatalf("LoadECDSAPrivateKey() error: %v", err)
			}

			headers, err := SignRequest(loaded, "key-123", now, subpath, body)
			if err != nil {
				t.Fatalf("SignRequest() error: %v", err)
			}
			if got := headers.Get("X-Apple-CloudKit-Request-KeyID"); got != "key-123" {
				t.Fatalf("KeyID header = %q, want key-123", got)
			}
			wantDate := "2026-12-03T09:34:05Z"
			if got := headers.Get("X-Apple-CloudKit-Request-ISO8601Date"); got != wantDate {
				t.Fatalf("ISO8601Date header = %q, want %q", got, wantDate)
			}

			sigBytes, err := base64.StdEncoding.DecodeString(headers.Get("X-Apple-CloudKit-Request-SignatureV1"))
			if err != nil {
				t.Fatalf("decode SignatureV1: %v", err)
			}
			bodyHash := sha256.Sum256(body)
			msg := wantDate + ":" + base64.StdEncoding.EncodeToString(bodyHash[:]) + ":" + subpath
			msgDigest := sha256.Sum256([]byte(msg))
			if !ecdsa.VerifyASN1(&priv.PublicKey, msgDigest[:], sigBytes) {
				t.Fatal("ecdsa.VerifyASN1() returned false for generated SignatureV1")
			}
		})
	}
}

func TestLoadECDSAPrivateKeyRejectsNonP256AndInvalidPEM(t *testing.T) {
	p384Key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey(P384) error: %v", err)
	}
	p384DER, err := x509.MarshalPKCS8PrivateKey(p384Key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	p384PEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p384DER}))
	if _, err := LoadECDSAPrivateKey(ServerKeyCredentials{KeyID: "k", PrivateKeyPEM: p384PEM}); err == nil {
		t.Fatal("expected P-384 key to be rejected")
	}

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey() error: %v", err)
	}
	rsaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}))
	if _, err := LoadECDSAPrivateKey(ServerKeyCredentials{KeyID: "k", PrivateKeyPEM: rsaPEM}); err == nil {
		t.Fatal("expected RSA key to be rejected")
	}

	if _, err := LoadECDSAPrivateKey(ServerKeyCredentials{KeyID: "k", PrivateKeyPEM: "not-pem"}); err == nil {
		t.Fatal("expected invalid PEM to be rejected")
	}
}
