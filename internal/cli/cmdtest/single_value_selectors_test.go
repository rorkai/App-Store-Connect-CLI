package cmdtest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// App Store Connect reads a comma in a filter as "or", so a list passed to a
// single-item selector could match, and act on, one of its other values.
func TestSingleItemSelectorsRejectCommaLists(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	importDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(importDir, "Deliverfile"), []byte("app_version \"1.0,2.0\"\nplatform \"ios\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		parameter string
		args      []string
	}{
		{"--version", []string{"review", "submit", "--app", "123456789", "--version", "2.0,3.0", "--build-id", "build-1", "--confirm"}},
		{"--version", []string{"review", "status", "--app", "123456789", "--version", "2.0,3.0"}},
		{"--version", []string{"validate", "--app", "123456789", "--version", "2.0,3.0"}},
		{"--version", []string{"metadata", "pull", "--app", "123456789", "--version", "2.0,3.0", "--dir", t.TempDir()}},
		{"--build-number", []string{"builds", "info", "--app", "123456789", "--build-number", "41,42", "--platform", "IOS"}},
		{"--version", []string{"builds", "info", "--app", "123456789", "--build-number", "42", "--version", "2.0,3.0", "--platform", "IOS"}},
		{"--version", []string{"publish", "appstore", "--app", "123456789", "--project", "Demo.xcodeproj", "--scheme", "Demo", "--version", "2.0,3.0", "--build-number", "42", "--dry-run"}},
		{"--version", []string{"release", "stage", "--app", "123456789", "--version", "2.0,3.0", "--build-id", "build-1", "--copy-metadata-from", "1.0", "--dry-run"}},
		{"Deliverfile app_version", []string{"migrate", "import", "--app", "123456789", "--fastlane-dir", importDir, "--dry-run"}},
	}
	for _, test := range tests {
		t.Run(strings.Join(test.args[:2], " ")+" "+test.parameter, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				for key, values := range req.URL.Query() {
					if strings.HasPrefix(key, "filter[version") && strings.Contains(values[0], ",") {
						t.Errorf("sent %s=%s", key, values[0])
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[],"links":{}}`))
			}))
			t.Cleanup(server.Close)

			var stderr string
			var code int
			_, processStderr := captureOutput(t, func() {
				_, stderr, code = runWithDeps(t, stubServerClient(t, server), test.args...)
			})
			stderr += processStderr
			if code != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, rootcmd.ExitUsage, stderr)
			}
			if want := test.parameter + " takes one value, not a comma-separated list"; !strings.Contains(stderr, want) {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		})
	}
}
