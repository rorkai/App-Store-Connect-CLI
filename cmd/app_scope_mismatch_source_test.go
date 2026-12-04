package cmd

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunAppScopeMismatchNamesConfiguredAppSource(t *testing.T) {
	const appInfoBody = `{"data":{"type":"appInfos","id":"info-1","attributes":{},"relationships":{"app":{"data":{"type":"apps","id":"222222222"}}}}}`
	transport := func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/appInfos/info-1" {
			return buildFailureJSONResponse(http.StatusOK, appInfoBody)
		}
		t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		return buildFailureJSONResponse(http.StatusInternalServerError, "")
	}
	command := []string{"localizations", "list", "--type", "app-info", "--app-info", "info-1"}

	for _, test := range []struct {
		name      string
		envAppID  string
		config    string
		args      []string
		wantHints []string
	}{
		{
			name:      "ASC_APP_ID",
			envAppID:  "111111111",
			args:      command,
			wantHints: []string{"ASC_APP_ID", "--app 222222222"},
		},
		{
			name:      "config default app",
			config:    `{"app_id":"111111111"}`,
			args:      command,
			wantHints: []string{"default app in your asc config", "--app 222222222"},
		},
		{
			name:     "explicit --app",
			envAppID: "333333333",
			args:     append([]string{"localizations", "list", "--app", "111111111"}, command[2:]...),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupBuildFailureOutcomeTest(t, transport)
			t.Setenv("ASC_APP_ID", test.envAppID)
			if test.envAppID == "" {
				_ = os.Unsetenv("ASC_APP_ID")
			}
			if test.config != "" {
				configPath := filepath.Join(t.TempDir(), "config.json")
				if err := os.WriteFile(configPath, []byte(test.config), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("ASC_CONFIG_PATH", configPath)
			}

			_, stderr := captureCommandOutput(t, func() {
				Run(test.args, "1.0.0")
			})

			if !strings.Contains(stderr, `app info "info-1" belongs to app "222222222", not "111111111"`) {
				t.Fatalf("stderr = %q, want the mismatch", stderr)
			}
			for _, want := range test.wantHints {
				if !strings.Contains(stderr, "Hint: ") || !strings.Contains(stderr, want) {
					t.Errorf("stderr = %q, want hint text %q", stderr, want)
				}
			}
			if len(test.wantHints) == 0 && strings.Contains(stderr, "Hint: ") {
				t.Errorf("stderr = %q, want no hint for an explicit --app", stderr)
			}
		})
	}
}
