package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunParserJSONRecovery(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")

	const private = "private-fixture-value"
	fixtures := t.TempDir()
	entitlements := filepath.Join(fixtures, "app.entitlements")
	screenshot := filepath.Join(fixtures, "review.png")
	if err := os.WriteFile(entitlements, []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>com.private-fixture-value.flag</key><true/></dict></plist>`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(screenshot, []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, kind string
		args       []string
		want       []string
	}{
		{"curated child", "unknown_command", []string{"apps", "find"}, []string{"asc apps list --name NAME"}},
		{"unknown entitlement key", "invalid_input", []string{"bundle-ids", "capabilities", "reconcile", "plan", "--bundle", "BUNDLE_1", "--entitlements", entitlements}, []string{"--ignore-unknown"}},
		{"raw API unknown operation", "invalid_input", []string{"api", "GET", "/v1/privateFixtureValues"}, []string{"asc schema QUERY", "--allow-unknown-path"}},
		{"raw API undocumented query", "invalid_input", []string{"api", "GET", "/v1/apps", "--query", private + "=1"}, []string{`asc schema "METHOD PATH"`}},
		{"review screenshot format", "invalid_input", []string{"subscriptions", "review-screenshots", "create", "--subscription-id", "SUB_1", "--file", screenshot}, []string{"PNG or JPEG", ".png, .jpg, or .jpeg"}},
		{"cloud builds", "unknown_command", []string{"xcode-cloud", "builds"}, []string{"asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID", "asc xcode-cloud products build-runs --id PRODUCT_ID"}},
		{"cloud builds by run", "unknown_command", []string{"xcode-cloud", "builds", "--run-id", private}, []string{"asc xcode-cloud build-runs builds --run-id BUILD_RUN_ID"}},
		{"cloud workflows by product", "invalid_flag", []string{"xcode-cloud", "workflows", "list", "--product-id", private}, []string{"asc xcode-cloud products workflows --id PRODUCT_ID"}},
		{"cloud runs by product", "invalid_flag", []string{"xcode-cloud", "build-runs", "--product", private}, []string{"asc xcode-cloud products build-runs --id PRODUCT_ID"}},
		{"cloud runs by app", "invalid_flag", []string{"xcode-cloud", "build-runs", "list", "--app", private}, []string{"asc xcode-cloud workflows list --app APP_ID", "asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID"}},
		{"task fallback", "unknown_command", []string{"builds", "buils"}, []string{"asc builds list --app APP_ID"}},
		{"app ID operand", "unknown_command", []string{"versions", "123456789"}, []string{"asc versions list --app APP_ID"}},
		{"REST filter", "invalid_flag", []string{"builds", "list", "--filter", "app=" + private + ",version=1.2.3", "--sort", private}, []string{"--app APP_ID", "--version VERSION", "--build-number BUILD_NUMBER", "--sort SORT"}},
		{"unmapped REST filter", "invalid_flag", []string{"builds", "list", "--app", private, "--filter", "preReleaseVersion.version=" + private}, []string{"--version", "--build-number", "--processing-state", "--exclude-expired"}},
		{"flag spelling", "invalid_flag", []string{"versions", "list", "--vers-ion", private}, []string{"--version", "asc versions list --help"}},
		{"repeated program name", "unknown_command", []string{"asc", "builds", "list", "--app", private}, []string{"asc builds list --help"}},
		{"legacy command", "unknown_command", []string{"reviewsubmissions", "list", "--app", private}, []string{"asc review submissions list --help"}},
		{"API resource name", "unknown_command", []string{"ciBuildRuns"}, []string{"asc xcode-cloud build-runs --help", "asc xcode-cloud run --help"}},
		{"analytics date", "invalid_flag", []string{"analytics", "download", "--date", "2030-12-31"}, []string{"asc analytics view --request-id REQUEST_ID --processing-date YYYY-MM-DD", "--instance-id INSTANCE_ID", "--all-segments --output-dir OUTPUT_DIR"}},
		{"group flag placement", "invalid_input", []string{"reviews", "--stars", "1", "list", "--app", "123456789"}, []string{"--stars must be passed after", "asc reviews list"}},
		{"positional value", "invalid_input", []string{"localizations", "view", private}, []string{"asc localizations view --id"}},
		{"bool flag value", "invalid_flag", []string{"subscriptions", "pricing", "prices", "list", "--resolved=" + private}, []string{"--resolved takes true or false, or no value"}},
		{"empty bool flag value", "invalid_flag", []string{"subscriptions", "pricing", "prices", "list", "--resolved="}, []string{"--resolved takes true or false, or no value"}},
		{"unsupported output format", "invalid_input", []string{"apps", "list", "--output", "csv"}, []string{"--output must be one of: json, table, markdown."}},
		{"raw API output format after the path", "invalid_input", []string{"api", "GET", "/v1/apps", "--output", "yaml"}, []string{"--output must be one of: json."}},
		{"search output format after the query", "invalid_input", []string{"search", "upload", "build", "--output", "yaml"}, []string{"--output must be one of: json, table, markdown."}},
		{"removed flag", "invalid_flag", []string{"web", "auth", "login", "--two-factor-code=654321"}, []string{"--two-factor-code-command", "ASC_WEB_2FA_CODE_COMMAND"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			deps := shared.DefaultDeps()
			deps.IO.Out, deps.IO.ErrOut = &stdout, &stderr
			deps.Client = func() (*asc.Client, error) {
				t.Fatal("invalid input must stop before creating an API client")
				return nil, nil
			}
			args := append([]string{"--error-format", "json"}, test.args...)
			if code := RunWithDeps(args, "test-version", deps); code != ExitUsage || stdout.Len() != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
			var envelope struct {
				Version int       `json:"schema_version"`
				Error   jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode JSON error: %v", err)
			}
			if envelope.Version != 1 || envelope.Error.Type != test.kind || envelope.Error.ExitCode != ExitUsage || envelope.Error.HTTPStatus != 0 {
				t.Fatalf("incorrect envelope: %+v", envelope)
			}
			for _, raw := range []string{private, "123456789", "1.2.3", "2030-12-31", "654321"} {
				if strings.Contains(stderr.String(), raw) {
					t.Fatalf("input leaked in JSON stderr: %q", stderr.String())
				}
			}
			for _, want := range test.want {
				if !strings.Contains(envelope.Error.Hint, want) {
					t.Errorf("hint %q missing %q", envelope.Error.Hint, want)
				}
			}
		})
	}
}
