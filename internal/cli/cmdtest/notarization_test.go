package cmdtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

func TestNotarizationValidationErrors(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "package missing app",
			args:    []string{"notarization", "package"},
			wantErr: "notarization package: --file must specify a signed .app directory",
		},
		{
			name:    "package unsupported input",
			args:    []string{"notarization", "package", "--file", "MyApp.zip", "--output-path", "out.zip"},
			wantErr: "notarization package: --file must specify a signed .app directory",
		},
		{
			name:    "package missing output",
			args:    []string{"notarization", "package", "--file", "MyApp.app"},
			wantErr: "notarization package: --output-path must specify a new .zip file",
		},
		{
			name:    "package unsupported output",
			args:    []string{"notarization", "package", "--file", "MyApp.app", "--output-path", "out.dmg"},
			wantErr: "notarization package: --output-path must specify a new .zip file",
		},
		{
			name:    "submit missing file",
			args:    []string{"notarization", "submit"},
			wantErr: "--file is required",
		},
		{
			name:    "status missing id",
			args:    []string{"notarization", "status"},
			wantErr: "--id is required",
		},
		{
			name:    "log missing id",
			args:    []string{"notarization", "log"},
			wantErr: "--id is required",
		},
		{
			name:    "log path without fetch",
			args:    []string{"notarization", "log", "--id", "sub-1", "--path", "log.json"},
			wantErr: "--path requires --fetch",
		},
		{
			name:    "log overwrite without path",
			args:    []string{"notarization", "log", "--id", "sub-1", "--fetch", "--overwrite"},
			wantErr: "--overwrite requires --path",
		},
		{
			name:    "log fetch to stdout with table output",
			args:    []string{"notarization", "log", "--id", "sub-1", "--fetch", "--output", "table"},
			wantErr: "--fetch prints JSON",
		},
		{
			name:    "log empty path",
			args:    []string{"notarization", "log", "--id", "sub-1", "--fetch", "--path", ""},
			wantErr: "--path must be a file path",
		},
		{
			name:    "log directory path",
			args:    []string{"notarization", "log", "--id", "sub-1", "--fetch", "--path", "logs/"},
			wantErr: "--path must be a file path",
		},
		{
			name:    "submit invalid poll interval",
			args:    []string{"notarization", "submit", "--file", "/tmp/test.zip", "--poll-interval", "invalid"},
			wantErr: "Error: notarization submit: --poll-interval must be a valid positive duration (e.g. 15s, 1m)",
		},
		{
			name:    "submit invalid timeout",
			args:    []string{"notarization", "submit", "--file", "/tmp/test.zip", "--timeout", "invalid"},
			wantErr: "Error: notarization submit: --timeout must be a valid positive duration (e.g. 30m, 1h)",
		},
		{
			name:    "submit poll interval without wait",
			args:    []string{"notarization", "submit", "--file", "/tmp/test.zip", "--poll-interval", "5s"},
			wantErr: "Error: notarization submit: --timeout and --poll-interval require --wait",
		},
		{
			name:    "submit timeout without wait",
			args:    []string{"notarization", "submit", "--file", "/tmp/test.zip", "--timeout", "1h"},
			wantErr: "Error: notarization submit: --timeout and --poll-interval require --wait",
		},
		{
			name:    "list negative limit",
			args:    []string{"notarization", "list", "--limit", "-1"},
			wantErr: "Error: notarization list: --limit must not be negative",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExitWithDeps(t, nil, test.args, test.wantErr)
		})
	}

	dir := t.TempDir()
	emptyFile := filepath.Join(dir, "empty.zip")
	if err := os.WriteFile(emptyFile, []byte{}, 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	badFile := filepath.Join(dir, "app.txt")
	if err := os.WriteFile(badFile, []byte("not a real archive"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	missingFile := filepath.Join(dir, "missing.zip")
	_, missingErr := os.Lstat(missingFile)
	if missingErr == nil {
		t.Fatal("expected missing file to be absent")
	}
	runtimeTests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "submit nonexistent file",
			args:    []string{"notarization", "submit", "--file", missingFile},
			wantErr: "Error: notarization submit: " + missingErr.Error(),
		},
		{
			name:    "submit directory",
			args:    []string{"notarization", "submit", "--file", dir},
			wantErr: fmt.Sprintf("Error: notarization submit: %q is a directory", dir),
		},
		{
			name:    "submit empty file",
			args:    []string{"notarization", "submit", "--file", emptyFile},
			wantErr: "Error: notarization submit: file must not be empty",
		},
		{
			name:    "submit unsupported extension",
			args:    []string{"notarization", "submit", "--file", badFile},
			wantErr: `Error: notarization submit: unsupported file type ".txt" (must be .zip, .dmg, or .pkg)`,
		},
	}
	for _, test := range runtimeTests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, test.args...)
			if code != rootcmd.ExitError {
				t.Fatalf("expected exit code %d, got %d", rootcmd.ExitError, code)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected stderr to contain %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestNotarizationLogFetch(t *testing.T) {
	const (
		submissionID = "550e8400-e29b-41d4-a716-446655440000"
		logBody      = `{"status":"Invalid","issues":[{"severity":"error","path":"App.zip/App.app"}]}`
		logSignature = "asc-sentinel-log-signature"
		logURL       = "https://notary-artifacts-prod.s3.amazonaws.com/prod/" + submissionID + "/developer_log.json?X-Amz-Signature=" + logSignature
		existing     = "existing"
	)

	tests := []struct {
		name         string
		flags        func(dir string) []string
		wantErr      string
		wantAPICalls int
		wantLogCalls int
		check        func(t *testing.T, dir, stdout string)
	}{
		{
			name:         "default prints the URL and leaves the log unfetched",
			flags:        func(string) []string { return []string{"--output", "json"} },
			wantAPICalls: 1,
			check: func(t *testing.T, _, stdout string) {
				var resp struct {
					Data struct {
						ID         string `json:"id"`
						Attributes struct {
							DeveloperLogURL string `json:"developerLogUrl"`
						} `json:"attributes"`
					} `json:"data"`
				}
				if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
					t.Fatalf("decode stdout %q: %v", stdout, err)
				}
				if resp.Data.ID != submissionID || resp.Data.Attributes.DeveloperLogURL != logURL {
					t.Fatalf("unexpected default output: %s", stdout)
				}
			},
		},
		{
			name:         "fetch prints the log JSON",
			flags:        func(string) []string { return []string{"--fetch"} },
			wantAPICalls: 1,
			wantLogCalls: 1,
			check: func(t *testing.T, _, stdout string) {
				if strings.TrimSpace(stdout) != logBody {
					t.Fatalf("stdout = %q, want log JSON", stdout)
				}
			},
		},
		{
			name: "path writes the log and prints a receipt",
			flags: func(dir string) []string {
				return []string{"--fetch", "--path", filepath.Join(dir, "log.json"), "--output", "json"}
			},
			wantAPICalls: 1,
			wantLogCalls: 1,
			check: func(t *testing.T, dir, stdout string) {
				path := filepath.Join(dir, "log.json")
				assertNotarizationLogFile(t, path, logBody)
				var receipt map[string]any
				if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
					t.Fatalf("decode receipt %q: %v", stdout, err)
				}
				if receipt["id"] != submissionID || receipt["outputPath"] != path || receipt["bytesWritten"] != float64(len(logBody)) {
					t.Fatalf("unexpected receipt: %s", stdout)
				}
				if strings.Contains(stdout, logSignature) {
					t.Fatalf("receipt leaked the signed URL: %s", stdout)
				}
			},
		},
		{
			name: "existing file is refused before any request",
			flags: func(dir string) []string {
				path := filepath.Join(dir, "log.json")
				writeNotarizationLogFixture(t, path)
				return []string{"--fetch", "--path", path}
			},
			wantErr: "notarization log:",
			check: func(t *testing.T, dir, _ string) {
				assertNotarizationLogFile(t, filepath.Join(dir, "log.json"), existing)
			},
		},
		{
			name: "overwrite replaces an existing file",
			flags: func(dir string) []string {
				path := filepath.Join(dir, "log.json")
				writeNotarizationLogFixture(t, path)
				return []string{"--fetch", "--path", path, "--overwrite"}
			},
			wantAPICalls: 1,
			wantLogCalls: 1,
			check: func(t *testing.T, dir, _ string) {
				assertNotarizationLogFile(t, filepath.Join(dir, "log.json"), logBody)
			},
		},
		{
			name: "overwrite refuses a symlink before any request",
			flags: func(dir string) []string {
				target := filepath.Join(dir, "target.json")
				writeNotarizationLogFixture(t, target)
				link := filepath.Join(dir, "log.json")
				if err := os.Symlink(target, link); err != nil {
					t.Fatalf("symlink: %v", err)
				}
				return []string{"--fetch", "--path", link, "--overwrite"}
			},
			wantErr: "notarization log:",
			check: func(t *testing.T, dir, _ string) {
				assertNotarizationLogFile(t, filepath.Join(dir, "target.json"), existing)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

			var apiCalls, logCalls int
			api := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				respond := func(body string) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    req,
					}, nil
				}
				switch req.URL.Host {
				case "appstoreconnect.apple.com":
					apiCalls++
					if !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer ") {
						t.Errorf("notary request has no bearer token")
					}
					return respond(`{"data":{"id":"` + submissionID + `","type":"submissionsLog","attributes":{"developerLogUrl":"` + logURL + `"}}}`)
				case "notary-artifacts-prod.s3.amazonaws.com":
					logCalls++
					if req.Header.Get("Authorization") != "" {
						t.Errorf("bearer token sent to the log host")
					}
					return respond(logBody)
				}
				t.Errorf("unexpected request to %s", req.URL.Host)
				return nil, errors.New("unexpected request")
			})

			dir := t.TempDir()
			args := append([]string{"notarization", "log", "--id", submissionID}, test.flags(dir)...)
			stdout, _, runErr := runRootWithDeps(t, stubClient(t, api), args...)

			if test.wantErr == "" && runErr != nil {
				t.Fatalf("run error: %v", runErr)
			}
			if test.wantErr != "" && (runErr == nil || !strings.Contains(runErr.Error(), test.wantErr)) {
				t.Fatalf("run error = %v, want %q", runErr, test.wantErr)
			}
			if apiCalls != test.wantAPICalls || logCalls != test.wantLogCalls {
				t.Fatalf("api calls = %d, log calls = %d, want %d and %d", apiCalls, logCalls, test.wantAPICalls, test.wantLogCalls)
			}
			test.check(t, dir, stdout)
		})
	}
}

func writeNotarizationLogFixture(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
}

func assertNotarizationLogFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}
