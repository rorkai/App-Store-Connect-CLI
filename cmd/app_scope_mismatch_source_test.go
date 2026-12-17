package cmd

import (
	"cmp"
	"encoding/json"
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
		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/111111111/inAppPurchasesV2" {
			return buildFailureJSONResponse(http.StatusOK, `{"data":[],"links":{}}`)
		}
		t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		return buildFailureJSONResponse(http.StatusInternalServerError, "")
	}
	command := []string{"localizations", "list", "--type", "app-info", "--app-info", "info-1"}
	const mismatch = `app info "info-1" belongs to app "222222222", not "111111111"`

	for _, test := range []struct {
		name      string
		envAppID  string
		config    string
		args      []string
		wantCode  int
		wantErr   string
		wantHints []string
		wantJSON  string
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
			name:      "explicit --app",
			envAppID:  "333333333",
			args:      append([]string{"localizations", "list", "--app", "111111111"}, command[2:]...),
			wantHints: []string{"--app 222222222", "resource ID from app 111111111"},
		},
		{
			name:      "ASC_APP_ID in-app purchase ID outside the app",
			envAppID:  "111111111",
			args:      []string{"iap", "content", "view", "--iap-id", "2024"},
			wantCode:  ExitNotFound,
			wantErr:   `in-app purchase resource ID "2024" is not a member of selected app "111111111"`,
			wantHints: []string{"App 111111111 was selected from ASC_APP_ID because --app was not passed", "asc iap list --app APP_ID"},
		},
		{
			name:     "ASC_APP_ID JSON",
			envAppID: "111111111",
			args:     append([]string{"--error-format", "json"}, command...),
			wantJSON: configuredAppScopeMismatchJSONHint,
		},
		{
			name:     "explicit --app JSON",
			args:     append([]string{"--error-format", "json", "localizations", "list", "--app", "111111111"}, command[2:]...),
			wantJSON: appScopeMismatchJSONHint,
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

			var code int
			_, stderr := captureCommandOutput(t, func() {
				code = Run(test.args, "1.0.0")
			})
			if wantCode := cmp.Or(test.wantCode, ExitError); code != wantCode {
				t.Fatalf("exit = %d, want %d", code, wantCode)
			}

			if test.wantJSON != "" {
				var envelope struct {
					Error struct {
						Type string `json:"type"`
						Hint string `json:"hint"`
					} `json:"error"`
				}
				if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &envelope); err != nil {
					t.Fatalf("stderr = %q, want a JSON error: %v", stderr, err)
				}
				if envelope.Error.Type != "invalid_input" || envelope.Error.Hint != test.wantJSON {
					t.Errorf("error = %+v, want invalid_input with hint %q", envelope.Error, test.wantJSON)
				}
				if strings.Contains(stderr, "111111111") || strings.Contains(stderr, "222222222") {
					t.Errorf("stderr = %q, want no app IDs in the JSON error", stderr)
				}
				return
			}
			if wantErr := cmp.Or(test.wantErr, mismatch); !strings.Contains(stderr, wantErr) {
				t.Fatalf("stderr = %q, want %q", stderr, wantErr)
			}
			for _, want := range test.wantHints {
				if !strings.Contains(stderr, "Hint: ") || !strings.Contains(stderr, want) {
					t.Errorf("stderr = %q, want hint text %q", stderr, want)
				}
			}
		})
	}
}
