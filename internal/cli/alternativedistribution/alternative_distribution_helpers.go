package alternativedistribution

import (
	"encoding/asn1"
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

const alternativeDistributionMaxLimit = 200

func readPublicKey(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("public key path is %w", inputerror.ErrRequired)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", fmt.Errorf("public key file is empty")
	}
	return value, nil
}

// holdsPrivateKey reports whether value is a private key: PEM text of any
// kind, or the DER of one, plain or as base64.
func holdsPrivateKey(value string) bool {
	if strings.Contains(strings.ToUpper(value), "PRIVATE KEY") {
		return true
	}
	if der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(value), "")); err == nil {
		value = string(der)
	}
	// Private key structures start with a version of 0 or 1. Public ones start
	// with an algorithm or a modulus.
	var sequence asn1.RawValue
	if _, err := asn1.Unmarshal([]byte(value), &sequence); err != nil || sequence.Tag != asn1.TagSequence {
		return false
	}
	var version int
	_, err := asn1.Unmarshal(sequence.Bytes, &version)
	return err == nil && (version == 0 || version == 1)
}
