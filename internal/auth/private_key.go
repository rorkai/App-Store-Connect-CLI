package auth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// PrivateKeyErrorKind classifies private-key failures without exposing key
// material or filesystem paths to callers that only need recovery metadata.
type PrivateKeyErrorKind string

const (
	PrivateKeyNotFound             PrivateKeyErrorKind = "not_found"
	PrivateKeyPermissionDenied     PrivateKeyErrorKind = "permission_denied"
	PrivateKeyPermissionsInsecure  PrivateKeyErrorKind = "permissions_insecure"
	PrivateKeyInvalidFormat        PrivateKeyErrorKind = "invalid_format"
	PrivateKeyUnsupportedAlgorithm PrivateKeyErrorKind = "unsupported_algorithm"
	PrivateKeyAccessFailed         PrivateKeyErrorKind = "access_failed"
)

// PrivateKeyError preserves the existing user-facing error while carrying a
// bounded reason that CLI diagnostics can classify without parsing text.
type PrivateKeyError struct {
	Kind PrivateKeyErrorKind
	err  error
}

func (e *PrivateKeyError) Error() string {
	if e == nil || e.err == nil {
		return "private key error"
	}
	return e.err.Error()
}

func (e *PrivateKeyError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// PrivateKeyErrorKindOf returns the structured kind carried by err.
func PrivateKeyErrorKindOf(err error) (PrivateKeyErrorKind, bool) {
	var keyErr *PrivateKeyError
	if !errors.As(err, &keyErr) || keyErr == nil {
		return "", false
	}
	return keyErr.Kind, true
}

func newPrivateKeyError(kind PrivateKeyErrorKind, err error) error {
	return &PrivateKeyError{Kind: kind, err: err}
}

func privateKeyAccessErrorKind(err error) PrivateKeyErrorKind {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return PrivateKeyNotFound
	case errors.Is(err, os.ErrPermission):
		return PrivateKeyPermissionDenied
	default:
		return PrivateKeyAccessFailed
	}
}

// privateKeyOpenError names the path the caller passed for a missing key file.
// The rooted open error would otherwise show only a root-relative remainder.
func privateKeyOpenError(path, action string, err error) error {
	kind := privateKeyAccessErrorKind(err)
	if kind != PrivateKeyNotFound {
		return newPrivateKeyError(kind, fmt.Errorf("%s: %w", action, err))
	}
	message := fmt.Sprintf("private key file not found: %q", path)
	if strings.HasPrefix(path, "~/") {
		message += " (the shell did not expand ~; use an absolute path)"
	}
	return newPrivateKeyError(PrivateKeyNotFound, errors.New(message))
}

// ValidateKeyFile validates that the private key file exists and is valid
func ValidateKeyFile(path string) error {
	_, err := loadValidatedPrivateKeyForOS(path, runtime.GOOS)
	return err
}

// LoadValidatedPrivateKey checks the key file's permissions and parses the
// key from the same open file.
func LoadValidatedPrivateKey(path string) (*ecdsa.PrivateKey, error) {
	return loadValidatedPrivateKeyForOS(path, runtime.GOOS)
}

func loadValidatedPrivateKeyForOS(path, goos string) (*ecdsa.PrivateKey, error) {
	data, err := readValidatedKeyFileForOS(path, goos)
	if err != nil {
		return nil, err
	}
	return LoadPrivateKeyFromPEM(data)
}

// ReadValidatedKeyFile reads a file holding private key material after the
// same checks ValidateKeyFile applies before it parses a key file.
func ReadValidatedKeyFile(path string) ([]byte, error) {
	return readValidatedKeyFileForOS(path, runtime.GOOS)
}

func readValidatedKeyFileForOS(path, goos string) ([]byte, error) {
	if info, err := os.Lstat(path); err == nil && info.IsDir() {
		return nil, newPrivateKeyError(PrivateKeyInvalidFormat, errors.New("private key path is a directory"))
	}
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return nil, privateKeyOpenError(path, "failed to open key file", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, newPrivateKeyError(privateKeyAccessErrorKind(err), fmt.Errorf("failed to stat key file: %w", err))
	}
	if filePermissionsTooPermissiveForOS(info.Mode(), goos) {
		if command, safe := FilePermissionRemediationCommand(path); safe {
			return nil, newPrivateKeyError(PrivateKeyPermissionsInsecure, fmt.Errorf("private key file is too permissive; run: %s", command))
		}
		return nil, newPrivateKeyError(PrivateKeyPermissionsInsecure, errors.New("private key file is too permissive; use auth login --fix-permissions or auth doctor --fix --confirm"))
	}

	data, err := io.ReadAll(file)
	if err != nil {
		return nil, newPrivateKeyError(privateKeyAccessErrorKind(err), fmt.Errorf("failed to read key file: %w", err))
	}
	return data, nil
}

// LoadPrivateKey loads the private key from the file
func LoadPrivateKey(path string) (*ecdsa.PrivateKey, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return nil, privateKeyOpenError(path, "failed to read key file", err)
	}
	data, readErr := io.ReadAll(file)
	closeErr := file.Close()
	if readErr != nil {
		return nil, newPrivateKeyError(privateKeyAccessErrorKind(readErr), fmt.Errorf("failed to read key file: %w", readErr))
	}
	if closeErr != nil {
		return nil, newPrivateKeyError(privateKeyAccessErrorKind(closeErr), fmt.Errorf("failed to close key file: %w", closeErr))
	}
	return LoadPrivateKeyFromPEM(data)
}

// LoadPrivateKeyFromPEM loads an ECDSA private key from PEM bytes.
func LoadPrivateKeyFromPEM(data []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, newPrivateKeyError(PrivateKeyInvalidFormat, errors.New("invalid PEM data"))
	}

	// Try PKCS8 first.
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err == nil {
		ecdsaKey, ok := key.(*ecdsa.PrivateKey)
		if !ok {
			return nil, newPrivateKeyError(PrivateKeyUnsupportedAlgorithm, errors.New("private key is not ECDSA"))
		}
		if ecdsaKey.Curve != elliptic.P256() {
			return nil, newPrivateKeyError(PrivateKeyUnsupportedAlgorithm, errors.New("private key must use the P-256 curve"))
		}
		return ecdsaKey, nil
	}

	// Try SEC1 EC private key as fallback.
	ecdsaKey, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		if _, rsaErr := x509.ParsePKCS1PrivateKey(block.Bytes); rsaErr == nil {
			return nil, newPrivateKeyError(PrivateKeyUnsupportedAlgorithm, errors.New("private key is not ECDSA"))
		}
		return nil, newPrivateKeyError(PrivateKeyInvalidFormat, fmt.Errorf("invalid private key format: %w", err))
	}
	if ecdsaKey.Curve != elliptic.P256() {
		return nil, newPrivateKeyError(PrivateKeyUnsupportedAlgorithm, errors.New("private key must use the P-256 curve"))
	}

	return ecdsaKey, nil
}

func loadPrivateKeyPEMForStorage(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return "", err
	}
	data, readErr := io.ReadAll(file)
	closeErr := file.Close()
	if readErr != nil {
		return "", readErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	return string(data), nil
}
