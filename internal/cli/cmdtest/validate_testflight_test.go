package cmdtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

type validateTestFlightFixture struct {
	app              string
	build            string
	buildApp         string
	betaDetail       string
	betaReviewDetail string
	appLocs          string
	buildLocs        string
	buildLocsPage2   string
}

func newValidateTestFlightClient(t *testing.T, fixture validateTestFlightFixture) *asc.Client {
	t.Helper()

	tmpDir := t.TempDir()
	keyPath := filepath.Join(tmpDir, "key.p8")
	writeECDSAPEM(t, keyPath)

	notFound := `{"errors":[{"code":"NOT_FOUND","title":"Not Found","detail":"resource not found"}]}`

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			return jsonResponse(http.StatusMethodNotAllowed, `{"errors":[{"status":405}]}`)
		}

		path := req.URL.Path
		switch path {
		case "/v1/apps/app-1":
			return jsonResponse(http.StatusOK, fixture.app)
		case "/v1/builds/build-1":
			if fixture.build != "" {
				return jsonResponse(http.StatusOK, fixture.build)
			}
			return jsonResponse(http.StatusNotFound, notFound)
		case "/v1/builds/build-1/app":
			return jsonResponse(http.StatusOK, fixture.buildApp)
		case "/v1/builds/build-1/buildBetaDetail":
			return jsonResponse(http.StatusOK, fixture.betaDetail)
		case "/v1/builds/build-1/appEncryptionDeclaration":
			return jsonResponse(http.StatusOK, `{"data":{"type":"appEncryptionDeclarations","id":"declaration-1","attributes":{"appEncryptionDeclarationState":"APPROVED"}}}`)
		case "/v1/apps/app-1/betaAppReviewDetail":
			if fixture.betaReviewDetail != "" {
				return jsonResponse(http.StatusOK, fixture.betaReviewDetail)
			}
			return jsonResponse(http.StatusNotFound, notFound)
		case "/v1/betaAppLocalizations":
			if got := req.URL.Query().Get("filter[app]"); got != "app-1" {
				t.Errorf("beta app localizations filter[app] = %q, want app-1", got)
			}
			return jsonResponse(http.StatusOK, fixture.appLocs)
		case "/v1/builds/build-1/betaBuildLocalizations":
			if req.URL.Query().Get("cursor") == "two" {
				if fixture.buildLocsPage2 == "" {
					return jsonResponse(http.StatusForbidden, `{"errors":[{"code":"FORBIDDEN","title":"Forbidden"}]}`)
				}
				return jsonResponse(http.StatusOK, fixture.buildLocsPage2)
			}
			if fixture.buildLocs != "" {
				return jsonResponse(http.StatusOK, fixture.buildLocs)
			}
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		}

		return jsonResponse(http.StatusNotFound, notFound)
	})

	httpClient := &http.Client{Transport: transport}
	client, err := asc.NewClientWithHTTPClient("KEY123", "ISS456", keyPath, httpClient)
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error: %v", err)
	}
	return client
}

func validValidateTestFlightFixture() validateTestFlightFixture {
	return validateTestFlightFixture{
		app:              `{"data":{"type":"apps","id":"app-1","attributes":{"primaryLocale":"en-US"}}}`,
		build:            `{"data":{"type":"builds","id":"build-1","attributes":{"version":"1.0","processingState":"VALID","expired":false,"usesNonExemptEncryption":false}}}`,
		buildApp:         `{"data":{"type":"apps","id":"app-1","attributes":{"primaryLocale":"en-US"}}}`,
		betaDetail:       `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"internalBuildState":"READY_FOR_BETA_TESTING"}}}`,
		betaReviewDetail: `{"data":{"type":"betaAppReviewDetails","id":"beta-detail-1","attributes":{"contactFirstName":"A","contactLastName":"B","contactEmail":"a@example.com","contactPhone":"123","demoAccountRequired":false}}}`,
		appLocs:          `{"data":[{"type":"betaAppLocalizations","id":"bal-1","attributes":{"locale":"en-US","description":"An app","feedbackEmail":"a@example.com"}}]}`,
		buildLocs:        `{"data":[{"type":"betaBuildLocalizations","id":"bbl-1","attributes":{"locale":"en-US","whatsNew":"Test this build"}}]}`,
	}
}

func TestValidateTestFlightRequiresAppAndBuild(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing app",
			args:    []string{"validate", "testflight", "--build-id", "build-1"},
			wantErr: "--app is required",
		},
		{
			name:    "missing build",
			args:    []string{"validate", "testflight", "--app", "app-1"},
			wantErr: "--build-id is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExit(t, test.args, test.wantErr)
		})
	}
}

func TestValidateTestFlightOutputsJSONAndTable(t *testing.T) {
	fixture := validValidateTestFlightFixture()
	client := newValidateTestFlightClient(t, fixture)
	stdout, stderr, err := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, "validate", "testflight", "--app", "app-1", "--build-id", "build-1")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var report validation.TestFlightReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("failed to parse JSON output: %v", err)
	}
	if report.Summary.Errors != 0 || report.Summary.Warnings != 0 {
		t.Fatalf("expected no issues, got %+v", report.Summary)
	}

	stdout, _, err = runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, "validate", "testflight", "--app", "app-1", "--build-id", "build-1", "--output", "table")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.Contains(stdout, "Severity") {
		t.Fatalf("expected table output to include headers, got %q", stdout)
	}
}

func TestValidateTestFlightFailsWhenFixtureIsIncomplete(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*validateTestFlightFixture)
		wantCheck string
		wantFix   string
	}{
		{
			name:      "no beta app localization",
			mutate:    func(f *validateTestFlightFixture) { f.appLocs = `{"data":[]}` },
			wantCheck: "testflight.beta_app_information.missing",
			wantFix:   `asc testflight app-localizations create --app "app-1" --locale "en-US" --description "DESCRIPTION" --feedback-email "EMAIL"`,
		},
		{
			name: "empty beta app description and feedback email",
			mutate: func(f *validateTestFlightFixture) {
				f.appLocs = `{"data":[{"type":"betaAppLocalizations","id":"bal-1","attributes":{"locale":"en-US"}}]}`
			},
			wantCheck: "testflight.beta_app_information.missing",
			wantFix:   `asc testflight app-localizations update --id "bal-1" --description "DESCRIPTION" --feedback-email "EMAIL"`,
		},
		{
			name: "only an empty beta app localization in another locale",
			mutate: func(f *validateTestFlightFixture) {
				f.appLocs = `{"data":[{"type":"betaAppLocalizations","id":"bal-1","attributes":{"locale":"de-DE"}}]}`
			},
			wantCheck: "testflight.beta_app_information.missing",
			wantFix:   `asc testflight app-localizations create --app "app-1" --locale "en-US" --description "DESCRIPTION" --feedback-email "EMAIL"`,
		},
		{
			name:      "no beta app localization in the primary locale",
			mutate:    func(f *validateTestFlightFixture) { f.appLocs = strings.Replace(f.appLocs, "en-US", "de-DE", 1) },
			wantCheck: "testflight.beta_app_information.missing",
			wantFix:   `asc testflight app-localizations create --app "app-1" --locale "en-US" --description "DESCRIPTION" --feedback-email "EMAIL"`,
		},
		{
			name:      "beta review details missing",
			mutate:    func(f *validateTestFlightFixture) { f.betaReviewDetail = "" },
			wantCheck: "testflight.review_details.missing",
		},
		{
			name: "export compliance unanswered",
			mutate: func(f *validateTestFlightFixture) {
				f.build = strings.Replace(f.build, `,"usesNonExemptEncryption":false`, "", 1)
				f.betaDetail = strings.Replace(f.betaDetail, "READY_FOR_BETA_TESTING", "MISSING_EXPORT_COMPLIANCE", 1)
			},
			wantCheck: "build.encryption.missing",
		},
		{
			name: "TestFlight processing failed",
			mutate: func(f *validateTestFlightFixture) {
				f.betaDetail = strings.Replace(f.betaDetail, "READY_FOR_BETA_TESTING", "PROCESSING_EXCEPTION", 1)
			},
			wantCheck: "testflight.build.internal_state",
		},
		{
			name:      "build app mismatch",
			mutate:    func(f *validateTestFlightFixture) { f.buildApp = `{"data":{"type":"apps","id":"app-2"}}` },
			wantCheck: "testflight.build.app_mismatch",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := validValidateTestFlightFixture()
			test.mutate(&fixture)

			client := newValidateTestFlightClient(t, fixture)
			stdout, _, runErr := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, "validate", "testflight", "--app", "app-1", "--build-id", "build-1")

			if _, ok := errors.AsType[ReportedError](runErr); !ok {
				t.Fatalf("expected ReportedError, got %v", runErr)
			}
			if hint := shared.JSONRecoveryHint(runErr); !strings.Contains(hint, "rerun asc validate testflight") {
				t.Fatalf("JSON hint = %q, want it to say to rerun asc validate testflight", hint)
			}
			var report validation.TestFlightReport
			if err := json.Unmarshal([]byte(stdout), &report); err != nil {
				t.Fatalf("failed to parse JSON output: %v", err)
			}
			check, ok := findCheck(report.Checks, test.wantCheck)
			if !ok || check.Severity != validation.SeverityError {
				t.Fatalf("expected blocking %s check, got %+v", test.wantCheck, report.Checks)
			}
			if test.wantFix != "" && (check.Resolution == nil || !slices.Equal(check.Resolution.Commands, []string{test.wantFix}) || !strings.Contains(check.Remediation, test.wantFix)) {
				t.Fatalf("check = %+v, want fix %s", check, test.wantFix)
			}
		})
	}
}

func TestValidateTestFlightWarnsAboutMissingNotes(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(fmt.Sprintf("strict=%t", strict), func(t *testing.T) {
			fixture := validValidateTestFlightFixture()
			fixture.buildLocs = `{"data":[{"type":"betaBuildLocalizations","id":"bbl-1","attributes":{"locale":"en-US","whatsNew":""}}]}`
			client := newValidateTestFlightClient(t, fixture)
			stdout, _, runErr := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, "validate", "testflight", "--app", "app-1", "--build-id", "build-1", fmt.Sprintf("--strict=%t", strict))
			if (runErr != nil) != strict {
				t.Fatalf("strict=%t, err=%v", strict, runErr)
			}
			var report validation.TestFlightReport
			if err := json.Unmarshal([]byte(stdout), &report); err != nil {
				t.Fatalf("failed to parse JSON output: %v", err)
			}
			if check, ok := findCheck(report.Checks, "testflight.whats_new.missing"); !ok || check.Severity != validation.SeverityWarning {
				t.Fatalf("expected a missing notes warning, got %+v", report.Checks)
			}
		})
	}
}

func TestValidateTestFlightDoesNotCheckNotesOfABuildItCannotUse(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*validateTestFlightFixture)
		wantCheck string
	}{
		{
			name:      "build of another app",
			mutate:    func(f *validateTestFlightFixture) { f.buildApp = `{"data":{"type":"apps","id":"app-2"}}` },
			wantCheck: "testflight.build.app_mismatch",
		},
		{
			name:      "unknown build",
			mutate:    func(f *validateTestFlightFixture) { f.build = "" },
			wantCheck: "testflight.build.missing",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := validValidateTestFlightFixture()
			// Reading the notes would fail on the second page.
			fixture.buildLocs = `{"data":[],"links":{"next":"https://api.appstoreconnect.apple.com/v1/builds/build-1/betaBuildLocalizations?cursor=two"}}`
			test.mutate(&fixture)

			client := newValidateTestFlightClient(t, fixture)
			stdout, _, _ := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, "validate", "testflight", "--app", "app-1", "--build-id", "build-1")

			var report validation.TestFlightReport
			if err := json.Unmarshal([]byte(stdout), &report); err != nil {
				t.Fatalf("failed to parse JSON output: %v", err)
			}
			if len(report.Checks) != 1 || report.Checks[0].ID != test.wantCheck {
				t.Fatalf("checks = %+v, want only %s", report.Checks, test.wantCheck)
			}
		})
	}
}

func TestValidateTestFlightMissingProcessingStateBlocksStrictOnly(t *testing.T) {
	fixture := validValidateTestFlightFixture()
	fixture.build = `{"data":{"type":"builds","id":"build-1","attributes":{"version":"1.0","expired":false}}}`
	client := newValidateTestFlightClient(t, fixture)

	for _, strict := range []bool{false, true} {
		args := []string{"validate", "testflight", "--app", "app-1", "--build-id", "build-1"}
		if strict {
			args = append(args, "--strict")
		}
		stdout, _, err := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, args...)
		if (err != nil) != strict {
			t.Fatalf("strict %v: error = %v", strict, err)
		}
		var report validation.TestFlightReport
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("failed to parse JSON output: %v", err)
		}
		if report.Valid == strict {
			t.Fatalf("strict %v: valid = %v", strict, report.Valid)
		}
		check, ok := findCheck(report.Checks, "testflight.build.processing_state_unverified")
		if !ok || check.Severity != validation.SeverityWarning {
			t.Fatalf("strict %v: checks = %+v, want an unverified processing state warning", strict, report.Checks)
		}
	}
}

func TestValidateTestFlightOnlyWarnsWhileAnApprovedDeclarationIsTakenOver(t *testing.T) {
	fixture := validValidateTestFlightFixture()
	fixture.build = strings.Replace(fixture.build, `"usesNonExemptEncryption":false`, `"usesNonExemptEncryption":true`, 1)
	fixture.betaDetail = strings.Replace(fixture.betaDetail, "READY_FOR_BETA_TESTING", "MISSING_EXPORT_COMPLIANCE", 1)
	client := newValidateTestFlightClient(t, fixture)
	stdout, _, err := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, "validate", "testflight", "--app", "app-1", "--build-id", "build-1")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	var report validation.TestFlightReport
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("failed to parse JSON output: %v", err)
	}
	if len(report.Checks) != 1 || report.Checks[0].ID != "testflight.build.internal_state" || report.Checks[0].Severity != validation.SeverityWarning {
		t.Fatalf("checks = %+v, want only a TestFlight state warning", report.Checks)
	}
}

func TestValidateTestFlightReadsEveryPageOfNotes(t *testing.T) {
	fixture := validValidateTestFlightFixture()
	fixture.buildLocs = `{"data":[{"type":"betaBuildLocalizations","id":"bbl-1","attributes":{"locale":"de-DE"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/builds/build-1/betaBuildLocalizations?cursor=two"}}`

	for _, test := range []struct{ name, page2, wantErr string }{
		{name: "notes on the second page", page2: validValidateTestFlightFixture().buildLocs},
		{name: "second page fails", wantErr: "failed to fetch beta build localizations: page 2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture.buildLocsPage2 = test.page2
			client := newValidateTestFlightClient(t, fixture)
			_, _, err := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, "validate", "testflight", "--app", "app-1", "--build-id", "build-1", "--strict")
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("run error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
		})
	}
}
