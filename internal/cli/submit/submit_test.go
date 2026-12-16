package submit

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestSubmitStatusCommand_ByIDUsesReviewSubmissionEndpoint(t *testing.T) {
	setupSubmitAuth(t)

	requests := make([]string, 0, 2)
	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/review-submission-123":
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "reviewSubmissions",
					"id": "review-submission-123",
					"attributes": {
						"state": "IN_REVIEW",
						"submittedDate": "2026-03-16T10:00:00Z"
					},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {
								"type": "appStoreVersions",
								"id": "version-123"
							}
						}
					}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {
						"versionString": "1.2.3",
						"platform": "IOS",
						"appStoreState": "WAITING_FOR_REVIEW"
					}
				}
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	})

	d, stdoutBuf := newSubmitTestDeps(t, transport)
	cmd := newSubmitStatusCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--id", "review-submission-123", "--output", "json"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	stdout := stdoutBuf.String()
	if err != nil {
		t.Fatalf("expected command to succeed, got %v", err)
	}

	var result asc.AppStoreVersionSubmissionStatusResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
	}
	if result.ID != "review-submission-123" {
		t.Fatalf("expected review submission ID, got %q", result.ID)
	}
	if result.VersionID != "version-123" {
		t.Fatalf("expected version ID version-123, got %q", result.VersionID)
	}
	if result.VersionString != "1.2.3" {
		t.Fatalf("expected version string 1.2.3, got %q", result.VersionString)
	}
	if result.Platform != "IOS" {
		t.Fatalf("expected platform IOS, got %q", result.Platform)
	}
	if result.State != "IN_REVIEW" {
		t.Fatalf("expected review submission state IN_REVIEW, got %q", result.State)
	}
	if result.CreatedDate == nil || *result.CreatedDate != "2026-03-16T10:00:00Z" {
		t.Fatalf("expected submittedDate to be surfaced as createdDate, got %+v", result.CreatedDate)
	}

	wantRequests := []string{
		"GET /v1/reviewSubmissions/review-submission-123?include=appStoreVersionForReview",
		"GET /v1/appStoreVersions/version-123",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitStatusCommand_ByIDIgnoresInaccessibleItemLookup(t *testing.T) {
	setupSubmitAuth(t)

	tests := []struct {
		name       string
		statusCode int
		body       string
	}{
		{
			name:       "forbidden items lookup",
			statusCode: http.StatusForbidden,
			body:       `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`,
		},
		{
			name:       "missing items lookup",
			statusCode: http.StatusNotFound,
			body:       `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := make([]string, 0, 3)
			transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests = append(requests, req.Method+" "+req.URL.RequestURI())

				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/review-submission-123":
					return submitJSONResponse(http.StatusOK, `{
						"data": {
							"type": "reviewSubmissions",
							"id": "review-submission-123",
							"attributes": {
								"state": "IN_REVIEW",
								"submittedDate": "2026-03-16T10:00:00Z"
							}
						}
					}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/review-submission-123/items":
					return submitJSONResponse(test.statusCode, test.body)
				default:
					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
				}
			})

			d, stdoutBuf := newSubmitTestDeps(t, transport)
			cmd := newSubmitStatusCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{"--id", "review-submission-123", "--output", "json"}); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			err := cmd.Exec(context.Background(), nil)
			stdout := stdoutBuf.String()
			if err != nil {
				t.Fatalf("expected command to succeed, got %v", err)
			}

			var result asc.AppStoreVersionSubmissionStatusResult
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
			}
			if result.ID != "review-submission-123" {
				t.Fatalf("expected review submission ID, got %q", result.ID)
			}
			if result.State != "IN_REVIEW" {
				t.Fatalf("expected review submission state IN_REVIEW, got %q", result.State)
			}
			if result.VersionID != "" {
				t.Fatalf("expected empty version ID when items lookup is inaccessible, got %q", result.VersionID)
			}
			if result.VersionString != "" {
				t.Fatalf("expected empty version string when items lookup is inaccessible, got %q", result.VersionString)
			}
			if result.Platform != "" {
				t.Fatalf("expected empty platform when items lookup is inaccessible, got %q", result.Platform)
			}
			if result.CreatedDate == nil || *result.CreatedDate != "2026-03-16T10:00:00Z" {
				t.Fatalf("expected submittedDate to remain available, got %+v", result.CreatedDate)
			}

			wantRequests := []string{
				"GET /v1/reviewSubmissions/review-submission-123?include=appStoreVersionForReview",
				"GET /v1/reviewSubmissions/review-submission-123/items?fields%5BreviewSubmissionItems%5D=state%2CappStoreVersion&include=appStoreVersion&limit=200",
			}
			if !reflect.DeepEqual(requests, wantRequests) {
				t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
			}
		})
	}
}

func TestSubmitStatusCommand_ByVersionIDUsesReviewSubmissionsForCurrentSubmission(t *testing.T) {
	setupSubmitAuth(t)

	requests := make([]string, 0, 2)
	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			if got := req.URL.Query().Get("include"); got != "app" {
				return nil, fmt.Errorf("expected include=app, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {
						"versionString": "1.2.3",
						"platform": "IOS",
						"appStoreState": "WAITING_FOR_REVIEW"
					},
					"relationships": {
						"app": {
							"data": {
								"type": "apps",
								"id": "app-123"
							}
						}
					}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions":
			if got := req.URL.Query().Get("include"); got != "appStoreVersionForReview" {
				return nil, fmt.Errorf("expected include=appStoreVersionForReview, got %q", got)
			}
			if got := req.URL.Query().Get("limit"); got != "200" {
				return nil, fmt.Errorf("expected limit=200, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{
						"type": "reviewSubmissions",
						"id": "review-submission-other",
						"attributes": {
							"state": "READY_FOR_REVIEW"
						},
						"relationships": {
							"appStoreVersionForReview": {
								"data": {
									"type": "appStoreVersions",
									"id": "version-other"
								}
							}
						}
					},
					{
						"type": "reviewSubmissions",
						"id": "review-submission-123",
						"attributes": {
							"state": "IN_REVIEW",
							"submittedDate": "2026-03-16T11:00:00Z"
						},
						"relationships": {
							"appStoreVersionForReview": {
								"data": {
									"type": "appStoreVersions",
									"id": "version-123"
								}
							}
						}
					}
				],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-123/reviewSubmissions"}
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	})

	d, stdoutBuf := newSubmitTestDeps(t, transport)
	cmd := newSubmitStatusCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--output", "json"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	stdout := stdoutBuf.String()
	if err != nil {
		t.Fatalf("expected command to succeed, got %v", err)
	}

	var result asc.AppStoreVersionSubmissionStatusResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
	}
	if result.ID != "review-submission-123" {
		t.Fatalf("expected review submission ID review-submission-123, got %q", result.ID)
	}
	if result.VersionID != "version-123" {
		t.Fatalf("expected version ID version-123, got %q", result.VersionID)
	}
	if result.State != "IN_REVIEW" {
		t.Fatalf("expected review submission state IN_REVIEW, got %q", result.State)
	}
	if result.VersionString != "1.2.3" || result.Platform != "IOS" {
		t.Fatalf("unexpected version details: %+v", result)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-123?include=app",
		"GET /v1/apps/app-123/reviewSubmissions?filter%5Bplatform%5D=IOS&include=appStoreVersionForReview&limit=200",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitStatusCommand_ByVersionIDFallsBackToLegacyRelationshipAndVersionState(t *testing.T) {
	setupSubmitAuth(t)

	requests := make([]string, 0, 3)
	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			if got := req.URL.Query().Get("include"); got != "app" {
				return nil, fmt.Errorf("expected include=app, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {
						"versionString": "1.2.3",
						"platform": "IOS",
						"appStoreState": "WAITING_FOR_REVIEW"
					},
					"relationships": {
						"app": {
							"data": {
								"type": "apps",
								"id": "app-123"
							}
						}
					}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-123/reviewSubmissions"}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersionSubmissions",
					"id": "legacy-submission-123",
					"attributes": {
						"createdDate": "2026-03-16T09:00:00Z"
					},
					"relationships": {
						"appStoreVersion": {
							"data": {
								"type": "appStoreVersions",
								"id": "version-123"
							}
						}
					}
				}
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	})

	d, stdoutBuf := newSubmitTestDeps(t, transport)
	cmd := newSubmitStatusCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--output", "json"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	stdout := stdoutBuf.String()
	if err != nil {
		t.Fatalf("expected command to succeed, got %v", err)
	}

	var result asc.AppStoreVersionSubmissionStatusResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
	}
	if result.ID != "legacy-submission-123" {
		t.Fatalf("expected legacy submission ID fallback, got %q", result.ID)
	}
	if result.State != "WAITING_FOR_REVIEW" {
		t.Fatalf("expected version state fallback WAITING_FOR_REVIEW, got %q", result.State)
	}
	if result.CreatedDate == nil || *result.CreatedDate != "2026-03-16T09:00:00Z" {
		t.Fatalf("expected legacy created date, got %+v", result.CreatedDate)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-123?include=app",
		"GET /v1/apps/app-123/reviewSubmissions?filter%5Bplatform%5D=IOS&include=appStoreVersionForReview&limit=200",
		"GET /v1/appStoreVersions/version-123/appStoreVersionSubmission",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitStatusCommand_ByVersionIDFallsBackWhenReviewSubmissionListingIsForbidden(t *testing.T) {
	setupSubmitAuth(t)

	requests := make([]string, 0, 3)
	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			if got := req.URL.Query().Get("include"); got != "app" {
				return nil, fmt.Errorf("expected include=app, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {
						"versionString": "1.2.3",
						"platform": "IOS",
						"appStoreState": "WAITING_FOR_REVIEW"
					},
					"relationships": {
						"app": {
							"data": {
								"type": "apps",
								"id": "app-123"
							}
						}
					}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions":
			return submitJSONResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersionSubmissions",
					"id": "legacy-submission-123",
					"attributes": {
						"createdDate": "2026-03-16T09:00:00Z"
					},
					"relationships": {
						"appStoreVersion": {
							"data": {
								"type": "appStoreVersions",
								"id": "version-123"
							}
						}
					}
				}
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	})

	d, stdoutBuf := newSubmitTestDeps(t, transport)
	cmd := newSubmitStatusCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--output", "json"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	stdout := stdoutBuf.String()
	if err != nil {
		t.Fatalf("expected command to succeed, got %v", err)
	}

	var result asc.AppStoreVersionSubmissionStatusResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
	}
	if result.ID != "legacy-submission-123" {
		t.Fatalf("expected legacy submission ID fallback, got %q", result.ID)
	}
	if result.State != "WAITING_FOR_REVIEW" {
		t.Fatalf("expected version state fallback WAITING_FOR_REVIEW, got %q", result.State)
	}
	if result.CreatedDate == nil || *result.CreatedDate != "2026-03-16T09:00:00Z" {
		t.Fatalf("expected legacy created date, got %+v", result.CreatedDate)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-123?include=app",
		"GET /v1/apps/app-123/reviewSubmissions?filter%5Bplatform%5D=IOS&include=appStoreVersionForReview&limit=200",
		"GET /v1/appStoreVersions/version-123/appStoreVersionSubmission",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitStatusCommand_ByIDNotFoundSuggestsVersionIDFallback(t *testing.T) {
	setupSubmitAuth(t)

	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/missing-submission" {
			return submitJSONResponse(http.StatusNotFound, `{
				"errors": [{
					"status": "404",
					"code": "NOT_FOUND",
					"title": "Not Found"
				}]
			}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	})

	d, _ := newSubmitTestDeps(t, transport)
	cmd := newSubmitStatusCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--id", "missing-submission"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `retry with --version-id to inspect the App Store version state`) {
		t.Fatalf("expected fallback hint in error, got %v", err)
	}
}

type submitRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn submitRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func setupSubmitAuth(t *testing.T) {
	t.Helper()

	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeSubmitECDSAPEM(t, keyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_KEY_ID", "TEST_KEY")
	t.Setenv("ASC_ISSUER_ID", "TEST_ISSUER")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_MAX_RETRIES", "0")
}

func writeSubmitECDSAPEM(t *testing.T, path string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key error: %v", err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if data == nil {
		t.Fatal("failed to encode PEM")
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write key file error: %v", err)
	}
}

func submitJSONResponse(status int, body string) (*http.Response, error) {
	return &http.Response{
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestSubmitCancelCommand_ByVersionIDAttemptsReviewCancelThenFallsBackToLegacyDelete(t *testing.T) {
	setupSubmitAuth(t)

	requests := make([]string, 0, 6)
	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.Path)

		switch {
		// Modern: resolve app ID from version — return version with app relationship
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123" && req.URL.Query().Get("include") == "app":
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions", "id": "version-123",
					"attributes": {"platform": "IOS", "versionString": "1.0"},
					"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
				}
			}`)
		// Modern: find review submissions for app — return empty (no active submission)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/reviewSubmissions"):
			return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`)
		// Legacy: version submission lookup
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"legacy-submission-123"}}`)
		// Modern cancel attempt (fails — not a modern submission)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/legacy-submission-123":
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		// Legacy delete (succeeds)
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/appStoreVersionSubmissions/legacy-submission-123":
			return submitJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})

	d, _ := newSubmitTestDeps(t, transport)
	cmd := newSubmitCancelCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), nil); err != nil {
		t.Fatalf("expected command to succeed, got %v", err)
	}

	// Should try modern API first, then fall back to legacy
	foundLegacyGet := false
	foundLegacyDelete := false
	for _, r := range requests {
		if r == "GET /v1/appStoreVersions/version-123/appStoreVersionSubmission" {
			foundLegacyGet = true
		}
		if r == "DELETE /v1/appStoreVersionSubmissions/legacy-submission-123" {
			foundLegacyDelete = true
		}
	}
	if !foundLegacyGet || !foundLegacyDelete {
		t.Fatalf("expected legacy fallback flow; requests: %v", requests)
	}
}

func TestSubmitCancelCommand_ByVersionIDIgnoresStaleEnvAppIDForModernLookup(t *testing.T) {
	setupSubmitAuth(t)
	t.Setenv("ASC_APP_ID", "wrong-app")

	requests := make([]string, 0, 3)
	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			if got := req.URL.Query().Get("include"); got != "app" {
				return nil, fmt.Errorf("expected include=app, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {"platform": "IOS", "versionString": "1.0"},
					"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "review-submission-123",
					"attributes": {"state": "READY_FOR_REVIEW"},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {"type": "appStoreVersions", "id": "version-123"}
						}
					}
					}],
					"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions"}
				}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/review-submission-123":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-submission-123"}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/wrong-app/reviewSubmissions":
			t.Fatalf("modern lookup should not use stale ASC_APP_ID; request: %s", req.URL.RequestURI())
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123/appStoreVersionSubmission":
			t.Fatalf("legacy lookup should not be used when modern lookup succeeds")
		}

		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	})

	d, _ := newSubmitTestDeps(t, transport)
	cmd := newSubmitCancelCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), nil); err != nil {
		t.Fatalf("expected command to succeed, got %v", err)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-123?include=app",
		"GET /v1/apps/app-1/reviewSubmissions?filter%5Bplatform%5D=IOS&include=appStoreVersionForReview&limit=200",
		"PATCH /v1/reviewSubmissions/review-submission-123",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitCancelCommand_ByVersionIDExplicitAppMismatchFailsFast(t *testing.T) {
	setupSubmitAuth(t)

	requests := make([]string, 0, 2)
	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			if got := req.URL.Query().Get("include"); got != "app" {
				return nil, fmt.Errorf("expected include=app, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {"platform": "IOS", "versionString": "1.0"},
					"relationships": {"app": {"data": {"type": "apps", "id": "app-actual"}}}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-actual/reviewSubmissions":
			t.Fatalf("did not expect lookup against version-owned app when explicit --app mismatches")
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-expected/reviewSubmissions":
			t.Fatalf("did not expect modern lookup to continue after explicit --app mismatch")
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123/appStoreVersionSubmission":
			t.Fatalf("did not expect legacy fallback after explicit --app mismatch")
		}

		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	})

	d, _ := newSubmitTestDeps(t, transport)
	cmd := newSubmitCancelCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--app", "app-expected", "--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	if err == nil {
		t.Fatal("expected explicit --app mismatch to fail, got nil")
	}
	if !strings.Contains(err.Error(), `version "version-123" belongs to app "app-actual", not "app-expected"`) {
		t.Fatalf("expected mismatch error, got %v", err)
	}

	wantRequests := []string{
		"GET /v1/appStoreVersions/version-123?include=app",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitCancelCommand_ByVersionIDRequiresExplicitAppOwnership(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"forbidden", http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`},
		{"missing linkage", http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-123"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupSubmitAuth(t)
			var requests []string
			transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				request := req.Method + " " + req.URL.Path
				requests = append(requests, req.Method+" "+req.URL.RequestURI())
				switch request {
				case "GET /v1/appStoreVersions/version-123":
					return submitJSONResponse(tc.status, tc.body)
				case "GET /v1/apps/app-expected/reviewSubmissions":
					return submitJSONResponse(http.StatusOK, `{"data":[]}`)
				case "GET /v1/appStoreVersions/version-123/appStoreVersionSubmission":
					return submitJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"legacy-submission-123"}}`)
				case "PATCH /v1/reviewSubmissions/legacy-submission-123":
					return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
				case "DELETE /v1/appStoreVersionSubmissions/legacy-submission-123":
					return submitJSONResponse(http.StatusNoContent, "")
				default:
					return nil, fmt.Errorf("unexpected request %s", request)
				}
			})
			d, stdoutBuf := newSubmitTestDeps(t, transport)
			cmd := newSubmitCancelCommand(d)
			if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--app", "app-expected", "--confirm", "--output", "json"}); err != nil {
				t.Fatalf("parse: %v", err)
			}
			err := cmd.Exec(context.Background(), nil)
			stdout := stdoutBuf.String()
			if err == nil || !strings.Contains(err.Error(), `could not verify app "app-expected" owns version "version-123"`) || stdout != "" {
				t.Errorf("expected ownership failure with no receipt, stdout=%q err=%v", stdout, err)
			}
			want := []string{
				"GET /v1/appStoreVersions/version-123?include=app",
				"GET /v1/apps/app-expected/reviewSubmissions?include=appStoreVersionForReview&limit=200",
			}
			if !reflect.DeepEqual(requests, want) {
				t.Errorf("requests = %v, want %v", requests, want)
			}
		})
	}
}

func TestSubmitCancelCommand_ByVersionIDModernLookupTimeoutRefreshesLegacyFallbackContext(t *testing.T) {
	setupSubmitAuth(t)
	t.Setenv("ASC_TIMEOUT", "40ms")

	requests := make([]string, 0, 5)
	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			if got := req.URL.Query().Get("include"); got != "app" {
				return nil, fmt.Errorf("expected include=app, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {"platform": "IOS", "versionString": "1.0"},
					"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			<-req.Context().Done()
			return nil, req.Context().Err()
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"legacy-submission-123"}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/legacy-submission-123":
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/appStoreVersionSubmissions/legacy-submission-123":
			return submitJSONResponse(http.StatusNoContent, "")
		}

		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	})

	d, stdoutBuf := newSubmitTestDeps(t, transport)
	cmd := newSubmitCancelCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--app", "app-1", "--confirm", "--output", "json"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	stdout := stdoutBuf.String()
	if err != nil {
		t.Fatalf("expected legacy fallback success after timeout refresh, got %v", err)
	}

	var result asc.AppStoreVersionSubmissionCancelResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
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
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestSubmitCancelCommand_ByVersionIDModernConflictSurfacesModernError(t *testing.T) {
	setupSubmitAuth(t)

	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			if got := req.URL.Query().Get("include"); got != "app" {
				return nil, fmt.Errorf("expected include=app, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {"platform": "IOS", "versionString": "1.0"},
					"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "review-submission-123",
					"attributes": {"state": "WAITING_FOR_REVIEW"},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {"type": "appStoreVersions", "id": "version-123"}
						}
					}
				}],
				"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
			}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/review-submission-123":
			return submitJSONResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in cancellable state"}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123/appStoreVersionSubmission":
			t.Fatalf("did not expect legacy fallback after matched modern submission conflict")
		}

		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	})

	d, _ := newSubmitTestDeps(t, transport)
	cmd := newSubmitCancelCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "version-123", "--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `submission review-submission-123 is no longer cancellable`) {
		t.Fatalf("expected modern non-cancellable error, got %v", err)
	}
	if !strings.Contains(err.Error(), "Resource is not in cancellable state") {
		t.Fatalf("expected original ASC conflict detail to be preserved, got %v", err)
	}
}

func TestSubmitCancelCommand_ByIDNotFoundReportsReviewSubmissionError(t *testing.T) {
	setupSubmitAuth(t)

	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/missing-review-id" {
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	})

	d, _ := newSubmitTestDeps(t, transport)
	cmd := newSubmitCancelCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--id", "missing-review-id", "--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `no review submission found for ID "missing-review-id"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSubmitCancelCommand_ByVersionIDNotFoundReportsLegacySubmissionError(t *testing.T) {
	setupSubmitAuth(t)

	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		switch {
		// Modern: resolve app ID from version — return 404 (no app relationship)
		case req.Method == http.MethodGet && path == "/v1/appStoreVersions/missing-version":
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		// Legacy: version submission lookup — return 404
		case req.Method == http.MethodGet && path == "/v1/appStoreVersions/missing-version/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	})

	d, _ := newSubmitTestDeps(t, transport)
	cmd := newSubmitCancelCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--version-id", "missing-version", "--confirm"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	err := cmd.Exec(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `no active submission found for version "missing-version"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestIsAppUpdate_IncludesReleasedAndRemovedStatesFilters(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			return nil, fmt.Errorf("unexpected method: %s", req.Method)
		}
		if req.URL.Path != "/v1/apps/app-123/appStoreVersions" {
			return nil, fmt.Errorf("unexpected path: %s", req.URL.Path)
		}

		query := req.URL.Query()
		if got := query.Get("filter[platform]"); got != "IOS" {
			return nil, fmt.Errorf("unexpected filter[platform]: got %q want %q", got, "IOS")
		}
		if got := query.Get("filter[appStoreState]"); got != "READY_FOR_SALE,DEVELOPER_REMOVED_FROM_SALE,REMOVED_FROM_SALE" {
			return nil, fmt.Errorf("unexpected filter[appStoreState]: %q", got)
		}
		if got := query.Get("limit"); got != "1" {
			return nil, fmt.Errorf("unexpected limit: got %q want %q", got, "1")
		}

		return submitJSONResponse(http.StatusOK, `{
			"data": [
				{
					"type": "appStoreVersions",
					"id": "version-1",
					"attributes": {}
				}
			]
		}`)
	}))

	isUpdate, err := isAppUpdate(context.Background(), client, "app-123", "IOS")
	if err != nil {
		t.Fatalf("isAppUpdate() error = %v", err)
	}
	if !isUpdate {
		t.Fatal("isAppUpdate() = false, want true when released/removed versions exist")
	}
}

func TestIsAppUpdate_EmptyPlatformSkipsPlatformFilter(t *testing.T) {
	var stateQueries []string
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			return nil, fmt.Errorf("unexpected method: %s", req.Method)
		}
		if req.URL.Path != "/v1/apps/app-123/appStoreVersions" {
			return nil, fmt.Errorf("unexpected path: %s", req.URL.Path)
		}

		query := req.URL.Query()
		if got := query.Get("filter[platform]"); got != "" {
			return nil, fmt.Errorf("did not expect filter[platform], got %q", got)
		}
		stateQuery := query.Get("filter[appStoreState]") + "|" + query.Get("filter[appVersionState]")
		if stateQuery != "READY_FOR_SALE,DEVELOPER_REMOVED_FROM_SALE,REMOVED_FROM_SALE|" && stateQuery != "|READY_FOR_DISTRIBUTION" {
			return nil, fmt.Errorf("unexpected state filters: %q", stateQuery)
		}
		stateQueries = append(stateQueries, stateQuery)
		if got := query.Get("limit"); got != "1" {
			return nil, fmt.Errorf("unexpected limit: got %q want %q", got, "1")
		}

		return submitJSONResponse(http.StatusOK, `{"data":[]}`)
	}))

	isUpdate, err := isAppUpdate(context.Background(), client, "app-123", "   ")
	if err != nil {
		t.Fatalf("isAppUpdate() error = %v", err)
	}
	if isUpdate {
		t.Fatal("isAppUpdate() = true, want false when no versions are returned")
	}
	if got, want := strings.Join(stateQueries, ","), "READY_FOR_SALE,DEVELOPER_REMOVED_FROM_SALE,REMOVED_FROM_SALE|,|READY_FOR_DISTRIBUTION"; got != want {
		t.Fatalf("state queries = %q, want %q", got, want)
	}
}

func TestIsAppUpdate_DetectsVersionLiveOnlyUnderAppVersionState(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/apps/app-123/appStoreVersions" {
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		query := req.URL.Query()
		switch {
		case query.Get("filter[appStoreState]") == "READY_FOR_SALE,DEVELOPER_REMOVED_FROM_SALE,REMOVED_FROM_SALE":
			return submitJSONResponse(http.StatusOK, `{"data":[]}`)
		case query.Get("filter[appVersionState]") == "READY_FOR_DISTRIBUTION":
			return submitJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","appVersionState":"READY_FOR_DISTRIBUTION"}}]}`)
		default:
			return nil, fmt.Errorf("unexpected query: %s", req.URL.RawQuery)
		}
	}))

	isUpdate, err := isAppUpdate(context.Background(), client, "app-123", "IOS")
	if err != nil {
		t.Fatalf("isAppUpdate() error = %v", err)
	}
	if !isUpdate {
		t.Fatal("isAppUpdate() = false, want true when a version is live under appVersionState")
	}
}

func TestIsAppUpdate_PropagatesClientErrors(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			return nil, fmt.Errorf("unexpected method: %s", req.Method)
		}
		if req.URL.Path != "/v1/apps/app-123/appStoreVersions" {
			return nil, fmt.Errorf("unexpected path: %s", req.URL.Path)
		}
		return submitJSONResponse(http.StatusInternalServerError, `{
			"errors": [{
				"status": "500",
				"code": "INTERNAL_ERROR",
				"title": "Internal Server Error"
			}]
		}`)
	}))

	_, err := isAppUpdate(context.Background(), client, "app-123", "IOS")
	if err == nil {
		t.Fatal("isAppUpdate() error = nil, want non-nil")
	}
}

func TestFindReviewSubmissionForVersion_FallsBackToSubmissionItems(t *testing.T) {
	requests := make([]string, 0, 2)
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{
						"type": "reviewSubmissions",
						"id": "review-submission-123",
						"attributes": {
							"state": "READY_FOR_REVIEW"
						}
					}
				],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-123/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/review-submission-123/items":
			if got := req.URL.Query().Get("fields[reviewSubmissionItems]"); got != "state,appStoreVersion" {
				return nil, fmt.Errorf("expected review submission items fields query, got %q", got)
			}
			if got := req.URL.Query().Get("limit"); got != "200" {
				return nil, fmt.Errorf("expected limit=200, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{
						"type": "reviewSubmissionItems",
						"id": "item-1",
						"relationships": {
							"appStoreVersion": {
								"data": {
									"type": "appStoreVersions",
									"id": "version-123"
								}
							}
						}
					}
				],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/reviewSubmissions/review-submission-123/items"}
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	submission, err := findReviewSubmissionForVersion(context.Background(), client, "app-123", "version-123", "", nil)
	if err != nil {
		t.Fatalf("findReviewSubmissionForVersion() error: %v", err)
	}
	if submission == nil {
		t.Fatal("expected review submission match, got nil")
		return
	}
	if submission.ID != "review-submission-123" {
		t.Fatalf("expected review submission ID review-submission-123, got %q", submission.ID)
	}

	wantRequests := []string{
		"GET /v1/apps/app-123/reviewSubmissions?include=appStoreVersionForReview&limit=200",
		"GET /v1/reviewSubmissions/review-submission-123/items?fields%5BreviewSubmissionItems%5D=state%2CappStoreVersion&include=appStoreVersion&limit=200",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
}

func TestFindReviewSubmissionForVersion_ContinuesAfterPerSubmissionLookupErrors(t *testing.T) {
	requests := make([]string, 0, 3)
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{
						"type": "reviewSubmissions",
						"id": "broken-submission",
						"attributes": {
							"state": "IN_REVIEW"
						}
					},
					{
						"type": "reviewSubmissions",
						"id": "current-submission",
						"attributes": {
							"state": "WAITING_FOR_REVIEW"
						},
						"relationships": {
							"appStoreVersionForReview": {
								"data": {
									"type": "appStoreVersions",
									"id": "version-123"
								}
							}
						}
					}
				],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-123/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/broken-submission/items":
			return submitJSONResponse(http.StatusForbidden, `{
				"errors": [{
					"status": "403",
					"code": "FORBIDDEN",
					"title": "Forbidden"
				}]
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	submission, err := findReviewSubmissionForVersion(context.Background(), client, "app-123", "version-123", "", nil)
	if err != nil {
		t.Fatalf("findReviewSubmissionForVersion() error: %v", err)
	}
	if submission == nil {
		t.Fatal("expected review submission match, got nil")
		return
	}
	if submission.ID != "current-submission" {
		t.Fatalf("expected current-submission, got %q", submission.ID)
	}
}

func TestFindReviewSubmissionForVersion_PrefersCurrentSubmissionOverHistoricalMatch(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{
						"type": "reviewSubmissions",
						"id": "historical-submission",
						"attributes": {
							"state": "COMPLETE",
							"submittedDate": "2026-03-15T11:00:00Z"
						},
						"relationships": {
							"appStoreVersionForReview": {
								"data": {
									"type": "appStoreVersions",
									"id": "version-123"
								}
							}
						}
					},
					{
						"type": "reviewSubmissions",
						"id": "current-submission",
						"attributes": {
							"state": "IN_REVIEW",
							"submittedDate": "2026-03-16T11:00:00Z"
						},
						"relationships": {
							"appStoreVersionForReview": {
								"data": {
									"type": "appStoreVersions",
									"id": "version-123"
								}
							}
						}
					}
				],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-123/reviewSubmissions"}
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	submission, err := findReviewSubmissionForVersion(context.Background(), client, "app-123", "version-123", "", nil)
	if err != nil {
		t.Fatalf("findReviewSubmissionForVersion() error: %v", err)
	}
	if submission == nil {
		t.Fatal("expected review submission match, got nil")
		return
	}
	if submission.ID != "current-submission" {
		t.Fatalf("expected current-submission, got %q", submission.ID)
	}
}

func TestFindReviewSubmissionForVersion_PropagatesUnexpectedLookupErrors(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{
						"type": "reviewSubmissions",
						"id": "broken-submission",
						"attributes": {
							"state": "WAITING_FOR_REVIEW"
						}
					}
				],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-123/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/broken-submission/items":
			return submitJSONResponse(http.StatusInternalServerError, `{
				"errors": [{
					"status": "500",
					"code": "INTERNAL_ERROR",
					"title": "Server Error"
				}]
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	submission, err := findReviewSubmissionForVersion(context.Background(), client, "app-123", "version-123", "", nil)
	if err == nil {
		t.Fatal("expected lookup error, got nil")
	}
	if submission != nil {
		t.Fatalf("expected nil submission on unexpected lookup error, got %#v", submission)
	}
	if !strings.Contains(err.Error(), "Server Error") {
		t.Fatalf("expected server error to propagate, got %v", err)
	}
}

func TestFindReviewSubmissionForVersion_SortsBeforeProbingAndFiltersPlatform(t *testing.T) {
	itemsRequests := 0
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions":
			if got := req.URL.Query().Get("filter[platform]"); got != "IOS" {
				return nil, fmt.Errorf("expected filter[platform]=IOS, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{
						"type": "reviewSubmissions",
						"id": "unlinked-1",
						"attributes": {
							"state": "COMPLETE",
							"submittedDate": "2026-03-14T10:00:00Z"
						}
					},
					{
						"type": "reviewSubmissions",
						"id": "unlinked-2",
						"attributes": {
							"state": "COMPLETE",
							"submittedDate": "2026-03-15T10:00:00Z"
						}
					},
					{
						"type": "reviewSubmissions",
						"id": "linked-target",
						"attributes": {
							"state": "IN_REVIEW",
							"submittedDate": "2026-03-16T10:00:00Z"
						},
						"relationships": {
							"appStoreVersionForReview": {
								"data": {
									"type": "appStoreVersions",
									"id": "version-123"
								}
							}
						}
					}
				],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-123/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/items"):
			itemsRequests++
			t.Fatalf("unexpected /items probe before checking higher-priority linked submission: %s", req.URL.Path)
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	submission, err := findReviewSubmissionForVersion(context.Background(), client, "app-123", "version-123", "IOS", nil)
	if err != nil {
		t.Fatalf("findReviewSubmissionForVersion() error: %v", err)
	}
	if submission == nil || submission.ID != "linked-target" {
		t.Fatalf("expected linked-target, got %+v", submission)
	}
	if itemsRequests != 0 {
		t.Fatalf("expected 0 /items requests, got %d", itemsRequests)
	}
}

func TestSubmitStatusCommand_ByIDIncludesAppStoreVersionForReview(t *testing.T) {
	setupSubmitAuth(t)

	transport := submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/review-submission-123":
			includes := strings.Split(req.URL.Query().Get("include"), ",")
			hasInclude := false
			for _, inc := range includes {
				if inc == "appStoreVersionForReview" {
					hasInclude = true
					break
				}
			}
			if !hasInclude {
				return submitJSONResponse(http.StatusOK, `{
					"data": {
						"type": "reviewSubmissions",
						"id": "review-submission-123",
						"attributes": {
							"state": "IN_REVIEW",
							"submittedDate": "2026-03-16T10:00:00Z"
						}
					}
				}`)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "reviewSubmissions",
					"id": "review-submission-123",
					"attributes": {
						"state": "IN_REVIEW",
						"submittedDate": "2026-03-16T10:00:00Z"
					},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {
								"type": "appStoreVersions",
								"id": "version-123"
							}
						}
					}
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/review-submission-123/items":
			t.Fatalf("unexpected /items fallback when include=appStoreVersionForReview is requested")
			return nil, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-123":
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "appStoreVersions",
					"id": "version-123",
					"attributes": {
						"versionString": "1.2.3",
						"platform": "IOS",
						"appStoreState": "IN_REVIEW"
					}
				}
			}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	})

	d, stdoutBuf := newSubmitTestDeps(t, transport)
	cmd := newSubmitStatusCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.FlagSet.Parse([]string{"--id", "review-submission-123", "--output", "json"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), nil); err != nil {
		t.Fatalf("expected command to succeed, got %v", err)
	}

	var result asc.AppStoreVersionSubmissionStatusResult
	if err := json.Unmarshal(stdoutBuf.Bytes(), &result); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdoutBuf.String())
	}
	if result.ID != "review-submission-123" || result.VersionID != "version-123" || result.VersionString != "1.2.3" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestFindReviewSubmissionForVersion_UsesPerRequestTimeout(t *testing.T) {
	setupSubmitAuth(t)

	itemBodies := map[string]string{
		"/v1/reviewSubmissions/unlinked-1/items": `{"data":[{"type":"reviewSubmissionItems","id":"item-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-other-1"}}}}]}`,
		"/v1/reviewSubmissions/unlinked-2/items": `{"data":[{"type":"reviewSubmissionItems","id":"item-2","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-other-2"}}}}]}`,
		"/v1/reviewSubmissions/unlinked-3/items": `{"data":[{"type":"reviewSubmissionItems","id":"item-3","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-other-3"}}}}]}`,
		"/v1/reviewSubmissions/unlinked-4/items": `{"data":[{"type":"reviewSubmissionItems","id":"item-4","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-other-4"}}}}]}`,
		"/v1/reviewSubmissions/target-sub/items": `{"data":[{"type":"reviewSubmissionItems","id":"item-5","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-123"}}}}]}`,
	}

	requests := 0
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-timer.C:
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		}

		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-123/reviewSubmissions" {
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{"type": "reviewSubmissions", "id": "unlinked-1", "attributes": {"state": "IN_REVIEW", "submittedDate": "2026-03-20T00:00:00Z"}},
					{"type": "reviewSubmissions", "id": "unlinked-2", "attributes": {"state": "IN_REVIEW", "submittedDate": "2026-03-19T00:00:00Z"}},
					{"type": "reviewSubmissions", "id": "unlinked-3", "attributes": {"state": "IN_REVIEW", "submittedDate": "2026-03-18T00:00:00Z"}},
					{"type": "reviewSubmissions", "id": "unlinked-4", "attributes": {"state": "IN_REVIEW", "submittedDate": "2026-03-17T00:00:00Z"}},
					{"type": "reviewSubmissions", "id": "target-sub", "attributes": {"state": "WAITING_FOR_REVIEW", "submittedDate": "2026-03-16T00:00:00Z"}}
				],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-123/reviewSubmissions"}
			}`)
		}
		if body, ok := itemBodies[req.URL.Path]; ok && req.Method == http.MethodGet {
			return submitJSONResponse(http.StatusOK, body)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	}))

	withTimeout := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(ctx, 5*time.Second)
	}

	var submission *asc.ReviewSubmissionResource
	var err error
	synctest.Test(t, func(*testing.T) {
		submission, err = findReviewSubmissionForVersion(context.Background(), client, "app-123", "version-123", "IOS", withTimeout)
	})
	if err != nil {
		t.Fatalf("findReviewSubmissionForVersion() error: %v", err)
	}
	if submission == nil || submission.ID != "target-sub" {
		t.Fatalf("expected target-sub, got %+v", submission)
	}
	if requests != 6 {
		t.Fatalf("expected 6 GET requests across list + 5 item probes, got %d", requests)
	}
}

func TestExtractExistingSubmissionID(t *testing.T) {
	t.Run("returns submission ID from associated error", func(t *testing.T) {
		err := &asc.APIError{
			Code:   "ENTITY_ERROR",
			Title:  "The request entity is not valid.",
			Detail: "An attribute value is not valid.",
			AssociatedErrors: map[string][]asc.APIAssociatedError{
				"/v1/reviewSubmissionItems": {
					{
						Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
						Detail: "appStoreVersions with id 883340862 was already added to another reviewSubmission with id fb5dad8e-bd5f-4d96-bc2f-561cf74a7e7a",
					},
				},
			},
		}
		got := extractExistingSubmissionID(err)
		want := "fb5dad8e-bd5f-4d96-bc2f-561cf74a7e7a"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("returns empty for non-APIError", func(t *testing.T) {
		err := fmt.Errorf("some random error")
		if got := extractExistingSubmissionID(err); got != "" {
			t.Fatalf("expected empty, got %q", got)
		}
	})

	t.Run("returns empty for APIError without matching detail", func(t *testing.T) {
		err := &asc.APIError{
			Code:   "ENTITY_ERROR",
			Title:  "Something else went wrong.",
			Detail: "Unrelated problem.",
			AssociatedErrors: map[string][]asc.APIAssociatedError{
				"/v1/reviewSubmissionItems": {
					{Code: "OTHER_ERROR", Detail: "something unrelated"},
				},
			},
		}
		if got := extractExistingSubmissionID(err); got != "" {
			t.Fatalf("expected empty, got %q", got)
		}
	})

	t.Run("returns empty for APIError with no associated errors", func(t *testing.T) {
		err := &asc.APIError{
			Code:  "ENTITY_ERROR",
			Title: "Something went wrong.",
		}
		if got := extractExistingSubmissionID(err); got != "" {
			t.Fatalf("expected empty, got %q", got)
		}
	})

	t.Run("works with wrapped APIError", func(t *testing.T) {
		apiErr := &asc.APIError{
			Code: "ENTITY_ERROR",
			AssociatedErrors: map[string][]asc.APIAssociatedError{
				"/v1/reviewSubmissionItems": {
					{
						Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
						Detail: "appStoreVersions with id 999 was already added to another reviewSubmission with id aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
					},
				},
			},
		}
		wrapped := fmt.Errorf("add item failed: %w", apiErr)
		got := extractExistingSubmissionID(wrapped)
		want := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("handles uppercase UUID", func(t *testing.T) {
		err := &asc.APIError{
			Code: "ENTITY_ERROR",
			AssociatedErrors: map[string][]asc.APIAssociatedError{
				"/v1/reviewSubmissionItems": {
					{
						Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
						Detail: "appStoreVersions with id 123 was Already Added to another reviewSubmission with id FB5DAD8E-BD5F-4D96-BC2F-561CF74A7E7A",
					},
				},
			},
		}
		got := extractExistingSubmissionID(err)
		want := "FB5DAD8E-BD5F-4D96-BC2F-561CF74A7E7A"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("handles non-UUID identifier", func(t *testing.T) {
		err := &asc.APIError{
			Code: "ENTITY_ERROR",
			AssociatedErrors: map[string][]asc.APIAssociatedError{
				"/v1/reviewSubmissionItems": {
					{
						Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
						Detail: "appStoreVersions with id 123 was already added to another reviewSubmission with id some-opaque-id-12345",
					},
				},
			},
		}
		got := extractExistingSubmissionID(err)
		want := "some-opaque-id-12345"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestVersionHeldByOtherSubmission(t *testing.T) {
	stillInProgress := &asc.APIError{
		Code:   "ENTITY_ERROR",
		Detail: "An attribute value is not valid.",
		AssociatedErrors: map[string][]asc.APIAssociatedError{
			"/v1/reviewSubmissionItems": {{Detail: "appStoreVersions with id version-1 is already in another reviewSubmission with id active-1 still in progress"}},
		},
	}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "legacy submission with another build", err: fmt.Errorf("review submit: %w", submittedVersionWithOtherBuildError("app-1", "version-1", "legacy-1", "build-0", "build-1")), want: true},
		{name: "review submission with another build", err: fmt.Errorf("review submit: %w", submittedWithOtherBuildError(openReviewSubmission{id: "sub-1", state: asc.ReviewSubmissionStateInReview}, "version-1", "build-0", "build-1")), want: true},
		{name: "version still in another submission", err: fmt.Errorf("review submit: add version to submission: %w", stillInProgress), want: true},
		{name: "unresolved issues", err: unresolvedSubmissionError("sub-1", "version-1", "build-1"), want: false},
		{name: "no error", err: nil, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := versionHeldByOtherSubmission(tt.err); got != tt.want {
				t.Fatalf("versionHeldByOtherSubmission() = %t, want %t", got, tt.want)
			}
		})
	}
}

// The submit flow read the open review submissions before it failed, so a
// refusal from that read carries the holder without another read. A
// still-in-progress conflict can come from a submission submitted after that
// read, so only the submission it names is read for its state.
func TestSubmissionHoldingVersionReadsOnlyNamedSubmission(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		reads map[string]string
		want  VersionHolder
	}{
		{
			name: "review submission with another build",
			err:  fmt.Errorf("review submit: %w", submittedWithOtherBuildError(openReviewSubmission{id: "sub-1", state: asc.ReviewSubmissionStateInReview}, "version-1", "build-0", "build-1")),
			want: VersionHolder{ID: "sub-1", State: asc.ReviewSubmissionStateInReview},
		},
		{
			name: "version still in another submission",
			err: &asc.APIError{
				Code: "ENTITY_ERROR",
				AssociatedErrors: map[string][]asc.APIAssociatedError{
					"/v1/reviewSubmissionItems": {{Detail: "appStoreVersions with id version-1 is already in another reviewSubmission with id active-1 still in progress"}},
				},
			},
			reads: map[string]string{"/v1/reviewSubmissions/active-1": `{"data":{"type":"reviewSubmissions","id":"active-1","attributes":{"state":"WAITING_FOR_REVIEW"}}}`},
			want:  VersionHolder{ID: "active-1", State: asc.ReviewSubmissionStateWaitingForReview},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if body, ok := tt.reads[req.URL.Path]; ok && req.Method == http.MethodGet {
					return submitJSONResponse(http.StatusOK, body)
				}
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}))
			holder, err := SubmissionHoldingVersion(context.Background(), client, tt.err, "app-1", "IOS", "version-1")
			if err != nil {
				t.Fatalf("SubmissionHoldingVersion() error: %v", err)
			}
			if holder != tt.want {
				t.Fatalf("holder = %+v, want %+v", holder, tt.want)
			}
		})
	}
}

func TestExtractSubmissionConflict(t *testing.T) {
	t.Run("captures still-in-progress submission ID", func(t *testing.T) {
		err := &asc.APIError{
			Code:   "ENTITY_ERROR",
			Title:  "The request entity is not valid.",
			Detail: "An attribute value is not valid.",
			AssociatedErrors: map[string][]asc.APIAssociatedError{
				"/v1/reviewSubmissionItems": {
					{
						Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
						Detail: "appStoreVersions with id 883340862 is already in another reviewSubmission with id active-submission-1 still in progress",
					},
				},
			},
		}

		conflict := extractSubmissionConflict(err)
		if conflict.Kind != submissionConflictStillInProgress {
			t.Fatalf("expected still-in-progress conflict kind, got %q", conflict.Kind)
		}
		if conflict.SubmissionID != "active-submission-1" {
			t.Fatalf("expected submission ID active-submission-1, got %q", conflict.SubmissionID)
		}
	})

	t.Run("returns no conflict without associated errors", func(t *testing.T) {
		conflict := extractSubmissionConflict(&asc.APIError{Code: "ENTITY_ERROR"})
		if conflict.Kind != submissionConflictNone {
			t.Fatalf("expected no conflict, got %q", conflict.Kind)
		}
		if conflict.SubmissionID != "" {
			t.Fatalf("expected empty submission ID, got %q", conflict.SubmissionID)
		}
	})
}

func TestCollectSubmissionErrorSignalsPrefersStructuredAPIDetailsOverWrappedErrorText(t *testing.T) {
	err := fmt.Errorf(
		"wrapper already added to another reviewSubmission with id wrapper-submission: %w",
		&asc.APIError{
			Code:   "ENTITY_ERROR",
			Title:  "The request entity is not valid.",
			Detail: "An attribute value is not valid.",
			AssociatedErrors: map[string][]asc.APIAssociatedError{
				"/v1/reviewSubmissionItems": {
					{
						Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
						Detail: "appStoreVersions with id version-1 was already added to another reviewSubmission with id canonical-submission",
					},
				},
			},
		},
	)

	signals := collectSubmissionErrorSignals(err)
	if signals.existingSubmissionID != "canonical-submission" {
		t.Fatalf("expected structured API detail to win, got %q", signals.existingSubmissionID)
	}
}

func TestCollectSubmissionErrorSignalsTraversesJoinedErrorTree(t *testing.T) {
	err := errors.Join(
		errors.New("unrelated validation failure"),
		fmt.Errorf(
			"wrapper already added to another reviewSubmission with id wrapper-submission: %w",
			&asc.APIError{
				Code:   "ENTITY_ERROR",
				Title:  "The request entity is not valid.",
				Detail: "An attribute value is not valid.",
				AssociatedErrors: map[string][]asc.APIAssociatedError{
					"/v1/reviewSubmissionItems": {
						{
							Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
							Detail: "appStoreVersions with id version-1 was already added to another reviewSubmission with id canonical-submission",
						},
					},
				},
			},
		),
	)

	signals := collectSubmissionErrorSignals(err)
	if signals.existingSubmissionID != "canonical-submission" {
		t.Fatalf("expected joined error tree to preserve structured API detail, got %q", signals.existingSubmissionID)
	}
}

// TestPrepareReviewSubmissionForCreateSkipsMixedTargetVersionSubmission proves
// that a submission holding the selected version alongside other review items
// (another version, an in-app purchase, an app event) is neither reused nor
// implicitly withdrawn: cancelling it would drop the unrelated review work.
func TestPrepareReviewSubmissionForCreateSkipsMixedTargetVersionSubmission(t *testing.T) {
	requests := make([]string, 0, 4)
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "mixed-submission",
					"attributes": {
						"state": "READY_FOR_REVIEW",
						"platform": "IOS"
					},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {"type": "appStoreVersions", "id": "version-1"}
						}
					}
				}],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/mixed-submission/items":
			if got := req.URL.Query().Get("limit"); got != "200" {
				return nil, fmt.Errorf("expected limit=200, got %q", got)
			}
			return submitJSONResponse(http.StatusOK, `{
				"data": [
					{
						"type": "reviewSubmissionItems",
						"id": "version-item",
						"relationships": {
							"appStoreVersion": {
								"data": {"type": "appStoreVersions", "id": "version-1"}
							}
						}
					},
					{
						"type": "reviewSubmissionItems",
						"id": "other-item"
					}
					],
					"links": {"self": "https://api.appstoreconnect.apple.com/v1/reviewSubmissions/mixed-submission/items"}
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
			t.Fatalf("expected mixed-item submission not to be reused, got %#v", got)
		}
		if got.reuseSubmissionHasVersion {
			t.Fatalf("expected mixed-item submission not to be marked as reusable target version, got %#v", got)
		}
	})

	wantRequests := []string{
		"GET /v1/apps/app-1/reviewSubmissions?filter%5Bplatform%5D=IOS&filter%5Bstate%5D=READY_FOR_REVIEW&include=appStoreVersionForReview&limit=200",
		"GET /v1/reviewSubmissions/mixed-submission/items?fields%5BreviewSubmissionItems%5D=state%2CappStoreVersion%2CsubscriptionGroupVersion%2CsubscriptionVersion&include=appStoreVersion%2CsubscriptionGroupVersion%2CsubscriptionVersion&limit=200",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
	if strings.Contains(stderr, "Reusing existing review submission mixed-submission") {
		t.Fatalf("did not expect reuse message, got %q", stderr)
	}
	if !strings.Contains(stderr, "Skipped stale review submission mixed-submission") {
		t.Fatalf("expected skip diagnostic naming the submission, got %q", stderr)
	}
	if !strings.Contains(stderr, "asc submit cancel") {
		t.Fatalf("expected skip diagnostic to point at explicit cancellation, got %q", stderr)
	}
}

func TestPrepareReviewSubmissionForCreateTreatsEmptyItemsAsMissingVersion(t *testing.T) {
	requests := make([]string, 0, 3)
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "empty-items-submission",
					"attributes": {
						"state": "READY_FOR_REVIEW",
						"platform": "IOS"
					},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {"type": "appStoreVersions", "id": "version-1"}
						}
					}
					}],
					"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions"}
				}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/empty-items-submission/items":
			return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions/empty-items-submission/items"}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	stderr := captureSubmitStderr(t, func(w io.Writer) {
		got, err := prepareReviewSubmissionForCreate(context.Background(), w, client, "app-1", "IOS", "version-1", nil)
		if err != nil {
			t.Fatalf("prepareReviewSubmissionForCreate() error: %v", err)
		}
		if got.reuseSubmissionID != "empty-items-submission" {
			t.Fatalf("expected empty-items submission to be reused, got %#v", got)
		}
		if got.reuseSubmissionHasVersion {
			t.Fatalf("expected empty-items submission to require re-attaching the version, got %#v", got)
		}
	})

	wantRequests := []string{
		"GET /v1/apps/app-1/reviewSubmissions?filter%5Bplatform%5D=IOS&filter%5Bstate%5D=READY_FOR_REVIEW&include=appStoreVersionForReview&limit=200",
		"GET /v1/reviewSubmissions/empty-items-submission/items?fields%5BreviewSubmissionItems%5D=state%2CappStoreVersion%2CsubscriptionGroupVersion%2CsubscriptionVersion&include=appStoreVersion%2CsubscriptionGroupVersion%2CsubscriptionVersion&limit=200",
	}
	if !reflect.DeepEqual(requests, wantRequests) {
		t.Fatalf("unexpected requests: got %v want %v", requests, wantRequests)
	}
	if !strings.Contains(stderr, "Reusing existing review submission empty-items-submission") {
		t.Fatalf("expected reuse message for empty-items submission, got %q", stderr)
	}
}

func TestPrepareReviewSubmissionForCreatePaginatesReadyForReviewLookups(t *testing.T) {
	requests := make([]string, 0, 5)
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.Method+" "+req.URL.RequestURI())

		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions" && req.URL.Query().Get("cursor") == "":
			return submitJSONResponse(http.StatusOK, `{
				"data": [],
				"links": {
					"self": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions",
					"next": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions?cursor=page-2"
				}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions" && req.URL.Query().Get("cursor") == "page-2":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "existing-submission",
					"attributes": {
						"state": "READY_FOR_REVIEW",
						"platform": "IOS"
					},
					"relationships": {
						"appStoreVersionForReview": {
							"data": {"type": "appStoreVersions", "id": "version-1"}
						}
					}
				}],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/existing-submission/items":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissionItems",
					"id": "version-item",
					"relationships": {
						"appStoreVersion": {
							"data": {"type": "appStoreVersions", "id": "version-1"}
						}
					}
				}],
				"links": {"self": "https://api.appstoreconnect.apple.com/v1/reviewSubmissions/existing-submission/items"}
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
		if got.reuseSubmissionID != "existing-submission" {
			t.Fatalf("expected paginated submission to be reused, got %#v", got)
		}
		if !got.reuseSubmissionHasVersion {
			t.Fatalf("expected reused paginated submission to already carry the target version, got %#v", got)
		}
	})

	if !strings.Contains(strings.Join(requests, "\n"), "GET /v1/apps/app-1/reviewSubmissions?cursor=page-2") {
		t.Fatalf("expected second review-submissions page lookup, got %v", requests)
	}
	if !strings.Contains(stderr, "Reusing existing review submission existing-submission") {
		t.Fatalf("expected reuse message for paginated submission, got %q", stderr)
	}
}

func TestSubmitPreflightRequestContextUsesDefaultTimeoutWithoutCallerDeadline(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "100ms")

	ctx, cancel := submitPreflightRequestContext(context.Background(), &shared.Deps{Timeout: shared.ContextWithTimeout}, 0)
	defer cancel()

	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("expected default preflight context to have a deadline")
	}
	if budget := time.Until(deadline); budget <= 0 || budget > 500*time.Millisecond {
		t.Fatalf("expected default preflight budget near ASC_TIMEOUT, got %v", budget)
	}
}

func TestSubmitPreflightRequestContextPreservesCallerDeadlineWithoutOverride(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "100ms")

	parentDeadline := time.Now().Add(2 * time.Minute)
	parentCtx, parentCancel := context.WithDeadline(context.Background(), parentDeadline)
	defer parentCancel()

	ctx, cancel := submitPreflightRequestContext(parentCtx, &shared.Deps{Timeout: shared.ContextWithTimeout}, 0)
	defer cancel()

	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("expected inherited preflight context to keep caller deadline")
	}
	if deadline.Before(parentDeadline.Add(-time.Second)) || deadline.After(parentDeadline.Add(time.Second)) {
		t.Fatalf("expected inherited deadline near %v, got %v", parentDeadline, deadline)
	}
	if budget := time.Until(deadline); budget < time.Minute {
		t.Fatalf("expected inherited budget to remain on caller timeout, got %v", budget)
	}
}

func TestSubmitPreflightRequestContextUsesConfiguredPhaseTimeout(t *testing.T) {
	const requestTimeout = 75 * time.Millisecond
	const deadlineTolerance = 10 * time.Millisecond

	parentDeadline := time.Now().Add(2 * time.Minute)
	parentCtx, parentCancel := context.WithDeadline(context.Background(), parentDeadline)
	defer parentCancel()

	startedAt := time.Now()
	ctx, cancel := submitPreflightRequestContext(parentCtx, &shared.Deps{Timeout: shared.ContextWithTimeout}, requestTimeout)
	finishedAt := time.Now()
	defer cancel()

	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("expected configured preflight context to have a deadline")
	}
	earliestDeadline := startedAt.Add(requestTimeout - deadlineTolerance)
	latestDeadline := finishedAt.Add(requestTimeout + deadlineTolerance)
	if deadline.Before(earliestDeadline) || deadline.After(latestDeadline) {
		t.Fatalf("configured preflight deadline = %v, want between %v and %v", deadline, earliestDeadline, latestDeadline)
	}
}

func TestPrintSubmissionErrorHintsUsesExistingRunnableCommands(t *testing.T) {
	stderr := captureSubmitStderr(t, func(w io.Writer) {
		printSubmissionErrorHints(w, errors.New("ageRatingDeclaration contentRightsDeclaration usesNonExemptEncryption appDataUsage primaryCategory"), submissionErrorHintContext{
			AppID: "app-1",
		})
	})

	for _, want := range []string{
		"Hint: Review current age rating: asc age-rating view --app app-1",
		"Hint: Review age-rating update flags: asc age-rating edit --help",
		"Hint: If your app does not use third-party content: asc apps update --id app-1 --content-rights DOES_NOT_USE_THIRD_PARTY_CONTENT",
		"Hint: If your app uses third-party content: asc apps update --id app-1 --content-rights USES_THIRD_PARTY_CONTENT",
		"Hint: Set Uses Non-Exempt Encryption for the attached build in App Store Connect, then retry submission.",
		"Hint: Complete App Privacy at: https://appstoreconnect.apple.com/apps/app-1/appPrivacy",
		"Hint: List available categories: asc categories list",
		"Hint: Review category update flags: asc app-setup categories set --help",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("expected hint %q in stderr, got %q", want, stderr)
		}
	}

	for _, unwanted := range []string{
		"--all-none",
		"content-rights set",
		"--uses-third-party-content",
		"builds update",
		"--primary SPORTS",
		"...",
		"|",
	} {
		if strings.Contains(stderr, unwanted) {
			t.Fatalf("did not expect %q in stderr, got %q", unwanted, stderr)
		}
	}
}

type silentSubmissionHintWrapper struct {
	err error
}

func (w silentSubmissionHintWrapper) Error() string {
	return "outer wrapper"
}

func (w silentSubmissionHintWrapper) Unwrap() error {
	return w.err
}

type silentSubmissionHintJoinWrapper struct {
	errs []error
}

func (w silentSubmissionHintJoinWrapper) Error() string {
	return "outer join wrapper"
}

func (w silentSubmissionHintJoinWrapper) Unwrap() []error {
	return w.errs
}

func TestPrintSubmissionErrorHintsTraversesWrappedErrors(t *testing.T) {
	wrapped := silentSubmissionHintWrapper{
		err: silentSubmissionHintWrapper{
			err: errors.New("ageRatingDeclaration appDataUsage"),
		},
	}

	stderr := captureSubmitStderr(t, func(w io.Writer) {
		printSubmissionErrorHints(w, wrapped, submissionErrorHintContext{
			AppID: "app-1",
		})
	})

	for _, want := range []string{
		"Hint: Review current age rating: asc age-rating view --app app-1",
		"Hint: Review age-rating update flags: asc age-rating edit --help",
		"Hint: Complete App Privacy at: https://appstoreconnect.apple.com/apps/app-1/appPrivacy",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("expected wrapped-error hint %q in stderr, got %q", want, stderr)
		}
	}
}

func TestPrintSubmissionErrorHintsTraversesJoinedErrors(t *testing.T) {
	joined := silentSubmissionHintJoinWrapper{
		errs: []error{
			errors.New("unrelated"),
			errors.New("primaryCategory"),
		},
	}

	stderr := captureSubmitStderr(t, func(w io.Writer) {
		printSubmissionErrorHints(w, joined, submissionErrorHintContext{
			AppID: "app-1",
		})
	})

	for _, want := range []string{
		"Hint: List available categories: asc categories list",
		"Hint: Review category update flags: asc app-setup categories set --help",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("expected joined-error hint %q in stderr, got %q", want, stderr)
		}
	}
}

func TestPrintSubmissionErrorHintsUsesAssociatedErrorsForSubmissionStateConflicts(t *testing.T) {
	err := &asc.APIError{
		Code:   "ENTITY_ERROR",
		Title:  "The request entity is not valid.",
		Detail: "This resource cannot be reviewed, please check associated errors to see why.",
		AssociatedErrors: map[string][]asc.APIAssociatedError{
			"/v1/reviewSubmissionItems": {
				{
					Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
					Detail: "appStoreVersions with id version-1 is already in another reviewSubmission with id active-submission-1 still in progress",
				},
			},
			"/v1/appStoreVersions/version-1": {
				{
					Code:   "STATE_ERROR.ENTITY_INVALID",
					Detail: "appStoreVersions with id version-1 is not ready to be submitted for review",
				},
			},
		},
	}

	stderr := captureSubmitStderr(t, func(w io.Writer) {
		printSubmissionErrorHints(w, err, submissionErrorHintContext{
			AppID:         "app-1",
			Platform:      "MAC_OS",
			VersionID:     "version-1",
			VersionString: "1.0",
		})
	})

	for _, want := range []string{
		"Hint: Check the active submission: asc submit status --id active-submission-1",
		"Hint: Inspect the active submission payload: asc review submissions-get --id active-submission-1",
		"Hint: Re-run readiness validation: asc validate --app app-1 --version-id version-1",
		"Hint: Review the release dashboard: asc status --app app-1 --include submission,appstore,review",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("expected hint %q in stderr, got %q", want, stderr)
		}
	}
	if strings.Contains(stderr, "Hint: Re-run readiness validation: asc validate --app app-1 --version 1.0 --platform MAC_OS") {
		t.Fatalf("did not expect duplicate version-string readiness hint, got %q", stderr)
	}
}

func newSubmitTestClient(t *testing.T, transport http.RoundTripper) *asc.Client {
	t.Helper()
	t.Setenv("ASC_BASE_DELAY", "1ms")

	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeSubmitECDSAPEM(t, keyPath)

	client, err := asc.NewClientWithHTTPClient("TEST_KEY", "TEST_ISSUER", keyPath, &http.Client{
		Transport: transport,
	})
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error: %v", err)
	}
	return client
}

func captureSubmitStderr(t *testing.T, fn func(stderr io.Writer)) string {
	t.Helper()

	var stderr bytes.Buffer
	fn(&stderr)
	return stderr.String()
}

// newSubmitTestDeps builds commands on a client that sends every request to
// transport and returns the buffer they print their output to.
func newSubmitTestDeps(t *testing.T, transport http.RoundTripper) (*shared.Deps, *bytes.Buffer) {
	t.Helper()

	client := newSubmitTestClient(t, transport)
	stdout := &bytes.Buffer{}
	return &shared.Deps{
		Client:    func() (*asc.Client, error) { return client, nil },
		IO:        &shared.IO{In: strings.NewReader(""), Out: stdout, ErrOut: io.Discard},
		Timeout:   shared.ContextWithTimeout,
		After:     time.After,
		LookupEnv: os.LookupEnv,
	}, stdout
}

func submitAlreadyAddedConflictBody(existingSubmissionID string) string {
	return fmt.Sprintf(`{
		"errors": [{
			"status": "409",
			"code": "ENTITY_ERROR",
			"title": "The request entity is not valid.",
			"detail": "An attribute value is not valid.",
			"meta": {
				"associatedErrors": {
					"/v1/reviewSubmissionItems": [{
						"code": "ENTITY_ERROR.RELATIONSHIP.INVALID",
						"detail": "appStoreVersions with id version-1 was already added to another reviewSubmission with id %s"
					}]
				}
			}
		}]
	}`, existingSubmissionID)
}

func extractExistingSubmissionID(err error) string {
	conflict := extractSubmissionConflict(err)
	if conflict.Kind != submissionConflictAlreadyAttached {
		return ""
	}
	return conflict.SubmissionID
}
