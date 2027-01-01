package cmdtest

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func setupSubmitCancelAuth(t *testing.T) {
	t.Helper()

	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeECDSAPEM(t, keyPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_KEY_ID", "TEST_KEY")
	t.Setenv("ASC_ISSUER_ID", "TEST_ISSUER")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_APP_ID", "")
}

func TestSubmitCancelByIDUsesReviewSubmissionEndpoint(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-submission-456").JSONBody(`{"data":{"type":"reviewSubmissions","id":"review-submission-456","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-submission-456"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--id", "review-submission-456", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result asc.AppStoreVersionSubmissionCancelResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v (stdout=%q)", err, stdout)
	}
	if result.ID != "review-submission-456" || !result.Cancelled {
		t.Fatalf("unexpected result: %+v", result)
	}

	wantRequests := []string{"PATCH /v1/reviewSubmissions/review-submission-456"}
	requests := submitCancelRequests(reg)
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitCancelByIDChecksExplicitApp(t *testing.T) {
	submissionOf := func(relationships string) asctest.Responder {
		return asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{"state":"WAITING_FOR_REVIEW"}`+relationships+`}}`)
	}
	const read, cancel = "GET /v1/reviewSubmissions/sub-1", "PATCH /v1/reviewSubmissions/sub-1"
	tests := []struct {
		name, app    string
		read         asctest.Responder
		wantRequests []string
		wantErr      string
		wantExit     int
	}{
		{"same app", "111", submissionOf(`,"relationships":{"app":{"data":{"type":"apps","id":"111"}}}`), []string{read, cancel}, "", rootcmd.ExitSuccess},
		{"same app by self-link", "https://api.appstoreconnect.apple.com/v1/apps/111", submissionOf(`,"relationships":{"app":{"data":{"type":"apps","id":"111"}}}`), []string{read, cancel}, "", rootcmd.ExitSuccess},
		{"other app", "111", submissionOf(`,"relationships":{"app":{"data":{"type":"apps","id":"222"}}}`), []string{read}, `belongs to app "222", not "111"`, rootcmd.ExitError},
		{"app not proven", "111", submissionOf(""), []string{read}, "did not prove its app relationship", rootcmd.ExitError},
		{"another submission returned", "111", asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"sub-2","attributes":{},"relationships":{"app":{"data":{"type":"apps","id":"111"}}}}}`), []string{read}, `returned reviewSubmissions "sub-2" instead`, rootcmd.ExitError},
		{"errors beside data", "111", asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{},"relationships":{"app":{"data":{"type":"apps","id":"111"}}}},"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"Unexpected"}]}`), []string{read}, "could not verify the app", rootcmd.ExitError},
		{"not found", "111", asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`), []string{read}, `no review submission found for ID "sub-1"`, rootcmd.ExitNotFound},
		{"blank app", " ", nil, nil, "--app must not be empty", rootcmd.ExitUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupSubmitCancelAuth(t)
			reg := asctest.NewRegistry(t)
			if tt.read != nil {
				reg.Register(asctest.GET("/v1/reviewSubmissions/sub-1", "include=app"), tt.read)
			}
			if tt.wantErr == "" {
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/sub-1").JSONBody(`{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{"canceled":true}}}`), submissionOf(""))
			}
			_, stderr, code := runWithDeps(t, stubClient(t, reg), "submit", "cancel", "--id", "sub-1", "--app", tt.app, "--confirm")
			if code != tt.wantExit || !strings.Contains(stderr, tt.wantErr) {
				t.Errorf("exit code = %d, stderr = %q, want %d and %q", code, stderr, tt.wantExit, tt.wantErr)
			}
			if requests := submitCancelRequests(reg); !slices.Equal(requests, tt.wantRequests) {
				t.Errorf("requests = %v, want %v", requests, tt.wantRequests)
			}
		})
	}
}

func TestSubmitCancelByVersionIDFallsBackToLegacyDelete(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-456", "include=app"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "appStoreVersions", "id": "version-456",
			"attributes": {"platform": "IOS", "versionString": "1.0"},
			"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
		}
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-456/appStoreVersionSubmission"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"legacy-submission-456"}}`))
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/legacy-submission-456").JSONBody(`{"data":{"type":"reviewSubmissions","id":"legacy-submission-456","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.DELETE("/v1/appStoreVersionSubmissions/legacy-submission-456"), asctest.JSON(http.StatusNoContent, ""))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-456", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	var result asc.AppStoreVersionSubmissionCancelResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v (stdout=%q)", err, stdout)
	}
	if result.ID != "legacy-submission-456" || !result.Cancelled {
		t.Fatalf("unexpected result: %+v", result)
	}

	foundLegacyDelete := false
	requests := submitCancelRequests(reg)
	for _, r := range requests {
		if r == "DELETE /v1/appStoreVersionSubmissions/legacy-submission-456" {
			foundLegacyDelete = true
		}
	}
	if !foundLegacyDelete {
		t.Fatalf("expected legacy delete fallback; requests: %v", requests)
	}
}

func TestSubmitCancelByVersionIDTreatsCancelingModernSubmissionAsSuccess(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-456", "include=app"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "appStoreVersions",
			"id": "version-456",
			"attributes": {"platform": "IOS", "versionString": "1.0"},
			"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
		}
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{
		"data": [{
			"type": "reviewSubmissions",
			"id": "review-submission-456",
			"attributes": {
				"state": "CANCELING",
				"submittedDate": "2026-03-15T11:00:00Z"
			},
			"relationships": {
				"appStoreVersionForReview": {
					"data": {"type": "appStoreVersions", "id": "version-456"}
				}
			}
		}]
	}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-456", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result asc.AppStoreVersionSubmissionCancelResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v (stdout=%q)", err, stdout)
	}
	if result.ID != "review-submission-456" || !result.Cancelled || result.State != "CANCELING" {
		t.Fatalf("unexpected result: %+v", result)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-456?include=app",
		"GET /v1/apps/app-1/reviewSubmissions?filter%5Bplatform%5D=IOS&include=appStoreVersionForReview&limit=200",
	}
	requests := submitCancelRequestURIs(reg)
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitCancelByVersionIDModernConflictDoesNotFallBackToLegacy(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-456", "include=app"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "appStoreVersions",
			"id": "version-456",
			"attributes": {"platform": "IOS", "versionString": "1.0"},
			"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
		}
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{
		"data": [{
			"type": "reviewSubmissions",
			"id": "review-submission-456",
			"attributes": {"state": "WAITING_FOR_REVIEW"},
			"relationships": {
				"appStoreVersionForReview": {
					"data": {"type": "appStoreVersions", "id": "version-456"}
				}
			}
		}]
	}`))
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-submission-456").JSONBody(`{"data":{"type":"reviewSubmissions","id":"review-submission-456","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in cancellable state"}]}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-submission-456"), func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unexpected request: GET /v1/reviewSubmissions/review-submission-456")
	})

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-456", "--confirm")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `submission review-submission-456 is no longer cancellable`) {
		t.Fatalf("expected modern non-cancellable error, got %v", err)
	}
	if !strings.Contains(err.Error(), "Resource is not in cancellable state") {
		t.Fatalf("expected original ASC conflict detail to be preserved, got %v", err)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func TestSubmitCancelByVersionIDModernConflictRefreshesCancelingStateToSuccess(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-456", "include=app"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "appStoreVersions",
			"id": "version-456",
			"attributes": {"platform": "IOS", "versionString": "1.0"},
			"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
		}
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{
		"data": [{
			"type": "reviewSubmissions",
			"id": "review-submission-456",
			"attributes": {"state": "WAITING_FOR_REVIEW"},
			"relationships": {
				"appStoreVersionForReview": {
					"data": {"type": "appStoreVersions", "id": "version-456"}
				}
			}
		}]
	}`))
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-submission-456").JSONBody(`{"data":{"type":"reviewSubmissions","id":"review-submission-456","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in cancellable state"}]}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-submission-456"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "reviewSubmissions",
			"id": "review-submission-456",
			"attributes": {"state": "CANCELING"},
			"relationships": {
				"appStoreVersionForReview": {
					"data": {"type": "appStoreVersions", "id": "version-456"}
				}
			}
		}
	}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-456", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result asc.AppStoreVersionSubmissionCancelResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v (stdout=%q)", err, stdout)
	}
	if result.ID != "review-submission-456" || !result.Cancelled || result.State != "CANCELING" {
		t.Fatalf("unexpected result: %+v", result)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-456?include=app",
		"GET /v1/apps/app-1/reviewSubmissions?filter%5Bplatform%5D=IOS&include=appStoreVersionForReview&limit=200",
		"PATCH /v1/reviewSubmissions/review-submission-456",
		"GET /v1/reviewSubmissions/review-submission-456",
	}
	requests := submitCancelRequestURIs(reg)
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitCancelByVersionIDVersionLookupErrorFallsBackToLegacy(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-lookup-error", "include=app"), asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Server Error"}]}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-lookup-error/appStoreVersionSubmission"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"legacy-submission-123"}}`))
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/legacy-submission-123").JSONBody(`{"data":{"type":"reviewSubmissions","id":"legacy-submission-123","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.DELETE("/v1/appStoreVersionSubmissions/legacy-submission-123"), asctest.JSON(http.StatusNoContent, ""))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-lookup-error", "--confirm")
	if err != nil {
		t.Fatalf("expected legacy fallback success, got %v", err)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result asc.AppStoreVersionSubmissionCancelResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v (stdout=%q)", err, stdout)
	}
	if result.ID != "legacy-submission-123" || !result.Cancelled {
		t.Fatalf("unexpected result: %+v", result)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-lookup-error?include=app",
		"GET /v1/appStoreVersions/version-lookup-error/appStoreVersionSubmission",
		"PATCH /v1/reviewSubmissions/legacy-submission-123",
		"DELETE /v1/appStoreVersionSubmissions/legacy-submission-123",
	}
	requests := submitCancelRequestURIs(reg)
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitCancelByVersionIDVersionLookupErrorFallsBackToExplicitApp(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-lookup-error", "include=app"), asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Server Error"}]}`))
	reg.Register(asctest.GET("/v1/apps/app-123/reviewSubmissions", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{
		"data": [{
			"type": "reviewSubmissions",
			"id": "review-submission-123",
			"attributes": {"state": "READY_FOR_REVIEW"},
			"relationships": {
				"appStoreVersionForReview": {
					"data": {"type": "appStoreVersions", "id": "version-lookup-error"}
				}
			}
		}]
	}`))
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-submission-123").JSONBody(`{"data":{"type":"reviewSubmissions","id":"review-submission-123","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-submission-123"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-lookup-error", "--app", "app-123", "--confirm")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var result asc.AppStoreVersionSubmissionCancelResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v (stdout=%q)", err, stdout)
	}
	if result.ID != "review-submission-123" || !result.Cancelled {
		t.Fatalf("unexpected result: %+v", result)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-lookup-error?include=app",
		"GET /v1/apps/app-123/reviewSubmissions?include=appStoreVersionForReview&limit=200",
		"PATCH /v1/reviewSubmissions/review-submission-123",
	}
	requests := submitCancelRequestURIs(reg)
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitCancelByVersionIDModernLookupErrorFallsBackToLegacy(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-123", "include=app"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "appStoreVersions",
			"id": "version-123",
			"attributes": {"platform": "IOS", "versionString": "1.0"},
			"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
		}
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Server Error"}]}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-123/appStoreVersionSubmission"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"legacy-submission-123"}}`))
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/legacy-submission-123").JSONBody(`{"data":{"type":"reviewSubmissions","id":"legacy-submission-123","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.DELETE("/v1/appStoreVersionSubmissions/legacy-submission-123"), asctest.JSON(http.StatusNoContent, ""))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-123", "--confirm")
	if err != nil {
		t.Fatalf("expected legacy fallback success, got %v", err)
	}
	var result asc.AppStoreVersionSubmissionCancelResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v (stdout=%q)", err, stdout)
	}
	if result.ID != "legacy-submission-123" || !result.Cancelled {
		t.Fatalf("unexpected result: %+v", result)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-123?include=app",
		"GET /v1/apps/app-1/reviewSubmissions?filter%5Bplatform%5D=IOS&include=appStoreVersionForReview&limit=200",
		"GET /v1/appStoreVersions/version-123/appStoreVersionSubmission",
		"PATCH /v1/reviewSubmissions/legacy-submission-123",
		"DELETE /v1/appStoreVersionSubmissions/legacy-submission-123",
	}
	requests := submitCancelRequestURIs(reg)
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

// A failed read of the version must not be reported as a missing submission.
func TestSubmitCancelByVersionIDKeepsFailedLookup(t *testing.T) {
	for _, defaultApp := range []string{"", "stale-app"} {
		t.Run("default app "+defaultApp, func(t *testing.T) {
			setupSubmitCancelAuth(t)
			t.Setenv("ASC_APP_ID", defaultApp)

			reg := asctest.NewRegistry(t)
			if defaultApp != "" {
				reg.Register(asctest.GET("/v1/apps/stale-app/reviewSubmissions", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"There is no resource of type 'apps' with id 'stale-app'"}]}`))
			}
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"This request is forbidden for security reasons","detail":"The API key in use does not allow this request"}]}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionSubmission"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"There is no submission for this version"}]}`))

			_, stderr, code := runWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-1", "--confirm")
			if code != rootcmd.ExitAuth || !strings.Contains(stderr, "could not tell whether version") {
				t.Fatalf("exit code = %d, stderr = %q, want the failed read", code, stderr)
			}
		})
	}
}

func TestSubmitCancelByVersionIDMissingLegacySubmissionReturnsClearError(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-missing", "include=app"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-missing/appStoreVersionSubmission"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-missing", "--confirm")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `no active submission found for version "version-missing"`) {
		t.Fatalf("unexpected error: %v", err)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func TestSubmitCancelByVersionIDLegacyForbiddenSurfacesPermissionError(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-forbidden", "include=app"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "appStoreVersions",
			"id": "version-forbidden",
			"attributes": {"platform": "IOS", "versionString": "1.0"},
			"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
		}
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-forbidden/appStoreVersionSubmission"), asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-forbidden", "--confirm")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if strings.Contains(err.Error(), `no active submission found for version "version-forbidden"`) {
		t.Fatalf("expected legacy forbidden error to surface, got %v", err)
	}
	if !strings.Contains(strings.ToUpper(err.Error()), "FORBIDDEN") {
		t.Fatalf("expected forbidden error to be preserved, got %v", err)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func TestSubmitCancelByVersionIDReportsFinishedReviewSubmission(t *testing.T) {
	tests := []struct {
		state string
		want  string
	}{
		{state: "COMPLETE", want: "nothing left to cancel"},
		{state: "COMPLETING", want: "App Review is finishing it"},
	}

	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			setupSubmitCancelAuth(t)

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/appStoreVersions/version-456", "include=app"), asctest.JSON(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-456",
					"attributes": {"platform": "IOS", "versionString": "1.0"},
					"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
				}
			}`))
			reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "historical-submission",
					"attributes": {
						"state": "`+tt.state+`",
						"submittedDate": "2026-03-15T11:00:00Z"
					},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {"type": "appStoreVersions", "id": "version-456"}
						}
					}
				}]
			}`))
			reg.Register(asctest.GET("/v1/appStoreVersions/version-456/appStoreVersionSubmission"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))

			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-456", "--confirm")
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			for _, want := range []string{
				`submit cancel: version "version-456" has no active submission to cancel: review submission historical-submission is already ` + tt.state,
				tt.want,
				"asc review submissions-get --id historical-submission",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err, want)
				}
			}
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d", got, rootcmd.ExitConflict)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}

			wantRequests := []string{
				"GET /v1/appStoreVersions/version-456?include=app",
				"GET /v1/apps/app-1/reviewSubmissions?filter%5Bplatform%5D=IOS&include=appStoreVersionForReview&limit=200",
				"GET /v1/appStoreVersions/version-456/appStoreVersionSubmission",
			}
			requests := submitCancelRequestURIs(reg)
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
			}
		})
	}
}

func TestSubmitCancelByIDExplainsNonCancellableState(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-submission-456").JSONBody(`{"data":{"type":"reviewSubmissions","id":"review-submission-456","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in cancellable state"}]}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-submission-456"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-submission-456","attributes":{"state":"UNRESOLVED_ISSUES"}}}`))

	stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--id", "review-submission-456", "--confirm")

	if runErr == nil {
		t.Fatal("expected error, got nil")
	}
	for _, want := range []string{
		"submit cancel: review submission review-submission-456 cannot be canceled in state UNRESOLVED_ISSUES",
		"Resolution Center",
		"Resource is not in cancellable state",
	} {
		if !strings.Contains(runErr.Error(), want) {
			t.Fatalf("error %q does not contain %q", runErr, want)
		}
	}
	wantRequests := []string{
		"PATCH /v1/reviewSubmissions/review-submission-456",
		"GET /v1/reviewSubmissions/review-submission-456",
	}
	requests := submitCancelRequests(reg)
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func TestSubmitCancelByVersionIDModernConflictExplainsRefreshedState(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-456", "include=app"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "appStoreVersions",
			"id": "version-456",
			"attributes": {"platform": "IOS", "versionString": "1.0"},
			"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
		}
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{
		"data": [{
			"type": "reviewSubmissions",
			"id": "review-submission-456",
			"attributes": {"state": "READY_FOR_REVIEW"},
			"relationships": {
				"appStoreVersionForReview": {
					"data": {"type": "appStoreVersions", "id": "version-456"}
				}
			}
		}]
	}`))
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-submission-456").JSONBody(`{"data":{"type":"reviewSubmissions","id":"review-submission-456","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in cancellable state"}]}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-submission-456"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-submission-456","attributes":{"state":"READY_FOR_REVIEW"}}}`))

	stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-456", "--confirm")

	if runErr == nil {
		t.Fatal("expected error, got nil")
	}
	for _, want := range []string{
		"submit cancel: review submission review-submission-456 cannot be canceled in state READY_FOR_REVIEW",
		"unsubmitted draft",
		"Resource is not in cancellable state",
	} {
		if !strings.Contains(runErr.Error(), want) {
			t.Fatalf("error %q does not contain %q", runErr, want)
		}
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func TestSubmitCancelByVersionIDLegacyLookupConflictExplainsState(t *testing.T) {
	setupSubmitCancelAuth(t)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/version-456", "include=app"), asctest.JSON(http.StatusOK, `{
		"data": {
			"type": "appStoreVersions", "id": "version-456",
			"attributes": {"platform": "IOS", "versionString": "1.0"},
			"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
		}
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-456/appStoreVersionSubmission"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"submission-456"}}`))
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/submission-456").JSONBody(`{"data":{"type":"reviewSubmissions","id":"submission-456","attributes":{"canceled":true}}}`), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in cancellable state"}]}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/submission-456"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"submission-456","attributes":{"state":"COMPLETE"}}}`))

	stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg), "submit", "cancel", "--version-id", "version-456", "--confirm")

	if runErr == nil {
		t.Fatal("expected error, got nil")
	}
	for _, want := range []string{
		"submit cancel: review submission submission-456 cannot be canceled in state COMPLETE",
		"nothing left to cancel",
		"Resource is not in cancellable state",
	} {
		if !strings.Contains(runErr.Error(), want) {
			t.Fatalf("error %q does not contain %q", runErr, want)
		}
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func TestSubmitCancelTreatsCancelingStateAsSuccessForEachSelector(t *testing.T) {
	conflict := asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in cancellable state"}]}`)
	canceling := func(id string) asctest.Responder {
		return asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"`+id+`","attributes":{"state":"CANCELING"}}}`)
	}
	cancelPatch := func(id string) asctest.Matcher {
		return asctest.PATCH("/v1/reviewSubmissions/" + id).JSONBody(`{"data":{"type":"reviewSubmissions","id":"` + id + `","attributes":{"canceled":true}}}`)
	}

	tests := []struct {
		name     string
		args     []string
		register func(reg *asctest.Registry)
		wantID   string
	}{
		{
			name: "id",
			args: []string{"--id", "review-submission-456"},
			register: func(reg *asctest.Registry) {
				reg.Register(cancelPatch("review-submission-456"), conflict)
				reg.Register(asctest.GET("/v1/reviewSubmissions/review-submission-456"), canceling("review-submission-456"))
			},
			wantID: "review-submission-456",
		},
		{
			name: "version-id legacy lookup",
			args: []string{"--version-id", "version-456"},
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/appStoreVersions/version-456", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-456","relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
				reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
				reg.Register(asctest.GET("/v1/appStoreVersions/version-456/appStoreVersionSubmission"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"submission-456"}}`))
				reg.Register(cancelPatch("submission-456"), conflict)
				reg.Register(asctest.GET("/v1/reviewSubmissions/submission-456"), canceling("submission-456"))
			},
			wantID: "submission-456",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupSubmitCancelAuth(t)
			reg := asctest.NewRegistry(t)
			tt.register(reg)

			args := append([]string{"submit", "cancel"}, tt.args...)
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), append(args, "--confirm")...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			var result asc.AppStoreVersionSubmissionCancelResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("failed to parse JSON output: %v (stdout=%q)", err, stdout)
			}
			want := asc.AppStoreVersionSubmissionCancelResult{ID: tt.wantID, Cancelled: true, State: "CANCELING"}
			if result != want {
				t.Fatalf("unexpected result: got %+v want %+v", result, want)
			}
		})
	}
}

func submitCancelRequests(reg *asctest.Registry) []string {
	requests := make([]string, 0, len(reg.Requests()))
	for _, req := range reg.Requests() {
		requests = append(requests, req.Method+" "+req.URL.Path)
	}
	return requests
}

func submitCancelRequestURIs(reg *asctest.Registry) []string {
	requests := make([]string, 0, len(reg.Requests()))
	for _, req := range reg.Requests() {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())
	}
	return requests
}
