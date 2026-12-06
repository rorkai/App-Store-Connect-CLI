package asc

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCertificateExportResultUsesCamelCaseJSONFields(t *testing.T) {
	csrMatched := true
	result := CertificateExportResult{
		Operation:         "certificates export",
		CertificatePath:   "certificate.cer",
		PrivateKeyPath:    "private.key",
		CSRPath:           "request.csr",
		P12Out:            "identity.p12",
		CertificateSHA256: "ABC123",
		NotBefore:         "2026-08-30T00:00:00Z",
		NotAfter:          "2027-08-30T00:00:00Z",
		KeyType:           "RSA",
		KeySize:           2048,
		PrivateKeyMatched: true,
		CSRMatched:        &csrMatched,
	}

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}
	for _, field := range []string{
		`"certificatePath"`,
		`"privateKeyPath"`,
		`"csrPath"`,
		`"p12Out"`,
		`"certificateSha256"`,
		`"notBefore"`,
		`"notAfter"`,
		`"keyType"`,
		`"keySize"`,
		`"privateKeyMatched"`,
		`"csrMatched"`,
	} {
		if !strings.Contains(string(encoded), field) {
			t.Fatalf("JSON output missing %s: %s", field, encoded)
		}
	}
}
