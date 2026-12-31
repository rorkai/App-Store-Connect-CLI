package certificates

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func certificatesTestDeps(client func() (*asc.Client, error)) *shared.Deps {
	return &shared.Deps{
		Client:  client,
		IO:      &shared.IO{In: strings.NewReader(""), Out: io.Discard, ErrOut: io.Discard},
		Now:     time.Now,
		Timeout: shared.ContextWithTimeout,
		Getwd:   os.Getwd,
	}
}

func TestCertificatesCreateCommand_MissingType(t *testing.T) {
	d := certificatesTestDeps(nil)
	cmd := newCertificatesCreateCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--csr", "./cert.csr"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --certificate-type is missing, got %v", err)
	}
}

func TestCertificatesCreateCommand_MissingCSR(t *testing.T) {
	d := certificatesTestDeps(nil)
	cmd := newCertificatesCreateCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--certificate-type", "IOS_DISTRIBUTION"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --csr is missing, got %v", err)
	}
}

func TestCertificatesCreateCommand_RefusesUnusableCSRFile(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "dist.key")
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	barePath := filepath.Join(dir, "bare.key")
	if err := os.WriteFile(barePath, []byte(base64.RawStdEncoding.EncodeToString(keyDER)), 0o600); err != nil {
		t.Fatal(err)
	}
	textPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(textPath, []byte("not a request"), 0o600); err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, append(keyPEM, "trailing text\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		path string
		code shared.DiagnosticCode
	}{
		{name: "private key", path: keyPath, code: shared.DiagnosticFileInvalidFormat},
		{name: "private key without PEM lines", path: barePath, code: shared.DiagnosticFileInvalidFormat},
		{name: "text", path: textPath, code: shared.DiagnosticFileInvalidFormat},
		{name: "missing file", path: filepath.Join(dir, "missing.csr"), code: shared.DiagnosticFileNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := newCertificatesCreateCommand(certificatesTestDeps(func() (*asc.Client, error) {
				return nil, errors.New("client must not be created")
			}))
			if err := cmd.FlagSet.Parse([]string{"--certificate-type", "IOS_DISTRIBUTION", "--csr", test.path}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Exec(context.Background(), nil)
			if diagnostic, _ := shared.DiagnosticFromError(err); diagnostic.Code != test.code || diagnostic.Parameter != "--csr" {
				t.Fatalf("error = %v, diagnostic = %+v, want %s for --csr", err, diagnostic, test.code)
			}
		})
	}
}

func newTestCSR(t *testing.T, rawSubject []byte) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{RawSubject: rawSubject}, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func TestEncodeCSRContentAcceptsEveryRequestEncoding(t *testing.T) {
	der := newTestCSR(t, nil)
	content := base64.StdEncoding.EncodeToString(der)
	key := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("key")})
	subject, err := asn1.Marshal(pkix.RDNSequence{{{
		Type:  asn1.ObjectIdentifier{2, 5, 4, 3},
		Value: asn1.RawValue{Tag: asn1.TagPrintableString, Bytes: []byte("my_app@example.com")},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	unusual := newTestCSR(t, subject)
	if _, err := x509.ParseCertificateRequest(unusual); err == nil {
		t.Fatal("the x509 package parses the unusual name")
	}
	for _, test := range []struct {
		name string
		data []byte
		want string
	}{
		{name: "PEM", data: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})},
		{name: "PEM with the older header", data: pem.EncodeToMemory(&pem.Block{Type: "NEW CERTIFICATE REQUEST", Bytes: der})},
		{name: "key before the request", data: append(key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})...)},
		{name: "bare base64", data: []byte(content[:64] + "\n" + content[64:] + "\n")},
		{name: "DER", data: der},
		{name: "name that Go does not parse", data: unusual, want: base64.StdEncoding.EncodeToString(unusual)},
	} {
		t.Run(test.name, func(t *testing.T) {
			want := cmp.Or(test.want, content)
			if got, err := encodeCSRContent(test.data); err != nil || got != want {
				t.Fatalf("encodeCSRContent() = %q, %v, want the request", got, err)
			}
		})
	}
}

func TestCertificatesCreateCommand_CSRAndGenerateCSRAreMutuallyExclusive(t *testing.T) {
	d := certificatesTestDeps(nil)
	cmd := newCertificatesCreateCommand(d)

	if err := cmd.FlagSet.Parse([]string{
		"--certificate-type", "IOS_DISTRIBUTION",
		"--csr", "./cert.csr",
		"--generate-csr",
		"--key-out", "./cert.key",
		"--csr-out", "./generated.csr",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp for mutually exclusive CSR flags, got %v", err)
	}
}

func TestCertificatesCreateCommand_PassTypeCertificateRequiresPassTypeIDBeforeCSRGeneration(t *testing.T) {
	dir := t.TempDir()
	keyOut := filepath.Join(dir, "pass.key")
	csrOut := filepath.Join(dir, "pass.csr")

	d := certificatesTestDeps(func() (*asc.Client, error) {
		t.Fatal("ASC client should not be resolved when --pass-type-id is missing")
		return nil, nil
	})

	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--certificate-type", "PASS_TYPE_ID",
		"--generate-csr",
		"--key-out", keyOut,
		"--csr-out", csrOut,
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --pass-type-id is missing, got %v", err)
	}
	if _, err := os.Stat(keyOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private key should not be generated, stat error: %v", err)
	}
	if _, err := os.Stat(csrOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CSR should not be generated, stat error: %v", err)
	}
}

func TestCertificatesCreateCommand_PassTypeIDRejectsIncompatibleTypeBeforeCSRGeneration(t *testing.T) {
	dir := t.TempDir()
	keyOut := filepath.Join(dir, "distribution.key")
	csrOut := filepath.Join(dir, "distribution.csr")

	d := certificatesTestDeps(func() (*asc.Client, error) {
		t.Fatal("ASC client should not be resolved for an incompatible --pass-type-id")
		return nil, nil
	})

	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--certificate-type", "IOS_DISTRIBUTION",
		"--pass-type-id", "pass-123",
		"--generate-csr",
		"--key-out", keyOut,
		"--csr-out", csrOut,
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp for an incompatible --pass-type-id, got %v", err)
	}
	if _, err := os.Stat(keyOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("private key should not be generated, stat error: %v", err)
	}
	if _, err := os.Stat(csrOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CSR should not be generated, stat error: %v", err)
	}
}

func TestCertificatesCreateCommand_PassTypeIDRelationship(t *testing.T) {
	csrPath := filepath.Join(t.TempDir(), "pass.csr")
	if err := os.WriteFile(csrPath, newTestCSR(t, nil), 0o600); err != nil {
		t.Fatalf("write CSR: %v", err)
	}

	var got asc.CertificateCreateRequest
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.URL.Path != "/v1/certificates" {
			t.Errorf("expected POST /v1/certificates, got %s %s", req.Method, req.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		if err := json.NewDecoder(req.Body).Decode(&got); err != nil {
			t.Errorf("decode request body: %v", err)
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"data":{"type":"certificates","id":"cert-1","attributes":{"name":"Pass Cert","certificateType":"PASS_TYPE_ID"}}}`)
	}))
	t.Cleanup(server.Close)

	transport, ok := server.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatalf("server transport type = %T, want *http.Transport", server.Client().Transport)
	}
	transport = transport.Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	transport.TLSClientConfig.ServerName = "example.com"
	dialer := &net.Dialer{}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, server.Listener.Addr().String())
	}
	client := newCertificatesTestClient(t, transport)

	d := certificatesTestDeps(func() (*asc.Client, error) { return client, nil })

	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--certificate-type", "pass_type_id",
		"--pass-type-id", "  pass-123  ",
		"--csr", csrPath,
		"--output", "json",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); err != nil {
		t.Fatalf("exec error: %v", err)
	}
	if got.Data.Relationships == nil || got.Data.Relationships.PassTypeID == nil {
		t.Fatal("expected passTypeId relationship")
	}
	if got.Data.Relationships.PassTypeID.Data.Type != asc.ResourceTypePassTypeIds {
		t.Fatalf("expected passTypeIds relationship type, got %q", got.Data.Relationships.PassTypeID.Data.Type)
	}
	if got.Data.Relationships.PassTypeID.Data.ID != "pass-123" {
		t.Fatalf("expected trimmed pass type ID, got %q", got.Data.Relationships.PassTypeID.Data.ID)
	}
}

func TestCertificatesCreateCommand_GenerateCSRCreatesFilesAndPostsCSR(t *testing.T) {
	dir := t.TempDir()
	keyOut := filepath.Join(dir, "dist.key")
	csrOut := filepath.Join(dir, "dist.csr")

	var got asc.CertificateCreateRequest
	client := newCertificatesTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/certificates" {
			t.Fatalf("expected /v1/certificates, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"cert-1","attributes":{"name":"Cert","certificateType":"IOS_DISTRIBUTION"}}}`), nil
	}))

	d := certificatesTestDeps(func() (*asc.Client, error) { return client, nil })

	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--certificate-type", "IOS_DISTRIBUTION",
		"--generate-csr",
		"--key-out", keyOut,
		"--csr-out", csrOut,
		"--common-name", "ASC Signing",
		"--output", "json",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); err != nil {
		t.Fatalf("exec error: %v", err)
	}

	if got.Data.Attributes.CertificateType != "IOS_DISTRIBUTION" {
		t.Fatalf("expected certificate type IOS_DISTRIBUTION, got %q", got.Data.Attributes.CertificateType)
	}
	csrPEM, err := os.ReadFile(csrOut)
	if err != nil {
		t.Fatalf("read generated CSR: %v", err)
	}
	csrBlock, _ := pem.Decode(csrPEM)
	if csrBlock == nil {
		t.Fatalf("generated CSR is not PEM")
	}
	if want := base64.StdEncoding.EncodeToString(csrBlock.Bytes); got.Data.Attributes.CSRContent != want {
		t.Fatalf("expected generated CSR content to be posted")
	}
	if _, err := os.Stat(keyOut); err != nil {
		t.Fatalf("expected generated private key: %v", err)
	}

	csr, err := x509.ParseCertificateRequest(csrBlock.Bytes)
	if err != nil {
		t.Fatalf("parse generated CSR: %v", err)
	}
	if err := csr.CheckSignature(); err != nil {
		t.Fatalf("generated CSR signature invalid: %v", err)
	}
	if csr.Subject.CommonName != "ASC Signing" {
		t.Fatalf("expected generated CSR CN ASC Signing, got %q", csr.Subject.CommonName)
	}
}

func TestCertificatesCreateCommand_GenerateCSRPreservesUnicodeSubject(t *testing.T) {
	dir := t.TempDir()
	keyOut := filepath.Join(dir, "unicode.key")
	csrOut := filepath.Join(dir, "unicode.csr")

	var got asc.CertificateCreateRequest
	client := newCertificatesTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"cert-1","attributes":{"name":"Cert","certificateType":"IOS_DISTRIBUTION"}}}`), nil
	}))

	d := certificatesTestDeps(func() (*asc.Client, error) { return client, nil })

	const (
		commonName         = "Jos\u00e9 \u0141ukasz"
		organization       = "M\u00fcnchen Labs"
		organizationalUnit = "Cr\u00e9dentials"
	)

	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--certificate-type", "IOS_DISTRIBUTION",
		"--generate-csr",
		"--key-out", keyOut,
		"--csr-out", csrOut,
		"--common-name", commonName,
		"--organization", organization,
		"--organizational-unit", organizationalUnit,
		"--output", "json",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); err != nil {
		t.Fatalf("exec error: %v", err)
	}

	csrDER, err := base64.StdEncoding.DecodeString(got.Data.Attributes.CSRContent)
	if err != nil {
		t.Fatalf("decode posted CSR content: %v", err)
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		t.Fatalf("parse posted CSR: %v", err)
	}
	if err := csr.CheckSignature(); err != nil {
		t.Fatalf("posted CSR signature invalid: %v", err)
	}
	if csr.Subject.CommonName != commonName {
		t.Fatalf("expected generated CSR CN %q, got %q", commonName, csr.Subject.CommonName)
	}
	if got := firstString(csr.Subject.Organization); got != organization {
		t.Fatalf("expected generated CSR organization %q, got %q", organization, got)
	}
	if got := firstString(csr.Subject.OrganizationalUnit); got != organizationalUnit {
		t.Fatalf("expected generated CSR organizational unit %q, got %q", organizationalUnit, got)
	}
}

func firstString(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func TestCertificatesCreateCommand_GenerateCSRWriteFailures(t *testing.T) {
	tests := []struct {
		name string
		key  func(dir string, parentFile string) string
		csr  func(dir string, parentFile string) string
	}{
		{
			name: "key output parent is file",
			key:  func(dir string, parentFile string) string { return filepath.Join(parentFile, "dist.key") },
			csr:  func(dir string, parentFile string) string { return filepath.Join(dir, "dist.csr") },
		},
		{
			name: "csr output parent is file",
			key:  func(dir string, parentFile string) string { return filepath.Join(dir, "dist.key") },
			csr:  func(dir string, parentFile string) string { return filepath.Join(parentFile, "dist.csr") },
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			parentFile := filepath.Join(dir, "parent")
			if err := os.WriteFile(parentFile, []byte{}, 0o644); err != nil {
				t.Fatalf("write parent file: %v", err)
			}
			keyOut := test.key(dir, parentFile)
			csrOut := test.csr(dir, parentFile)

			client := newCertificatesTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("ASC request should not be sent when CSR artifacts cannot be written")
				return nil, nil
			}))
			d := certificatesTestDeps(func() (*asc.Client, error) { return client, nil })

			cmd := newCertificatesCreateCommand(d)
			if err := cmd.FlagSet.Parse([]string{
				"--certificate-type", "IOS_DISTRIBUTION",
				"--generate-csr",
				"--key-out", keyOut,
				"--csr-out", csrOut,
			}); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			err := cmd.Exec(context.Background(), []string{})
			if err == nil {
				t.Fatalf("expected write failure")
			}
			if !strings.Contains(err.Error(), parentFile) {
				t.Fatalf("expected error to mention parent path %q, got %v", parentFile, err)
			}
			if _, err := os.Stat(keyOut); err == nil {
				t.Fatalf("expected key output to not be created")
			}
			if _, err := os.Stat(csrOut); err == nil {
				t.Fatalf("expected CSR output to not be created")
			}
		})
	}
}

func TestCertificatesCreateCommand_GenerateCSRWithoutCredentialsKeepsExistingKey(t *testing.T) {
	dir := t.TempDir()
	keyOut, csrOut := filepath.Join(dir, "dist.key"), filepath.Join(dir, "dist.csr")
	if err := os.WriteFile(keyOut, []byte("earlier key"), 0o600); err != nil {
		t.Fatal(err)
	}
	noCredentials := errors.New("no credentials")
	d := certificatesTestDeps(func() (*asc.Client, error) { return nil, noCredentials })
	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{"--certificate-type", "IOS_DISTRIBUTION", "--generate-csr", "--key-out", keyOut, "--csr-out", csrOut, "--force"}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Exec(context.Background(), nil); !errors.Is(err, noCredentials) {
		t.Fatalf("error = %v, want the missing credentials", err)
	}
	if key, err := os.ReadFile(keyOut); err != nil || string(key) != "earlier key" {
		t.Fatalf("the earlier key was replaced (read error %v)", err)
	}
	if _, err := os.Stat(csrOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CSR stat error = %v, want no file", err)
	}
}

func TestCertificatesCreateCommand_GenerateCSRReadOnlyWritesNoFiles(t *testing.T) {
	t.Setenv(readonly.EnvVar, "1")
	dir := t.TempDir()
	d := certificatesTestDeps(func() (*asc.Client, error) { return &asc.Client{}, nil })
	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{"--certificate-type", "IOS_DISTRIBUTION", "--generate-csr", "--key-out", filepath.Join(dir, "dist.key"), "--csr-out", filepath.Join(dir, "dist.csr")}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Exec(context.Background(), nil); !errors.Is(err, readonly.ErrRefused) {
		t.Fatalf("error = %v, want the read-only refusal", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("files after the refusal = %v (error %v), want none", entries, err)
	}
}

func TestValidateCSRFileOutputPathRejectsWindowsSeparators(t *testing.T) {
	windowsPathSeparator := func(character uint8) bool {
		return character == '\\' || character == '/'
	}

	for _, path := range []string{"output/", `output\`} {
		if _, err := validateCSRFileOutputPathWithSeparator(path, windowsPathSeparator); err == nil {
			t.Fatalf("validateCSRFileOutputPathWithSeparator(%q) error = nil, want file-path error", path)
		}
	}
}

func TestValidateCSRPairOutputPathsCleansAbsolutePaths(t *testing.T) {
	dir := t.TempDir()
	keyOut := filepath.Join(dir, "output")
	csrOut := filepath.Join(dir, "discard") + string(filepath.Separator) + ".." + string(filepath.Separator) + "output" + string(filepath.Separator) + "request.csr"

	err := validateCSRPairOutputPaths(certificatesTestDeps(nil), keyOut, csrOut)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("validateCSRPairOutputPaths() error = %v, want flag.ErrHelp", err)
	}
	if err.Error() != "--key-out and --csr-out must not be nested paths" {
		t.Fatalf("validateCSRPairOutputPaths() error = %q, want nested-path error", err)
	}
}

func TestCertificatesRevokeCommand_MissingID(t *testing.T) {
	d := certificatesTestDeps(nil)
	cmd := newCertificatesRevokeCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --id is missing, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func newCertificatesTestClient(t *testing.T, transport http.RoundTripper) *asc.Client {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	keyPath := filepath.Join(t.TempDir(), "AuthKey_TEST.p8")
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatalf("WriteFile(keyPath) error: %v", err)
	}

	client, err := asc.NewClientWithHTTPClient("TESTKEY123", "TESTISSUER", keyPath, &http.Client{Transport: transport})
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error: %v", err)
	}
	return client
}

func jsonHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestCertificatesRevokeCommand_MissingConfirm(t *testing.T) {
	d := certificatesTestDeps(nil)
	cmd := newCertificatesRevokeCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--id", "CERT_ID"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --confirm is missing, got %v", err)
	}
}

func TestCertificatesGetCommand_MissingID(t *testing.T) {
	d := certificatesTestDeps(nil)
	cmd := newCertificatesGetCommand(d)

	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --id is missing, got %v", err)
	}
}

func TestCertificatesCreateCommand_PostsCanonicalCertificateType(t *testing.T) {
	dir := t.TempDir()
	keyOut := filepath.Join(dir, "canonical.key")
	csrOut := filepath.Join(dir, "canonical.csr")

	var got asc.CertificateCreateRequest
	client := newCertificatesTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read request body: %v", err)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode request body: %v", err)
		}
		return jsonHTTPResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"cert-1","attributes":{"name":"Cert","certificateType":"IOS_DISTRIBUTION"}}}`), nil
	}))

	d := certificatesTestDeps(func() (*asc.Client, error) { return client, nil })

	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--certificate-type", "ios-distribution",
		"--generate-csr",
		"--key-out", keyOut,
		"--csr-out", csrOut,
		"--common-name", "ASC Signing",
		"--output", "json",
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); err != nil {
		t.Fatalf("exec error: %v", err)
	}

	if got.Data.Attributes.CertificateType != "IOS_DISTRIBUTION" {
		t.Fatalf("expected canonical certificate type IOS_DISTRIBUTION, got %q", got.Data.Attributes.CertificateType)
	}
}

func TestCertificatesCreateCommand_PassTypeRequirementSurvivesNonCanonicalSpelling(t *testing.T) {
	dir := t.TempDir()
	keyOut := filepath.Join(dir, "pass.key")
	csrOut := filepath.Join(dir, "pass.csr")

	d := certificatesTestDeps(nil)
	cmd := newCertificatesCreateCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--certificate-type", "pass-type-id",
		"--generate-csr",
		"--key-out", keyOut,
		"--csr-out", csrOut,
	}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), []string{})
	if err == nil {
		t.Fatal("expected --pass-type-id to be required for a pass type certificate")
	}
	if _, statErr := os.Stat(keyOut); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("private key should not be generated, stat error: %v", statErr)
	}
	if _, statErr := os.Stat(csrOut); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("CSR should not be generated, stat error: %v", statErr)
	}
}

func TestCertificatesCreateCommand_HelpListsEveryCreatableType(t *testing.T) {
	d := certificatesTestDeps(nil)
	cmd := newCertificatesCreateCommand(d)
	usage := cmd.FlagSet.Lookup("certificate-type").Usage
	for _, value := range []string{"APPLE_PAY_MERCHANT_IDENTITY", "MAC_INSTALLER_DISTRIBUTION"} {
		if !strings.Contains(usage, value) {
			t.Fatalf("--certificate-type help should list %q, got %q", value, usage)
		}
	}
	merchantFlag := cmd.FlagSet.Lookup("merchant-id")
	if merchantFlag == nil {
		t.Fatal("expected --merchant-id on certificates create")
	}
	if !strings.Contains(merchantFlag.Usage, "APPLE_PAY") {
		t.Fatalf("--merchant-id help should explain the Apple Pay requirement, got %q", merchantFlag.Usage)
	}
}

func TestMerchantIDCertificatesCreateCommand_OmitsPassTypeFlag(t *testing.T) {
	cmd := NewMerchantIDCertificatesCreateCommand(certificatesTestDeps(nil))
	if cmd.FlagSet.Lookup("pass-type-id") != nil {
		t.Fatal("merchant ID certificate create must not offer --pass-type-id")
	}
	for _, name := range []string{"merchant-id", "certificate-type", "csr", "generate-csr", "key-out", "csr-out"} {
		if cmd.FlagSet.Lookup(name) == nil {
			t.Fatalf("expected --%s on merchant-ids certificates create", name)
		}
	}
}

// canceledLater is a context that is canceled after its first check.
type canceledLater struct {
	context.Context
	checks int
}

func (c *canceledLater) Err() error {
	c.checks++
	if c.checks == 1 {
		return nil
	}
	return context.Canceled
}

func TestCSRGenerateKeepsExistingFilesWhenCanceled(t *testing.T) {
	dir := t.TempDir()
	keyPath, csrPath := filepath.Join(dir, "cert.key"), filepath.Join(dir, "cert.csr")
	for _, path := range []string{keyPath, csrPath} {
		if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before, cancel := context.WithCancel(context.Background())
	cancel()
	for name, ctx := range map[string]context.Context{"before the key": before, "after the key": &canceledLater{Context: context.Background()}} {
		_, _, err := generateCSRFiles(ctx, certificatesTestDeps(nil), csrGenerateOptions{KeyOut: keyPath, CSROut: csrPath, KeySize: 2048, Force: true})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled %s: error = %v, want the cancellation", name, err)
		}
		for _, path := range []string{keyPath, csrPath} {
			if content, err := os.ReadFile(path); err != nil || string(content) != "existing" {
				t.Fatalf("canceled %s: %s = %q (%v), want it unchanged", name, path, content, err)
			}
		}
	}
}
