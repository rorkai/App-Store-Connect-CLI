package reviews

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
)

func TestWithReviewItemsAddConflictHintClosedSubmissionOverridesStateErrorCode(t *testing.T) {
	setupReviewTestAuth(t)
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, []byte(os.Getenv("ASC_PRIVATE_KEY")), 0o600); err != nil {
		t.Fatalf("write test key: %v", err)
	}
	client, err := asc.NewClientWithHTTPClient(
		"KEY_ID",
		"ISSUER_ID",
		keyPath,
		&http.Client{Transport: reviewRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v1/reviewSubmissions/sub-1":
				return reviewJSONResponse(http.StatusOK, `{
					"data": {
						"type": "reviewSubmissions",
						"id": "sub-1",
						"attributes": {"state": "WAITING_FOR_REVIEW", "platform": "IOS"},
						"relationships": {"app": {"data": {"type": "apps", "id": "app-1"}}}
					}
				}`)
			case "/v1/apps/app-1/reviewSubmissions":
				return reviewJSONResponse(http.StatusOK, `{
					"data": [
						{"type": "reviewSubmissions", "id": "draft-2", "attributes": {"state": "READY_FOR_REVIEW", "platform": "IOS"}}
					]
				}`)
			default:
				return nil, fmt.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
		})},
	)
	if err != nil {
		t.Fatalf("NewClientWithHTTPClient() error = %v", err)
	}

	apiErr := &asc.APIError{
		StatusCode: http.StatusConflict,
		Code:       submitcli.NotReviewableCode,
		Title:      "The request cannot be fulfilled because of the state of another resource.",
		Detail:     "reviewSubmission state does not allow adding more items.",
	}

	got := withReviewItemsAddConflictHint(context.Background(), client, "sub-1", asc.ReviewSubmissionItemTypeAppStoreVersion, "ver-1", apiErr)
	hinted, ok := errors.AsType[*shared.HintedError](got)
	if !ok {
		t.Fatalf("expected HintedError, got %T: %v", got, got)
	}
	if !strings.Contains(hinted.Hint, "Submission sub-1 is WAITING_FOR_REVIEW") {
		t.Fatalf("hint = %q, want WAITING_FOR_REVIEW state", hinted.Hint)
	}
	if !strings.Contains(hinted.Hint, "draft-2") {
		t.Fatalf("hint = %q, want draft-2 suggestion", hinted.Hint)
	}
	if strings.Contains(hinted.Hint, "associated errors listed above") {
		t.Fatalf("hint = %q, must not misclassify closed submission as item associated errors", hinted.Hint)
	}
}

func TestReviewItemNotReviewableHintsMatchesAlreadyInAnotherSubmission(t *testing.T) {
	apiErr := &asc.APIError{
		StatusCode: http.StatusConflict,
		Code:       submitcli.NotReviewableCode,
		Detail:     "This resource cannot be reviewed, please check associated errors to see why.",
		AssociatedErrors: map[string][]asc.APIAssociatedError{
			"/v1/reviewSubmissionItems": {
				{
					Code:   "ENTITY_ERROR.RELATIONSHIP.INVALID",
					Detail: "appStoreVersions with id version-1 is already in another reviewSubmission with id active-sub-99 still in progress",
				},
			},
		},
	}

	hint, recovery := submitcli.NotReviewableHints(apiErr, asc.ReviewSubmissionItemTypeAppStoreVersion, "version-1", "add it again")
	if !strings.Contains(hint, "active-sub-99") {
		t.Fatalf("hint = %q, want active-sub-99", hint)
	}
	if !strings.Contains(string(recovery), "already on another submission") {
		t.Fatalf("recovery = %q, want already on another submission", recovery)
	}
}

func TestWithSubmissionNeedsVersionHintReportsLockedAndUnresolvedStates(t *testing.T) {
	apiErr := &asc.APIError{
		StatusCode: http.StatusConflict,
		Code:       "STATE_ERROR.ENTITY_STATE_INVALID",
		Detail:     "Submission cannot be submitted in its current state.",
	}

	tests := []struct {
		name         string
		state        asc.ReviewSubmissionState
		wantHint     string
		wantRecovery string
	}{
		{
			name:         "unresolved issues",
			state:        asc.ReviewSubmissionStateUnresolvedIssues,
			wantHint:     "Submission sub-1 has UNRESOLVED_ISSUES",
			wantRecovery: "asc review items update --id ITEM_ID --resolved true",
		},
		{
			name:         "complete",
			state:        asc.ReviewSubmissionStateComplete,
			wantHint:     "Submission sub-1 is COMPLETE and cannot be submitted again",
			wantRecovery: "asc review submissions-create --app APP_ID --platform PLATFORM",
		},
		{
			name:         "canceling",
			state:        asc.ReviewSubmissionStateCanceling,
			wantHint:     "Submission sub-1 is CANCELING and cannot be submitted again",
			wantRecovery: "asc review submissions-create --app APP_ID --platform PLATFORM",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			submission := &asc.ReviewSubmissionResponse{
				Data: asc.ReviewSubmissionResource{
					ID: "sub-1",
					Attributes: asc.ReviewSubmissionAttributes{
						SubmissionState: test.state,
						Platform:        asc.PlatformIOS,
					},
					Relationships: &asc.ReviewSubmissionRelationships{
						App: &asc.Relationship{
							Data: asc.ResourceData{ID: "app-1"},
						},
					},
				},
			}
			got := withSubmissionNeedsVersionHint(context.Background(), nil, submission, "sub-1", apiErr)
			hinted, ok := errors.AsType[*shared.HintedError](got)
			if !ok {
				t.Fatalf("expected HintedError, got %T: %v", got, got)
			}
			if !strings.Contains(hinted.Hint, test.wantHint) {
				t.Fatalf("hint = %q, want %q", hinted.Hint, test.wantHint)
			}
			if recovery := shared.JSONRecoveryHint(got); !strings.Contains(recovery, test.wantRecovery) {
				t.Fatalf("recovery = %q, want %q", recovery, test.wantRecovery)
			}
		})
	}
}

func TestWithSubmissionNeedsVersionHintPrefersComplianceHintOverStateHint(t *testing.T) {
	complianceErr := &asc.APIError{
		StatusCode: http.StatusConflict,
		Code:       "ENTITY_ERROR.ATTRIBUTE.INVALID",
		Title:      "Conflict",
		Detail:     "The request cannot be fulfilled because of the state of another entity.",
		AssociatedErrors: map[string][]asc.APIAssociatedError{
			"/v1/appStoreVersions/ver-1": {
				{
					Code:   "STATE_ERROR.ENTITY_STATE_INVALID",
					Detail: "You must provide compliance requirement information before submitting.",
				},
			},
		},
	}
	submission := &asc.ReviewSubmissionResponse{
		Data: asc.ReviewSubmissionResource{
			ID: "sub-1",
			Attributes: asc.ReviewSubmissionAttributes{
				SubmissionState: asc.ReviewSubmissionStateUnresolvedIssues,
				Platform:        asc.PlatformIOS,
			},
		},
	}

	got := withSubmissionNeedsVersionHint(context.Background(), nil, submission, "sub-1", complianceErr)
	hinted, ok := errors.AsType[*shared.HintedError](got)
	if !ok {
		t.Fatalf("expected HintedError, got %T: %v", got, got)
	}
	if !strings.Contains(hinted.Hint, "compliance") {
		t.Fatalf("expected compliance hint to take precedence over UNRESOLVED_ISSUES hint, got: %q", hinted.Hint)
	}
}
