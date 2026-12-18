package asc

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// BetaBackgroundAssetReviewSubmissionAttributes describes a TestFlight
// review submission of a background asset version, as
// GET /v1/betaBackgroundAssetReviewSubmissions/{id} returns it.
type BetaBackgroundAssetReviewSubmissionAttributes struct {
	SubmittedDate string `json:"submittedDate,omitempty"`
	State         string `json:"state,omitempty"`
}

// BetaBackgroundAssetReviewSubmissionResponse is the response of
// POST /v1/betaBackgroundAssetReviewSubmissions.
type BetaBackgroundAssetReviewSubmissionResponse = SingleResponse[BetaBackgroundAssetReviewSubmissionAttributes]

// BetaBackgroundAssetReviewSubmissionCreateRelationships is the
// data.relationships object of a TestFlight review submission create request.
type BetaBackgroundAssetReviewSubmissionCreateRelationships struct {
	BackgroundAssetVersion Relationship `json:"backgroundAssetVersion"`
}

// BetaBackgroundAssetReviewSubmissionCreateData is the data object of a
// TestFlight review submission create request.
type BetaBackgroundAssetReviewSubmissionCreateData struct {
	Type          ResourceType                                           `json:"type"`
	Relationships BetaBackgroundAssetReviewSubmissionCreateRelationships `json:"relationships"`
}

// BetaBackgroundAssetReviewSubmissionCreateRequest submits one background
// asset version for TestFlight external testing review.
type BetaBackgroundAssetReviewSubmissionCreateRequest struct {
	Data BetaBackgroundAssetReviewSubmissionCreateData `json:"data"`
}

// CreateBetaBackgroundAssetReviewSubmission submits the external beta release
// of a background asset version for TestFlight review with
// POST /v1/betaBackgroundAssetReviewSubmissions, the request App Store
// Connect's "Submit for Review" button sends to its web host. The OpenAPI
// snapshot does not list the operation; the API reports CREATE, DELETE and
// GET_INSTANCE for the resource, requires its backgroundAssetVersion
// relationship, and answered 201 to this request live (see docs/API_NOTES.md).
func (c *Client) CreateBetaBackgroundAssetReviewSubmission(ctx context.Context, versionID string) (*BetaBackgroundAssetReviewSubmissionResponse, error) {
	versionID = strings.TrimSpace(versionID)
	if versionID == "" {
		return nil, fmt.Errorf("background asset version ID is required")
	}
	payload := BetaBackgroundAssetReviewSubmissionCreateRequest{
		Data: BetaBackgroundAssetReviewSubmissionCreateData{
			Type: ResourceTypeBetaBackgroundAssetReviewSubmissions,
			Relationships: BetaBackgroundAssetReviewSubmissionCreateRelationships{
				BackgroundAssetVersion: Relationship{
					Data: ResourceData{Type: ResourceTypeBackgroundAssetVersions, ID: versionID},
				},
			},
		},
	}
	response, err := sendJSON[BetaBackgroundAssetReviewSubmissionResponse](ctx, c, writeRequest{
		Method:  http.MethodPost,
		Path:    "/v1/betaBackgroundAssetReviewSubmissions",
		Payload: payload,
	})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(response.Data.ID) == "" {
		return nil, &successResponseDecodeError{err: fmt.Errorf("App Store Connect answered the submission with no %s ID", ResourceTypeBetaBackgroundAssetReviewSubmissions)}
	}
	return response, nil
}
