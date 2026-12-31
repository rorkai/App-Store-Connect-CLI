package submit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestSubmitResolvedVersionReusesReadySubmissionWithTargetVersion(t *testing.T) {
	var (
		createdSubmission   bool
		addedItem           bool
		canceledSubmission  bool
		submittedSubmission bool
		emittedMessages     []string
	)

	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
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
				"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
			}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/existing-submission/items":
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissionItems",
					"id": "item-1",
					"relationships": {
						"appStoreVersion": {
							"data": {"type": "appStoreVersions", "id": "version-1"}
						}
					}
				}],
				"links": {"self": "/v1/reviewSubmissions/existing-submission/items"}
				}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/existing-submission":
			return submitJSONResponse(http.StatusOK, `{
				"data": {
					"type": "reviewSubmissions",
					"id": "existing-submission",
					"attributes": {
						"state": "READY_FOR_REVIEW",
						"platform": "IOS"
					},
					"relationships": {
						"app": {
							"data": {"type": "apps", "id": "app-1"}
						}
					}
				}
			}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissions":
			createdSubmission = true
			return submitJSONResponse(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"new-submission"}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissionItems":
			addedItem = true
			return submitJSONResponse(http.StatusCreated, `{"data":{"type":"reviewSubmissionItems","id":"item-2"}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/existing-submission":
			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, fmt.Errorf("read patch body: %w", err)
			}
			var payload asc.ReviewSubmissionUpdateRequest
			if err := json.Unmarshal(body, &payload); err != nil {
				return nil, fmt.Errorf("decode patch body: %w", err)
			}
			switch {
			case payload.Data.Attributes.Canceled != nil && payload.Data.Attributes.Canceled.Value != nil && *payload.Data.Attributes.Canceled.Value:
				canceledSubmission = true
				return submitJSONResponse(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"existing-submission","attributes":{"state":"DEVELOPER_REMOVED_FROM_SALE"}}}`)
			case payload.Data.Attributes.Submitted != nil && payload.Data.Attributes.Submitted.Value != nil && *payload.Data.Attributes.Submitted.Value:
				submittedSubmission = true
				return submitJSONResponse(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"existing-submission","attributes":{"state":"WAITING_FOR_REVIEW","submittedDate":"2026-03-29T00:00:00Z"}}}`)
			default:
				return nil, fmt.Errorf("unexpected review submission update payload: %s", string(body))
			}
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	got, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID:     "app-1",
		VersionID: "version-1",
		Platform:  "IOS",
		Emit: func(message string) {
			emittedMessages = append(emittedMessages, message)
		},
	})
	if err != nil {
		t.Fatalf("SubmitResolvedVersion() error: %v", err)
	}

	if got.SubmissionID != "existing-submission" {
		t.Fatalf("expected reused submission ID existing-submission, got %#v", got)
	}
	if !submittedSubmission {
		t.Fatal("expected existing submission to be submitted")
	}
	if canceledSubmission {
		t.Fatal("did not expect reused submission to be canceled first")
	}
	if createdSubmission {
		t.Fatal("did not expect a new review submission to be created")
	}
	if addedItem {
		t.Fatal("did not expect target version to be re-added when already attached")
	}
	wantMessage := "Reusing existing review submission existing-submission because the target version is already attached."
	if !strings.Contains(strings.Join(got.Messages, "\n"), wantMessage) {
		t.Fatalf("expected result messages to include reuse notice, got %#v", got.Messages)
	}
	if !strings.Contains(strings.Join(emittedMessages, "\n"), wantMessage) {
		t.Fatalf("expected emit callback to receive reuse notice, got %#v", emittedMessages)
	}
}

func TestSubmitResolvedVersionFailsClosedWhenReviewSubmissionPreparationFails(t *testing.T) {
	transportErr := errors.New("review submission lookup transport failed")
	tests := []struct {
		name      string
		handler   func(*http.Request) (*http.Response, error)
		wantAPI   bool
		wantCause error
	}{
		{
			name: "initial submission lookup",
			handler: func(req *http.Request) (*http.Response, error) {
				return submitJSONResponse(http.StatusBadRequest, `{"errors":[{"status":"400","code":"BAD_REQUEST","title":"Invalid request"}]}`)
			},
			wantAPI: true,
		},
		{
			name: "initial transport failure",
			handler: func(req *http.Request) (*http.Response, error) {
				return nil, transportErr
			},
			wantCause: transportErr,
		},
		{
			name: "initial malformed response",
			handler: func(req *http.Request) (*http.Response, error) {
				return submitJSONResponse(http.StatusOK, `{`)
			},
		},
		{
			name: "initial response missing data",
			handler: func(req *http.Request) (*http.Response, error) {
				return submitJSONResponse(http.StatusOK, `{}`)
			},
		},
		{
			name: "initial response has null data",
			handler: func(req *http.Request) (*http.Response, error) {
				return submitJSONResponse(http.StatusOK, `{"data":null}`)
			},
		},
		{
			name: "initial response claims omitted submissions",
			handler: func(req *http.Request) (*http.Response, error) {
				return submitJSONResponse(http.StatusOK, `{
					"data": [],
				"links": {"self": "/v1/apps/app-1/reviewSubmissions"},
					"meta": {"paging": {"total": 1, "limit": 200}}
				}`)
			},
		},
		{
			name: "later submission page",
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Query().Get("cursor") == "" {
					return submitJSONResponse(http.StatusOK, `{
						"data": [],
					"links": {"self": "/v1/apps/app-1/reviewSubmissions", "next": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions?cursor=page-2"}
					}`)
				}
				return submitJSONResponse(http.StatusBadRequest, `{"errors":[{"status":"400","code":"BAD_REQUEST","title":"Invalid request"}]}`)
			},
			wantAPI: true,
		},
		{
			name: "later submission page missing data",
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Query().Get("cursor") == "" {
					return submitJSONResponse(http.StatusOK, `{
						"data": [],
					"links": {"self": "/v1/apps/app-1/reviewSubmissions", "next": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions?cursor=page-2"}
					}`)
				}
				return submitJSONResponse(http.StatusOK, `{}`)
			},
		},
		{
			name: "submission item inspection",
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/apps/app-1/reviewSubmissions" {
					return submitJSONResponse(http.StatusOK, `{
						"data": [{
							"type": "reviewSubmissions",
							"id": "unproven-submission",
							"attributes": {"state": "READY_FOR_REVIEW", "platform": "IOS"}
						}],
						"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
					}`)
				}
				return submitJSONResponse(http.StatusBadRequest, `{"errors":[{"status":"400","code":"BAD_REQUEST","title":"Invalid request"}]}`)
			},
			wantAPI: true,
		},
		{
			name: "submission item response missing data",
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/apps/app-1/reviewSubmissions" {
					return submitJSONResponse(http.StatusOK, `{
						"data": [{
							"type": "reviewSubmissions",
							"id": "unproven-submission",
							"attributes": {"state": "READY_FOR_REVIEW", "platform": "IOS"}
						}],
						"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
					}`)
				}
				return submitJSONResponse(http.StatusOK, `{}`)
			},
		},
		{
			name: "submission item response has null data",
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/apps/app-1/reviewSubmissions" {
					return submitJSONResponse(http.StatusOK, `{
						"data": [{
							"type": "reviewSubmissions",
							"id": "unproven-submission",
							"attributes": {"state": "READY_FOR_REVIEW", "platform": "IOS"}
						}],
						"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
					}`)
				}
				return submitJSONResponse(http.StatusOK, `{"data":null}`)
			},
		},
		{
			name: "submission item response claims omitted items",
			handler: func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/v1/apps/app-1/reviewSubmissions" {
					return submitJSONResponse(http.StatusOK, `{
						"data": [{
							"type": "reviewSubmissions",
							"id": "unproven-submission",
							"attributes": {"state": "READY_FOR_REVIEW", "platform": "IOS"}
						}],
						"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
					}`)
				}
				return submitJSONResponse(http.StatusOK, `{
					"data": [],
					"links": {"self": "/v1/apps/app-1/reviewSubmissions"},
					"meta": {"paging": {"total": 1, "limit": 200}}
				}`)
			},
		},
		{
			name: "ready submission missing ID",
			handler: func(req *http.Request) (*http.Response, error) {
				return submitJSONResponse(http.StatusOK, `{
					"data": [{
						"type": "reviewSubmissions",
						"id": "",
						"attributes": {"state": "READY_FOR_REVIEW", "platform": "IOS"}
					}],
					"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
				}`)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mutated := false
			client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet {
					mutated = true
					return nil, errors.New("mutation attempted after uncertain preparation")
				}
				return tt.handler(req)
			}))

			_, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
				AppID:     "app-1",
				VersionID: "version-1",
				Platform:  "IOS",
			})
			if err == nil {
				t.Fatal("expected preparation failure")
			}
			if mutated {
				t.Fatal("review submission preparation failure must stop before mutation")
			}
			if tt.wantAPI {
				var apiErr *asc.APIError
				if !errors.As(err, &apiErr) {
					t.Fatalf("expected API error identity to be preserved, got %T: %v", err, err)
				}
			}
			if tt.wantCause != nil && !errors.Is(err, tt.wantCause) {
				t.Fatalf("expected error to preserve %v, got %v", tt.wantCause, err)
			}
		})
	}
}

func TestSubmitResolvedVersionPreflightsBeforeBuildAttachment(t *testing.T) {
	buildLookup := false
	mutated := false
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusBadRequest, `{"errors":[{"status":"400","code":"BAD_REQUEST","title":"Invalid request"}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			buildLookup = true
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-old"}}`)
		default:
			if req.Method != http.MethodGet {
				mutated = true
			}
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	_, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID:               "app-1",
		VersionID:           "version-1",
		BuildID:             "build-target",
		Platform:            "IOS",
		EnsureBuildAttached: true,
	})
	if err == nil {
		t.Fatal("expected review submission preflight failure")
	}
	if buildLookup {
		t.Fatal("build attachment lookup must not run before review submission preflight succeeds")
	}
	if mutated {
		t.Fatal("review submission preflight failure must stop before mutation")
	}
}

func TestSubmitResolvedVersionRejectsRepeatedPreparationPageBeforeMutation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pageReads := 0
	mutated := false
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			mutated = true
			return nil, errors.New("mutation attempted after repeated pagination URL")
		}
		pageReads++
		if pageReads > 2 {
			cancel()
			return nil, context.Canceled
		}
		return submitJSONResponse(http.StatusOK, `{
			"data": [],
			"links": {"self": "/v1/apps/app-1/reviewSubmissions", "next": "https://api.appstoreconnect.apple.com/v1/apps/app-1/reviewSubmissions?cursor=same"}
		}`)
	}))

	_, err := SubmitResolvedVersionWith(ctx, shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID:     "app-1",
		VersionID: "version-1",
		Platform:  "IOS",
	})
	if !errors.Is(err, asc.ErrRepeatedPaginationURL) {
		t.Fatalf("expected repeated-pagination error, got %v", err)
	}
	if pageReads != 2 {
		t.Fatalf("review submission pages read = %d, want 2", pageReads)
	}
	if mutated {
		t.Fatal("repeated review submission page must stop before mutation")
	}
}

func TestSubmitResolvedVersionSkipsBuildAttachmentWhenAlreadySubmitted(t *testing.T) {
	var (
		buildLookup bool
		buildAttach bool
	)

	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			buildLookup = true
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-target"}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
			buildAttach = true
			return submitJSONResponse(http.StatusNoContent, "")
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"legacy-sub-1"}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	got, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID:                    "app-1",
		VersionID:                "version-1",
		BuildID:                  "build-target",
		Platform:                 "IOS",
		EnsureBuildAttached:      true,
		LookupExistingSubmission: true,
	})
	if err != nil {
		t.Fatalf("SubmitResolvedVersion() error: %v", err)
	}

	if !got.AlreadySubmitted {
		t.Fatalf("expected already submitted result, got %#v", got)
	}
	if got.SubmissionID != "legacy-sub-1" {
		t.Fatalf("expected submission ID legacy-sub-1, got %#v", got)
	}
	if !buildLookup {
		t.Fatal("expected the submitted version's build to be read back before reporting it submitted")
	}
	if buildAttach {
		t.Fatal("did not expect build attachment before existing-submission short-circuit")
	}
	if got.BuildAttachment != nil {
		t.Fatalf("expected build attachment result to be omitted, got %#v", got.BuildAttachment)
	}
}

func TestSubmitResolvedVersionResultJSONOmitsBuildAttachmentWhenUnused(t *testing.T) {
	data, err := json.Marshal(SubmitResolvedVersionResult{
		SubmissionID: "review-sub-1",
	})
	if err != nil {
		t.Fatalf("json.Marshal() error: %v", err)
	}

	if strings.Contains(string(data), "buildAttachment") {
		t.Fatalf("expected buildAttachment to be omitted when unset, got %s", data)
	}
}

func TestEnsureBuildAttachedAlreadyAttached(t *testing.T) {
	var buildAttach bool

	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1"}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
			buildAttach = true
			return submitJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	got, err := EnsureBuildAttachedWith(context.Background(), shared.DefaultDeps(), client, " version-1 ", " build-1 ", false)
	if err != nil {
		t.Fatalf("EnsureBuildAttached() error: %v", err)
	}
	if got.VersionID != "version-1" || got.BuildID != "build-1" {
		t.Fatalf("expected trimmed IDs in result, got %#v", got)
	}
	if !got.AlreadyAttached {
		t.Fatalf("expected already attached result, got %#v", got)
	}
	if got.CurrentBuildID != "build-1" {
		t.Fatalf("expected current build ID build-1, got %#v", got)
	}
	if got.Attached || got.WouldAttach {
		t.Fatalf("did not expect attach or dry-run flags, got %#v", got)
	}
	if buildAttach {
		t.Fatal("did not expect attach request when build is already attached")
	}
}

func TestEnsureBuildAttachedDryRunSkipsMutation(t *testing.T) {
	var buildAttach bool

	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-old"}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
			buildAttach = true
			return submitJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	got, err := EnsureBuildAttachedWith(context.Background(), shared.DefaultDeps(), client, "version-1", "build-new", true)
	if err != nil {
		t.Fatalf("EnsureBuildAttached() error: %v", err)
	}
	if !got.WouldAttach {
		t.Fatalf("expected dry-run would-attach result, got %#v", got)
	}
	if got.CurrentBuildID != "build-old" {
		t.Fatalf("expected current build ID build-old, got %#v", got)
	}
	if got.Attached || got.AlreadyAttached {
		t.Fatalf("did not expect attached/already-attached flags, got %#v", got)
	}
	if buildAttach {
		t.Fatal("did not expect attach request during dry run")
	}
}

func TestEnsureBuildAttachedAttachesWhenNoCurrentBuild(t *testing.T) {
	var buildAttach bool

	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
			buildAttach = true
			return submitJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	got, err := EnsureBuildAttachedWith(context.Background(), shared.DefaultDeps(), client, "version-1", "build-new", false)
	if err != nil {
		t.Fatalf("EnsureBuildAttached() error: %v", err)
	}
	if !got.Attached {
		t.Fatalf("expected attached result, got %#v", got)
	}
	if got.CurrentBuildID != "" {
		t.Fatalf("expected empty current build ID when none exists, got %#v", got)
	}
	if !buildAttach {
		t.Fatal("expected attach request when no current build exists")
	}
}

func TestEnsureBuildAttachedUsesFreshDeadlineForMutation(t *testing.T) {
	t.Setenv("ASC_TIMEOUT", "100ms")
	t.Setenv("ASC_MAX_RETRIES", "0")
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			time.Sleep(60 * time.Millisecond)
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
			deadline, ok := req.Context().Deadline()
			if !ok || time.Until(deadline) != 100*time.Millisecond {
				t.Fatalf("expected fresh attach deadline, remaining=%s", time.Until(deadline))
			}
			return submitJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	var result BuildAttachmentResult
	var err error
	synctest.Test(t, func(*testing.T) {
		result, err = EnsureBuildAttachedWith(context.Background(), shared.DefaultDeps(), client, "version-1", "build-new", false)
	})
	if err != nil || !result.Attached {
		t.Fatalf("unexpected attach result: result=%+v err=%v", result, err)
	}
}

func TestEnsureBuildAttachedReconcilesAmbiguousMutation(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	t.Setenv("ASC_TIMEOUT", "100ms")
	reads := 0
	patches := 0
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			reads++
			if reads == 1 {
				return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
			}
			deadline, ok := req.Context().Deadline()
			if !ok || time.Until(deadline) != 100*time.Millisecond {
				t.Fatalf("expected fresh readback deadline, remaining=%s", time.Until(deadline))
			}
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-new"}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
			patches++
			time.Sleep(60 * time.Millisecond)
			return submitJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"ambiguous"}]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	var result BuildAttachmentResult
	var err error
	synctest.Test(t, func(*testing.T) {
		result, err = EnsureBuildAttachedWith(context.Background(), shared.DefaultDeps(), client, "version-1", "build-new", false)
	})
	if err != nil || !result.Attached || reads != 2 || patches != 1 {
		t.Fatalf("unexpected reconcile result: result=%+v reads=%d patches=%d err=%v", result, reads, patches, err)
	}
}

func TestEnsureBuildAttachedReplaysOnlyAfterTwoNegativeReadbacks(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	t.Setenv("ASC_BASE_DELAY", "1ms")
	t.Setenv("ASC_MAX_DELAY", "1ms")
	reads := 0
	patches := 0
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			reads++
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
			patches++
			if patches == 1 {
				return submitJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","detail":"temporary"}]}`)
			}
			return submitJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	result, err := EnsureBuildAttachedWith(context.Background(), shared.DefaultDeps(), client, "version-1", "build-new", false)
	if err != nil || !result.Attached || reads != 3 || patches != 2 {
		t.Fatalf("unexpected bounded replay: result=%+v reads=%d patches=%d err=%v", result, reads, patches, err)
	}
}

func TestEnsureBuildAttachedPreservesNonTransientFailure(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "1")
	reads := 0
	patches := 0
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
			reads++
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
			patches++
			return submitJSONResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR","detail":"invalid build"}]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	result, err := EnsureBuildAttachedWith(context.Background(), shared.DefaultDeps(), client, "version-1", "build-new", false)
	var apiErr *asc.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected typed non-transient error, result=%+v err=%T %v", result, err, err)
	}
	if reads != 2 || patches != 1 || result.Attached {
		t.Fatalf("unexpected non-transient calls: result=%+v reads=%d patches=%d", result, reads, patches)
	}
}

func TestLookupExistingSubmissionForVersionReturnsTrimmedID(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":" legacy-submission-1 "}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	got, err := LookupExistingSubmissionForVersion(context.Background(), client, " version-1 ", 0)
	if err != nil {
		t.Fatalf("LookupExistingSubmissionForVersion() error: %v", err)
	}
	if got != "legacy-submission-1" {
		t.Fatalf("expected trimmed submission ID, got %q", got)
	}
}

func TestLookupExistingSubmissionForVersionServerError(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_SERVER_ERROR","title":"Internal Error"}]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	_, err := LookupExistingSubmissionForVersion(context.Background(), client, "version-1", 0)
	if err == nil {
		t.Fatal("expected lookup error for server failure")
	}
}

func TestLookupExistingSubmissionForVersionNotFoundReturnsEmptyID(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionSubmission":
			return submitJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	got, err := LookupExistingSubmissionForVersion(context.Background(), client, "version-1", 0)
	if err != nil {
		t.Fatalf("LookupExistingSubmissionForVersion() error: %v", err)
	}
	if got != "" {
		t.Fatalf("expected empty submission ID when lookup returns 404, got %q", got)
	}
}

func TestLookupExistingSubmissionForVersionRejectsEmptyVersionID(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	}))

	_, err := LookupExistingSubmissionForVersion(context.Background(), client, " \t ", 0)
	if err == nil {
		t.Fatal("expected validation error for empty version ID")
	}
	if !strings.Contains(err.Error(), "resolved version ID is empty") {
		t.Fatalf("expected empty version ID validation error, got %v", err)
	}
}

func TestSubmitResolvedVersionPreservesCreatedSubmissionMissingTargetVersion(t *testing.T) {
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissions":
			return submitJSONResponse(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"new-submission"}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/new-submission":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"new-submission","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/new-submission/items":
			return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/reviewSubmissions/new-submission/items"}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissionItems":
			return submitJSONResponse(http.StatusCreated, `{"data":{"type":"reviewSubmissionItems","id":"item-1"}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	got, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID:     "app-1",
		VersionID: "version-1",
		Platform:  "IOS",
	})
	if err == nil || !strings.Contains(err.Error(), "does not contain target version version-1") {
		t.Fatalf("expected missing target version error, got %v", err)
	}
	assertSubmitDiagnostic(t, err, shared.DiagnosticStateNotReady)
	// The preserved submission is a READY_FOR_REVIEW draft, which App Store
	// Connect refuses to cancel, so the notice must also name the draft path.
	messages := strings.Join(got.Messages, "\n")
	for _, want := range []string{
		"asc review submissions-submit --id new-submission --confirm",
		"asc submit cancel --id new-submission --confirm",
	} {
		if !strings.Contains(messages, want) {
			t.Fatalf("expected preserved submission notice to contain %q, got %#v", want, got.Messages)
		}
	}
}

func TestReviewSubmissionValidationFailuresAreClassified(t *testing.T) {
	const otherItem = `{"type":"reviewSubmissionItems","id":"item-2","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-2"}}}}`
	const targetItem = `{"type":"reviewSubmissionItems","id":"item-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}`
	transport := func(state, items string) submitRoundTripFunc {
		return func(req *http.Request) (*http.Response, error) {
			switch {
			case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissionItems":
				return submitJSONResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","detail":"appStoreVersions with id version-1 was already added to another reviewSubmission with id sub-1"}]}`)
			case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/sub-0/items":
				return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/reviewSubmissions/sub-0/items"}}`)
			case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/sub-1/items":
				return submitJSONResponse(http.StatusOK, `{"data":[`+items+`],"links":{"self":"/v1/reviewSubmissions/sub-1/items"}}`)
			case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/v1/reviewSubmissions/"):
				id, submissionState := strings.TrimPrefix(req.URL.Path, "/v1/reviewSubmissions/"), state
				if id == "sub-0" {
					submissionState = "READY_FOR_REVIEW"
				}
				return submitJSONResponse(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"`+id+`","attributes":{"state":"`+submissionState+`","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`)
			default:
				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
			}
		}
	}

	tests := []struct {
		name  string
		state string
		items string
		run   func(*asc.Client) error
		want  shared.DiagnosticCode
	}{
		{
			name:  "unrelated items before submit",
			state: "READY_FOR_REVIEW",
			items: targetItem + "," + otherItem,
			run: func(client *asc.Client) error {
				_, err := verifyReviewSubmissionForSubmit(context.Background(), client, "sub-1", "app-1", "IOS", "version-1")
				return err
			},
			want: shared.DiagnosticResourceConflict,
		},
		{
			name:  "unrelated items before add",
			state: "READY_FOR_REVIEW",
			items: otherItem,
			run: func(client *asc.Client) error {
				_, err := validateReviewSubmissionBeforeAdd(context.Background(), client, "sub-1", "app-1", "IOS", "version-1")
				return err
			},
			want: shared.DiagnosticResourceConflict,
		},
		{
			name:  "submission no longer ready",
			state: "WAITING_FOR_REVIEW",
			items: targetItem,
			run: func(client *asc.Client) error {
				_, err := verifyReviewSubmissionForSubmit(context.Background(), client, "sub-1", "app-1", "IOS", "version-1")
				return err
			},
			want: shared.DiagnosticStateNotReady,
		},
		{
			name:  "conflicting submission cannot be reused",
			state: "WAITING_FOR_REVIEW",
			items: targetItem,
			run: func(client *asc.Client) error {
				_, _, err := addVersionToSubmissionOrRecover(context.Background(), io.Discard, client, "sub-0", "version-1", "app-1", "IOS", func(string) {})
				return err
			},
			want: shared.DiagnosticResourceConflict,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newSubmitTestClient(t, transport(tt.state, tt.items))
			assertSubmitDiagnostic(t, tt.run(client), tt.want)
		})
	}
}

func assertSubmitDiagnostic(t *testing.T, err error, want shared.DiagnosticCode) {
	t.Helper()
	if !shared.IsValidationError(err) {
		t.Fatalf("expected a validation-class error, got %v", err)
	}
	if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != want {
		t.Fatalf("expected diagnostic %q, got %+v (ok=%v) for %v", want, diagnostic, ok, err)
	}
}

// Catches the regression where a version App Review returned with unresolved
// issues made submit create a new review submission, fail to add the version
// to it, and leave that empty submission behind, and the one where --dry-run
// reported such a version as one it would submit.
func TestSubmitResolvedVersionStopsWhenVersionIsInUnresolvedSubmission(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		t.Run(fmt.Sprintf("dryRun=%v", dryRun), func(t *testing.T) {
			var readyQueried, createdSubmission, addedItem bool

			client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
					switch state := req.URL.Query().Get("filter[state]"); state {
					case openStatesFilter:
						return submitJSONResponse(http.StatusOK, `{
							"data": [
								{
									"type": "reviewSubmissions",
									"id": "other-version-submission",
									"attributes": {"state": "UNRESOLVED_ISSUES", "platform": "IOS"},
									"relationships": {"appStoreVersionForReview": {"data": {"type": "appStoreVersions", "id": "version-0"}}}
								},
								{
									"type": "reviewSubmissions",
									"id": "rejected-submission",
									"attributes": {"state": "UNRESOLVED_ISSUES", "platform": "IOS"},
									"relationships": {"appStoreVersionForReview": {"data": {"type": "appStoreVersions", "id": "version-1"}}}
								}
							],
							"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
						}`)
					case string(asc.ReviewSubmissionStateReadyForReview):
						readyQueried = true
						return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`)
					default:
						return nil, fmt.Errorf("unexpected review submission state filter %q", state)
					}
				case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/rejected-submission/items":
					return submitJSONResponse(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"item-1","attributes":{"state":"REJECTED"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/reviewSubmissions/rejected-submission/items"}}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissions":
					createdSubmission = true
					return submitJSONResponse(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"new-submission"}}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissionItems":
					addedItem = true
					return submitJSONResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR"}]}`)
				default:
					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
				}
			}))

			result, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
				AppID:     "app-1",
				VersionID: "version-1",
				Platform:  "IOS",
				DryRun:    dryRun,
			})
			if err == nil {
				t.Fatalf("expected an error for a version held by an unresolved submission, got %+v", result)
			}
			if result.WouldSubmit {
				t.Fatal("expected WouldSubmit false for a version held by an unresolved submission")
			}
			if !strings.Contains(err.Error(), "rejected-submission") || !strings.Contains(err.Error(), "no new submission was created") {
				t.Fatalf("expected error to name the unresolved submission, got %v", err)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !ok {
				t.Fatalf("expected a hinted error, got %T", err)
			}
			for _, want := range []string{
				`asc review items update --id "ITEM_ID" --resolved true`,
				`asc review submissions-submit --id "rejected-submission" --confirm`,
			} {
				if !strings.Contains(hinted.Hint, want) {
					t.Fatalf("expected hint to contain %q, got %q", want, hinted.Hint)
				}
			}
			// App Store Connect refuses to cancel an UNRESOLVED_ISSUES submission.
			if strings.Contains(hinted.Hint, "submissions-cancel") {
				t.Fatalf("expected hint not to suggest canceling, got %q", hinted.Hint)
			}
			if createdSubmission || addedItem || readyQueried {
				t.Fatalf("expected no further requests, got create=%v addItem=%v readyQuery=%v", createdSubmission, addedItem, readyQueried)
			}
		})
	}
}

var openStatesFilter = strings.Join(openReviewSubmissionStates, ",")

// Catches the regression where rerunning a submit that already went through
// (for example after the first run timed out on the final PATCH) created a new
// draft and failed with App Store Connect's 409 that the version is in another
// submission still in progress, instead of reporting the existing submission.
func TestSubmitResolvedVersionConvergesWhenVersionIsAlreadySubmitted(t *testing.T) {
	tests := []struct {
		name            string
		state           asc.ReviewSubmissionState
		dryRun          bool
		attachedBuildID string
		wantErr         string
	}{
		{name: "waiting with requested build", state: asc.ReviewSubmissionStateWaitingForReview, attachedBuildID: "build-1"},
		{name: "in review with requested build", state: asc.ReviewSubmissionStateInReview, attachedBuildID: "build-1"},
		{name: "dry run with requested build", state: asc.ReviewSubmissionStateWaitingForReview, dryRun: true, attachedBuildID: "build-1"},
		{name: "waiting with another build", state: asc.ReviewSubmissionStateWaitingForReview, attachedBuildID: "build-0", wantErr: `already in review submission submitted-1 (WAITING_FOR_REVIEW) with build "build-0", not "build-1"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var unexpected []string
			client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions" && req.URL.Query().Get("filter[state]") == openStatesFilter:
					return submitJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"reviewSubmissions","id":"submitted-1","attributes":{"state":%q,"platform":"IOS"},"relationships":{"appStoreVersionForReview":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`, test.state))
				case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/submitted-1/items":
					return submitJSONResponse(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"item-1","attributes":{"state":"READY_FOR_REVIEW"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/reviewSubmissions/submitted-1/items"}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
					return submitJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"builds","id":%q}}`, test.attachedBuildID))
				default:
					unexpected = append(unexpected, req.Method+" "+req.URL.RequestURI())
					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
				}
			}))

			result, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
				AppID:               "app-1",
				VersionID:           "version-1",
				BuildID:             "build-1",
				Platform:            "IOS",
				EnsureBuildAttached: true,
				DryRun:              test.dryRun,
			})
			if len(unexpected) > 0 {
				t.Fatalf("expected no other requests, got %v", unexpected)
			}
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("expected error %q, got %v", test.wantErr, err)
				}
				if diagnostic, _ := shared.DiagnosticFromError(err); diagnostic.Code != shared.DiagnosticResourceConflict {
					t.Fatalf("expected resource_conflict diagnostic, got %+v", diagnostic)
				}
				hinted, ok := errors.AsType[*shared.HintedError](err)
				if !ok || !strings.Contains(hinted.Hint, `asc review submit --app "app-1" --version-id "version-1" --build-id "build-1" --wait --replace-in-review --confirm`) {
					t.Fatalf("expected a replace hint, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("SubmitResolvedVersion() error: %v", err)
			}
			if !result.AlreadySubmitted || result.SubmissionID != "submitted-1" || result.WouldSubmit {
				t.Fatalf("expected the existing submission reported as already submitted, got %+v", result)
			}
			if result.BuildAttachment == nil || !result.BuildAttachment.AlreadyAttached {
				t.Fatalf("expected the attached build in the receipt, got %+v", result.BuildAttachment)
			}
		})
	}
}

// Catches regressions where a rejected submission that no longer holds the
// version blocks a normal submit: one for another version, or one that still
// links the version after its item was removed (App Store Connect keeps
// appStoreVersionForReview on a submission whose only item is REMOVED).
func TestSubmitResolvedVersionIgnoresUnresolvedSubmissionsWithoutTheVersion(t *testing.T) {
	var submitted, added bool

	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions":
			if req.URL.Query().Get("filter[state]") == openStatesFilter {
				return submitJSONResponse(http.StatusOK, `{
					"data": [
						{
							"type": "reviewSubmissions",
							"id": "other-version-submission",
							"attributes": {"state": "UNRESOLVED_ISSUES", "platform": "IOS"},
							"relationships": {"appStoreVersionForReview": {"data": {"type": "appStoreVersions", "id": "version-0"}}}
						},
						{
							"type": "reviewSubmissions",
							"id": "removed-version-submission",
							"attributes": {"state": "UNRESOLVED_ISSUES", "platform": "IOS"},
							"relationships": {"appStoreVersionForReview": {"data": {"type": "appStoreVersions", "id": "version-1"}}}
						}
					],
					"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
				}`)
			}
			return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/removed-version-submission/items":
			return submitJSONResponse(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"removed-item","attributes":{"state":"REMOVED"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/reviewSubmissions/removed-version-submission/items"}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissions":
			return submitJSONResponse(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"new-submission","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/new-submission":
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"new-submission","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/new-submission/items":
			if !added {
				return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/reviewSubmissions/new-submission/items"}}`)
			}
			return submitJSONResponse(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"item-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/reviewSubmissions/new-submission/items"}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissionItems":
			added = true
			return submitJSONResponse(http.StatusCreated, `{"data":{"type":"reviewSubmissionItems","id":"item-1"}}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/new-submission":
			submitted = true
			return submitJSONResponse(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"new-submission","attributes":{"state":"WAITING_FOR_REVIEW","submittedDate":"2026-03-29T00:00:00Z"}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		}
	}))

	_, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID:     "app-1",
		VersionID: "version-1",
		Platform:  "IOS",
	})
	if err != nil {
		t.Fatalf("SubmitResolvedVersion() error: %v", err)
	}
	if !submitted {
		t.Fatal("expected the new submission to be submitted")
	}
}

// Catches the regression where submitting a new build for a rejected version
// stopped before attaching it, and the hint resubmitted the rejected build.
func TestSubmitResolvedVersionUnresolvedHintAttachesRequestedBuild(t *testing.T) {
	var otherRequests []string

	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions" &&
			req.URL.Query().Get("filter[state]") == openStatesFilter {
			return submitJSONResponse(http.StatusOK, `{
				"data": [{
					"type": "reviewSubmissions",
					"id": "rejected-submission",
					"attributes": {"state": "UNRESOLVED_ISSUES", "platform": "IOS"},
					"relationships": {"appStoreVersionForReview": {"data": {"type": "appStoreVersions", "id": "version-1"}}}
				}],
				"links": {"self": "/v1/apps/app-1/reviewSubmissions"}
			}`)
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/rejected-submission/items" {
			return submitJSONResponse(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"item-1","attributes":{"state":"REJECTED"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/reviewSubmissions/rejected-submission/items"}}`)
		}
		otherRequests = append(otherRequests, req.Method+" "+req.URL.RequestURI())
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	}))

	_, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID:               "app-1",
		VersionID:           "version-1",
		Platform:            "IOS",
		BuildID:             "build-6",
		EnsureBuildAttached: true,
	})
	if err == nil {
		t.Fatal("expected an error for a version held by an unresolved submission")
	}
	hinted, ok := errors.AsType[*shared.HintedError](err)
	if !ok {
		t.Fatalf("expected a hinted error, got %T", err)
	}
	attach := `asc versions attach-build --version-id "version-1" --build-id "build-6"`
	resubmit := `asc review submissions-submit --id "rejected-submission" --confirm`
	attachAt, resubmitAt := strings.Index(hinted.Hint, attach), strings.Index(hinted.Hint, resubmit)
	if attachAt < 0 || resubmitAt < 0 || attachAt > resubmitAt {
		t.Fatalf("expected hint to attach the requested build before resubmitting, got %q", hinted.Hint)
	}
	jsonHint := shared.JSONRecoveryHint(err)
	attachAt = strings.Index(jsonHint, "asc versions attach-build --version-id VERSION_ID --build-id BUILD_ID")
	resubmitAt = strings.Index(jsonHint, "asc review submissions-submit --id SUBMISSION_ID --confirm")
	resolveAt := strings.Index(jsonHint, "asc review items update --id ITEM_ID --resolved true")
	if resolveAt < 0 || attachAt <= resolveAt || resubmitAt <= attachAt || strings.Contains(jsonHint, "rejected-submission") || strings.Contains(jsonHint, "build-6") {
		t.Fatalf("expected sanitized JSON guidance to attach the requested build before resubmission, got %q", jsonHint)
	}
	if len(otherRequests) > 0 {
		t.Fatalf("expected nothing written when the check fires, got %v", otherRequests)
	}
}

func TestSubmitResolvedVersionStopsWhenUnresolvedQueryFails(t *testing.T) {
	var otherRequests []string

	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/reviewSubmissions" &&
			req.URL.Query().Get("filter[state]") == openStatesFilter {
			return submitJSONResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"forbidden"}]}`)
		}
		otherRequests = append(otherRequests, req.Method+" "+req.URL.RequestURI())
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
	}))

	_, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID:               "app-1",
		VersionID:           "version-1",
		Platform:            "IOS",
		BuildID:             "build-6",
		EnsureBuildAttached: true,
	})
	if err == nil || !strings.Contains(err.Error(), "query open review submissions") {
		t.Fatalf("expected the unresolved submission query error, got %v", err)
	}
	if len(otherRequests) > 0 {
		t.Fatalf("expected no request after the failed query, got %v", otherRequests)
	}
}

func TestSubmitResolvedVersionChecksLostSubmissionBeforeRetry(t *testing.T) {
	var writes []string
	var items []string
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		const draft = `{"data":{"type":"reviewSubmissions","id":"draft-local","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`
		if req.Method != http.MethodGet {
			writes = append(writes, req.Method+" "+req.URL.Path)
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/apps/app-1/reviewSubmissions":
			return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`)
		case "GET /v1/apps/app-1/subscriptionGroups":
			return submitJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroups","id":"group-1","attributes":{"referenceName":"Starter"}}],"links":{"self":"/v1/apps/app-1/subscriptionGroups"}}`)
		case "GET /v1/subscriptionGroups/group-1/subscriptions":
			return submitJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Monthly","productId":"com.example.monthly","state":"READY_TO_SUBMIT","groupLevel":1}}],"links":{"self":"/v1/subscriptionGroups/group-1/subscriptions"}}`)
		case "GET /v1/subscriptionGroups/group-1/versions":
			return submitJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionGroupVersions","id":"gv-1","attributes":{"version":1,"state":"APPROVED"}}],"links":{"self":"/v1/subscriptionGroups/group-1/versions"}}`)
		case "GET /v1/subscriptions/sub-1/versions":
			return submitJSONResponse(http.StatusOK, `{"data":[{"type":"subscriptionVersions","id":"sv-1","attributes":{"version":1,"state":"PREPARE_FOR_SUBMISSION"}}],"links":{"self":"/v1/subscriptions/sub-1/versions"}}`)
		case "POST /v1/reviewSubmissions":
			return submitJSONResponse(http.StatusCreated, draft)
		case "GET /v1/reviewSubmissions/draft-local":
			return submitJSONResponse(http.StatusOK, draft)
		case "GET /v1/reviewSubmissions/draft-local/items":
			return submitJSONResponse(http.StatusOK, `{"data":[`+strings.Join(items, ",")+`],"links":{"self":"/v1/reviewSubmissions/draft-local/items"}}`)
		case "POST /v1/reviewSubmissionItems":
			var payload struct {
				Data struct{ Relationships json.RawMessage }
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				return nil, err
			}
			item := fmt.Sprintf(`{"type":"reviewSubmissionItems","id":"item-%d","attributes":{"state":"READY_FOR_REVIEW"},"relationships":%s}`, len(items), payload.Data.Relationships)
			items = append(items, item)
			return submitJSONResponse(http.StatusCreated, `{"data":`+item+`}`)
		case "PATCH /v1/reviewSubmissions/draft-local":
			return submitJSONResponse(http.StatusRequestTimeout, `{"errors":[{"status":"408","code":"REQUEST_TIMEOUT","title":"Request timeout"}]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
		}
	}))
	result, err := SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID: "app-1", VersionID: "version-1", Platform: "IOS", SubscriptionIDs: []string{"sub-1"},
	})
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusRequestTimeout || len(writes) != 4 || writes[3] != "PATCH /v1/reviewSubmissions/draft-local" {
		t.Fatalf("expected 408 without rollback or replay, got %v, writes %v", err, writes)
	}
	if strings.Contains(strings.Join(result.Messages, " "), "Retry the command") {
		t.Fatalf("unsafe retry guidance: %v", result.Messages)
	}
	hinted, ok := errors.AsType[*shared.HintedError](err)
	if !ok || !strings.Contains(hinted.Hint, "asc review submissions-get --id draft-local") {
		t.Fatalf("expected readback guidance for the staged submission, got %#v", hinted)
	}
	if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "asc review submissions-get --id SUBMISSION_ID") || strings.Contains(hint, "draft-local") {
		t.Fatalf("expected a redacted readback command, got %q", hint)
	}
}

func TestSubmitCanceledBeforeDispatchDoesNotReportAnUnknownOutcome(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var writes []string
	client := newSubmitTestClient(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		const draft = `{"type":"reviewSubmissions","id":"draft-1","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}`
		if req.Method != http.MethodGet {
			writes = append(writes, req.Method+" "+req.URL.Path)
			return nil, fmt.Errorf("unexpected write")
		}
		switch req.URL.Path {
		case "/v1/apps/app-1/reviewSubmissions":
			if req.URL.Query().Get("filter[state]") != "READY_FOR_REVIEW" {
				return submitJSONResponse(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`)
			}
			return submitJSONResponse(http.StatusOK, `{"data":[`+draft+`],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`)
		case "/v1/reviewSubmissions/draft-1":
			return submitJSONResponse(http.StatusOK, `{"data":`+draft+`}`)
		case "/v1/reviewSubmissions/draft-1/items":
			return submitJSONResponse(http.StatusOK, `{"data":[
				{"type":"reviewSubmissionItems","id":"item-v","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}},
				{"type":"reviewSubmissionItems","id":"item-s","relationships":{"subscriptionVersion":{"data":{"type":"subscriptionVersions","id":"sub-1"}}}}
			],"links":{"self":"/v1/reviewSubmissions/draft-1/items"}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s", req.URL)
		}
	}))
	_, err := SubmitResolvedVersionWith(ctx, shared.DefaultDeps(), client, SubmitResolvedVersionOptions{
		AppID: "app-1", VersionID: "version-1", Platform: "IOS",
		Emit: func(message string) {
			if strings.Contains(message, "item-s") {
				cancel()
			}
		},
	})
	if !errors.Is(err, context.Canceled) || len(writes) != 0 {
		t.Fatalf("expected cancellation without a write, got %v, writes %v", err, writes)
	}
	if errors.Is(err, ErrReviewSubmitOutcomeUnknown) || shared.JSONRecoveryHint(err) != "" {
		t.Fatalf("unsent submission reported as uncertain: %v", err)
	}
}
