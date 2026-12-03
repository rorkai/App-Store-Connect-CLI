package cmdtest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

func writeCloudKitTestP256Key(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey() error: %v", err)
	}
	path := filepath.Join(t.TempDir(), "ck-server-key.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	return path
}

func isolateCloudKitEnv(t *testing.T) {
	t.Helper()
	setCmdtestHome(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CLOUDKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("ASC_CLOUDKIT_USER_TOKEN", "")
	t.Setenv("CLOUDKIT_USER_TOKEN", "")
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", "")
}

func TestCloudKitMissingFlagsAndImportProductionGuard(t *testing.T) {
	isolateCloudKitEnv(t)

	cktoolCalled := false
	restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, _ []string, _ []string, _ io.Reader, _, _ io.Writer) error {
		cktoolCalled = true
		return nil
	})
	defer restore()

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "auth login missing type",
			args:    []string{"cloudkit", "auth", "login"},
			wantErr: "--type is required",
		},
		{
			name:    "schema export missing team-id",
			args:    []string{"cloudkit", "schema", "export"},
			wantErr: "--team-id is required",
		},
		{
			name:    "schema import rejects production",
			args:    []string{"cloudkit", "schema", "import", "--team-id", "TEAM1", "--container", "iCloud.com.example.app", "--environment", "production", "--file", "schema.ckdb"},
			wantErr: "--environment must be development",
		},
		{
			name:    "records query missing type",
			args:    []string{"cloudkit", "records", "query", "--container", "iCloud.com.example.app"},
			wantErr: "--type is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, err := runRootWithDeps(t, nil, tc.args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("err = %v, want flag.ErrHelp", err)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantErr)
			}
		})
	}
	if cktoolCalled {
		t.Fatal("cktool should not be called on usage error")
	}
}

func TestCloudKitMissingCredentialsExitAuthAndJSONHint(t *testing.T) {
	isolateCloudKitEnv(t)

	recordsFile := filepath.Join(t.TempDir(), "records.json")
	if err := os.WriteFile(recordsFile, []byte(`[{"recordName":"r1","fields":{"title":"hi"}}]`), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	var exitCode int
	stdout, stderr := captureOutput(t, func() {
		exitCode = rootcmd.Run([]string{
			"--error-format", "json",
			"cloudkit", "records", "upsert",
			"--container", "iCloud.com.example.app",
			"--environment", "development",
			"--type", "Article",
			"--file", recordsFile,
		}, "1.2.3")
	})
	if exitCode != rootcmd.ExitAuth {
		t.Fatalf("exit code = %d, want %d (stdout=%q stderr=%q)", exitCode, rootcmd.ExitAuth, stdout, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on JSON error, got %q", stdout)
	}
	var envelope struct {
		Error struct {
			Type     string `json:"type"`
			ExitCode int    `json:"exit_code"`
			Hint     string `json:"hint"`
		} `json:"error"`
	}
	idx := strings.Index(stderr, "{")
	if idx < 0 {
		t.Fatalf("expected JSON error in stderr, got %q", stderr)
	}
	if err := json.Unmarshal([]byte(stderr[idx:]), &envelope); err != nil {
		t.Fatalf("unmarshal JSON error %q: %v", stderr[idx:], err)
	}
	if envelope.Error.Type != "authentication_required" ||
		envelope.Error.ExitCode != rootcmd.ExitAuth ||
		!strings.Contains(envelope.Error.Hint, "asc cloudkit auth status") {
		t.Fatalf("unexpected JSON error envelope: %+v", envelope)
	}
}

func TestCloudKitRecordsUpsertDryRunAndConfirmEndToEnd(t *testing.T) {
	isolateCloudKitEnv(t)
	keyPath := writeCloudKitTestP256Key(t)
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "ck-key-1")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", keyPath)

	recordsFile := filepath.Join(t.TempDir(), "records.json")
	if err := os.WriteFile(recordsFile, []byte(`[
		{"recordName":"art-1","fields":{"title":"Existing"}},
		{"recordName":"art-2","fields":{"title":"New"}}
	]`), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	var modifyCalled bool
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.apple-cloudkit.com" {
			t.Fatalf("unexpected host %q", req.URL.Host)
		}
		if req.Header.Get("X-Apple-CloudKit-Request-KeyID") != "ck-key-1" ||
			req.Header.Get("X-Apple-CloudKit-Request-SignatureV1") == "" {
			t.Fatalf("missing CloudKit request signature headers")
		}
		switch req.URL.Path {
		case "/database/1/iCloud.com.example.app/production/public/records/lookup":
			body := `{"records":[{"recordName":"art-1","recordType":"Article","recordChangeTag":"tag-1"},{"recordName":"art-2","serverErrorCode":"NOT_FOUND"}]}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		case "/database/1/iCloud.com.example.app/production/public/records/modify":
			modifyCalled = true
			body := `{"records":[{"recordName":"art-1","recordType":"Article","recordChangeTag":"tag-2"},{"recordName":"art-2","recordType":"Article","recordChangeTag":"tag-1"}]}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		default:
			t.Fatalf("unexpected path %q", req.URL.Path)
			return nil, nil
		}
	})

	stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport,
		"cloudkit", "records", "upsert",
		"--container", "iCloud.com.example.app",
		"--environment", "production",
		"--type", "Article",
		"--file", recordsFile,
		"--dry-run",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("dry-run err = %v (stderr=%q)", err, stderr)
	}
	if modifyCalled {
		t.Fatal("dry-run should not send records/modify")
	}
	var dryOut struct {
		DryRun  bool `json:"dryRun"`
		Created int  `json:"created"`
		Updated int  `json:"updated"`
	}
	if err := json.Unmarshal([]byte(stdout), &dryOut); err != nil {
		t.Fatalf("unmarshal dry-run output %q: %v", stdout, err)
	}
	if !dryOut.DryRun || dryOut.Created != 1 || dryOut.Updated != 1 {
		t.Fatalf("unexpected dry-run output: %+v", dryOut)
	}

	stdout, stderr, err = runRootWithHTTPTransport(t, nil, transport,
		"cloudkit", "records", "upsert",
		"--container", "iCloud.com.example.app",
		"--environment", "production",
		"--type", "Article",
		"--file", recordsFile,
		"--confirm",
		"--output", "json",
	)
	if err != nil {
		t.Fatalf("confirm upsert err = %v (stderr=%q)", err, stderr)
	}
	if !modifyCalled {
		t.Fatal("expected records/modify to be called with --confirm")
	}
	var applyOut struct {
		DryRun  bool `json:"dryRun"`
		Created int  `json:"created"`
		Updated int  `json:"updated"`
		Failed  int  `json:"failed"`
	}
	if err := json.Unmarshal([]byte(stdout), &applyOut); err != nil {
		t.Fatalf("unmarshal apply output %q: %v", stdout, err)
	}
	if applyOut.DryRun || applyOut.Created != 1 || applyOut.Updated != 1 || applyOut.Failed != 0 {
		t.Fatalf("unexpected apply output: %+v", applyOut)
	}
}

func TestCloudKitRootfsRefusesSymlinks(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("ASC_CLOUDKIT_MANAGEMENT_TOKEN", "mgmt-tok")

	dir := t.TempDir()
	realFile := filepath.Join(dir, "real.ckdb")
	if err := os.WriteFile(realFile, []byte("DEFINE SCHEMA\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}
	linkFile := filepath.Join(dir, "link.ckdb")
	if err := os.Symlink(realFile, linkFile); err != nil {
		t.Fatalf("Symlink() error: %v", err)
	}

	_, _, err := runRootWithDeps(t, nil,
		"cloudkit", "schema", "validate",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--file", linkFile,
	)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink refusal on --file, got %v", err)
	}

	restore := cloudkit.SetRunCKToolForTesting(func(_ context.Context, _ []string, _ []string, _ io.Reader, stdout, _ io.Writer) error {
		_, _ = io.WriteString(stdout, "DEFINE SCHEMA\n")
		return nil
	})
	defer restore()

	_, _, err = runRootWithDeps(t, nil,
		"cloudkit", "schema", "export",
		"--team-id", "TEAM1",
		"--container", "iCloud.com.example.app",
		"--environment", "development",
		"--out", linkFile,
	)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink refusal on --out, got %v", err)
	}
}
