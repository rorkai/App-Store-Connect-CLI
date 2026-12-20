package submit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// TestPrepareReviewSubmissionForCreateDoesNotCancelSubmissionForAnotherVersion
// proves that preparation never withdraws a review submission holding another
// version's review items.
func TestPrepareReviewSubmissionForCreateDoesNotCancelSubmissionForAnotherVersion(t *testing.T) {
	requests := make([]string, 0, 2)
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "other-version-submission",
					"attributes": {"state": "READY_FOR_REVIEW", "platform": "IOS"},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {"type": "appStoreVersions", "id": "version-2"}
						}
					}
				}],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/other-version-submission/items":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissionItems",
					"id": "other-version-item",
					"relationships": {
						"appStoreVersion": {
							"data": {"type": "appStoreVersions", "id": "version-2"}
						}
					}
				}],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/reviewSubmissions/other-version-submission/items"}
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	stderr := captureSubmitStderr(t, func(w io.Writer) {
		got, err := prepareReviewSubmissionForCreate(context.Background(), w, client, "app-1", "IOS", "version-1", nil)
		if err != nil {
			t.Fatalf("prepareReviewSubmissionForCreate() error: %v", err)
		}
		if got.reuseSubmissionID != "" {
			t.Fatalf("expected no reusable submission, got %#v", got)
		}
	})

	wantRequests := []string{
		"GET /v1/apps/app-1/reviewSubmissions?filter%5Bplatform%5D=IOS&filter%5Bstate%5D=READY_FOR_REVIEW&include=appStoreVersionForReview&limit=200",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
	if !strings.Contains(stderr, "Skipped stale review submission other-version-submission") {
		t.Fatalf("expected skip diagnostic naming the submission, got %q", stderr)
	}
	if !strings.Contains(stderr, "asc submit cancel") {
		t.Fatalf("expected skip diagnostic to point at explicit cancellation, got %q", stderr)
	}
}

// TestPrepareReviewSubmissionForCreateDoesNotCancelUnprovenSubmission proves
// that a failed item lookup blocks reuse without falling back to cancellation.
func TestPrepareReviewSubmissionForCreateDoesNotCancelUnprovenSubmission(t *testing.T) {
	requests := make([]string, 0, 2)
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "unproven-submission",
					"attributes": {"state": "READY_FOR_REVIEW", "platform": "IOS"}
				}],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/unproven-submission/items":
			return submitJSONResponse(http.StatusBadRequest, `{"errors":[{"status":"400","title":"Invalid request"}]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	stderr := captureSubmitStderr(t, func(w io.Writer) {
		got, err := prepareReviewSubmissionForCreate(context.Background(), w, client, "app-1", "IOS", "version-1", nil)
		if err == nil {
			t.Fatal("expected unproven submission inspection to fail")
		}
		if got.reuseSubmissionID != "" {
			t.Fatalf("expected unproven submission not to be reused, got %#v", got)
		}
	})

	for _, request := range requests {
		if strings.HasPrefix(request, http.MethodPatch) {
			t.Fatalf("expected no cancellation request, got %v", requests)
		}
	}
	if stderr != "" {
		t.Fatalf("expected preparation failure to return through the error channel, got stderr %q", stderr)
	}
}

func TestSubmitCancelAppOwnershipMismatchValidationDiagnostic(t *testing.T) {
	d, _ := newSubmitTestDeps(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/ver-1" {
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "ver-1",
					"attributes": {"platform": "IOS", "versionString": "1.0.0"},
					"relationships": {"app": {"data": {"type": "apps", "id": "app-real"}}}
				}
			}`)
		}
		t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		return nil, nil
	}))
	cmd := newSubmitCancelCommand(d)
	if err := cmd.FlagSet.Parse([]string{"--app", "app-other", "--version-id", "ver-1", "--confirm"}); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	err := cmd.Exec(context.Background(), nil)
	if err == nil {
		t.Fatal("expected ownership mismatch error, got nil")
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("expected validation error, got %v", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticInvalidInput || diag.Parameter != "--version-id" {
		t.Fatalf("diagnostic = %+v (ok=%v), want %s on --version-id", diag, ok, shared.DiagnosticInvalidInput)
	}
}

func TestSubmitStatusDecodesIncludedVersionBeforeFallback(t *testing.T) {
	t.Run("uses included appStoreVersionForReview without extra GET", func(t *testing.T) {
		d, stdout := newSubmitTestDeps(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/sub-1" {
				return submitJSONResponse(http.StatusOK, `{
					"data": {
						"type": "reviewSubmissions",
						"id": "sub-1",
						"attributes": {"state": "WAITING_FOR_REVIEW", "platform": "IOS"},
						"relationships": {
							"appStoreVersionForReview": {"data": {"type": "appStoreVersions", "id": "ver-1"}}
						}
					},
					"included": [
						{"type": "apps", "id": "app-1", "attributes": {"name": "Example"}},
						{"type": "appStoreVersions", "id": "ver-1", "attributes": {"versionString": "2.3.4", "platform": "IOS", "appVersionState": "WAITING_FOR_REVIEW"}}
					]
				}`)
			}
			t.Fatalf("unexpected extra request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}))
		cmd := newSubmitStatusCommand(d)
		if err := cmd.FlagSet.Parse([]string{"--id", "sub-1", "--output", "json"}); err != nil {
			t.Fatalf("parse flags: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("Exec() error: %v", err)
		}
		var payload struct {
			VersionID     string `json:"versionId"`
			VersionString string `json:"versionString"`
			Platform      string `json:"platform"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal stdout: %v (%s)", err, stdout.String())
		}
		if payload.VersionID != "ver-1" || payload.VersionString != "2.3.4" || payload.Platform != "IOS" {
			t.Fatalf("unexpected payload: %+v", payload)
		}
	})

	t.Run("falls back to GetAppStoreVersion when included version lacks attributes", func(t *testing.T) {
		versionFetched := false
		d, stdout := newSubmitTestDeps(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v1/reviewSubmissions/sub-1":
				return submitJSONResponse(http.StatusOK, `{
					"data": {
						"type": "reviewSubmissions",
						"id": "sub-1",
						"attributes": {"state": "WAITING_FOR_REVIEW", "platform": "IOS"},
						"relationships": {
							"appStoreVersionForReview": {"data": {"type": "appStoreVersions", "id": "ver-1"}}
						}
					},
					"included": [
						{"type": "appStoreVersions", "id": "ver-1"}
					]
				}`)
			case "/v1/appStoreVersions/ver-1":
				versionFetched = true
				return submitJSONResponse(http.StatusOK, `{
					"data": {"type": "appStoreVersions", "id": "ver-1", "attributes": {"versionString": "2.3.5", "platform": "IOS", "appVersionState": "WAITING_FOR_REVIEW"}}
				}`)
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		}))
		cmd := newSubmitStatusCommand(d)
		if err := cmd.FlagSet.Parse([]string{"--id", "sub-1", "--output", "json"}); err != nil {
			t.Fatalf("parse flags: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("Exec() error: %v", err)
		}
		if !versionFetched {
			t.Fatal("expected fallback GetAppStoreVersion request")
		}
		if !strings.Contains(stdout.String(), `"2.3.5"`) {
			t.Fatalf("expected version 2.3.5 in stdout, got %s", stdout.String())
		}
	})

	t.Run("falls back to GetAppStoreVersion when submission and included version both omit state", func(t *testing.T) {
		versionFetched := false
		d, stdout := newSubmitTestDeps(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/v1/reviewSubmissions/sub-1":
				return submitJSONResponse(http.StatusOK, `{
					"data": {
						"type": "reviewSubmissions",
						"id": "sub-1",
						"attributes": {"platform": "IOS"},
						"relationships": {
							"appStoreVersionForReview": {"data": {"type": "appStoreVersions", "id": "ver-1"}}
						}
					},
					"included": [
						{"type": "appStoreVersions", "id": "ver-1", "attributes": {"versionString": "2.3.6", "platform": "IOS"}}
					]
				}`)
			case "/v1/appStoreVersions/ver-1":
				versionFetched = true
				return submitJSONResponse(http.StatusOK, `{
					"data": {"type": "appStoreVersions", "id": "ver-1", "attributes": {"versionString": "2.3.6", "platform": "IOS", "appVersionState": "WAITING_FOR_REVIEW"}}
				}`)
			default:
				t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
				return nil, nil
			}
		}))
		cmd := newSubmitStatusCommand(d)
		if err := cmd.FlagSet.Parse([]string{"--id", "sub-1", "--output", "json"}); err != nil {
			t.Fatalf("parse flags: %v", err)
		}
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("Exec() error: %v", err)
		}
		if !versionFetched {
			t.Fatal("expected fallback GetAppStoreVersion request when neither submission nor included version has state")
		}
		var payload struct {
			VersionID     string `json:"versionId"`
			VersionString string `json:"versionString"`
			Platform      string `json:"platform"`
			State         string `json:"state"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal stdout: %v (%s)", err, stdout.String())
		}
		if payload.VersionID != "ver-1" || payload.VersionString != "2.3.6" || payload.Platform != "IOS" || payload.State != "WAITING_FOR_REVIEW" {
			t.Fatalf("unexpected payload: %+v", payload)
		}
	})
}
