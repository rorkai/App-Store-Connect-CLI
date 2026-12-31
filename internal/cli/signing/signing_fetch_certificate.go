package signing

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

type createdSigningIdentity struct {
	CertificateID        string
	CertificateSHA256    string
	PrivateKeyPath       string
	CSRPath              string
	P12Path              string
	CertificatePath      string
	CertificateAttempted bool
}

type signingCertificateCreateRequest struct {
	CertificateType string
	Outputs         *signingCertificateOutputs
	KeyPath         string
	CSRPath         string
	P12Path         string
	P12Encoding     shared.PKCS12Encoding
	Password        []byte
	Force           bool
}

func createMissingSigningCertificate(ctx context.Context, client *asc.Client, request signingCertificateCreateRequest) (asc.Resource[asc.CertificateAttributes], createdSigningIdentity, error) {
	certificateType := strings.TrimSpace(request.CertificateType)
	if certificateType == "" {
		return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, fmt.Errorf("certificate type is %w", inputerror.ErrRequired)
	}
	for _, path := range []string{request.KeyPath, request.CSRPath, request.P12Path} {
		if strings.TrimSpace(path) == "" {
			return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, fmt.Errorf("certificate output path is %w", inputerror.ErrRequired)
		}
	}
	if len(request.Password) == 0 {
		return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, fmt.Errorf("identity password is empty")
	}
	outputPaths := []string{request.KeyPath, request.CSRPath, request.P12Path}
	outputs := request.Outputs
	ownedOutputs := false
	if outputs == nil {
		outputs = &signingCertificateOutputs{}
		ownedOutputs = true
	}
	if ownedOutputs {
		defer outputs.Close()
	}
	if err := outputs.Prepare(outputPaths, request.Force); err != nil {
		return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, err
	}

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, fmt.Errorf("generate private key: %w", err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:            pkix.Name{CommonName: "asc"},
		SignatureAlgorithm: x509.SHA256WithRSA,
	}, privateKey)
	if err != nil {
		return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, fmt.Errorf("generate certificate request: %w", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, fmt.Errorf("marshal private key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	if err := outputs.Write(0, keyPEM); err != nil {
		return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, fmt.Errorf("write private key: %w", err)
	}
	if err := outputs.Write(1, csrPEM); err != nil {
		return asc.Resource[asc.CertificateAttributes]{}, createdSigningIdentity{}, fmt.Errorf("write certificate request: %w", err)
	}

	identity := createdSigningIdentity{
		PrivateKeyPath:       request.KeyPath,
		CSRPath:              request.CSRPath,
		CertificateAttempted: true,
	}
	created, err := client.CreateCertificate(ctx, base64.StdEncoding.EncodeToString(csrDER), certificateType)
	if err != nil {
		return asc.Resource[asc.CertificateAttributes]{}, identity, fmt.Errorf("create certificate: %w", err)
	}
	identity.CertificateID = created.Data.ID
	certDER, err := decodeBase64Content("certificate", created.Data.Attributes.CertificateContent)
	if err != nil {
		return created.Data, identity, err
	}
	certificate, err := x509.ParseCertificate(certDER)
	if err != nil {
		return created.Data, identity, fmt.Errorf("parse created certificate: %w", err)
	}
	if err := signingCertificateMatchesKey(certificate, privateKey); err != nil {
		return created.Data, identity, err
	}
	p12, err := shared.EncodePKCS12Identity(request.P12Encoding, privateKey, certificate, string(request.Password))
	if err != nil {
		return created.Data, identity, fmt.Errorf("encode p12: %w", err)
	}
	if err := outputs.Write(2, p12); err != nil {
		return created.Data, identity, fmt.Errorf("write p12: %w", err)
	}
	sum := sha256.Sum256(certDER)
	identity.CertificateSHA256 = hex.EncodeToString(sum[:])
	identity.P12Path = request.P12Path
	if created.Data.Attributes.ExpirationDate == "" {
		created.Data.Attributes.ExpirationDate = certificate.NotAfter.UTC().Format(time.RFC3339)
	}
	return created.Data, identity, nil
}

// signingSyncCertificateDir is the owner-only folder that holds a new
// certificate's private key until signing sync push publishes the encrypted
// identity.
type signingSyncCertificateDir struct {
	path string
	kept bool
}

// keep handles a push that failed with err. The folder may hold the only
// private key of a certificate App Store Connect issued, or may have issued, so
// it survives cleanup, and the returned error and result say where it is and
// how to finish the push.
func (dir *signingSyncCertificateDir) keep(err error, created createdSigningIdentity, result *asc.SigningSyncResult) error {
	if !created.CertificateAttempted || (created.CertificateID == "" && certificateCreateRefused(err)) {
		return err
	}
	dir.kept = true
	result.PrivateKeyPath = created.PrivateKeyPath
	result.P12Path = created.P12Path

	issued := "App Store Connect may have issued a certificate"
	certificateID := "CERTIFICATE_ID"
	if created.CertificateID != "" {
		certificateID = shared.ShellQuotePathOr(created.CertificateID, certificateID, runtime.GOOS)
		issued = "App Store Connect issued certificate " + created.CertificateID
	}
	const p12Placeholder, keyPlaceholder = "P12_PATH", "KEY_PATH"
	path := shared.ShellQuotePathOr(created.P12Path, p12Placeholder, runtime.GOOS)
	finish := fmt.Sprintf("rerun the same `asc signing sync push` command with `--identity %s` in place of --create-missing-certificate", path)
	if created.P12Path == "" {
		path = shared.ShellQuotePathOr(created.PrivateKeyPath, keyPlaceholder, runtime.GOOS)
		finish = fmt.Sprintf("find the certificate with `asc certificates list` and, if it is there, get the SHA-256 of its decoded certificateContent, for example with `asc certificates view --id %s --output json | jq -r .data.attributes.certificateContent | openssl base64 -d -A | shasum -a 256`, and rerun the same `asc signing sync push` command with `--private-key %s --identity-sha256 CERTIFICATE_SHA256` in place of --create-missing-certificate and --identity-password-file", certificateID, path)
	}
	switch path {
	case p12Placeholder:
		finish += ", where P12_PATH is " + filepath.Base(created.P12Path) + " in that folder"
	case keyPlaceholder:
		finish += ", where KEY_PATH is " + filepath.Base(created.PrivateKeyPath) + " in that folder"
	}
	err = fmt.Errorf("%w; %s, and its only private key was kept in %s; that folder is temporary, so finish now or copy the key somewhere safe first; to finish, %s; then delete that folder, because it holds an unencrypted private key", err, issued, dir.path, finish)
	return shared.WithJSONRecoveryHint(err, "A new certificate's only private key was kept, unencrypted, at the receipt's privateKeyPath. That folder is temporary, so finish now or copy the key somewhere safe first. To finish, rerun signing sync push with --identity set to the receipt's p12Path in place of --create-missing-certificate, or, without a p12Path, with --private-key and --identity-sha256, the SHA-256 of the certificateContent from asc certificates view after base64 decoding, and without --identity-password-file. Then delete the folder.")
}

func (dir *signingSyncCertificateDir) cleanup() {
	if !dir.kept {
		_ = os.RemoveAll(dir.path)
	}
}

// certificateCreateRefused reports whether a failed certificate request
// certainly issued nothing: it was not sent, or App Store Connect refused it.
func certificateCreateRefused(err error) bool {
	if errors.Is(err, readonly.ErrRefused) || errfmt.IsNetworkAccessBlocked(err) {
		return true
	}
	if opErr, ok := errors.AsType[*net.OpError](err); ok && opErr.Op == "dial" {
		return true
	}
	var response interface{ HTTPStatusCode() int }
	if !errors.As(err, &response) {
		return false
	}
	status := response.HTTPStatusCode()
	return status >= http.StatusBadRequest && status < http.StatusInternalServerError && status != http.StatusRequestTimeout
}

func signingCertificateMatchesKey(certificate *x509.Certificate, privateKey *rsa.PrivateKey) error {
	publicDER, err := x509.MarshalPKIXPublicKey(certificate.PublicKey)
	if err != nil {
		return fmt.Errorf("read created certificate public key: %w", err)
	}
	privateDER, err := x509.MarshalPKIXPublicKey(privateKey.Public())
	if err != nil {
		return fmt.Errorf("read generated public key: %w", err)
	}
	if string(publicDER) != string(privateDER) {
		return fmt.Errorf("created certificate does not match the generated private key")
	}
	return nil
}

func writeSigningProfilesMetadata(path string, metadata signingProfilesMetadata) error {
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeBinaryFile(path, data)
}

type signingProfilesMetadata struct {
	CertificateID     string `json:"certificateId,omitempty"`
	CertificateSHA256 string `json:"certificateSha256,omitempty"`
	P12Path           string `json:"p12Path,omitempty"`
	PrivateKeyPath    string `json:"privateKeyPath,omitempty"`
	ProfilePath       string `json:"profilePath,omitempty"`
}

type signingCertificateOutput struct {
	original  string
	canonical string
	rooted    string
	root      *rootfs.Root
}

// signingCertificateOutputs retains descriptor-backed roots from the final
// preflight before certificate creation through the key, CSR, and PKCS#12
// publications. Explicit output paths may have different operator-selected
// parents, so each distinct parent is anchored independently.
type signingCertificateOutputs struct {
	BasePath string
	// BaseSelected is true when the operator named BasePath. A default one
	// comes from the checkout, so it must not be a symlink.
	BaseSelected bool
	prepared     bool
	replace      bool
	paths        []signingCertificateOutput
	roots        []*rootfs.Root
}

func (outputs *signingCertificateOutputs) Prepare(paths []string, replace bool) error {
	if outputs == nil {
		return fmt.Errorf("certificate outputs are %w", inputerror.ErrRequired)
	}
	if outputs.prepared {
		if outputs.replace != replace || len(outputs.paths) != len(paths) {
			return fmt.Errorf("certificate output plan changed after preflight")
		}
		for index, path := range paths {
			if outputs.paths[index].original != path {
				return fmt.Errorf("certificate output plan changed after preflight")
			}
		}
		return outputs.preflight()
	}

	basePath := strings.TrimSpace(outputs.BasePath)
	if basePath != "" {
		var err error
		basePath, err = filepath.Abs(basePath)
		if err != nil {
			return fmt.Errorf("resolve certificate output root %s: %w", outputs.BasePath, err)
		}
		// The profile and certificate go here even when every path is elsewhere.
		if !outputs.BaseSelected {
			info, err := os.Lstat(basePath)
			if err == nil && info.Mode()&os.ModeSymlink != 0 {
				err = rootfs.ErrSymlink
			}
			if err != nil {
				return fmt.Errorf("inspect output parent %s: %w", outputs.BasePath, err)
			}
		}
	}
	rootByParent := make(map[string]*rootfs.Root, len(paths))
	prepared := make([]signingCertificateOutput, 0, len(paths))
	closeOnError := func() {
		for _, root := range rootByParent {
			_ = root.Close()
		}
	}
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			closeOnError()
			return fmt.Errorf("certificate output path is %w", inputerror.ErrRequired)
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			closeOnError()
			return fmt.Errorf("resolve output path %s: %w", path, err)
		}
		parent := filepath.Dir(absolute)
		physicalParent, err := filepath.EvalSymlinks(parent)
		if err != nil {
			closeOnError()
			return fmt.Errorf("inspect output parent %s: %w", parent, err)
		}
		canonical := filepath.Join(physicalParent, filepath.Base(absolute))
		for _, previous := range prepared {
			if previous.canonical == canonical {
				closeOnError()
				return fmt.Errorf("output paths must be distinct: %s aliases %s", path, previous.original)
			}
		}

		anchor := parent
		if basePath != "" && pathWithinDirectory(basePath, absolute) {
			anchor = basePath
		} else {
			parentInfo, err := os.Lstat(parent)
			if err != nil {
				closeOnError()
				return fmt.Errorf("inspect output parent %s: %w", parent, err)
			}
			if parentInfo.Mode()&os.ModeSymlink != 0 {
				closeOnError()
				return fmt.Errorf("inspect output parent %s: %w", parent, rootfs.ErrSymlink)
			}
		}
		root := rootByParent[anchor]
		if root == nil {
			selected, err := rootfs.New(anchor)
			if err != nil {
				closeOnError()
				return fmt.Errorf("anchor output parent %s: %w", anchor, err)
			}
			root = &selected
			rootByParent[anchor] = root
			if anchor == basePath && !outputs.BaseSelected {
				if err := checkDefaultOutputDirectory(selected, basePath); err != nil {
					closeOnError()
					return fmt.Errorf("inspect output parent %s: %w", outputs.BasePath, err)
				}
			}
		}
		rooted, err := root.Resolve(absolute)
		if err != nil {
			closeOnError()
			return fmt.Errorf("resolve output path %s: %w", path, err)
		}
		private := root.WithPrivateNewFiles()
		prepared = append(prepared, signingCertificateOutput{
			original:  path,
			canonical: canonical,
			rooted:    rooted,
			root:      &private,
		})
	}
	outputs.prepared = true
	outputs.replace = replace
	outputs.paths = prepared
	for _, root := range rootByParent {
		outputs.roots = append(outputs.roots, root)
	}
	err := outputs.preflight()
	if err == nil {
		err = outputs.checkAliases()
	}
	if err != nil {
		_ = outputs.Close()
		return err
	}
	return nil
}

// checkDefaultOutputDirectory requires the opened root to be the directory at
// path itself, not one that a symlink there led to.
func checkDefaultOutputDirectory(root rootfs.Root, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	opened, err := root.OpenRoot()
	if err != nil {
		return err
	}
	defer opened.Close()
	identity, err := opened.Stat(".")
	if err != nil {
		return err
	}
	if !os.SameFile(info, identity) {
		return rootfs.ErrSymlink
	}
	return nil
}

// checkAliases finds paths that only the filesystem knows to be one file. It
// writes next to the outputs, so preflight must accept their folders first.
func (outputs *signingCertificateOutputs) checkAliases() error {
	for index, output := range outputs.paths {
		for _, previous := range outputs.paths[:index] {
			alias, err := shared.OutputPathsAlias(previous.canonical, output.canonical)
			if err != nil {
				return fmt.Errorf("compare output paths %s and %s: %w", previous.original, output.original, err)
			}
			if alias {
				return fmt.Errorf("output paths must be distinct: %s aliases %s", output.original, previous.original)
			}
		}
	}
	return nil
}

func pathWithinDirectory(directory, path string) bool {
	relative, err := filepath.Rel(directory, path)
	if err != nil {
		return false
	}
	return relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (outputs *signingCertificateOutputs) preflight() error {
	for _, output := range outputs.paths {
		if err := output.root.CheckDirectoryWritable(filepath.Dir(output.rooted), 0o600); err != nil {
			return fmt.Errorf("inspect output parent %s: %w", filepath.Dir(output.rooted), err)
		}
		var err error
		if outputs.replace {
			err = output.root.CheckWriteFile(output.rooted)
		} else {
			err = output.root.CheckCreateNewFile(output.rooted)
		}
		if err != nil {
			if !outputs.replace && errors.Is(err, os.ErrExist) {
				return fmt.Errorf("output file already exists: %s: %w", output.original, err)
			}
			return fmt.Errorf("preflight output path %s: %w", output.original, err)
		}
	}
	return nil
}

func (outputs *signingCertificateOutputs) CheckDistinct(path string) error {
	if outputs == nil || !outputs.prepared {
		return fmt.Errorf("certificate outputs were not prepared")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve output path %s: %w", path, err)
	}
	physicalParent, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return fmt.Errorf("inspect output parent %s: %w", filepath.Dir(absolute), err)
	}
	canonical := filepath.Join(physicalParent, filepath.Base(absolute))
	for _, output := range outputs.paths {
		if canonical == output.canonical {
			return fmt.Errorf("output paths must be distinct: %s aliases %s", path, output.original)
		}
	}
	return nil
}

func (outputs *signingCertificateOutputs) Write(index int, data []byte) error {
	if outputs == nil || !outputs.prepared || index < 0 || index >= len(outputs.paths) {
		return fmt.Errorf("certificate output plan is unavailable")
	}
	output := outputs.paths[index]
	if outputs.replace {
		return output.root.WriteFile(output.rooted, data, 0o600)
	}
	return output.root.CreateNewFile(output.rooted, data, 0o600)
}

func (outputs *signingCertificateOutputs) Close() error {
	if outputs == nil {
		return nil
	}
	var closeErr error
	for _, root := range outputs.roots {
		closeErr = errors.Join(closeErr, root.Close())
	}
	outputs.prepared = false
	outputs.paths = nil
	outputs.roots = nil
	return closeErr
}

func primarySigningCertificateType(profileType, explicit string) (string, error) {
	if strings.HasPrefix(strings.TrimSpace(explicit), ",") {
		return "", fmt.Errorf("certificate type is %w", inputerror.ErrRequired)
	}
	types, err := resolveSigningCertificateTypes(profileType, explicit)
	if err != nil {
		return "", err
	}
	primary, _, _ := strings.Cut(types, ",")
	return primary, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func applyCreatedIdentity(result *asc.SigningFetchResult, identity createdSigningIdentity, created bool) {
	if result == nil {
		return
	}
	if identity.CertificateID != "" {
		seen := false
		for _, certificateID := range result.CertificateIDs {
			if certificateID == identity.CertificateID {
				seen = true
				break
			}
		}
		if !seen {
			result.CertificateIDs = append(result.CertificateIDs, identity.CertificateID)
		}
	}
	result.PrivateKeyPath = identity.PrivateKeyPath
	result.CSRPath = identity.CSRPath
	result.P12Path = identity.P12Path
	if !created {
		return
	}
	value := true
	result.CertificateCreated = &value
	result.CertificateSHA256 = identity.CertificateSHA256
	if identity.CertificatePath != "" {
		result.CertificateFiles = append(result.CertificateFiles, identity.CertificatePath)
	}
}

func applyCreatedIdentityToSyncResult(result *asc.SigningSyncResult, identity createdSigningIdentity, created bool) {
	if result == nil {
		return
	}
	if identity.CertificateID != "" {
		seen := false
		for _, certificateID := range result.CertificateIDs {
			if certificateID == identity.CertificateID {
				seen = true
				break
			}
		}
		if !seen {
			result.CertificateIDs = append(result.CertificateIDs, identity.CertificateID)
		}
	}
	if identity.CertificateAttempted {
		result.CertificateCreationState = "unknown"
	}
	if created {
		result.CertificateCreationState = "created"
	}
}

func noSigningCertificates(err error) bool {
	return err != nil && strings.Contains(err.Error(), "no certificates found for type")
}
