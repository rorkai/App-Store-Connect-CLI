package storekit

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"
)

type testSigningChain struct {
	roots        *x509.CertPool
	key          *ecdsa.PrivateKey
	x5c          []string
	leafNotAfter time.Time
}

var testChainNow = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func newTestSigningChain(t *testing.T, leafOID, intermediateOID bool) testSigningChain {
	t.Helper()
	appleNull := []byte{0x05, 0x00}
	issue := func(template, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if parent == nil {
			parent, parentKey = template, key
		}
		der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return cert, key
	}
	ca := func(serial int64, name string, oid bool) *x509.Certificate {
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: testChainNow.AddDate(-1, 0, 0), NotAfter: testChainNow.AddDate(5, 0, 0),
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
		}
		if oid {
			template.ExtraExtensions = []pkix.Extension{{Id: appleJWSIntermediateOID, Value: appleNull}}
		}
		return template
	}
	root, rootKey := issue(ca(1, "Test Root", false), nil, nil)
	intermediate, intermediateKey := issue(ca(2, "Test WWDR", intermediateOID), root, rootKey)
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "Test Signing"},
		NotBefore: testChainNow.AddDate(0, -1, 0), NotAfter: testChainNow.AddDate(0, 1, 0),
		KeyUsage: x509.KeyUsageDigitalSignature,
	}
	if leafOID {
		leafTemplate.ExtraExtensions = []pkix.Extension{{Id: appleJWSLeafOID, Value: appleNull}}
	}
	leaf, leafKey := issue(leafTemplate, intermediate, intermediateKey)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	return testSigningChain{
		roots: roots, key: leafKey, leafNotAfter: leaf.NotAfter,
		x5c: []string{
			base64.StdEncoding.EncodeToString(leaf.Raw),
			base64.StdEncoding.EncodeToString(intermediate.Raw),
			base64.StdEncoding.EncodeToString(root.Raw),
		},
	}
}

func (c testSigningChain) sign(t *testing.T, payload any) string {
	t.Helper()
	return c.signWithHeader(t, map[string]any{"alg": "ES256", "x5c": c.x5c}, payload)
}

func (c testSigningChain) signWithHeader(t *testing.T, rawHeader map[string]any, payload any) string {
	t.Helper()
	header, err := json.Marshal(rawHeader)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, c.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func TestDecodeNotificationVerifiesNestedJWS(t *testing.T) {
	chain := newTestSigningChain(t, true, true)
	signedDate := testChainNow.UnixMilli()
	transaction := chain.sign(t, map[string]any{"transactionId": "2000000000000001", "signedDate": signedDate})
	renewal := chain.sign(t, map[string]any{"autoRenewProductId": "com.example.monthly", "signedDate": signedDate})
	notification := chain.sign(t, map[string]any{
		"notificationType": "DID_RENEW", "subtype": "BILLING_RECOVERY", "notificationUUID": "uuid-1", "signedDate": signedDate,
		"data": map[string]any{"environment": "Sandbox", "bundleId": "com.example.app", "signedTransactionInfo": transaction, "signedRenewalInfo": renewal},
	})

	result, err := DecodeNotification(notification, chain.roots, testChainNow)
	if err != nil {
		t.Fatalf("DecodeNotification() error = %v", err)
	}
	if !result.Verified || result.NotificationType != "DID_RENEW" || result.Subtype != "BILLING_RECOVERY" || result.Environment != "Sandbox" || result.BundleID != "com.example.app" ||
		!strings.Contains(string(result.Transaction), `"transactionId":"2000000000000001"`) || !strings.Contains(string(result.RenewalInfo), `"autoRenewProductId":"com.example.monthly"`) {
		t.Fatalf("result = %+v transaction=%s renewal=%s", result, result.Transaction, result.RenewalInfo)
	}

	other := newTestSigningChain(t, true, true)
	forgedTransaction := other.sign(t, map[string]any{"transactionId": "2000000000000002", "signedDate": signedDate})
	forged := chain.sign(t, map[string]any{
		"notificationType": "DID_RENEW", "notificationUUID": "uuid-2", "signedDate": signedDate,
		"data": map[string]any{"signedTransactionInfo": forgedTransaction},
	})
	if _, err := DecodeNotification(forged, chain.roots, testChainNow); err == nil || !strings.Contains(err.Error(), "signedTransactionInfo") {
		t.Fatalf("nested JWS from another root: error = %v", err)
	}
	if result, err := DecodeNotification(transaction, chain.roots, testChainNow); err == nil {
		t.Fatalf("a signed transaction passed as a notification: %+v", result)
	}
}

func TestVerifyJWSRejects(t *testing.T) {
	valid := newTestSigningChain(t, true, true)
	noLeafOID := newTestSigningChain(t, false, true)
	noIntermediateOID := newTestSigningChain(t, true, false)
	tampered := strings.Split(valid.sign(t, map[string]any{"notificationType": "REFUND"}), ".")
	tampered[1] = base64.RawURLEncoding.EncodeToString([]byte(`{"notificationType":"SUBSCRIBED"}`))
	critToken := valid.signWithHeader(t, map[string]any{"alg": "ES256", "x5c": valid.x5c, "crit": []string{"exp"}}, map[string]any{"notificationType": "REFUND"})
	tests := []struct {
		name    string
		token   string
		roots   *x509.CertPool
		wantErr string
	}{
		{"nil roots fails closed", valid.sign(t, map[string]any{}), nil, "root certificate pool is required"},
		{"unsupported crit header", critToken, valid.roots, "unsupported critical extensions"},
		{"tampered payload", strings.Join(tampered, "."), valid.roots, "signature is invalid"},
		{"untrusted root", valid.sign(t, map[string]any{}), AppleRootCertPool(), "verify certificate chain"},
		{"signed after leaf expired", valid.sign(t, map[string]any{"signedDate": valid.leafNotAfter.Add(time.Hour).UnixMilli()}), valid.roots, "verify certificate chain"},
		{"leaf without Apple extension", noLeafOID.sign(t, map[string]any{}), noLeafOID.roots, "leaf certificate lacks"},
		{"intermediate without Apple extension", noIntermediateOID.sign(t, map[string]any{}), noIntermediateOID.roots, "intermediate certificate lacks"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := VerifyJWS(test.token, test.roots, testChainNow)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("VerifyJWS() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}
