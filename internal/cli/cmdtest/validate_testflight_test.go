package cmdtest

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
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
	betaReviewDetail string
	buildLocs        string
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
		case "/v1/apps/app-1/betaAppReviewDetail":
			if fixture.betaReviewDetail != "" {
				return jsonResponse(http.StatusOK, fixture.betaReviewDetail)
			}
			return jsonResponse(http.StatusNotFound, notFound)
		case "/v1/builds/build-1/betaBuildLocalizations":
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
		betaReviewDetail: `{"data":{"type":"betaAppReviewDetails","id":"beta-detail-1","attributes":{"contactFirstName":"A","contactLastName":"B","contactEmail":"a@example.com","contactPhone":"123","demoAccountRequired":false}}}`,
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
	}{
		{
			name:      "beta review details missing",
			mutate:    func(f *validateTestFlightFixture) { f.betaReviewDetail = "" },
			wantCheck: "testflight.review_details.missing",
		},
		{
			name: "whats new missing",
			mutate: func(f *validateTestFlightFixture) {
				f.buildLocs = `{"data":[{"type":"betaBuildLocalizations","id":"bbl-1","attributes":{"locale":"en-US","whatsNew":""}}]}`
			},
			wantCheck: "testflight.whats_new.missing",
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
		})
	}
}
