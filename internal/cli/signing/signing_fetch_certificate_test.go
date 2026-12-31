package signing

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	modernpkcs12 "software.sslmate.com/src/go-pkcs12"
)

func TestSigningFetchCreateMissingCertificateUsage(t *testing.T) {
	for _, test := range []struct {
		name, profileType, want string
		args                    []string
	}{
		{name: "without create missing", profileType: "IOS_APP_STORE", want: "--create-missing-certificate requires --create-missing"},
		{name: "unknown profile type", profileType: "IOS_APP_STORE_TYPO", args: []string{"--create-missing"}, want: "--profile-type must be a supported App Store Connect profile type"},
		{name: "certificate types without a value", profileType: "IOS_APP_STORE", args: []string{"--create-missing", "--certificate-type", ","}, want: "--certificate-type must not be empty"},
		{name: "devices without a value", profileType: "IOS_APP_DEVELOPMENT", args: []string{"--create-missing", "--device", ","}, want: "--device must not be empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			d, _, _ := newSigningTestDeps()
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(append([]string{
				"--bundle-id", "com.example.app",
				"--profile-type", test.profileType,
				"--create-missing-certificate",
				"--identity-password-file", "password",
			}, test.args...)); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Run(context.Background()); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestSigningFetchRejectsEmptyIdentityPasswordBeforeClientCreation(t *testing.T) {
	for _, test := range []struct {
		name     string
		password []byte
	}{
		{name: "empty", password: nil},
		{name: "line feed", password: []byte("\n")},
		{name: "carriage return and line feed", password: []byte("\r\n")},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			clientCreations := 0
			clientFactory := func() (*asc.Client, error) {
				clientCreations++
				return nil, fmt.Errorf("client must not be created")
			}
			passwordPath := filepath.Join(t.TempDir(), "password")
			if err := os.WriteFile(passwordPath, test.password, 0o600); err != nil {
				t.Fatal(err)
			}
			d, _, stderr := newSigningTestDeps()
			d.Client = clientFactory
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse([]string{
				"--bundle-id", "com.example.app",
				"--profile-type", "IOS_APP_STORE",
				"--create-missing",
				"--create-missing-certificate",
				"--identity-password-file", passwordPath,
				"--output", t.TempDir(),
			}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if err == nil || !strings.Contains(err.Error(), "identity password file is empty") {
				t.Fatalf("error = %v, want empty identity password diagnostic", err)
			}
			if got := stderr.String(); got != "Error: identity password file is empty\n" {
				t.Fatalf("deps stderr = %q, want the usage error", got)
			}
			if clientCreations != 0 {
				t.Fatalf("client creations = %d, want 0", clientCreations)
			}
		})
	}
}

func TestSigningSyncPushRejectsEmptyIdentityPasswordBeforeClientCreation(t *testing.T) {
	for _, test := range []struct {
		name     string
		password []byte
	}{
		{name: "empty", password: nil},
		{name: "line feed", password: []byte("\n")},
		{name: "carriage return and line feed", password: []byte("\r\n")},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			clientCreations := 0
			clientFactory := func() (*asc.Client, error) {
				clientCreations++
				return nil, fmt.Errorf("client must not be created")
			}
			secrets := t.TempDir()
			repositoryPassword := filepath.Join(secrets, "repository-password")
			if err := os.WriteFile(repositoryPassword, []byte("repository-password"), 0o600); err != nil {
				t.Fatal(err)
			}
			identityPassword := filepath.Join(secrets, "identity-password")
			if err := os.WriteFile(identityPassword, test.password, 0o600); err != nil {
				t.Fatal(err)
			}
			d, _, _ := newSigningTestDeps()
			d.Client = clientFactory
			cmd := syncPushCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse([]string{
				"--bundle-id", "com.example.app",
				"--profile-type", "IOS_APP_STORE",
				"--repo", filepath.Join(t.TempDir(), "unused.git"),
				"--password-file", repositoryPassword,
				"--create-missing",
				"--create-missing-certificate",
				"--identity-password-file", identityPassword,
			}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if err == nil || !strings.Contains(err.Error(), "identity password file is empty") {
				t.Fatalf("error = %v, want empty identity password diagnostic", err)
			}
			if clientCreations != 0 {
				t.Fatalf("client creations = %d, want 0", clientCreations)
			}
		})
	}
}

func TestSigningFetchCreatesCertificateThenSkipsOnRerun(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	var posted int
	var certificateContent string
	client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/profiles") && strings.Contains(req.URL.Path, "/certificates"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"certificates","id":"cert-1","attributes":{"displayName":"iOS Distribution","expirationDate":"2099-01-01T00:00:00Z","certificateContent":"`+certificateContent+`"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/profiles"):
			if posted == 0 {
				return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
			}
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"profiles","id":"profile-1","attributes":{"name":"App Store","profileType":"IOS_APP_STORE","profileState":"ACTIVE","profileContent":"`+base64.StdEncoding.EncodeToString([]byte("profile"))+`"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIds"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/certificates"):
			if posted == 0 {
				return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
			}
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"certificates","id":"cert-1","attributes":{"displayName":"iOS Distribution","expirationDate":"2099-01-01T00:00:00Z","certificateContent":"`+certificateContent+`"}}]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
			posted++
			body, _ := io.ReadAll(req.Body)
			var payload struct {
				Data struct {
					Attributes struct {
						CSRContent      string `json:"csrContent"`
						CertificateType string `json:"certificateType"`
					} `json:"attributes"`
				} `json:"data"`
			}
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode csr: %v", err)
			}
			if payload.Data.Attributes.CertificateType != "DISTRIBUTION" {
				t.Fatalf("certificate type = %s", payload.Data.Attributes.CertificateType)
			}
			der, err := base64.StdEncoding.DecodeString(payload.Data.Attributes.CSRContent)
			if err != nil {
				t.Fatal(err)
			}
			csr, err := x509.ParseCertificateRequest(der)
			if err != nil {
				t.Fatal(err)
			}
			certificateContent = issuedCertificateContent(t, csr)
			return signingFetchJSONResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"cert-1","attributes":{"displayName":"iOS Distribution","expirationDate":"2099-01-01T00:00:00Z","certificateContent":"`+certificateContent+`"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/profiles":
			return signingFetchJSONResponse(http.StatusCreated, `{"data":{"type":"profiles","id":"profile-1","attributes":{"name":"App Store","profileContent":"`+base64.StdEncoding.EncodeToString([]byte("profile"))+`","profileType":"IOS_APP_STORE"}}}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	output := t.TempDir()
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	firstOutput := filepath.Join(output, "first")
	secondOutput := filepath.Join(output, "second")
	run := func(dir string) (string, error) {
		d, depsStdout, _ := newSigningTestDeps()
		d.Client = func() (*asc.Client, error) { return client, nil }
		cmd := newSigningFetchCommand(d)
		cmd.FlagSet.SetOutput(io.Discard)
		if err := cmd.Parse([]string{
			"--bundle-id", "com.example.app",
			"--profile-type", "IOS_APP_STORE",
			"--create-missing",
			"--create-missing-certificate",
			"--identity-password-file", password,
			"--p12-encoding", "legacy",
			"--output", dir,
			"--format", "json",
		}); err != nil {
			t.Fatal(err)
		}
		runErr := cmd.Run(context.Background())
		stdout := depsStdout.String()
		return stdout, runErr
	}
	stdout, err := run(firstOutput)
	if err != nil {
		t.Fatalf("first run: %v\n%s", err, stdout)
	}
	if strings.Contains(stdout, "PRIVATE KEY") {
		t.Fatal("stdout included the private key")
	}
	var result struct {
		CertificateCreated *bool  `json:"certificateCreated"`
		P12Path            string `json:"p12Path"`
		PrivateKeyPath     string `json:"privateKeyPath"`
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.CertificateCreated == nil || !*result.CertificateCreated || result.P12Path == "" || result.PrivateKeyPath == "" {
		t.Fatalf("result = %#v", result)
	}
	p12, err := os.ReadFile(result.P12Path)
	if err != nil {
		t.Fatalf("read generated p12: %v", err)
	}
	if _, _, err := modernpkcs12.Decode(p12, "secret"); err != nil {
		t.Fatalf("decode generated p12 with normalized password: %v", err)
	}
	if _, _, err := modernpkcs12.Decode(p12, "secret\n"); err == nil {
		t.Fatal("generated p12 retained the password file newline")
	}
	legacyBagOID, err := asn1.Marshal(asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 3})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(p12, legacyBagOID) {
		t.Fatal("--p12-encoding legacy did not write a legacy-encoded p12")
	}
	if posted != 1 {
		t.Fatalf("posted %d certificates", posted)
	}
	stdout, err = run(secondOutput)
	if err != nil {
		t.Fatalf("rerun: %v\n%s", err, stdout)
	}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.CertificateCreated == nil || *result.CertificateCreated {
		t.Fatalf("rerun certificateCreated = %#v", result.CertificateCreated)
	}
	if posted != 1 {
		t.Fatal("rerun posted another certificate")
	}
}

func TestSigningFetchMinimumValidityDaysReplacesExpiringCertificate(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	const expiringCertificate = `{"type":"certificates","id":"cert-old","attributes":{"certificateType":"DISTRIBUTION","activated":true,"expirationDate":"2026-01-06T00:00:00Z","certificateContent":"Y2VydA=="}}`
	for _, test := range []struct {
		name            string
		args            []string
		wantProfileID   string
		wantCertificate string
		wantPosts       int
		newExpiration   string
		wantWarning     string
	}{
		{name: "default keeps the expiring certificate", wantProfileID: "profile-old", wantCertificate: "cert-old"},
		{name: "thirty days replaces it", args: []string{"--minimum-validity-days", "30"}, wantProfileID: "profile-new", wantCertificate: "cert-new", wantPosts: 2, newExpiration: `"expirationDate":"2027-01-01T00:00:00Z",`},
		{name: "new certificate without an expiration date is judged by its content", args: []string{"--minimum-validity-days", "30"}, wantProfileID: "profile-new", wantCertificate: "cert-new", wantPosts: 2},
		{name: "new certificate inside the window is still used with a warning", args: []string{"--minimum-validity-days", "400"}, wantProfileID: "profile-new", wantCertificate: "cert-new", wantPosts: 2, newExpiration: `"expirationDate":"2027-01-01T00:00:00Z",`, wantWarning: "Warning: created certificate cert-new expires 2027-01-01T00:00:00Z, within --minimum-validity-days 400"},
	} {
		t.Run(test.name, func(t *testing.T) {
			posts := 0
			var profileCertificateID string
			client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds":
					return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds/bundle-1/profiles":
					return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"profiles","id":"profile-old","attributes":{"name":"App Store","profileType":"IOS_APP_STORE","profileState":"ACTIVE","expirationDate":"2026-01-06T00:00:00Z","profileContent":"cHJvZmlsZQ=="}}]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/profiles/profile-old/certificates":
					return signingFetchJSONResponse(http.StatusOK, `{"data":[`+expiringCertificate+`]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
					return signingFetchJSONResponse(http.StatusOK, `{"data":[`+expiringCertificate+`]}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
					posts++
					var payload struct {
						Data struct {
							Attributes struct {
								CSRContent string `json:"csrContent"`
							} `json:"attributes"`
						} `json:"data"`
					}
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					der, err := base64.StdEncoding.DecodeString(payload.Data.Attributes.CSRContent)
					if err != nil {
						t.Fatal(err)
					}
					csr, err := x509.ParseCertificateRequest(der)
					if err != nil {
						t.Fatal(err)
					}
					return signingFetchJSONResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"cert-new","attributes":{"certificateType":"DISTRIBUTION","activated":true,`+test.newExpiration+`"certificateContent":"`+issuedCertificateContent(t, csr)+`"}}}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/profiles":
					posts++
					var payload struct {
						Data struct {
							Relationships struct {
								Certificates struct {
									Data []struct {
										ID string `json:"id"`
									} `json:"data"`
								} `json:"certificates"`
							} `json:"relationships"`
						} `json:"data"`
					}
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					if len(payload.Data.Relationships.Certificates.Data) == 1 {
						profileCertificateID = payload.Data.Relationships.Certificates.Data[0].ID
					}
					return signingFetchJSONResponse(http.StatusCreated, `{"data":{"type":"profiles","id":"profile-new","attributes":{"name":"App Store","profileType":"IOS_APP_STORE","profileState":"ACTIVE","expirationDate":"2027-01-01T00:00:00Z","profileContent":"cHJvZmlsZQ=="}}}`)
				default:
					t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
					return nil
				}
			})
			password := filepath.Join(t.TempDir(), "password")
			if err := os.WriteFile(password, []byte("secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			d, stdout, stderr := newSigningTestDeps()
			d.Now = func() time.Time { return now }
			d.Client = func() (*asc.Client, error) { return client, nil }
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(append([]string{
				"--bundle-id", "com.example.app",
				"--profile-type", "IOS_APP_STORE",
				"--create-missing",
				"--create-missing-certificate",
				"--identity-password-file", password,
				"--output", t.TempDir(),
				"--format", "json",
			}, test.args...)); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Run(context.Background()); err != nil {
				t.Fatalf("run: %v", err)
			}
			if !strings.Contains(stderr.String(), test.wantWarning) || (test.wantWarning == "" && strings.Contains(stderr.String(), "Warning:")) {
				t.Fatalf("stderr = %q, want warning %q", stderr.String(), test.wantWarning)
			}
			var result struct {
				ProfileID      string   `json:"profileId"`
				CertificateIDs []string `json:"certificateIds"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.ProfileID != test.wantProfileID || len(result.CertificateIDs) != 1 || result.CertificateIDs[0] != test.wantCertificate {
				t.Fatalf("result = %+v, want profile %s with certificate %s", result, test.wantProfileID, test.wantCertificate)
			}
			if posts != test.wantPosts {
				t.Fatalf("posts = %d, want %d", posts, test.wantPosts)
			}
			if test.wantPosts > 0 && profileCertificateID != "cert-new" {
				t.Fatalf("created profile certificate = %q, want cert-new", profileCertificateID)
			}
		})
	}
}

func TestSigningFetchReadOnlyWritesNoCertificateFiles(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv(readonly.EnvVar, "1")
	client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
		if req.URL.Path == "/v1/bundleIds" {
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
		}
		return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
	})
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	d, _, _ := newSigningTestDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }
	cmd := newSigningFetchCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{
		"--bundle-id", "com.example.app",
		"--profile-type", "IOS_APP_STORE",
		"--create-missing",
		"--create-missing-certificate",
		"--identity-password-file", password,
		"--output", output,
	}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(context.Background()); !errors.Is(err, readonly.ErrRefused) {
		t.Fatalf("error = %v, want the read-only refusal", err)
	}
	if entries, err := os.ReadDir(output); err != nil || len(entries) != 0 {
		t.Fatalf("files after the refusal = %v (error %v), want none", entries, err)
	}
}

func TestSigningFetchCreateMissingCertificateType(t *testing.T) {
	for _, test := range []struct {
		name            string
		profileType     string
		certificateType string
		existingType    string
		wantCreated     string
	}{
		{name: "development created as cross-platform", profileType: "IOS_APP_DEVELOPMENT", wantCreated: "DEVELOPMENT"},
		{name: "mac distribution unchanged", profileType: "MAC_APP_STORE", wantCreated: "MAC_APP_DISTRIBUTION"},
		{name: "in-house distribution unchanged", profileType: "IOS_APP_INHOUSE", wantCreated: "IOS_DISTRIBUTION"},
		{name: "legacy certificate reused", profileType: "IOS_APP_STORE", existingType: "IOS_DISTRIBUTION"},
		{name: "cross-platform certificate reused", profileType: "IOS_APP_STORE", existingType: "DISTRIBUTION"},
		{name: "explicit legacy type created", profileType: "IOS_APP_STORE", certificateType: "IOS_DISTRIBUTION", wantCreated: "IOS_DISTRIBUTION"},
		{name: "explicit type in another spelling created", profileType: "IOS_APP_STORE", certificateType: "ios-distribution", wantCreated: "IOS_DISTRIBUTION"},
		{name: "explicit legacy-first list reuses cross-platform", profileType: "IOS_APP_STORE", certificateType: "IOS_DISTRIBUTION,DISTRIBUTION", existingType: "DISTRIBUTION"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			var created []string
			certificate := func(certificateType, content string) string {
				return `{"type":"certificates","id":"cert-1","attributes":{"certificateType":"` + certificateType + `","expirationDate":"2099-01-01T00:00:00Z","certificateContent":"` + content + `"}}`
			}
			client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
				switch {
				case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIds"):
					if strings.HasSuffix(req.URL.Path, "/profiles") {
						return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
					}
					return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
					for _, filter := range strings.Split(req.URL.Query().Get("filter[certificateType]"), ",") {
						if test.existingType != "" && filter == test.existingType {
							return signingFetchJSONResponse(http.StatusOK, `{"data":[`+certificate(test.existingType, base64.StdEncoding.EncodeToString([]byte("certificate")))+`]}`)
						}
					}
					return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
					var payload struct {
						Data struct {
							Attributes struct {
								CSRContent      string `json:"csrContent"`
								CertificateType string `json:"certificateType"`
							} `json:"attributes"`
						} `json:"data"`
					}
					if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
						t.Fatal(err)
					}
					created = append(created, payload.Data.Attributes.CertificateType)
					der, err := base64.StdEncoding.DecodeString(payload.Data.Attributes.CSRContent)
					if err != nil {
						t.Fatal(err)
					}
					csr, err := x509.ParseCertificateRequest(der)
					if err != nil {
						t.Fatal(err)
					}
					return signingFetchJSONResponse(http.StatusCreated, `{"data":`+certificate(payload.Data.Attributes.CertificateType, issuedCertificateContent(t, csr))+`}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/profiles":
					return signingFetchJSONResponse(http.StatusCreated, `{"data":{"type":"profiles","id":"profile-1","attributes":{"name":"Profile","profileContent":"`+base64.StdEncoding.EncodeToString([]byte("profile"))+`","profileType":"`+test.profileType+`"}}}`)
				default:
					t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
					return nil
				}
			})
			clientFactory := func() (*asc.Client, error) { return client, nil }
			password := filepath.Join(t.TempDir(), "password")
			if err := os.WriteFile(password, []byte("secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			args := []string{
				"--bundle-id", "com.example.app",
				"--profile-type", test.profileType,
				"--create-missing",
				"--create-missing-certificate",
				"--identity-password-file", password,
				"--output", t.TempDir(),
				"--format", "json",
			}
			if test.certificateType != "" {
				args = append(args, "--certificate-type", test.certificateType)
			}
			if test.profileType == "IOS_APP_DEVELOPMENT" {
				args = append(args, "--device", "device-1")
			}
			d, depsStdout, _ := newSigningTestDeps()
			d.Client = clientFactory
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(args); err != nil {
				t.Fatal(err)
			}
			runErr := cmd.Run(context.Background())
			stdout := depsStdout.String()
			if runErr != nil {
				t.Fatalf("run: %v\n%s", runErr, stdout)
			}
			want := []string(nil)
			if test.wantCreated != "" {
				want = []string{test.wantCreated}
			}
			if strings.Join(created, ",") != strings.Join(want, ",") {
				t.Fatalf("created certificate types = %v, want %v", created, want)
			}
		})
	}
}

func TestSigningFetchReportsPartialCertificateCreate(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIds"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/certificates"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
			body, _ := io.ReadAll(req.Body)
			var payload struct {
				Data struct {
					Attributes struct {
						CSRContent string `json:"csrContent"`
					} `json:"attributes"`
				} `json:"data"`
			}
			_ = json.Unmarshal(body, &payload)
			der, _ := base64.StdEncoding.DecodeString(payload.Data.Attributes.CSRContent)
			csr, err := x509.ParseCertificateRequest(der)
			if err != nil {
				t.Fatal(err)
			}
			content := issuedCertificateContent(t, csr)
			return signingFetchJSONResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"cert-1","attributes":{"displayName":"iOS Distribution","expirationDate":"2099-01-01T00:00:00Z","certificateContent":"`+content+`"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/profiles":
			return signingFetchJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED","detail":"profile create failed"}]}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	clientFactory := func() (*asc.Client, error) { return client, nil }
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, depsStdout, _ := newSigningTestDeps()
	d.Client = clientFactory
	cmd := newSigningFetchCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{
		"--bundle-id", "com.example.app",
		"--profile-type", "IOS_APP_STORE",
		"--create-missing",
		"--create-missing-certificate",
		"--identity-password-file", password,
		"--output", t.TempDir(),
		"--format", "json",
	}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := depsStdout.String()
	if runErr == nil {
		t.Fatal("expected profile create failure")
	}
	if !strings.Contains(stdout, `"certificateCreated":true`) {
		t.Fatalf("partial receipt missing certificateCreated: %s", stdout)
	}
}

func TestSigningFetchPreflightsCertificateCreationBeforeCertificatePOST(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	certificatePosts := 0
	client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIds"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/profiles"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
			certificatePosts++
			return signingFetchJSONResponse(http.StatusInternalServerError, `{"errors":[{"detail":"must not create"}]}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	clientFactory := func() (*asc.Client, error) { return client, nil }

	output := t.TempDir()
	sentinel := []byte("existing metadata")
	metadataPath := filepath.Join(output, "profiles.json")
	if err := os.WriteFile(metadataPath, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	d, depsStdout, _ := newSigningTestDeps()
	d.Client = clientFactory
	cmd := newSigningFetchCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{
		"--bundle-id", "com.example.app",
		"--profile-type", "IOS_APP_STORE",
		"--create-missing",
		"--create-missing-certificate",
		"--identity-password-file", password,
		"--output", output,
		"--format", "json",
	}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := depsStdout.String()
	if runErr == nil || !strings.Contains(runErr.Error(), "output file already exists") {
		t.Fatalf("error = %v, want deterministic metadata preflight failure", runErr)
	}
	if certificatePosts != 0 {
		t.Fatalf("certificate POSTs = %d, want 0", certificatePosts)
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want no receipt before remote mutation", stdout)
	}
	got, err := os.ReadFile(metadataPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(sentinel) {
		t.Fatalf("metadata = %q, want sentinel %q", got, sentinel)
	}
}

func TestSigningFetchPreflightsGeneratedOutputStructureBeforeCertificatePOST(t *testing.T) {
	fixedProfileTime := time.Date(2026, time.September, 22, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name      string
		pathArgs  func(string) []string
		wantError string
		now       time.Time
		// foldsCase skips the case on a filesystem where the names differ.
		foldsCase bool
	}{
		{
			name: "missing p12 parent",
			pathArgs: func(output string) []string {
				return []string{"--p12-out", filepath.Join(output, "missing", "distribution.p12")}
			},
			wantError: "inspect output parent",
		},
		{
			name: "duplicate identity paths",
			pathArgs: func(output string) []string {
				shared := filepath.Join(output, "identity.bin")
				return []string{"--key-out", shared, "--csr-out", shared}
			},
			wantError: "output paths must be distinct",
		},
		{
			name: "identity paths differ only in case",
			pathArgs: func(output string) []string {
				return []string{"--key-out", filepath.Join(output, "App.pem"), "--csr-out", filepath.Join(output, "app.pem"), "--force"}
			},
			wantError: "output paths must be distinct",
			foldsCase: true,
		},
		{
			name: "identity path aliases planned profile",
			pathArgs: func(output string) []string {
				plannedProfile := profileOutputPath(output, profileCreateNameForTarget("IOS_APP_STORE", "com.example.app", fixedProfileTime), "", "IOS_APP_STORE")
				return []string{"--key-out", plannedProfile}
			},
			wantError: "output paths must be distinct",
			now:       fixedProfileTime,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			certificatePosts := 0
			client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
				switch {
				case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIds"):
					return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
				case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/profiles"):
					return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
					return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
					certificatePosts++
					return signingFetchJSONResponse(http.StatusInternalServerError, `{"errors":[{"detail":"must not create"}]}`)
				default:
					t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
					return nil
				}
			})
			clientFactory := func() (*asc.Client, error) { return client, nil }

			output := t.TempDir()
			password := filepath.Join(t.TempDir(), "password")
			if err := os.WriteFile(password, []byte("secret"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(password), "PASSWORD")); test.foldsCase && err != nil {
				t.Skip("this filesystem keeps names that differ only in case apart")
			}
			args := []string{
				"--bundle-id", "com.example.app",
				"--profile-type", "IOS_APP_STORE",
				"--create-missing",
				"--create-missing-certificate",
				"--identity-password-file", password,
				"--output", output,
				"--format", "json",
			}
			args = append(args, test.pathArgs(output)...)

			d, depsStdout, _ := newSigningTestDeps()
			d.Client = clientFactory
			if !test.now.IsZero() {
				d.Now = func() time.Time { return test.now }
			}
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(args); err != nil {
				t.Fatal(err)
			}
			runErr := cmd.Run(context.Background())
			stdout := depsStdout.String()
			if runErr == nil || !strings.Contains(runErr.Error(), test.wantError) {
				t.Fatalf("error = %v, want %q", runErr, test.wantError)
			}
			if certificatePosts != 0 {
				t.Fatalf("certificate POSTs = %d, want 0", certificatePosts)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want no receipt before remote mutation", stdout)
			}
		})
	}
}

func TestSigningFetchRefusesSymlinkedIdentityParentBeforeCertificatePOST(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	certificatePosts := 0
	client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIds"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/profiles"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
			certificatePosts++
			return signingFetchJSONResponse(http.StatusInternalServerError, `{"errors":[{"detail":"must not create"}]}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	clientFactory := func() (*asc.Client, error) { return client, nil }

	output := t.TempDir()
	outside := t.TempDir()
	linkedParent := filepath.Join(output, "linked")
	if err := os.Symlink(outside, linkedParent); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, _, _ := newSigningTestDeps()
	d.Client = clientFactory
	cmd := newSigningFetchCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{
		"--bundle-id", "com.example.app",
		"--profile-type", "IOS_APP_STORE",
		"--create-missing",
		"--create-missing-certificate",
		"--identity-password-file", password,
		"--output", output,
		"--key-out", filepath.Join(linkedParent, "distribution.key"),
	}); err != nil {
		t.Fatal(err)
	}
	err := cmd.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "refusing to follow symlink") {
		t.Fatalf("error = %v, want symlink refusal", err)
	}
	if certificatePosts != 0 {
		t.Fatalf("certificate POSTs = %d, want 0", certificatePosts)
	}
	entries, readErr := os.ReadDir(outside)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("outside entries = %v, want no writes", entries)
	}
}

func TestSigningCertificateOutputsFollowOnlyASelectedSymlink(t *testing.T) {
	target, link := t.TempDir(), filepath.Join(t.TempDir(), "signing")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	paths := []string{filepath.Join(link, "distribution.key")}

	selected := &signingCertificateOutputs{BasePath: link, BaseSelected: true}
	defer selected.Close()
	if err := selected.Prepare(paths, false); err != nil {
		t.Fatalf("Prepare(selected directory) error = %v", err)
	}
	byDefault := &signingCertificateOutputs{BasePath: link}
	defer byDefault.Close()
	if err := byDefault.Prepare(paths, false); !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("Prepare(default directory) error = %v, want ErrSymlink", err)
	}
	// The profile and certificate still go to the default directory.
	elsewhere := &signingCertificateOutputs{BasePath: link}
	defer elsewhere.Close()
	if err := elsewhere.Prepare([]string{filepath.Join(t.TempDir(), "distribution.key")}, false); !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("Prepare(default directory, key elsewhere) error = %v, want ErrSymlink", err)
	}
}

func TestCheckDefaultOutputDirectoryRefusesADirectoryReplacedAfterOpening(t *testing.T) {
	directory, target := filepath.Join(t.TempDir(), "signing"), t.TempDir()
	if err := os.Symlink(target, directory); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	root, err := rootfs.New(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	if err := checkDefaultOutputDirectory(root, directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed directory error = %v, want ErrNotExist", err)
	}
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkDefaultOutputDirectory(root, directory); !errors.Is(err, rootfs.ErrSymlink) {
		t.Fatalf("replaced directory error = %v, want ErrSymlink", err)
	}
}

func TestSigningCertificateOutputsForceReplacesRegularFilesButRefusesSymlinks(t *testing.T) {
	output := t.TempDir()
	paths := []string{
		filepath.Join(output, "distribution.key"),
		filepath.Join(output, "distribution.csr"),
		filepath.Join(output, "distribution.p12"),
	}
	for _, path := range paths {
		if err := os.WriteFile(path, []byte("sentinel"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	outputs := &signingCertificateOutputs{BasePath: output}
	defer outputs.Close()
	if err := outputs.Prepare(paths, true); err != nil {
		t.Fatalf("prepare regular outputs: %v", err)
	}
	for index, path := range paths {
		wanted := []byte(fmt.Sprintf("replacement-%d", index))
		if err := outputs.Write(index, wanted); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(wanted) {
			t.Fatalf("%s = %q, want %q", path, got, wanted)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", path, info.Mode().Perm())
		}
	}
	if err := outputs.Close(); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("protected"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(paths[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, paths[0]); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	symlinkOutputs := &signingCertificateOutputs{BasePath: output}
	defer symlinkOutputs.Close()
	if err := symlinkOutputs.Prepare(paths, true); err == nil || !strings.Contains(err.Error(), "refusing to follow symlink") {
		t.Fatalf("prepare symlink output error = %v, want symlink refusal", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "protected" {
		t.Fatalf("symlink target = %q, want protected", got)
	}
}

func TestSigningCertificateOutputsRetainRootAcrossParentReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("renaming an open directory is not supported on Windows")
	}
	parent := t.TempDir()
	output := filepath.Join(parent, "output")
	if err := os.Mkdir(output, 0o755); err != nil {
		t.Fatal(err)
	}
	paths := []string{
		filepath.Join(output, "distribution.key"),
		filepath.Join(output, "distribution.csr"),
		filepath.Join(output, "distribution.p12"),
	}
	outputs := &signingCertificateOutputs{BasePath: output}
	defer outputs.Close()
	if err := outputs.Prepare(paths, false); err != nil {
		t.Fatal(err)
	}
	selected := output + "-selected"
	if err := os.Rename(output, selected); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(output, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := outputs.Write(0, []byte("private")); err == nil {
		t.Fatal("write through replaced selected root succeeded")
	}
	if _, err := os.Stat(filepath.Join(output, "distribution.key")); !os.IsNotExist(err) {
		t.Fatalf("replacement root received private key: %v", err)
	}
}

func TestSigningFetchPreservesUnknownCertificateCreationReceipt(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIds"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/profiles"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
			return nil
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	clientFactory := func() (*asc.Client, error) { return client, nil }

	output := t.TempDir()
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, depsStdout, _ := newSigningTestDeps()
	d.Client = clientFactory
	cmd := newSigningFetchCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{
		"--bundle-id", "com.example.app",
		"--profile-type", "IOS_APP_STORE",
		"--create-missing",
		"--create-missing-certificate",
		"--identity-password-file", password,
		"--output", output,
		"--format", "json",
	}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := depsStdout.String()
	if runErr == nil {
		t.Fatal("expected certificate creation failure")
	}
	var receipt struct {
		Partial                  bool   `json:"partial"`
		CertificateCreationState string `json:"certificateCreationState"`
		PrivateKeyPath           string `json:"privateKeyPath"`
		CSRPath                  string `json:"csrPath"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("partial receipt = %q: %v", stdout, err)
	}
	if !receipt.Partial || receipt.CertificateCreationState != "unknown" || receipt.PrivateKeyPath == "" || receipt.CSRPath == "" {
		t.Fatalf("receipt = %#v, want partial unknown certificate state and preserved local paths", receipt)
	}
}

func TestSigningFetchPreservesUnknownReceiptWhenCertificateResponseCannotBeParsed(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/bundleIds"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/profiles"):
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
			return signingFetchJSONResponse(http.StatusCreated, `{"data":{"type":"certificates","id":"cert-unknown","attributes":{"certificateContent":"!!!"}}}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.Path)
			return nil
		}
	})
	clientFactory := func() (*asc.Client, error) { return client, nil }

	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, depsStdout, _ := newSigningTestDeps()
	d.Client = clientFactory
	cmd := newSigningFetchCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{
		"--bundle-id", "com.example.app",
		"--profile-type", "IOS_APP_STORE",
		"--create-missing",
		"--create-missing-certificate",
		"--identity-password-file", password,
		"--output", t.TempDir(),
		"--format", "json",
	}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := depsStdout.String()
	if runErr == nil {
		t.Fatal("expected certificate response parsing failure")
	}
	var receipt struct {
		CertificateIDs           []string `json:"certificateIds"`
		CertificateCreationState string   `json:"certificateCreationState"`
		Partial                  bool     `json:"partial"`
		P12Path                  string   `json:"p12Path"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("decode partial receipt %q: %v", stdout, err)
	}
	if !receipt.Partial || receipt.CertificateCreationState != "unknown" || strings.Join(receipt.CertificateIDs, ",") != "cert-unknown" || receipt.P12Path != "" {
		t.Fatalf("receipt = %#v, want unknown state with certificate ID and no p12", receipt)
	}
}

func TestSigningSyncPushPreservesPartialCertificateReceipt(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	remoteURL, _ := newSigningSyncBareRemote(t)
	repoPassword := filepath.Join(t.TempDir(), "repo-password")
	identityPassword := filepath.Join(t.TempDir(), "identity-password")
	if err := os.WriteFile(repoPassword, []byte("repository-password"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(identityPassword, []byte("identity-password"), 0o600); err != nil {
		t.Fatal(err)
	}
	client := newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds":
			return signingFetchJSONResponse(http.StatusOK, `{"data":[{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/bundleIds/bundle-1/profiles":
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/certificates":
			return signingFetchJSONResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/certificates":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatalf("read certificate create request: %v", err)
			}
			var payload asc.CertificateCreateRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				t.Fatalf("decode certificate create request: %v", err)
			}
			csrDER, err := base64.StdEncoding.DecodeString(payload.Data.Attributes.CSRContent)
			if err != nil {
				t.Fatalf("decode CSR: %v", err)
			}
			csr, err := x509.ParseCertificateRequest(csrDER)
			if err != nil {
				t.Fatalf("parse CSR: %v", err)
			}
			certificateContent := issuedCertificateContentWithTeam(t, csr)
			return signingFetchJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"certificates","id":"certificate-new","attributes":{"serialNumber":"new-serial","certificateType":"IOS_DISTRIBUTION","expirationDate":"2100-01-01T00:00:00Z","certificateContent":%q}}}`, certificateContent))
		case req.Method == http.MethodPost && req.URL.Path == "/v1/profiles":
			return signingFetchJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","detail":"profile create failed"}]}`)
		default:
			t.Fatalf("unexpected %s %s", req.Method, req.URL.String())
			return nil
		}
	})
	clientFactory := func() (*asc.Client, error) { return client, nil }

	d, depsStdout, _ := newSigningTestDeps()
	d.Client = clientFactory
	cmd := syncPushCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{
		"--bundle-id", "com.example.app",
		"--profile-type", "IOS_APP_STORE",
		"--repo", remoteURL,
		"--password-file", repoPassword,
		"--create-missing",
		"--create-missing-certificate",
		"--identity-password-file", identityPassword,
		"--output", "json",
	}); err != nil {
		t.Fatal(err)
	}
	runErr := cmd.Run(context.Background())
	stdout := depsStdout.String()
	if runErr == nil || !strings.Contains(runErr.Error(), "profile create failed") {
		t.Fatalf("error = %v, want profile creation failure", runErr)
	}
	var receipt struct {
		Partial                  bool     `json:"partial"`
		CertificateIDs           []string `json:"certificateIds"`
		CertificateCreationState string   `json:"certificateCreationState"`
		ProfileCreationState     string   `json:"profileCreationState"`
	}
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("partial receipt = %q: %v", stdout, err)
	}
	if !receipt.Partial || receipt.CertificateCreationState != "created" || receipt.ProfileCreationState != "unknown" || strings.Join(receipt.CertificateIDs, ",") != "certificate-new" {
		t.Fatalf("receipt = %#v, want created certificate and unknown profile state", receipt)
	}
}

func issuedCertificateContent(t *testing.T, csr *x509.CertificateRequest) string {
	t.Helper()
	key := testSigningRSAKey(t, 2)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      csr.Subject,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, csr.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(der)
}
