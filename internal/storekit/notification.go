package storekit

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// appleRootCAG3PEM is Apple Root CA - G3 from
// https://www.apple.com/certificateauthority/ (SHA-256 fingerprint
// 63:34:3A:BF:B8:9A:6A:03:EB:B5:7E:9B:3F:5F:A7:BE:7C:4F:5C:75:6F:30:17:B3:A8:C4:88:C3:65:3E:91:79).
const appleRootCAG3PEM = `-----BEGIN CERTIFICATE-----
MIICQzCCAcmgAwIBAgIILcX8iNLFS5UwCgYIKoZIzj0EAwMwZzEbMBkGA1UEAwwS
QXBwbGUgUm9vdCBDQSAtIEczMSYwJAYDVQQLDB1BcHBsZSBDZXJ0aWZpY2F0aW9u
IEF1dGhvcml0eTETMBEGA1UECgwKQXBwbGUgSW5jLjELMAkGA1UEBhMCVVMwHhcN
MTQwNDMwMTgxOTA2WhcNMzkwNDMwMTgxOTA2WjBnMRswGQYDVQQDDBJBcHBsZSBS
b290IENBIC0gRzMxJjAkBgNVBAsMHUFwcGxlIENlcnRpZmljYXRpb24gQXV0aG9y
aXR5MRMwEQYDVQQKDApBcHBsZSBJbmMuMQswCQYDVQQGEwJVUzB2MBAGByqGSM49
AgEGBSuBBAAiA2IABJjpLz1AcqTtkyJygRMc3RCV8cWjTnHcFBbZDuWmBSp3ZHtf
TjjTuxxEtX/1H7YyYl3J6YRbTzBPEVoA/VhYDKX1DyxNB0cTddqXl5dvMVztK517
IDvYuVTZXpmkOlEKMaNCMEAwHQYDVR0OBBYEFLuw3qFYM4iapIqZ3r6966/ayySr
MA8GA1UdEwEB/wQFMAMBAf8wDgYDVR0PAQH/BAQDAgEGMAoGCCqGSM49BAMDA2gA
MGUCMQCD6cHEFl4aXTQY2e3v9GwOAEZLuN+yRhHFD/3meoyhpmvOwgPUnPWTxnS4
at+qIxUCMG1mihDK1A3UT82NQz60imOlM27jbdoXt2QfyFMm+YhidDkLF1vLUagM
6BgD56KyKA==
-----END CERTIFICATE-----`

// Apple marks the certificates that sign App Store JWS with these
// extensions; Apple's App Store Server Libraries require both.
var (
	appleJWSLeafOID         = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 11, 1}
	appleJWSIntermediateOID = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 2, 1}
)

// AppleRootCertPool returns a pool holding only Apple Root CA - G3.
func AppleRootCertPool() *x509.CertPool {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(appleRootCAG3PEM)) {
		panic("storekit: embedded Apple Root CA - G3 is invalid")
	}
	return pool
}

// VerifyJWS checks that an App Store compact JWS is ES256-signed by a leaf
// certificate chaining through its x5c intermediate to roots, with Apple's
// leaf and intermediate extensions, and returns the payload. Like Apple's
// libraries without online checks, certificates are checked at the payload's
// signedDate (or receiptCreationDate), falling back to now.
func VerifyJWS(token string, roots *x509.CertPool, now time.Time) (json.RawMessage, error) {
	if roots == nil {
		return nil, fmt.Errorf("root certificate pool is required")
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("JWS must have three dot-separated parts")
	}
	headerJSON, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("decode JWS header: %w", err)
	}
	var header struct {
		Alg  string   `json:"alg"`
		X5C  []string `json:"x5c"`
		Crit []string `json:"crit"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil {
		return nil, fmt.Errorf("decode JWS header: %w", err)
	}
	if header.Alg != "ES256" {
		return nil, fmt.Errorf("JWS alg %q is not ES256", header.Alg)
	}
	if len(header.Crit) > 0 {
		return nil, fmt.Errorf("JWS header contains unsupported critical extensions: %v", header.Crit)
	}
	if len(header.X5C) != 3 {
		return nil, fmt.Errorf("JWS x5c header must hold 3 certificates, got %d", len(header.X5C))
	}
	certs := make([]*x509.Certificate, 2)
	for i := range certs {
		der, err := base64.StdEncoding.DecodeString(header.X5C[i])
		if err != nil {
			return nil, fmt.Errorf("decode x5c certificate %d: %w", i, err)
		}
		if certs[i], err = x509.ParseCertificate(der); err != nil {
			return nil, fmt.Errorf("parse x5c certificate %d: %w", i, err)
		}
	}
	leaf, intermediate := certs[0], certs[1]

	payload, err := DecodeJWSPayloadUnverified(token)
	if err != nil {
		return nil, err
	}
	var dates struct {
		SignedDate          int64 `json:"signedDate"`
		ReceiptCreationDate int64 `json:"receiptCreationDate"`
	}
	_ = json.Unmarshal(payload, &dates)
	effective := now
	if millis := max(dates.SignedDate, dates.ReceiptCreationDate); millis > 0 {
		effective = time.UnixMilli(millis)
	}

	intermediates := x509.NewCertPool()
	intermediates.AddCert(intermediate)
	chains, err := leaf.Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   effective,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	})
	if err != nil {
		return nil, fmt.Errorf("verify certificate chain: %w", err)
	}
	if !hasExtension(leaf, appleJWSLeafOID) {
		return nil, fmt.Errorf("leaf certificate lacks Apple's App Store signing extension")
	}
	if !slices.ContainsFunc(chains, func(chain []*x509.Certificate) bool {
		return len(chain) == 3 && chain[1].Equal(intermediate) && hasExtension(intermediate, appleJWSIntermediateOID)
	}) {
		return nil, fmt.Errorf("intermediate certificate lacks Apple's WWDR extension")
	}

	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("leaf certificate key is not ECDSA P-256")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) != 64 {
		return nil, fmt.Errorf("JWS signature is not a 64-byte ES256 signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])
	if !ecdsa.Verify(key, digest[:], r, s) {
		return nil, fmt.Errorf("JWS signature is invalid")
	}
	return payload, nil
}

func hasExtension(cert *x509.Certificate, oid asn1.ObjectIdentifier) bool {
	return slices.ContainsFunc(cert.Extensions, func(ext pkix.Extension) bool { return ext.Id.Equal(oid) })
}

// DecodeNotification decodes an App Store Server Notifications V2
// signedPayload and the signed transaction, renewal, and app transaction
// payloads inside it. With nil roots nothing is verified and the result is
// marked unverified; otherwise every JWS must pass VerifyJWS.
func DecodeNotification(signedPayload string, roots *x509.CertPool, now time.Time) (*asc.StoreKitNotification, error) {
	decode := DecodeJWSPayloadUnverified
	if roots != nil {
		decode = func(token string) (json.RawMessage, error) { return VerifyJWS(token, roots, now) }
	}
	payload, err := decode(signedPayload)
	if err != nil {
		return nil, fmt.Errorf("signedPayload: %w", err)
	}
	var claims struct {
		NotificationType string                 `json:"notificationType"`
		Subtype          string                 `json:"subtype"`
		NotificationUUID string                 `json:"notificationUUID"`
		Data             *notificationAppClaims `json:"data"`
		Summary          *notificationAppClaims `json:"summary"`
		ExternalPurchase *notificationAppClaims `json:"externalPurchaseToken"`
		AppData          *notificationAppClaims `json:"appData"`
		UnclaimInfo      *notificationAppClaims `json:"unclaimInfo"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("decode signedPayload: %w", err)
	}
	// Apple signs transactions and renewal info with the same certificates.
	if roots != nil && (claims.NotificationType == "" || claims.NotificationUUID == "") {
		return nil, fmt.Errorf("signedPayload is not an App Store Server Notification: notificationType or notificationUUID is missing")
	}
	if token := claims.ExternalPurchase; token != nil && token.Environment == "" && token.ExternalPurchaseID != "" {
		token.Environment = "Production"
		if strings.HasPrefix(token.ExternalPurchaseID, "SANDBOX") {
			token.Environment = "Sandbox"
		}
	}
	result := &asc.StoreKitNotification{
		Verified:         roots != nil,
		NotificationType: claims.NotificationType,
		Subtype:          claims.Subtype,
		NotificationUUID: claims.NotificationUUID,
		Payload:          payload,
	}
	for _, app := range []*notificationAppClaims{claims.Data, claims.Summary, claims.ExternalPurchase, claims.AppData, claims.UnclaimInfo} {
		if app == nil {
			continue
		}
		result.Environment = cmp.Or(result.Environment, app.Environment)
		result.BundleID = cmp.Or(result.BundleID, app.BundleID)
		for _, nested := range []struct {
			name  string
			token string
			dest  *json.RawMessage
		}{
			{"signedTransactionInfo", app.SignedTransactionInfo, &result.Transaction},
			{"signedRenewalInfo", app.SignedRenewalInfo, &result.RenewalInfo},
			{"signedAppTransactionInfo", app.SignedAppTransactionInfo, &result.AppTransaction},
		} {
			if nested.token == "" {
				continue
			}
			if *nested.dest, err = decode(nested.token); err != nil {
				return nil, fmt.Errorf("%s: %w", nested.name, err)
			}
		}
	}
	return result, nil
}

type notificationAppClaims struct {
	Environment              string `json:"environment"`
	ExternalPurchaseID       string `json:"externalPurchaseId"`
	BundleID                 string `json:"bundleId"`
	SignedTransactionInfo    string `json:"signedTransactionInfo"`
	SignedRenewalInfo        string `json:"signedRenewalInfo"`
	SignedAppTransactionInfo string `json:"signedAppTransactionInfo"`
}
