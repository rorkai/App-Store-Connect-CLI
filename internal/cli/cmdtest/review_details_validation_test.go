package cmdtest

import (
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestReviewDetailsCreateRejectsDemoAccountRequiredWithoutCredentials(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "review", "details-create",
		"--version-id", "version-1",
		"--demo-account-required=true")

	if !errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--demo-account-required=true requires both --demo-account-name and --demo-account-password") {
		t.Fatalf("expected local demo credential validation error, got %q", stderr)
	}
}

func TestReviewDetailsCreateAllowsDemoAccountRequiredWithBothCredentials(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.POST("/v1/appStoreReviewDetails").JSONBody(`{"data":{"type":"appStoreReviewDetails","attributes":{"contactFirstName":"Dev","contactLastName":"Support","contactPhone":"+1 408 555 0100","contactEmail":"dev@example.com","demoAccountName":"reviewer@example.com","demoAccountPassword":"app-specific-password","demoAccountRequired":true},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"demoAccountRequired":true,"demoAccountName":"reviewer@example.com","demoAccountPassword":"app-specific-password"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "review", "details-create",
		"--version-id", "version-1",
		"--contact-first-name", "Dev",
		"--contact-last-name", "Support",
		"--contact-email", "dev@example.com",
		"--contact-phone", "+1 408 555 0100",
		"--demo-account-required=true",
		"--demo-account-name", "reviewer@example.com",
		"--demo-account-password", "app-specific-password")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.HasPrefix(stderr, hiddenDemoPasswordNoteText) || strings.Count(stderr, "\n") != 1 {
		t.Fatalf("expected only the hidden password note on stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"detail-1"`) {
		t.Fatalf("expected detail id in output, got %q", stdout)
	}
}

func TestReviewDetailsUpdateRejectsDemoAccountRequiredWhenExistingCredentialsAreIncomplete(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"contactFirstName":"Dev","contactLastName":"Support","contactEmail":"dev@example.com","contactPhone":"123","demoAccountRequired":false}}}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "review", "details-update",
		"--id", "detail-1",
		"--demo-account-required=true")

	if !errors.Is(runErr, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--demo-account-required=true requires both --demo-account-name and --demo-account-password") {
		t.Fatalf("expected local demo credential validation error, got %q", stderr)
	}
}

func TestReviewDetailsUpdateAcceptsMaxLengthDemoAccountPassword(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/appStoreReviewDetails/detail-1").JSONBody(`{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"demoAccountPassword":"`+strings.Repeat("p", 100)+`"}}}`),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"demoAccountPassword":"`+strings.Repeat("p", 100)+`"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "review", "details-update",
		"--id", "detail-1",
		"--demo-account-password", strings.Repeat("p", 100))
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.HasPrefix(stderr, hiddenDemoPasswordNoteText) || strings.Count(stderr, "\n") != 1 {
		t.Fatalf("expected only the hidden password note on stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"detail-1"`) {
		t.Fatalf("expected detail id in output, got %q", stdout)
	}
}

func TestRunReviewDetailsRejectsOverlongDemoAccountPasswordWithUsageExit(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	tests := []struct {
		name string
		args []string
	}{
		{
			name: "details-create",
			args: []string{
				"review", "details-create",
				"--version-id", "version-1",
				"--demo-account-password", strings.Repeat("p", 101),
			},
		},
		{
			name: "details-update",
			args: []string{
				"review", "details-update",
				"--id", "detail-1",
				"--demo-account-password", strings.Repeat("p", 101),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, test.args...)
			if code != cmd.ExitUsage {
				t.Fatalf("expected exit code %d, got %d", cmd.ExitUsage, code)
			}

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, "--demo-account-password must be 100 characters or fewer") {
				t.Fatalf("expected local demo account password length error, got %q", stderr)
			}
		})
	}
}

func TestReviewDetailsUpdateAllowsDemoAccountRequiredWhenExistingCredentialsArePresent(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"contactFirstName":"Dev","contactLastName":"Support","contactEmail":"dev@example.com","contactPhone":"123","demoAccountRequired":false,"demoAccountName":"reviewer@example.com","demoAccountPassword":"app-specific-password"}}}`))
	reg.Register(asctest.PATCH("/v1/appStoreReviewDetails/detail-1").JSONBody(`{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"demoAccountRequired":true}}}`),
		asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"demoAccountRequired":true,"demoAccountName":"reviewer@example.com","demoAccountPassword":"app-specific-password"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "review", "details-update",
		"--id", "detail-1",
		"--demo-account-required=true")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.HasPrefix(stderr, hiddenDemoPasswordNoteText) || strings.Count(stderr, "\n") != 1 {
		t.Fatalf("expected only the hidden password note on stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"detail-1"`) {
		t.Fatalf("expected detail id in output, got %q", stdout)
	}
}

func TestReviewDetailsForVersionReturnsNotConfiguredStateWhenUnset(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	for _, test := range []struct {
		name   string
		detail asctest.Responder
	}{
		{name: "not found", detail: asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)},
		{name: "null data", detail: asctest.JSON(http.StatusOK, `{"data":null,"links":{"self":"https://api.appstoreconnect.apple.com/v1/appStoreVersions/version-1/appStoreReviewDetail"}}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreReviewDetail"), test.detail)
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0"}}}`))

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "review", "details-for-version", "--version-id", "version-1", "--output", "json")
			if err != nil {
				t.Fatalf("run error: %v", err)
			}

			if !strings.Contains(stderr, "Warning: App Store review detail is not configured for version \"version-1\".") {
				t.Fatalf("expected not-configured warning, got %q", stderr)
			}

			var payload struct {
				VersionID  string `json:"versionId"`
				Configured *bool  `json:"configured"`
				Message    string `json:"message"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("unmarshal output: %v\nstdout=%s", err, stdout)
			}
			if payload.VersionID != "version-1" {
				t.Fatalf("expected versionId version-1, got %q", payload.VersionID)
			}
			if payload.Configured == nil || *payload.Configured {
				t.Fatalf("expected configured=false, got %s", stdout)
			}
			if payload.Message == "" {
				t.Fatal("expected message")
			}
		})
	}
}

func TestReviewDetailsForVersionPreservesErrorForUnknownVersionID(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/missing-version/appStoreReviewDetail"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/missing-version"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "review", "details-for-version", "--version-id", "missing-version", "--output", "json")

	if runErr == nil {
		t.Fatal("expected error, got nil")
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(runErr.Error(), "review details-for-version: failed to fetch:") {
		t.Fatalf("expected wrapped fetch error, got %v", runErr)
	}
	if strings.Contains(runErr.Error(), "not configured") {
		t.Fatalf("expected unknown version to remain a hard error, got %v", runErr)
	}
}

func TestReviewDetailsGetSelectsByVersionOrApp(t *testing.T) {
	type stub struct {
		matcher asctest.Matcher
		body    string
	}
	detail := stub{
		matcher: asctest.GET("/v1/appStoreVersions/version-1/appStoreReviewDetail"),
		body:    `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"notes":"Sign in with the demo account"}}}`,
	}
	detailOwner := stub{
		matcher: asctest.GET("/v1/appStoreReviewDetails/detail-1", "fields[appStoreReviewDetails]=appStoreVersion", "include=appStoreVersion"),
		body:    `{"data":{"type":"appStoreReviewDetails","id":"detail-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`,
	}
	detailByID := stub{matcher: asctest.GET("/v1/appStoreReviewDetails/detail-1"), body: detail.body}
	versionOf := func(versionID, appID string) stub {
		return stub{
			matcher: asctest.GET("/v1/appStoreVersions/"+versionID, "include=app"),
			body:    `{"data":{"type":"appStoreVersions","id":"` + versionID + `","attributes":{"versionString":"1.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"` + appID + `"}}}}}`,
		}
	}
	tests := []struct {
		name         string
		args         []string
		envApp       string
		stubs        []stub
		wantStdout   string
		wantStderr   string
		wantErr      string
		wantRequests int
	}{
		{
			name:       "version ID",
			args:       []string{"--version-id", "version-1"},
			stubs:      []stub{detail},
			wantStdout: `"id":"detail-1"`,
		},
		{
			name:       "version ID of the app",
			args:       []string{"--app", "100000001", "--version-id", "version-1"},
			stubs:      []stub{versionOf("version-1", "100000001"), detail},
			wantStdout: `"id":"detail-1"`,
		},
		{
			name:    "version ID of another app",
			args:    []string{"--app", "100000001", "--version-id", "version-9"},
			stubs:   []stub{versionOf("version-9", "200000002")},
			wantErr: `version "version-9" belongs to app "200000002", not "100000001"`,
		},
		{
			name: "app alone reads its editable version",
			args: []string{"--app", "100000001"},
			stubs: []stub{
				{
					matcher: asctest.GET("/v1/apps/100000001/appStoreVersions", "filter[appVersionState]=DEVELOPER_REJECTED,INVALID_BINARY,METADATA_REJECTED,PREPARE_FOR_SUBMISSION,READY_FOR_REVIEW,REJECTED,WAITING_FOR_REVIEW", "limit=200"),
					body:    `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.1","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`,
				},
				detail,
			},
			wantStdout: `"id":"detail-1"`,
			wantStderr: "Using version 1.1 (PREPARE_FOR_SUBMISSION) for platform IOS; pass --version-id to override",
		},
		{
			name:       "detail ID of the app and version",
			args:       []string{"--id", "detail-1", "--app", "100000001", "--version-id", "version-1"},
			stubs:      []stub{detailOwner, versionOf("version-1", "100000001"), detailByID},
			wantStdout: `"id":"detail-1"`,
		},
		{
			name:    "detail ID of another app",
			args:    []string{"--id", "detail-1", "--app", "100000001"},
			stubs:   []stub{detailOwner, versionOf("version-1", "200000002")},
			wantErr: `version "version-1" belongs to app "200000002", not "100000001"`,
		},
		{
			name:       "detail ID of the version",
			args:       []string{"--id", "detail-1", "--version-id", "version-1"},
			stubs:      []stub{detailOwner, detailByID},
			wantStdout: `"id":"detail-1"`,
		},
		{
			name:    "detail ID with explicit app and platform",
			args:    []string{"--id", "detail-1", "--app", "100000001", "--platform", "IOS"},
			wantErr: "--platform picks the version for --app; pass it with --app and without --id or --version-id",
		},
		{
			name:    "detail ID of another version",
			args:    []string{"--id", "detail-1", "--version-id", "version-9"},
			stubs:   []stub{detailOwner},
			wantErr: `review detail "detail-1" belongs to version "version-1", not "version-9"`,
		},
		{
			name:   "configured bundle miss does not use app name",
			envApp: "com.example.missing",
			args:   []string{"--version-id", "version-1"},
			stubs: []stub{
				{matcher: asctest.GET("/v1/apps", "filter[bundleId]=com.example.missing", "limit=200"), body: `{"data":[{"type":"apps","id":"name-collision","attributes":{"bundleId":"com.other.app","name":"com.example.missing"}}]}`},
			},
			wantErr:      `no app found for bundle ID "com.example.missing" (exact match required)`,
			wantRequests: 1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", test.envApp)
			reg := asctest.NewRegistry(t)
			for _, stub := range test.stubs {
				reg.Register(stub.matcher, asctest.JSON(http.StatusOK, stub.body))
			}

			args := append([]string{"review", "details-get", "--output", "json"}, test.args...)
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), args...)

			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error()+stderr, test.wantErr) {
					t.Fatalf("err = %v, stderr = %q, want %q", err, stderr, test.wantErr)
				}
				if stdout != "" {
					t.Fatalf("expected no output, got %q", stdout)
				}
				if test.wantRequests > 0 && len(reg.Requests()) != test.wantRequests {
					t.Fatalf("requests = %d, want %d; got %+v", len(reg.Requests()), test.wantRequests, reg.Requests())
				}
				return
			}
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !strings.Contains(stdout, test.wantStdout) {
				t.Fatalf("stdout = %q, want %s", stdout, test.wantStdout)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
		})
	}
}

func TestReviewDetailsVersionSelectorsCheckSelectedAppBeforeReadsOrWrites(t *testing.T) {
	for _, test := range []struct {
		name           string
		args           []string
		hint, jsonHint string
	}{
		{
			name:     "for version",
			args:     []string{"review", "details-for-version", "--version-id", "version-1"},
			hint:     "Hint: App 100000001 was selected from ASC_APP_ID because --app was not passed; pass --app 200000002 to use the app that owns it.",
			jsonHint: "Pass --app OWNER_APP_ID for the app that owns it",
		},
		{
			name: "create",
			args: []string{
				"review", "details-create", "--version-id", "version-1",
				"--contact-first-name", "Dev", "--contact-phone", "+1 408 555 0100",
			},
			hint:     "Hint: App 100000001 was selected from ASC_APP_ID or the default app in your asc config; set ASC_APP_ID=200000002 to use the app that owns it, or set ASC_APP_ID= (empty) to use the ID alone.",
			jsonHint: "Set ASC_APP_ID=OWNER_APP_ID for the app that owns it",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "100000001")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			for range 2 {
				reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusOK,
					`{"data":{"type":"appStoreVersions","id":"version-1","relationships":{"app":{"data":{"type":"apps","id":"200000002"}}}}}`))
			}

			stdout, stderr, _ := runWithDeps(t, stubClient(t, reg), test.args...)
			if !strings.Contains(stderr, `version "version-1" belongs to app "200000002", not "100000001"`) ||
				!strings.Contains(stderr, test.hint) {
				t.Fatalf("stderr=%q, want the selected-app ownership failure and %q", stderr, test.hint)
			}
			if stdout != "" {
				t.Fatalf("expected no output, got %q", stdout)
			}
			if requests := reg.Requests(); len(requests) != 1 {
				t.Fatalf("expected one ownership lookup and no detail read/write, got %d requests", len(requests))
			}

			_, stderr, _ = runWithDeps(t, stubClient(t, reg), append([]string{"--error-format", "json"}, test.args...)...)
			if !strings.Contains(stderr, test.jsonHint) || strings.Contains(stderr, "200000002") {
				t.Fatalf("JSON stderr = %q, want %q without app IDs", stderr, test.jsonHint)
			}
		})
	}
}

func TestReviewDetailsCreateSelectedAppWritesOnceAfterOwnershipCheck(t *testing.T) {
	t.Setenv("ASC_APP_ID", "100000001")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusOK,
		`{"data":{"type":"appStoreVersions","id":"version-1","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`))
	reg.Register(asctest.POST("/v1/appStoreReviewDetails"), asctest.JSON(http.StatusCreated,
		`{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"contactFirstName":"Dev","contactPhone":"+1 408 555 0100"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg),
		"review", "details-create", "--version-id", "version-1",
		"--contact-first-name", "Dev", "--contact-phone", "+1 408 555 0100")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" || !strings.Contains(stdout, `"id":"detail-1"`) {
		t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
	}
	requests := reg.Requests()
	if len(requests) != 2 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodPost {
		t.Fatalf("expected one ownership GET followed by one create POST, got %+v", requests)
	}
}

func TestReviewDetailsDirectIDsCheckSelectedAppBeforeReadOrWrite(t *testing.T) {
	for _, test := range []struct {
		name string
		args []string
	}{
		{
			name: "get mismatch",
			args: []string{"review", "details-get", "--id", "detail-1"},
		},
		{
			name: "update mismatch",
			args: []string{"review", "details-update", "--id", "detail-1", "--notes", "Updated"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "100000001")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1", "fields[appStoreReviewDetails]=appStoreVersion", "include=appStoreVersion"), asctest.JSON(http.StatusOK,
				`{"data":{"type":"appStoreReviewDetails","id":"detail-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusOK,
				`{"data":{"type":"appStoreVersions","id":"version-1","relationships":{"app":{"data":{"type":"apps","id":"200000002"}}}}}`))

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), test.args...)
			if err == nil || !strings.Contains(err.Error()+stderr, `version "version-1" belongs to app "200000002", not "100000001"`) {
				t.Fatalf("err=%v stderr=%q, want selected-app ownership failure", err, stderr)
			}
			if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Parameter != "--id" || diagnostic.Code != shared.DiagnosticInvalidInput {
				t.Fatalf("unexpected diagnostic: %+v", diagnostic)
			}
			if !strings.Contains(err.Error()+stderr, `verify review detail "detail-1"`) || !strings.Contains(err.Error()+stderr, "ASC_APP_ID=") {
				t.Fatalf("err=%v stderr=%q, want scoped recovery guidance", err, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected no output, got %q", stdout)
			}
			if requests := reg.Requests(); len(requests) != 2 {
				t.Fatalf("expected sparse detail and version ownership reads only, got %d requests", len(requests))
			}
		})
	}
}

func TestReviewDetailsDirectIDOwnershipRejectsMalformedRelationship(t *testing.T) {
	t.Setenv("ASC_APP_ID", "100000001")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1", "fields[appStoreReviewDetails]=appStoreVersion", "include=appStoreVersion"), asctest.JSON(http.StatusOK,
		`{"data":{"type":"appStoreReviewDetails","id":"detail-1","relationships":{"appStoreVersion":{"data":{"type":"appInfos","id":"version-1"}}}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "review", "details-get", "--id", "detail-1")
	if err == nil || !strings.Contains(err.Error()+stderr, `expected review detail appStoreVersion relationship type "appStoreVersions", got "appInfos"`) {
		t.Fatalf("err=%v stderr=%q, want malformed relationship error", err, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected no output, got %q", stdout)
	}
	if requests := reg.Requests(); len(requests) != 1 {
		t.Fatalf("expected only sparse ownership read, got %d requests", len(requests))
	}
}

func TestReviewDetailsDirectIDOwnershipRejectsWrongIdentity(t *testing.T) {
	t.Setenv("ASC_APP_ID", "100000001")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1", "fields[appStoreReviewDetails]=appStoreVersion", "include=appStoreVersion"), asctest.JSON(http.StatusOK,
		`{"data":{"type":"appStoreReviewDetails","id":"detail-other","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "review", "details-get", "--id", "detail-1")
	if err == nil || !strings.Contains(err.Error()+stderr, `expected review detail "detail-1", got "detail-other"`) {
		t.Fatalf("err=%v stderr=%q, want wrong identity error", err, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected no output, got %q", stdout)
	}
	if requests := reg.Requests(); len(requests) != 1 {
		t.Fatalf("expected only sparse ownership read, got %d requests", len(requests))
	}
}

func TestReviewDetailsDirectIDMatchingAppWritesAfterOwnershipCheck(t *testing.T) {
	t.Setenv("ASC_APP_ID", "100000001")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	for _, test := range []struct {
		name string
		args []string
	}{
		{name: "get", args: []string{"review", "details-get", "--id", "detail-1"}},
		{name: "update", args: []string{"review", "details-update", "--id", "detail-1", "--notes", "Updated"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1", "fields[appStoreReviewDetails]=appStoreVersion", "include=appStoreVersion"), asctest.JSON(http.StatusOK,
				`{"data":{"type":"appStoreReviewDetails","id":"detail-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusOK,
				`{"data":{"type":"appStoreVersions","id":"version-1","relationships":{"app":{"data":{"type":"apps","id":"100000001"}}}}}`))
			if test.name == "get" {
				reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1"), asctest.JSON(http.StatusOK,
					`{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"notes":"Updated"}}}`))
			} else {
				reg.Register(asctest.PATCH("/v1/appStoreReviewDetails/detail-1"), asctest.JSON(http.StatusOK,
					`{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"notes":"Updated"}}}`))
			}

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), test.args...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if stderr != "" || !strings.Contains(stdout, `"id":"detail-1"`) {
				t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
			}
			requests := reg.Requests()
			if len(requests) != 3 || requests[0].Method != http.MethodGet || requests[1].Method != http.MethodGet || requests[2].Method != map[string]string{"get": http.MethodGet, "update": http.MethodPatch}[test.name] {
				t.Fatalf("expected two ownership reads and one final operation, got %+v", requests)
			}
		})
	}
}

// Catches a write to a detail that is not the one of the given version.
func TestReviewDetailsUpdateChecksTheVersionOfTheDetail(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	for versionID, writes := range map[string]int{"version-1": 1, "version-9": 0} {
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.GET("/v1/appStoreReviewDetails/detail-1", "fields[appStoreReviewDetails]=appStoreVersion", "include=appStoreVersion"), asctest.JSON(http.StatusOK,
			`{"data":{"type":"appStoreReviewDetails","id":"detail-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`))
		if writes == 1 {
			reg.Register(asctest.PATCH("/v1/appStoreReviewDetails/detail-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"notes":"Updated"}}}`))
		}
		_, stderr, err := runRootWithDeps(t, stubClient(t, reg), "review", "details-update", "--id", "detail-1", "--version-id", versionID, "--notes", "Updated")
		if (err == nil) != (writes == 1) || len(reg.Requests()) != 1+writes {
			t.Fatalf("%s: err=%v stderr=%q requests=%d", versionID, err, stderr, len(reg.Requests()))
		}
	}
}

func TestReviewDetailsDirectIDUpdateWithoutSelectedAppWritesOnce(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/appStoreReviewDetails/detail-1"), asctest.JSON(http.StatusOK,
		`{"data":{"type":"appStoreReviewDetails","id":"detail-1","attributes":{"notes":"Updated"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg),
		"review", "details-update", "--id", "detail-1", "--notes", "Updated")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" || !strings.Contains(stdout, `"id":"detail-1"`) {
		t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
	}
	requests := reg.Requests()
	if len(requests) != 1 || requests[0].Method != http.MethodPatch {
		t.Fatalf("expected one unrestricted direct-ID PATCH, got %+v", requests)
	}
}

func TestReviewDetailsGetConfiguredAppVersionMismatchStopsBeforeDetailRead(t *testing.T) {
	t.Setenv("ASC_APP_ID", "100000001")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusOK,
		`{"data":{"type":"appStoreVersions","id":"version-1","relationships":{"app":{"data":{"type":"apps","id":"200000002"}}}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "review", "details-get", "--version-id", "version-1", "--output", "json")
	if err == nil || !strings.Contains(err.Error()+stderr, `version "version-1" belongs to app "200000002", not "100000001"`) {
		t.Fatalf("err=%v stderr=%q, want selected-app ownership failure", err, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected no output, got %q", stdout)
	}
	if requests := reg.Requests(); len(requests) != 1 {
		t.Fatalf("expected one version ownership lookup and no detail read, got %d requests", len(requests))
	}
}
