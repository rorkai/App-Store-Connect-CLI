package cmd

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/appleads"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

func TestRunOptInJSONError(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("ASC_DEFAULT_OUTPUT", "invalid")
	for _, name := range []string{"ASC_STOREKIT_ENVIRONMENT", "ASC_STOREKIT_PROFILE", "ASC_STOREKIT_ISSUER_ID", "ASC_STOREKIT_PRIVATE_KEY_PATH", "ASC_STOREKIT_PRIVATE_KEY", "ASC_STOREKIT_PRIVATE_KEY_B64", "ASC_STOREKIT_BUNDLE_ID"} {
		t.Setenv(name, "")
	}
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_STOREKIT_KEY_ID", "partial-key-id")
	t.Setenv("ASC_STOREKIT_STRICT_AUTH", "1")
	storeKitProfile := storekit.Credentials{KeyID: "PROFILE_KEY", IssuerID: "PROFILE_ISSUER", PrivateKeyPath: "/profiles/SubscriptionKey.p8", BundleID: "com.example.profile"}
	if err := storekit.StoreCredentialsConfigAt("saved", storeKitProfile, configPath); err != nil {
		t.Fatal(err)
	}
	query := filepath.Join(t.TempDir(), "query.json")
	if err := os.WriteFile(query, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	existingReport := filepath.Join(t.TempDir(), "junit.xml")
	if err := os.WriteFile(existingReport, []byte("<testsuites/>"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		args []string
		exit int
		kind string
	}{
		{"unknown command", []string{"--error-format=json", "not-a-command"}, ExitUsage, "unknown_command"},
		{"unknown group child", []string{"--error-format=json", "apps", "not-a-command"}, ExitUsage, "unknown_command"},
		{"removed group child", []string{"--error-format=json", "review", "items-get"}, ExitUsage, "unknown_command"},
		{"unknown flag", []string{"--error-format", "json", "apps", "list", "--not-a-flag"}, ExitUsage, "invalid_flag"},
		{"unknown root flag before format", []string{"--not-a-flag", "--error-format=json", "apps", "list"}, ExitUsage, "invalid_flag"},
		{"stray leaf operand", []string{"--error-format=json", "apps", "view", "123"}, ExitUsage, "invalid_input"},
		{"group flag before subcommand", []string{"--error-format", "json", "reviews", "--stars", "1", "list", "--app", "123"}, ExitUsage, "invalid_input"},
		{"literal flag query with invalid limit", []string{"--error-format=json", "search", "--output", "json", "--limit", "0", "--", "--app"}, ExitUsage, "usage_error"},
		{"missing input", []string{"--error-format=json", "metadata", "push", "--output", "json"}, ExitUsage, "required_input_missing"},
		{"missing flag reported by a validator", []string{"--error-format=json", "subscriptions", "offers", "offer-codes", "create", "--subscription-id", "123", "--name", "SPRING"}, ExitUsage, "required_input_missing"},
		{"missing flag before the usage page", []string{"--error-format=json", "iap", "create", "--app", "123", "--ref-name", "Pro", "--product-id", "com.example.pro"}, ExitUsage, "required_input_missing"},
		{"missing flag after the command name", []string{"--error-format=json", "screenshots", "reorder", "--ids", "a,b"}, ExitUsage, "required_input_missing"},
		{"invalid storekit environment", []string{"--error-format=json", "storekit", "retention-messaging", "messages", "list", "--environment", "staging"}, ExitUsage, "invalid_input"},
		{"storekit performance test outside sandbox", []string{"--error-format=json", "storekit", "retention-messaging", "performance", "view", "--request-id", "request-1", "--environment", "production"}, ExitUsage, "invalid_input"},
		{"subscription offer code environment outside its list", []string{"--error-format=json", "subscriptions", "offers", "offer-codes", "generate", "--offer-code-id", "1", "--quantity", "500", "--expiration-date", "2099-12-31", "--environment", "beta"}, ExitUsage, "invalid_input"},
		{"iap offer code environment outside its list", []string{"--error-format=json", "iap", "offer-codes", "one-time-codes", "create", "--offer-code-id", "1", "--quantity", "500", "--expiration-date", "2099-12-31", "--environment", "beta"}, ExitUsage, "invalid_input"},
		{"iap offer code without expiration date", []string{"--error-format=json", "iap", "offer-codes", "one-time-codes", "create", "--offer-code-id", "1", "--quantity", "500"}, ExitUsage, "required_input_missing"},
		{"iap offer code without quantity", []string{"--error-format=json", "iap", "offer-codes", "one-time-codes", "create", "--offer-code-id", "1", "--expiration-date", "2099-12-31"}, ExitUsage, "required_input_missing"},
		{"incomplete storekit environment credentials", []string{"--error-format=json", "storekit", "retention-messaging", "messages", "list", "--environment", "sandbox"}, ExitUsage, "required_input_missing"},
		{"storekit profile mixed with environment credentials", []string{"--error-format=json", "storekit", "retention-messaging", "messages", "list", "--environment", "sandbox", "--storekit-profile", "saved"}, ExitUsage, "conflicting_input"},
		{"both of two exclusive flags", []string{"--error-format=json", "storekit", "auth", "logout", "--name", "saved", "--all", "--confirm"}, ExitUsage, "conflicting_input"},
		{"exclusive flags with reported selector guidance", []string{"--error-format=json", "subscriptions", "offers", "introductory", "create", "--subscription-id", "8000000001", "--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1", "--territory", "USA", "--all-territories"}, ExitUsage, "conflicting_input"},
		{"flag outside the mode it needs", []string{"--error-format=json", "cloudkit", "schema", "diff", "--container", "iCloud.com.example.app", "--from", "production", "--to", "development", "--fail-on-breaking"}, ExitUsage, "conflicting_input"},
		{"ads query shape", []string{"--error-format=json", "ads", "campaigns", "find", "--file", query}, ExitError, "file_invalid_format"},
		{"ads missing file", []string{"--error-format=json", "ads", "api", "request", "--method", "POST", "--path", "v1/campaigns/query", "--file", query + ".missing"}, ExitError, "file_not_found"},
		{"legacy usage writer", []string{"--error-format=json", "profiles", "download", "--all", "--id", "X"}, ExitUsage, "usage_error"},
		{"auth", []string{"--error-format=json", "apps", "list"}, ExitAuth, "authentication_required"},
		{"unknown child with unwritable report", []string{"--error-format=json", "--report", "junit", "--report-file", existingReport, "builds", "lsit"}, ExitError, "resource_conflict"},
		{"repeated program name with unwritable report", []string{"--error-format=json", "--report", "junit", "--report-file", existingReport, "asc", "apps", "list"}, ExitError, "resource_conflict"},
		{"stray operand with unwritable report", []string{"--error-format=json", "--report", "junit", "--report-file", existingReport, "apps", "view", "123"}, ExitError, "resource_conflict"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return nil, shared.ErrMissingAuth }
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			if got := RunWithDeps(tt.args, "test-version", d); got != tt.exit {
				t.Fatalf("exit = %d, want %d, stderr = %q", got, tt.exit, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("unexpected stdout: %q", stdout.String())
			}
			var envelope struct {
				SchemaVersion int `json:"schema_version"`
				Error         struct {
					Type     string `json:"type"`
					ExitCode int    `json:"exit_code"`
					Message  string `json:"message"`
					Hint     string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("stderr must be one JSON error: %v, got %q", err, stderr.String())
			}
			if envelope.SchemaVersion != 1 || envelope.Error.Type != tt.kind || envelope.Error.ExitCode != tt.exit || envelope.Error.Message == "" || envelope.Error.Hint == "" {
				t.Fatalf("unexpected error envelope: %s", stderr.String())
			}
		})
	}
}

func TestRunJSONErrorTypesInvalidPlatformAlike(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")
	dir := t.TempDir()
	const platformHint = "--platform must be one of: IOS, MAC_OS, TV_OS, VISION_OS."
	const territoryHint = ". Use a three-letter territory ID such as USA, a two-letter code such as US, or the exact English country name. List territories with asc pricing territories list --paginate."
	for _, tt := range []struct {
		args     []string
		wantHint string
	}{
		{[]string{"apps", "info", "view", "--app", "1", "--platform", "FOO"}, platformHint},
		{[]string{"metadata", "pull", "--app", "1", "--version", "1.0", "--dir", dir, "--platform", "FOO"}, platformHint},
		{[]string{"metadata", "keywords", "audit", "--app", "1", "--version", "1.0", "--platform", "FOO"}, platformHint},
		{[]string{"localizations", "list", "--app", "1", "--version", "1.0", "--platform", "FOO"}, platformHint},
		{[]string{"versions", "list", "--app", "1", "--platform", "FOO"}, platformHint},
		{[]string{"status", "--app", "1", "--platform", "FOO"}, platformHint},
		{[]string{"builds", "wait", "--app", "1", "--build-number", "1", "--platform", "FOO"}, platformHint},
		{[]string{"product-pages", "experiments", "create", "--v2", "--app", "1", "--name", "Test", "--traffic-proportion", "25", "--platform", "FOO"}, platformHint},
		{[]string{"builds", "list", "--app", "1", "--processing-state", "FOO"}, "Pass a comma-separated --processing-state list from: VALID, PROCESSING, FAILED, INVALID, all."},
		{[]string{"nominations", "list", "--status", "DRAFT,FOO"}, "Pass a comma-separated --status list from: DRAFT, SUBMITTED, ARCHIVED."},
		{[]string{"versions", "create", "--app", "1", "--version", "1.0", "--if-exists", "FOO"}, "--if-exists must be one of: fail, skip, update."},
		{[]string{"subscriptions", "offers", "introductory", "create", "--subscription-id", "1", "--territory", "USA", "--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1", "--target-subscription-plan-type", "FOO"}, "--target-subscription-plan-type must be one of: MONTHLY, UPFRONT."},
		{[]string{"subscriptions", "setup", "--group-id", "1", "--reference-name", "Pro", "--product-id", "pro", "--territories", "USA,EU"}, "Check the value of --territories" + territoryHint},
		{[]string{"subscriptions", "setup", "--group-id", "1", "--reference-name", "Pro", "--product-id", "pro", "--price-territory", "EU"}, "Check the value of --price-territory" + territoryHint},
		{[]string{"iap", "pricing", "availability", "set", "--iap-id", "1", "--territories", "all"}, "Check the value of --territories" + territoryHint},
		{[]string{"iap", "offer-codes", "create", "--iap-id", "1", "--name", "Spring", "--prices", "EU:1"}, "Check the value of --prices" + territoryHint},
		{[]string{"pricing", "availability", "edit", "--app", "1", "--territory", "EU", "--available", "true"}, "Check the value of --territory" + territoryHint},
	} {
		t.Run(strings.Join(tt.args[:2], " "), func(t *testing.T) {
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return nil, shared.ErrMissingAuth }
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			if got := RunWithDeps(append([]string{"--error-format=json"}, tt.args...), "test-version", d); got != ExitUsage {
				t.Fatalf("exit = %d, want %d, stderr = %q", got, ExitUsage, stderr.String())
			}
			var envelope struct {
				Error struct {
					Type string `json:"type"`
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("stderr must be one JSON error: %v, got %q", err, stderr.String())
			}
			if envelope.Error.Type != "invalid_input" || envelope.Error.Hint != tt.wantHint {
				t.Fatalf("error = %+v, want invalid_input with hint %q", envelope.Error, tt.wantHint)
			}
		})
	}
}

func TestRunJSONErrorForKeychainApprovalNamesWorkingRecoveries(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) {
		return nil, shared.UnreadableKeychainError(auth.WrapKeychainAccessError(auth.ErrKeychainInteractionNotAllowed, "asc auth status --validate", ""))
	}
	var stdout, stderr bytes.Buffer
	d.IO.Out, d.IO.ErrOut = &stdout, &stderr

	exit := RunWithDeps([]string{"--error-format=json", "apps", "list"}, "test-version", d)

	var envelope struct {
		Error struct {
			Type string `json:"type"`
			Hint string `json:"hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatalf("stderr must be one JSON error: %v, got %q", err, stderr.String())
	}
	hint := envelope.Error.Hint
	if exit != ExitAuth || envelope.Error.Type != "dependency_failed" {
		t.Fatalf("exit = %d, type = %q, want %d and dependency_failed", exit, envelope.Error.Type, ExitAuth)
	}
	// Bypassing the keychain cannot recover here: this failure is reported only
	// after the config file had no copy of the key.
	if !strings.Contains(hint, "asc auth status --validate") || !strings.Contains(hint, "ASC_PRIVATE_KEY_PATH") || !strings.Contains(hint, "ASC_KEY_TYPE=individual") || strings.Contains(hint, "ASC_BYPASS_KEYCHAIN") || strings.Contains(hint, auth.APIKeysURL) {
		t.Fatalf("hint = %q, want the approval command or environment credentials, not a keychain bypass or a new API key", hint)
	}
}

func TestRunMediaUploadModeConflictJSONGuidance(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	for _, args := range [][]string{
		{"video-previews", "upload", "--version-localization", "fixture-localization", "--path", "fixture.mov", "--device-type", "IPHONE_65", "--dry-run"},
		{"screenshots", "upload", "--app", "123456789", "--version-localization", "fixture-localization", "--path", "fixture.png", "--device-type", "IPHONE_65", "--dry-run"},
		{"screenshots", "plan", "--app", "123456789", "--version", "1.2.3"},
		{"screenshots", "apply", "--app", "123456789", "--version", "1.2.3", "--confirm"},
	} {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) {
				t.Fatal("conflicting upload modes must be rejected before creating an API client")
				return nil, nil
			}
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			flags := append([]string{"--error-format=json"}, args...)
			flags = append(flags, "--skip-existing", "--replace")
			if code := RunWithDeps(flags, "test-version", d); code != ExitUsage || stdout.Len() != 0 {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr.String(), err)
			}
			if envelope.Error.Type != "usage_error" || envelope.Error.ExitCode != ExitUsage {
				t.Fatalf("unexpected error envelope: %+v", envelope.Error)
			}
			if hint := envelope.Error.Hint; !strings.Contains(hint, "--skip-existing") || !strings.Contains(hint, "--replace") || !strings.Contains(hint, "keep existing media") {
				t.Fatalf("missing upload-mode guidance: %q", hint)
			}
		})
	}
}

func TestRunSchemaOutputJSONHint(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	for _, args := range [][]string{
		{"--output", "DO_NOT_PRINT", "apps"},
		{"apps", "--output=DO_NOT_PRINT"},
	} {
		d := shared.DefaultDeps()
		var stdout, stderr bytes.Buffer
		d.IO.Out, d.IO.ErrOut = &stdout, &stderr
		code := RunWithDeps(append([]string{"--error-format=json", "schema"}, args...), "test", d)
		var result struct{ Error jsonError }
		if code != ExitUsage || stdout.Len() != 0 || json.Unmarshal(stderr.Bytes(), &result) != nil || strings.Contains(stderr.String(), "DO_NOT_PRINT") {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
		}
		if hint := result.Error.Hint; !strings.Contains(hint, "omit --output") || !strings.Contains(hint, "--pretty") {
			t.Errorf("%v: missing schema output guidance in %q", args, hint)
		}
	}
}

func TestRunAppsInfoVersionPlatformJSONHint(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	for _, args := range [][]string{
		{"view", "--app", "100000001", "--version", "1.2.3"},
		{"edit", "--app", "100000001", "--version", "1.2.3", "--platform", "IOS,MAC_OS", "--dry-run"},
	} {
		d := shared.DefaultDeps()
		var stdout, stderr bytes.Buffer
		d.IO.Out, d.IO.ErrOut = &stdout, &stderr
		code := RunWithDeps(append([]string{"--error-format=json", "apps", "info"}, args...), "test", d)
		var result struct{ Error jsonError }
		if code != ExitUsage || stdout.Len() != 0 || json.Unmarshal(stderr.Bytes(), &result) != nil || result.Error.Type != "required_input_missing" {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
		}
		if hint := result.Error.Hint; !strings.Contains(hint, "--platform") || !strings.Contains(hint, "--version") {
			t.Errorf("%v: missing platform guidance in %q", args, hint)
		}
	}
}

func TestRunMissingReportVendorJSONGuidance(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_VENDOR_NUMBER", "")
	t.Setenv("ASC_ANALYTICS_VENDOR_NUMBER", "")
	t.Setenv("DO_NOT_TRACK", "1")
	for _, command := range [][]string{{"analytics", "sales"}, {"finance", "reports"}} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			d := shared.DefaultDeps()
			d.ClientWithTimeout = func(time.Duration) (*asc.Client, error) {
				t.Fatal("missing vendor must be rejected before creating an API client")
				return nil, nil
			}
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			args := append([]string{"--error-format=json"}, command...)
			if code := RunWithDeps(args, "test-version", d); code != ExitUsage || stdout.Len() != 0 {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr.String(), err)
			}
			if envelope.Error.Type != "required_input_missing" || envelope.Error.ExitCode != ExitUsage || envelope.Error.HTTPStatus != 0 {
				t.Fatalf("unexpected error envelope: %+v", envelope.Error)
			}
			hint := envelope.Error.Hint
			if !strings.Contains(hint, "Reports section of App Store Connect") || !strings.Contains(hint, "--vendor") || !strings.Contains(hint, "ASC_VENDOR_NUMBER") {
				t.Fatalf("missing vendor recovery guidance: %s", hint)
			}
		})
	}
}

func TestRunRefusedFlagJSONHintNamesFlag(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	for _, tc := range []struct {
		args []string
		kind string
		want string
	}{
		{args: []string{"builds", "add-groups", "--build-id", "BUILD_ID"}, kind: "required_input_missing", want: "Pass --group."},
		{args: []string{"versions", "view"}, kind: "required_input_missing", want: "Pass --version-id."},
		{args: []string{"screenshots", "upload", "--version-localization", "LOC_123", "--path", "shots", "--device-type", "IPHONE_65", "--concurrency", "0"}, kind: "invalid_input", want: "Check the value of --concurrency."},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			d := shared.DefaultDeps()
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			code := RunWithDeps(append([]string{"--error-format=json"}, tc.args...), "test", d)
			var result struct{ Error jsonError }
			if code != ExitUsage || stdout.Len() != 0 || json.Unmarshal(stderr.Bytes(), &result) != nil || result.Error.Type != tc.kind {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if !strings.HasPrefix(result.Error.Hint, tc.want) {
				t.Fatalf("hint = %q, want it to start with %q", result.Error.Hint, tc.want)
			}
		})
	}
}

// Catches local screenshot commands failing in JSON mode without saying which
// input is missing or that Koubou needs setup.
func TestRunScreenshotFrameJSONHints(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(dir, "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("PATH", dir)
	input := filepath.Join(dir, "home.png")
	if err := os.WriteFile(input, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	frame := []string{"screenshots", "frame", "--device", "iphone-air", "--output-dir", filepath.Join(dir, "framed")}
	for _, tc := range []struct {
		name, kou string
		args      []string
		wantType  string
		wantHint  string
	}{
		{name: "missing input", args: append(frame[:len(frame):len(frame)], "--input", missing), wantType: "file_not_found", wantHint: "--input names"},
		{name: "missing input directory", args: append(frame[:len(frame):len(frame)], "--input-dir", missing, "--output-dir", dir), wantType: "file_not_found", wantHint: "--input-dir names"},
		{name: "missing framed directory", args: []string{"screenshots", "review-generate", "--framed-dir", missing}, wantType: "file_not_found", wantHint: "--framed-dir names"},
		{name: "Koubou not installed", args: append(frame[:len(frame):len(frame)], "--input", input), wantType: "dependency_failed", wantHint: "pip install koubou=="},
		{name: "unsupported Koubou", kou: "echo kou 0.1.0", args: append(frame[:len(frame):len(frame)], "--input", input), wantType: "dependency_failed", wantHint: "Install the supported Koubou version"},
		{name: "device frames not downloaded", kou: `[ "$1" = --version ] && echo kou 0.21.0`, args: append(frame[:len(frame):len(frame)], "--input", input), wantType: "dependency_failed", wantHint: "Run `kou setup-frames` with network access"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.kou != "" {
				if runtime.GOOS == "windows" {
					t.Skip("POSIX kou fixture")
				}
				bin := t.TempDir()
				t.Setenv("PATH", bin)
				if err := os.WriteFile(filepath.Join(bin, "kou"), []byte("#!/bin/sh\n"+tc.kou+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			d := shared.DefaultDeps()
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			code := RunWithDeps(append([]string{"--error-format=json"}, tc.args...), "test", d)
			var result struct{ Error jsonError }
			line := stderr.String()[max(0, strings.LastIndex(stderr.String(), `{"schema_version"`)):]
			if err := json.Unmarshal([]byte(line), &result); err != nil {
				t.Fatalf("decode %q: %v", stderr.String(), err)
			}
			if code != ExitError || result.Error.Type != tc.wantType || !strings.Contains(result.Error.Hint, tc.wantHint) {
				t.Fatalf("exit=%d error=%+v, want type %q and hint %q", code, result.Error, tc.wantType, tc.wantHint)
			}
		})
	}
}

func TestRunSubscriptionDescriptionLengthJSONGuidance(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	description := strings.Repeat("private-description", 4)
	deps := shared.DefaultDeps()
	calls := 0
	deps.Client = func() (*asc.Client, error) {
		calls++
		return nil, shared.ErrMissingAuth
	}
	var stdout, stderr bytes.Buffer
	deps.IO.Out, deps.IO.ErrOut = &stdout, &stderr
	args := []string{"--error-format=json", "subscriptions", "setup", "--group-id", "group", "--reference-name", "Pro", "--product-id", "com.example.pro", "--subscription-period", "ONE_MONTH", "--locale", "en-US", "--display-name", "Pro", "--description", description}
	if got := RunWithDeps(args, "test-version", deps); got != ExitUsage || stdout.Len() != 0 || calls != 0 {
		t.Fatalf("exit=%d stdout=%q stderr=%q client calls=%d", got, stdout.String(), stderr.String(), calls)
	}
	var envelope struct {
		Error jsonError `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatalf("decode stderr %q: %v", stderr.String(), err)
	}
	if envelope.Error.Type != "invalid_input" || envelope.Error.ExitCode != ExitUsage || envelope.Error.Hint != "Shorten --description to at most 55 characters, then retry." {
		t.Fatalf("unexpected length guidance: %+v", envelope.Error)
	}
	if strings.Contains(stderr.String(), "private-description") {
		t.Fatalf("JSON stderr contains the supplied value: %q", stderr.String())
	}
}

func TestRunReviewDetailsFileDiagnostics(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")

	dir := t.TempDir()
	invalid := filepath.Join(dir, "invalid-review.json")
	if err := os.WriteFile(invalid, []byte(`{"private_fixture_field":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty-review.json")
	password := filepath.Join(dir, "password-review.json")
	t.Setenv("ASC_PRIVATE_REVIEW_PASSWORD", "")
	if err := os.Unsetenv("ASC_PRIVATE_REVIEW_PASSWORD"); err != nil {
		t.Fatal(err)
	}
	envPassword := filepath.Join(dir, "env-password-review.json")
	syntax := filepath.Join(dir, "syntax-review.json")
	wantDetail := map[string]string{
		invalid: "Remove the 1 unsupported field from --file",
		syntax:  "Fix the JSON syntax at line 3, column 2 of --file.",
	}
	for path, payload := range map[string]string{
		empty:       `{}`,
		password:    `{"demoAccountPassword":"private-password-fixture"}`,
		envPassword: `{"demoAccountPassword":"@env:ASC_PRIVATE_REVIEW_PASSWORD"}`,
		syntax:      "{\n \"notes\": \"private\"\n \"contactPhone\": \"1\"\n}",
	} {
		if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dirFile := filepath.Join(dir, "private-review-dir")
	if err := os.Mkdir(dirFile, 0o755); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(dir, "private-unreadable-review.json")
	if err := os.WriteFile(unreadable, []byte(`{}`), 0o000); err != nil {
		t.Fatal(err)
	}
	metadataDir := filepath.Join(dir, "private-metadata-dir")
	ageRatingDir := filepath.Join(metadataDir, "age-rating.json")
	if err := os.MkdirAll(ageRatingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		command string
		path    string
		kind    shared.DiagnosticCode
		exit    int
		args    []string
	}{
		{"missing file", "plan", filepath.Join(dir, "missing-review.json"), shared.DiagnosticFileNotFound, ExitUsage, nil},
		{"plan schema", "plan", invalid, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"set schema", "set", invalid, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"plan syntax", "plan", syntax, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"plan empty", "plan", empty, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"set empty", "set", empty, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"plan password", "plan", password, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"set password", "set", password, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"plan env password", "plan", envPassword, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"set env password", "set", envPassword, shared.DiagnosticFileInvalidFormat, ExitUsage, nil},
		{"plan directory", "plan", dirFile, shared.DiagnosticInvalidInput, ExitError, nil},
		{"plan permission denied", "plan", unreadable, shared.DiagnosticFilePermissionDenied, ExitError, nil},
		{"metadata plan age-rating directory", "", ageRatingDir, shared.DiagnosticInvalidInput, ExitError, []string{"--error-format=json", "metadata", "plan", "--app", "123", "--version", "1.2.3", "--dir", metadataDir, "--include", "age-rating"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.kind == shared.DiagnosticFilePermissionDenied && os.Geteuid() == 0 {
				t.Skip("root ignores 0000 file permissions")
			}
			deps := shared.DefaultDeps()
			deps.Client = func() (*asc.Client, error) {
				t.Fatal("review file must be validated before making an API client")
				return nil, nil
			}
			var stdout, stderr bytes.Buffer
			deps.IO.Out, deps.IO.ErrOut = &stdout, &stderr
			args := test.args
			if args == nil {
				args = []string{"--error-format=json", "review", "details", test.command, "--version-id", "fixture-version", "--file", test.path}
			}
			if got := RunWithDeps(args, "test-version", deps); got != test.exit || stdout.Len() != 0 {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", got, stdout.String(), stderr.String())
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode stderr %q: %v", stderr.String(), err)
			}
			if envelope.Error.Type != string(test.kind) || envelope.Error.ExitCode != test.exit {
				t.Fatalf("error = %+v, want %s with exit %d", envelope.Error, test.kind, test.exit)
			}
			if test.kind == shared.DiagnosticFileInvalidFormat {
				for _, recovery := range []string{"--file", "JSON object", "asc review details plan --help", "@env:", "@file:"} {
					if !strings.Contains(envelope.Error.Hint, recovery) {
						t.Fatalf("schema hint must explain %q: %+v", recovery, envelope.Error)
					}
				}
				if detail := wantDetail[test.path]; !strings.HasPrefix(envelope.Error.Hint, detail) {
					t.Fatalf("schema hint must start with %q: %+v", detail, envelope.Error)
				}
			}
			if strings.Contains(stderr.String(), filepath.Base(test.path)) || strings.Contains(stderr.String(), "private") {
				t.Fatalf("JSON stderr contains private file details: %q", stderr.String())
			}
		})
	}
}

func TestRunJSONErrorFormatPreservesTerminalStdout(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "")
	if err := os.Unsetenv("NO_COLOR"); err != nil {
		t.Fatal(err)
	}
	var outputs []string
	for _, format := range []string{"text", "json"} {
		d := shared.DefaultDeps()
		var stdout, stderr bytes.Buffer
		d.IO.Out, d.IO.ErrOut = &stdout, &stderr
		d.IO.StdoutTTY, d.IO.StderrTTY = true, true
		if code := RunWithDeps([]string{"--error-format", format, "telemetry", "status", "--output", "table"}, "test-version", d); code != ExitSuccess {
			t.Fatalf("%s exit = %d, stderr = %q", format, code, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("%s stderr = %q, want empty", format, stderr.String())
		}
		outputs = append(outputs, stdout.String())
	}
	if !strings.Contains(outputs[0], "\x1b[1mTELEMETRY\x1b[22m") {
		t.Fatalf("text mode omitted terminal section styling: %q", outputs[0])
	}
	if outputs[1] != outputs[0] {
		t.Fatalf("JSON error mode changed terminal stdout: got %q, want %q", outputs[1], outputs[0])
	}
}

func TestRunRejectsInvalidErrorFormatBeforeExecution(t *testing.T) {
	t.Setenv("DO_NOT_TRACK", "1")
	d := shared.DefaultDeps()
	d.Client = func() (*asc.Client, error) {
		t.Fatal("invalid error format must be rejected before creating a client")
		return nil, nil
	}
	var stderr bytes.Buffer
	d.IO.ErrOut = &stderr
	if got := RunWithDeps([]string{"--error-format", "yaml", "apps", "list"}, "test-version", d); got != ExitUsage {
		t.Fatalf("exit = %d, want %d", got, ExitUsage)
	}
	if got := stderr.String(); got != "Error: --error-format requires text or json. Place it before the subcommand.\n" {
		t.Fatalf("unexpected stderr: %q", got)
	}
}

func TestJSONErrorOmitsUnreviewedTextHint(t *testing.T) {
	var stderr bytes.Buffer
	err := &shared.HintedError{Err: errors.New("private-provider-detail"), Hint: "private-text-only-hint"}
	writeJSONError(&stderr, ExitError, "", "", err, "")

	var envelope struct {
		Error jsonError `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatalf("decode JSON error: %v", err)
	}
	if envelope.Error.ExitCode != ExitError || envelope.Error.Type != "command_failed" ||
		strings.Contains(stderr.String(), "private-provider-detail") || strings.Contains(stderr.String(), "private-text-only-hint") {
		t.Fatalf("unexpected envelope: %s", stderr.String())
	}
}

func TestJSONErrorReportsProviderRetryAfter(t *testing.T) {
	_, notaryWrite := asc.RetryIdempotent(t.Context(), http.MethodPost, func() (struct{}, error) {
		return struct{}{}, &asc.RetryableError{Err: &asc.APIError{StatusCode: http.StatusTooManyRequests}, RetryAfter: 30 * time.Second}
	})
	if _, ok := errors.AsType[*asc.RetryableError](notaryWrite); ok {
		t.Fatalf("terminal error is still retryable: %#v", notaryWrite)
	}
	t.Setenv("ASC_MAX_RETRIES", "0")
	asc.ResetConfigCacheForTest()
	t.Cleanup(asc.ResetConfigCacheForTest)
	adsTokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer adsTokenServer.Close()
	adsKeyPath := filepath.Join(t.TempDir(), "ads.p8")
	writeRunTestECDSAPEM(t, adsKeyPath)
	adsClient, err := appleads.NewClient(appleads.Credentials{ClientID: "CLIENT", TeamID: "TEAM", KeyID: "KEY", PrivateKeyPath: adsKeyPath}, appleads.WithTokenURL(adsTokenServer.URL), appleads.WithHTTPClient(adsTokenServer.Client()))
	if err != nil {
		t.Fatal(err)
	}
	_, adsToken := adsClient.AccessToken(t.Context())
	if _, ok := errors.AsType[*asc.RetryableError](adsToken); ok {
		t.Fatalf("terminal Apple Ads token error is still retryable: %#v", adsToken)
	}
	tests := []struct {
		name string
		err  error
		want int64
	}{
		{name: "shared retry error", err: &asc.RetryableError{Err: errors.New("rate limited"), RetryAfter: 1500 * time.Millisecond}, want: 2},
		{name: "StoreKit", err: &storekit.APIError{StatusCode: http.StatusTooManyRequests, RetryAfter: time.Now().Add(90 * time.Second)}, want: 90},
		{name: "CloudKit management", err: &cloudkit.APIError{StatusCode: http.StatusServiceUnavailable, RetryAfterSeconds: 30}, want: 30},
		{name: "CloudKit Web Services", err: &cloudkit.WebServicesError{StatusCode: http.StatusServiceUnavailable, RetryAfter: 2500 * time.Millisecond}, want: 3},
		{name: "terminal provider error from a single-attempt write", err: notaryWrite, want: 30},
		{name: "terminal Apple Ads token error", err: adsToken, want: 30},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			writeJSONError(&stderr, ExitError, "", "", tt.err, "")
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode JSON error: %v", err)
			}
			if envelope.Error.RetryAfterSeconds != tt.want {
				t.Fatalf("retry_after_seconds = %d, want %d: %s", envelope.Error.RetryAfterSeconds, tt.want, stderr.String())
			}
		})
	}
}

func TestRunAnalyticsViewRateLimitAdvice(t *testing.T) {
	const requestID = "11111111-1111-1111-1111-111111111111"
	for _, tt := range []struct {
		name           string
		header         [2]string
		wantText       string
		avoidText      string
		wantHint       string
		wantRetryAfter int64
	}{
		{name: "hourly limit used up", header: [2]string{"X-Rate-Limit", "user-hour-lim:3500;user-hour-rem:0;"}, wantText: "hourly request limit of 3500 is used up", wantHint: "asc quota"},
		{name: "Retry-After above the cap", header: [2]string{"Retry-After", "90"}, wantText: "asked to wait 1m30s, exceeding the 30s retry cap", avoidText: "ASC_BASE_DELAY", wantHint: "reported delay", wantRetryAfter: 90},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "3")
			t.Setenv("ASC_MAX_DELAY", "30s")
			t.Setenv("ASC_TIMEOUT", "5m")
			requests := 0
			handler := func(w http.ResponseWriter, _ *http.Request) {
				requests++
				w.Header().Set(tt.header[0], tt.header[1])
				w.WriteHeader(http.StatusTooManyRequests)
				fmt.Fprint(w, `{"errors":[{"status":"429","code":"RATE_LIMIT_EXCEEDED","title":"The request rate limit has been reached."}]}`)
			}
			text := runSubscriptionPricingCommand(t, handler, "analytics", "view", "--request-id", requestID)
			if requests != 1 || !strings.Contains(text.stderr, tt.wantText) || (tt.avoidText != "" && strings.Contains(text.stderr, tt.avoidText)) {
				t.Fatalf("requests = %d, stderr = %q, want one request, %q and not %q", requests, text.stderr, tt.wantText, tt.avoidText)
			}

			run := runSubscriptionPricingCommand(t, handler, "--error-format", "json", "analytics", "view", "--request-id", requestID)
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(run.stderr), &envelope); err != nil {
				t.Fatalf("decode JSON error: %v: %q", err, run.stderr)
			}
			if got := envelope.Error; got.Type != "rate_limited" || got.RetryAfterSeconds != tt.wantRetryAfter || !strings.Contains(got.Hint, tt.wantHint) {
				t.Fatalf("JSON error = %+v, want hint %q and retry_after_seconds %d", got, tt.wantHint, tt.wantRetryAfter)
			}
		})
	}
}

func TestJSONScopedRecoveryRetainsBearerRenewal(t *testing.T) {
	const recovery = "Verify the upload before using the retry receipt."
	var stderr bytes.Buffer
	err := shared.WithJSONRecoveryHint(asc.ErrBearerTokenExpired, recovery)
	writeJSONError(&stderr, ExitAuth, "", "asc screenshots upload", err, "")
	var envelope struct {
		Error jsonError `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Error.ExitCode != ExitAuth || !strings.Contains(envelope.Error.Hint, recovery) || !strings.Contains(envelope.Error.Hint, "Set ASC_BEARER_TOKEN to a new token") {
		t.Fatalf("JSON error lost retry or renewal guidance: %s", stderr.String())
	}
}

func TestRunLegacyRemovedCommandsPreserveJSONRecoveryHint(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")

	for _, tc := range []struct {
		name     string
		args     []string
		wantHint string
	}{
		{"apps create", []string{"apps", "create"}, "asc web apps create"},
		{"review items-get", []string{"review", "items-get"}, "asc review items list --submission SUBMISSION_ID"},
		{"review items view", []string{"review", "items", "view"}, "asc review items list --submission SUBMISSION_ID"},
		{"submit create", []string{"submit", "create"}, "asc review submit"},
		{"submit preflight", []string{"submit", "preflight"}, "asc validate"},
		{"ads v5 campaigns list", []string{"ads", "v5", "campaigns", "list"}, "asc ads campaigns find"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := shared.DefaultDeps()
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			args := append([]string{"--error-format=json"}, tc.args...)
			if got := RunWithDeps(args, "test-version", d); got != ExitUsage {
				t.Fatalf("exit = %d, want %d, stderr = %q", got, ExitUsage, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Fatalf("unexpected stdout: %q", stdout.String())
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode JSON error: %v, got %q", err, stderr.String())
			}
			if envelope.Error.Type != "unknown_command" || !strings.Contains(envelope.Error.Hint, tc.wantHint) {
				t.Fatalf("unexpected envelope %+v, want hint containing %q", envelope.Error, tc.wantHint)
			}
		})
	}
}

func TestRunMetadataInitOverwriteDiagnostics(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")

	dir := filepath.Join(t.TempDir(), "secret-metadata-dir")
	appInfoDir := filepath.Join(dir, "app-info")
	if err := os.MkdirAll(appInfoDir, 0o755); err != nil {
		t.Fatalf("mkdir app-info: %v", err)
	}
	if err := os.WriteFile(filepath.Join(appInfoDir, "en-US.json"), []byte(`{"name":"App"}`), 0o644); err != nil {
		t.Fatalf("write existing file: %v", err)
	}

	d := shared.DefaultDeps()
	var stdout, stderr bytes.Buffer
	d.IO.Out, d.IO.ErrOut = &stdout, &stderr
	if got := RunWithDeps([]string{"--error-format=json", "metadata", "init", "--dir", dir, "--locale", "en-US"}, "test-version", d); got != ExitError {
		t.Fatalf("exit = %d, want %d, stderr = %q", got, ExitError, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
	var envelope struct {
		Error jsonError `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatalf("decode JSON error: %v, got %q", err, stderr.String())
	}
	if envelope.Error.Type != "state_not_ready" || envelope.Error.ExitCode != ExitError || envelope.Error.Message != "The command could not finish." {
		t.Fatalf("unexpected error envelope: %+v", envelope.Error)
	}
	if !strings.Contains(envelope.Error.Hint, "--force") || !strings.Contains(envelope.Error.Hint, "asc metadata pull") {
		t.Fatalf("JSON hint missing recovery actions: %q", envelope.Error.Hint)
	}
	if strings.Contains(stderr.String(), "secret-metadata-dir") {
		t.Fatalf("JSON error leaked local path: %q", stderr.String())
	}
}

func TestRunScreenshotsListPaginationJSONHint(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	d := shared.DefaultDeps()
	var stdout, stderr bytes.Buffer
	d.IO.Out, d.IO.ErrOut = &stdout, &stderr
	args := []string{"--error-format=json", "screenshots", "list", "--version", "version-1", "--limit", "10"}
	code := RunWithDeps(args, "test", d)
	var result struct{ Error jsonError }
	if code != ExitUsage || stdout.Len() != 0 || json.Unmarshal(stderr.Bytes(), &result) != nil || result.Error.Type != "usage_error" || result.Error.ExitCode != ExitUsage {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	hint := result.Error.Hint
	if !strings.Contains(hint, "--limit") || !strings.Contains(hint, "--set-id") || strings.Contains(hint, "--fields") || strings.Contains(hint, "version-1") {
		t.Fatalf("unexpected pagination guidance: %q", hint)
	}
}

func TestRunScreenshotsUploadValidationJSONRecoveryHint(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")

	base := []string{"--error-format=json", "screenshots", "upload"}
	for _, tc := range []struct {
		name         string
		args         []string
		kind         string
		wantHints    []string
		withoutHints []string
	}{
		{"missing upload selector", []string{}, "required_input_missing", []string{"--version-localization VERSION_LOCALIZATION_ID", "--app APP_ID", "--version ", "--version-id", "without --path", "--resume ARTIFACT_PATH", "--device-type DEVICE_TYPE"}, nil},
		{"missing upload selector dry run", []string{"--dry-run"}, "required_input_missing", []string{"--version-localization VERSION_LOCALIZATION_ID", "--app APP_ID", "--version ", "--version-id"}, []string{"--resume"}},
		{"missing upload selector replace dry run", []string{"--replace", "--dry-run"}, "required_input_missing", []string{"(--app APP_ID or ASC_APP_ID) and either --version-localization VERSION_LOCALIZATION_ID", "--version VERSION", "--version-id VERSION_ID"}, []string{"--resume"}},
		{"missing upload selector skip existing", []string{"--skip-existing"}, "required_input_missing", []string{"--version-localization VERSION_LOCALIZATION_ID", "--app APP_ID", "--version ", "--version-id"}, []string{"--resume"}},
		{"missing upload selector max screenshots", []string{"--max-screenshots", "3"}, "required_input_missing", []string{"--version-localization VERSION_LOCALIZATION_ID", "--app APP_ID", "--version ", "--version-id"}, []string{"--resume"}},
		{"locale with version localization", []string{"--version-localization", "LOC_ID", "--locale", "en-US"}, "conflicting_input", []string{"--locale", "--version-localization", "--app", "--version"}, nil},
		{"asset library locale with version localization", []string{"--asset-library", "--version-localization", "LOC_ID", "--locale", "en-US"}, "conflicting_input", []string{"--asset-library", "--version-localization", "Omit --locale"}, []string{"--app", "--version ", "--version-id"}},
		{"missing device", []string{"--version-localization", "LOC_ID", "--path", "./shots"}, "required_input_missing", []string{"--device-type", "asc screenshots sizes --all"}, nil},
		{"unsupported device", []string{"--version-localization", "LOC_ID", "--path", "./shots", "--device-type", "UNKNOWN_DEVICE"}, "invalid_input", []string{"--device-type", "asc screenshots sizes --all"}, nil},
		{"resume missing device", []string{"--resume", "receipt.json", "--app", "100", "--version-localization", "LOC_ID"}, "required_input_missing", []string{"--device-type", "asc screenshots sizes --all"}, nil},
		{"resume unsupported device", []string{"--resume", "receipt.json", "--app", "100", "--version-localization", "LOC_ID", "--device-type", "UNKNOWN_DEVICE"}, "invalid_input", []string{"--device-type", "asc screenshots sizes --all"}, nil},
		{"replace with conflicting version", []string{"--version-localization", "LOC_ID", "--app", "100", "--version", "1.2", "--replace"}, "conflicting_input", []string{"--version-localization", "--version", "keep --app"}, nil},
		{"append with version", []string{"--version-localization", "LOC_ID", "--app", "100", "--version", "1.2"}, "conflicting_input", []string{"--version-localization", "omit --version"}, nil},
		{"replace without confirm", []string{"--version-localization", "LOC_ID", "--replace"}, "required_input_missing", []string{"--replace --dry-run", "--replace --confirm"}, nil},
		{"confirm without replace", []string{"--version-localization", "LOC_ID", "--confirm"}, "invalid_input", []string{"Remove --confirm", "--replace"}, nil},
		{"multiple locales", []string{"--app", "100", "--version", "1.2", "--locale", "en-US,fr-FR"}, "invalid_input", []string{"--locale", "--path", "subdirectories"}, nil},
		{"invalid locale", []string{"--app", "100", "--version", "1.2", "--locale", "invalid"}, "invalid_input", []string{"--locale", "en-US"}, nil},
		{"missing version", []string{"--app", "100", "--locale", "en-US"}, "required_input_missing", []string{"--version ", "--version-id"}, nil},
		{"both version selectors", []string{"--app", "100", "--version", "1.2", "--version-id", "VERSION_ID"}, "conflicting_input", []string{"--version ", "--version-id"}, nil},
		{"version without app", []string{"--version", "1.2.3"}, "required_input_missing", []string{"--app", "ASC_APP_ID", "--version-localization"}, nil},
		{"replace version without app", []string{"--version", "1.2", "--replace", "--dry-run"}, "required_input_missing", []string{"--app", "ASC_APP_ID", "configure a default app"}, nil},
		{"replace locale without app", []string{"--locale", "en-US", "--replace", "--dry-run"}, "required_input_missing", []string{"--app", "ASC_APP_ID", "configure a default app"}, nil},
		{"replace without app", []string{"--version-localization", "LOC_ID", "--replace", "--dry-run"}, "required_input_missing", []string{"--app", "ASC_APP_ID"}, nil},
		{"replace with app name", []string{"--app", "My App", "--version-localization", "LOC_ID", "--replace", "--dry-run"}, "invalid_input", []string{"numeric", "asc apps list"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := shared.DefaultDeps()
			var stdout, stderr bytes.Buffer
			d.IO.Out, d.IO.ErrOut = &stdout, &stderr
			args := append(append([]string{}, base...), tc.args...)
			if !slices.Contains(args, "--resume") && !slices.Contains(args, "--path") {
				args = append(args, "--path", "./shots", "--device-type", "IPHONE_65")
			}
			if got := RunWithDeps(args, "test-version", d); got != ExitUsage {
				t.Fatalf("exit = %d, want %d, stderr = %q", got, ExitUsage, stderr.String())
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode JSON error: %v, got %q", err, stderr.String())
			}
			if envelope.Error.Type != tc.kind {
				t.Fatalf("type = %q, want %q", envelope.Error.Type, tc.kind)
			}
			for _, want := range tc.wantHints {
				if !strings.Contains(envelope.Error.Hint, want) {
					t.Fatalf("hint = %q, want it to contain %q", envelope.Error.Hint, want)
				}
			}
			for _, unwanted := range tc.withoutHints {
				if strings.Contains(envelope.Error.Hint, unwanted) {
					t.Fatalf("hint = %q, unexpected %q", envelope.Error.Hint, unwanted)
				}
			}
			if stdout.Len() != 0 || strings.Contains(stderr.String(), "UNKNOWN_DEVICE") || strings.Contains(stderr.String(), "LOC_ID") || strings.Contains(stderr.String(), "My App") {
				t.Fatalf("JSON error leaked invocation values: %q", stderr.String())
			}

			text := shared.DefaultDeps()
			var textErr bytes.Buffer
			text.IO.Out, text.IO.ErrOut = io.Discard, &textErr
			if got := RunWithDeps(args[1:], "test-version", text); got != ExitUsage {
				t.Fatalf("text exit = %d, want %d, stderr = %q", got, ExitUsage, textErr.String())
			}
			if got := strings.Count(textErr.String(), envelope.Error.Hint); got > 1 || got == 0 && !strings.Contains(textErr.String(), "\nHint: ") {
				t.Fatalf("text stderr shows the JSON hint %d times and no other hint: hint = %q, stderr = %q", got, envelope.Error.Hint, textErr.String())
			}
		})
	}
}

func TestRunValidateAndSalesDiagnosticsJSONRecovery(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_VENDOR_NUMBER", "")
	t.Setenv("ASC_ANALYTICS_VENDOR_NUMBER", "")
	t.Setenv("DO_NOT_TRACK", "1")

	emptyShotsDir := t.TempDir()
	metaDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(metaDir, "app-info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(metaDir, "app-info", "en-US.json"), []byte(`{"name":"Example"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name        string
		args        []string
		exit        int
		kind        string
		allowStdout bool
		wantHints   []string
		forbid      []string
	}{
		{
			name:      "screenshots validate invalid device type",
			args:      []string{"screenshots", "validate", "--path", emptyShotsDir, "--device-type", "NOT_A_DEVICE"},
			exit:      ExitUsage,
			kind:      "invalid_input",
			wantHints: []string{"asc screenshots sizes --all", "--device-type"},
			forbid:    []string{"NOT_A_DEVICE"},
		},
		{
			name:        "screenshots validate directory errors exit 1 json hint",
			args:        []string{"screenshots", "validate", "--path", emptyShotsDir, "--device-type", "IPHONE_65"},
			exit:        ExitError,
			kind:        "state_not_ready",
			allowStdout: true,
			wantHints:   []string{"asc screenshots validate --path"},
		},
		{
			name:      "metadata validate platform without app",
			args:      []string{"metadata", "validate", "--dir", metaDir, "--platform", "IOS"},
			exit:      ExitUsage,
			kind:      "conflicting_input",
			wantHints: []string{"--app", "--platform"},
		},
		{
			name:      "metadata validate invalid platform",
			args:      []string{"metadata", "validate", "--dir", metaDir, "--app", "123456789", "--platform", "BADPLAT"},
			exit:      ExitUsage,
			kind:      "invalid_input",
			wantHints: []string{"IOS", "MAC_OS", "--platform"},
			forbid:    []string{"BADPLAT"},
		},
		{
			name:      "missing app names apps list",
			args:      []string{"insights", "weekly"},
			exit:      ExitUsage,
			kind:      "required_input_missing",
			wantHints: []string{"asc apps list", "--app"},
		},
		{
			name:      "analytics sales unsupported tuple",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "DETAILED", "--frequency", "DAILY"},
			exit:      ExitUsage,
			kind:      "invalid_input",
			wantHints: []string{"This --type supports --subtype (--frequency): SUMMARY (DAILY"},
			forbid:    []string{"12345678"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runJSONErrorEnvelope(t, nil, tc.args, tc.exit, tc.kind, 0, tc.allowStdout, tc.wantHints, tc.forbid)
		})
	}
}

func TestRunForbiddenRoleHintsJSONRecovery(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		if r.Method == http.MethodPost {
			_, _ = w.Write([]byte(`{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"This request is forbidden for security reasons","detail":"This operation can only be performed by the Account Holder."}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden","detail":"Resource forbidden"}]}`))
	}))
	defer server.Close()

	client := newHTTPStatusTestClient(t, server.URL)
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))
	configure := func(d *shared.Deps) {
		d.ClientWithTimeout = func(time.Duration) (*asc.Client, error) { return client, nil }
	}

	runJSONErrorEnvelope(t, configure, []string{"certificates", "list"}, ExitAuth, "authentication_required", http.StatusForbidden, false, []string{"Access to Certificates, Identifiers & Profiles"}, nil)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	csrPath := filepath.Join(t.TempDir(), "developer-id.csr")
	if err := os.WriteFile(csrPath, csr, 0o600); err != nil {
		t.Fatal(err)
	}
	runJSONErrorEnvelope(t, configure, []string{"certificates", "create", "--certificate-type", "DEVELOPER_ID_APPLICATION", "--csr", csrPath}, ExitAuth, "authentication_required", http.StatusForbidden, false, []string{"only the Account Holder", "https://developer.apple.com/account/resources/certificates/add"}, []string{"likely lacks"})
}

func TestRunAmbiguousAgeRatingAppInfoJSONRecovery(t *testing.T) {
	resetReportFlags(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"type":"appInfos","id":"info-1","attributes":{"state":"WAITING_FOR_REVIEW"}},{"type":"appInfos","id":"info-2","attributes":{"state":"IN_REVIEW"}}]}`))
	}))
	defer server.Close()

	client := newHTTPStatusTestClient(t, server.URL)
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

	runJSONErrorEnvelope(t, nil, []string{"age-rating", "view", "--app", "100000001"}, ExitUsage, "conflicting_input", 0, false, []string{"asc apps info list --app APP_ID", "--app-info-id APP_INFO_ID"}, nil)
}

func runJSONErrorEnvelope(t *testing.T, configure func(*shared.Deps), args []string, wantExit int, wantType string, wantStatus int, allowStdout bool, wantHints, forbid []string) {
	t.Helper()
	d := shared.DefaultDeps()
	if configure != nil {
		configure(d)
	}
	var stdout, stderr bytes.Buffer
	d.IO.Out, d.IO.ErrOut = &stdout, &stderr
	if got := RunWithDeps(append([]string{"--error-format=json"}, args...), "test-version", d); got != wantExit {
		t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", got, wantExit, stdout.String(), stderr.String())
	}
	if !allowStdout && stdout.Len() != 0 {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
	var envelope struct {
		Error jsonError `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatalf("decode JSON stderr %q: %v", stderr.String(), err)
	}
	if envelope.Error.Type != wantType || envelope.Error.ExitCode != wantExit || envelope.Error.HTTPStatus != wantStatus {
		t.Fatalf("envelope = %+v, want type=%q exit=%d status=%d", envelope.Error, wantType, wantExit, wantStatus)
	}
	for _, want := range wantHints {
		if !strings.Contains(envelope.Error.Hint, want) {
			t.Fatalf("hint = %q, missing %q", envelope.Error.Hint, want)
		}
	}
	for _, bad := range forbid {
		if strings.Contains(stderr.String(), bad) {
			t.Fatalf("JSON error leaked %q: %q", bad, stderr.String())
		}
	}
}

func TestWriteJSONErrorMutationOutcomeUnknownPreservesHTTPStatus(t *testing.T) {
	apiErr := &asc.APIError{
		StatusCode: http.StatusGatewayTimeout,
		Title:      "Gateway Timeout",
	}
	err := shared.NewReportedError(shared.NewBatchWriteError("import failed", &shared.MutationOutcomeUnknownError{Err: apiErr}))

	var out bytes.Buffer
	writeJSONError(&out, ExitError, "", "asc subscriptions offers introductory import", err, "")

	var envelope struct {
		Error jsonError `json:"error"`
	}
	if decodeErr := json.Unmarshal(out.Bytes(), &envelope); decodeErr != nil {
		t.Fatalf("decode JSON error %q: %v", out.String(), decodeErr)
	}
	if envelope.Error.HTTPStatus != http.StatusGatewayTimeout {
		t.Fatalf("http_status = %d, want %d", envelope.Error.HTTPStatus, http.StatusGatewayTimeout)
	}
	if envelope.Error.Type != "request_failed" {
		t.Fatalf("type = %q, want request_failed", envelope.Error.Type)
	}
	if strings.Contains(envelope.Error.Message, "rejected the request") {
		t.Fatalf("message = %q, must not claim the provider rejected the request", envelope.Error.Message)
	}
	if !strings.Contains(strings.ToLower(envelope.Error.Message), "unknown") || !strings.Contains(strings.ToLower(envelope.Error.Hint), "verify") {
		t.Fatalf("unexpected unknown-outcome JSON error: %+v", envelope.Error)
	}

	readback401 := &asc.APIError{StatusCode: http.StatusUnauthorized, Title: "Unauthorized"}
	mixed := errors.Join(&shared.MutationOutcomeUnknownError{Err: context.DeadlineExceeded}, readback401)
	var mixedOut bytes.Buffer
	writeJSONError(&mixedOut, ExitAuth, "", "asc versions release", mixed, "")
	var mixedEnv struct {
		Error jsonError `json:"error"`
	}
	if decodeErr := json.Unmarshal(mixedOut.Bytes(), &mixedEnv); decodeErr != nil {
		t.Fatalf("decode mixed JSON error %q: %v", mixedOut.String(), decodeErr)
	}
	if !strings.Contains(strings.ToLower(mixedEnv.Error.Message), "unknown") || !strings.Contains(strings.ToLower(mixedEnv.Error.Hint), "verify") {
		t.Fatalf("mixed readback 401 + unknown outcome JSON error = %+v, want unknown-outcome warning", mixedEnv.Error)
	}
}
