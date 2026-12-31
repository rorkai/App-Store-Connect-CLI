package alternativedistribution

import (
	"bytes"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

const alternativeDistributionMaxLimit = 200

// errHoldsPrivateKey refuses a private key where a public key belongs.
var errHoldsPrivateKey = errors.New("holds a private key")

func readPublicKey(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("public key path is %w", inputerror.ErrRequired)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	// The bytes of a binary key can end like white space, so check them first.
	if holdsPrivateKey(data) {
		return "", errHoldsPrivateKey
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", fmt.Errorf("public key file is empty")
	}
	return value, nil
}

// holdsPrivateKey reports whether data is a private key: PEM text of any kind
// or DER, plain or as base64.
func holdsPrivateKey(data []byte) bool {
	if bytes.Contains(bytes.ToUpper(data), []byte("PRIVATE KEY")) || isPrivateKeyDER(data) {
		return true
	}
	text := strings.TrimRight(strings.Join(strings.Fields(string(data)), ""), "=")
	decoded, err := base64.RawStdEncoding.DecodeString(text)
	if err != nil {
		decoded, err = base64.RawURLEncoding.DecodeString(text)
	}
	return err == nil && len(decoded) > 0 && holdsPrivateKey(decoded)
}

func isPrivateKeyDER(data []byte) bool {
	var sequence, first, second asn1.RawValue
	if _, err := asn1.Unmarshal(data, &sequence); err != nil || sequence.Tag != asn1.TagSequence {
		return false
	}
	rest, err := asn1.Unmarshal(sequence.Bytes, &first)
	if err != nil {
		return false
	}
	// Private keys start with a version of 0 or 1. Public ones start with an
	// algorithm or a modulus.
	if first.Tag == asn1.TagInteger {
		return len(first.Bytes) == 1 && first.Bytes[0] <= 1
	}
	// An encrypted private key is an algorithm and an octet string. A public
	// key has a bit string there.
	_, err = asn1.Unmarshal(rest, &second)
	return err == nil && first.Tag == asn1.TagSequence && second.Tag == asn1.TagOctetString
}
