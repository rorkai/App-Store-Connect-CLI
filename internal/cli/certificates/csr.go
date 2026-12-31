package certificates

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type csrGenerateSubject struct {
	CommonName         string `json:"commonName"`
	Email              string `json:"email,omitempty"`
	Organization       string `json:"organization,omitempty"`
	OrganizationalUnit string `json:"organizationalUnit,omitempty"`
	Country            string `json:"country,omitempty"`
}

type csrGenerateResult struct {
	KeyOut  string             `json:"keyOut"`
	CSROut  string             `json:"csrOut"`
	KeyType string             `json:"keyType"`
	KeySize int                `json:"keySize"`
	Subject csrGenerateSubject `json:"subject"`
}

type csrGenerateOptions struct {
	KeyOut             string
	CSROut             string
	CommonName         string
	Email              string
	Organization       string
	OrganizationalUnit string
	Country            string
	KeyType            string
	KeySize            int
	Force              bool
	// BeforeKey runs after every check and before the private key exists.
	BeforeKey func() error
}

// CertificatesCSRCommand returns the certificates csr command group.
func newCertificatesCSRCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "csr",
		ShortUsage: "asc certificates csr <subcommand> [flags]",
		ShortHelp:  "Generate certificate signing requests (CSR).",
		LongHelp: `Generate certificate signing requests (CSR).

Examples:
  asc certificates csr generate --key-out "./signing/cert.key" --csr-out "./signing/cert.csr"
  asc certificates csr generate --common-name "ASC Signing" --key-out "./signing/cert.key" --csr-out "./signing/cert.csr"`,
	},
		newCertificatesCSRGenerateCommand(d),
	)
}

// CertificatesCSRGenerateCommand returns the certificates csr generate subcommand.
func newCertificatesCSRGenerateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("generate", flag.ExitOnError)

	keyOut := fs.String("key-out", "", "Private key output path (PEM)")
	csrOut := fs.String("csr-out", "", "CSR output path (PEM)")
	commonName := fs.String("common-name", "asc", "Subject Common Name (CN)")
	email := fs.String("email", "", "Subject email address")
	organization := fs.String("organization", "", "Subject organization (O)")
	orgUnit := fs.String("organizational-unit", "", "Subject organizational unit (OU)")
	country := fs.String("country", "", "Subject country (C)")
	keyType := fs.String("key-type", "rsa", "Key type: rsa")
	keySize := fs.Int("key-size", 2048, "RSA key size in bits (e.g., 2048)")
	force := fs.Bool("force", false, "Overwrite existing output files")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "generate",
		ShortUsage: "asc certificates csr generate --key-out \"./signing/cert.key\" --csr-out \"./signing/cert.csr\"",
		ShortHelp:  "Generate a private key and CSR.",
		LongHelp: `Generate a private key and certificate signing request (CSR).

This command is non-interactive and does not print key material to stdout/stderr.

Examples:
  asc certificates csr generate --key-out "./signing/cert.key" --csr-out "./signing/cert.csr"
  asc certificates csr generate --common-name "ASC Signing" --key-out "./signing/cert.key" --csr-out "./signing/cert.csr"
  asc certificates csr generate --key-out "./signing/cert.key" --csr-out "./signing/cert.csr" --force`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			keyOutValue := strings.TrimSpace(*keyOut)
			if keyOutValue == "" {
				return d.RequiredFlag("--key-out")
			}
			csrOutValue := strings.TrimSpace(*csrOut)
			if csrOutValue == "" {
				return d.RequiredFlag("--csr-out")
			}
			if err := validateCSRPairOutputPaths(d, keyOutValue, csrOutValue); err != nil {
				return err
			}

			result, _, err := generateCSRFiles(ctx, d, csrGenerateOptions{
				KeyOut:             keyOutValue,
				CSROut:             csrOutValue,
				CommonName:         *commonName,
				Email:              *email,
				Organization:       *organization,
				OrganizationalUnit: *orgUnit,
				Country:            *country,
				KeyType:            *keyType,
				KeySize:            *keySize,
				Force:              *force,
			})
			if err != nil {
				return fmt.Errorf("certificates csr generate: %w", err)
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderCSRGenerateResult(d.IO.Out, result, false) },
				func() error { return renderCSRGenerateResult(d.IO.Out, result, true) },
			)
		},
	}
}

func generateCSRFiles(ctx context.Context, d *shared.Deps, opts csrGenerateOptions) (*csrGenerateResult, []byte, error) {
	keyOutValue := strings.TrimSpace(opts.KeyOut)
	if keyOutValue == "" {
		return nil, nil, &shared.MissingFlagError{Flag: "--key-out"}
	}
	csrOutValue := strings.TrimSpace(opts.CSROut)
	if csrOutValue == "" {
		return nil, nil, &shared.MissingFlagError{Flag: "--csr-out"}
	}
	if err := validateCSRPairOutputPaths(d, keyOutValue, csrOutValue); err != nil {
		return nil, nil, err
	}

	normalizedKeyType := strings.ToLower(strings.TrimSpace(opts.KeyType))
	if normalizedKeyType == "" {
		normalizedKeyType = "rsa"
	}
	if normalizedKeyType != "rsa" {
		return nil, nil, d.InvalidUsageError("--key-type must be one of: rsa")
	}
	if opts.KeySize < 2048 {
		return nil, nil, d.InvalidUsageError("--key-size must be at least 2048")
	}

	subject := csrGenerateSubject{
		CommonName:         strings.TrimSpace(opts.CommonName),
		Email:              strings.TrimSpace(opts.Email),
		Organization:       strings.TrimSpace(opts.Organization),
		OrganizationalUnit: strings.TrimSpace(opts.OrganizationalUnit),
		Country:            strings.TrimSpace(opts.Country),
	}
	if subject.CommonName == "" {
		subject.CommonName = "asc"
	}

	// Preflight both outputs before generating or replacing either file. This is
	// not a cross-file transaction, but it catches deterministic path failures.
	for _, output := range []struct {
		flag string
		path string
	}{
		{flag: "--key-out", path: keyOutValue},
		{flag: "--csr-out", path: csrOutValue},
	} {
		if err := preflightCSRFileWrite(d, output.path, opts.Force); err != nil {
			return nil, nil, fmt.Errorf("write %s: %w", output.flag, err)
		}
	}

	keyPath, csrPath := d.OSPath(keyOutValue), d.OSPath(csrOutValue)
	if !opts.Force {
		// Creating a new file resolves ".." before symbolic links; replacing
		// one leaves that to the filesystem.
		keyPath, csrPath = filepath.Clean(keyPath), filepath.Clean(csrPath)
	}
	alias, err := shared.OutputPathsAlias(keyPath, csrPath)
	if err != nil {
		return nil, nil, fmt.Errorf("write --key-out: %w", err)
	}
	if alias {
		return nil, nil, d.InvalidUsageError("--key-out and --csr-out must be different paths")
	}

	if opts.BeforeKey != nil {
		if err := opts.BeforeKey(); err != nil {
			return nil, nil, err
		}
	}

	// Generating a large key takes a while, and it cannot be interrupted, so
	// this also runs again before the files are written.
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	privateKey, err := rsa.GenerateKey(rand.Reader, opts.KeySize)
	if err != nil {
		return nil, nil, fmt.Errorf("generate key: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if keyPEM == nil {
		return nil, nil, fmt.Errorf("encode key PEM failed")
	}

	req := &x509.CertificateRequest{
		SignatureAlgorithm: x509.SHA256WithRSA,
		Subject: pkix.Name{
			CommonName: subject.CommonName,
		},
	}
	if subject.Organization != "" {
		req.Subject.Organization = []string{subject.Organization}
	}
	if subject.OrganizationalUnit != "" {
		req.Subject.OrganizationalUnit = []string{subject.OrganizationalUnit}
	}
	if subject.Country != "" {
		req.Subject.Country = []string{subject.Country}
	}
	if subject.Email != "" {
		req.EmailAddresses = []string{subject.Email}
	}

	csrDER, err := x509.CreateCertificateRequest(rand.Reader, req, privateKey)
	if err != nil {
		return nil, nil, fmt.Errorf("create csr: %w", err)
	}
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	if csrPEM == nil {
		return nil, nil, fmt.Errorf("encode csr PEM failed")
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	// Write key first: if anything fails, do not leave a CSR without its key.
	if err := writeFileBytesNoSymlink(d, keyOutValue, keyPEM, 0o600, opts.Force, removeInheritedKeyACL); err != nil {
		return nil, nil, fmt.Errorf("write --key-out: %w", err)
	}
	if err := writeFileBytesNoSymlink(d, csrOutValue, csrPEM, 0o644, opts.Force, nil); err != nil {
		return nil, nil, fmt.Errorf("write --csr-out: %w", err)
	}

	result := &csrGenerateResult{
		KeyOut:  keyOutValue,
		CSROut:  csrOutValue,
		KeyType: normalizedKeyType,
		KeySize: opts.KeySize,
		Subject: subject,
	}
	return result, csrPEM, nil
}

func renderCSRGenerateResult(w io.Writer, result *csrGenerateResult, markdown bool) error {
	if result == nil {
		return fmt.Errorf("result is nil")
	}

	render := asc.RenderTableTo
	if markdown {
		render = asc.MarkdownTables()
	}

	render(w,
		[]string{"Key Out", "CSR Out", "Key Type", "Key Size"},
		[][]string{{
			result.KeyOut,
			result.CSROut,
			result.KeyType,
			fmt.Sprintf("%d", result.KeySize),
		}},
	)
	render(w,
		[]string{"Common Name", "Email", "Organization", "Org Unit", "Country"},
		[][]string{{
			result.Subject.CommonName,
			result.Subject.Email,
			result.Subject.Organization,
			result.Subject.OrganizationalUnit,
			result.Subject.Country,
		}},
	)
	return nil
}

func validateCSRPairOutputPaths(d *shared.Deps, keyOut string, csrOut string) error {
	keyPath, err := d.Abs(keyOut)
	if err != nil {
		return fmt.Errorf("resolve --key-out: %w", err)
	}
	csrPath, err := d.Abs(csrOut)
	if err != nil {
		return fmt.Errorf("resolve --csr-out: %w", err)
	}
	if keyPath == csrPath {
		return d.InvalidUsageError("--key-out and --csr-out must be different paths")
	}
	if csrLexicalPathContains(keyPath, csrPath) || csrLexicalPathContains(csrPath, keyPath) {
		return d.InvalidUsageError("--key-out and --csr-out must not be nested paths")
	}
	return nil
}

func csrLexicalPathContains(parent string, child string) bool {
	if !os.IsPathSeparator(parent[len(parent)-1]) {
		parent += string(filepath.Separator)
	}
	return strings.HasPrefix(child, parent)
}

func preflightCSRFileWrite(d *shared.Deps, path string, force bool) error {
	trimmed, err := validateCSRFileOutputPath(path)
	if err != nil {
		return err
	}
	if err := preflightCSRParentDirectory(d.OSPath(trimmed)); err != nil {
		return err
	}

	info, err := os.Lstat(d.OSPath(trimmed))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !force {
		return fmt.Errorf("output file already exists: %w", os.ErrExist)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink %q", trimmed)
	}
	if info.IsDir() {
		return fmt.Errorf("output path %q is a directory", trimmed)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("output path %q is not a regular file", trimmed)
	}
	return nil
}

func preflightCSRParentDirectory(path string) error {
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if errors.Is(err, os.ErrNotExist) {
			if next := filepath.Dir(parent); next != parent {
				continue
			}
			return err
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			info, err = os.Stat(parent)
			if err != nil {
				return err
			}
		}
		if !info.IsDir() {
			return fmt.Errorf("%q is not a directory", parent)
		}
		return nil
	}
}

func validateCSRFileOutputPath(path string) (string, error) {
	return validateCSRFileOutputPathWithSeparator(path, os.IsPathSeparator)
}

func validateCSRFileOutputPathWithSeparator(path string, isPathSeparator func(uint8) bool) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("output path is %w", inputerror.ErrRequired)
	}
	if isPathSeparator(trimmed[len(trimmed)-1]) {
		return "", fmt.Errorf("output path must be a file")
	}
	return trimmed, nil
}

func writeFileBytesNoSymlink(d *shared.Deps, path string, data []byte, perm os.FileMode, force bool, protect func(*os.File) error) error {
	trimmed, err := validateCSRFileOutputPath(path)
	if err != nil {
		return err
	}

	_, err = shared.SafeWriteFileNoSymlinkWithPreparation(
		d.OSPath(trimmed),
		perm,
		force,
		".asc-csr-*",
		".asc-csr-backup-*",
		protect,
		func(f *os.File) (int64, error) {
			n, err := f.Write(data)
			return int64(n), err
		},
	)
	return err
}
