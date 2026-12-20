package asc

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestHandWrittenWritesReportUndecodableSuccessResponse guards the writes that
// decode their own response: a 2xx body that is not JSON must stay an
// ambiguous outcome so reconciled mutations read the remote state back.
func TestHandWrittenWritesReportUndecodableSuccessResponse(t *testing.T) {
	available := true
	payload := json.RawMessage(`{"data":{}}`)
	tests := map[string]func(context.Context, *Client) error{
		"CreateAppStoreReviewDetail": func(ctx context.Context, c *Client) error {
			_, err := c.CreateAppStoreReviewDetail(ctx, "version-1", nil)
			return err
		},
		"UpdateAppStoreReviewDetail": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateAppStoreReviewDetail(ctx, "detail-1", AppStoreReviewDetailUpdateAttributes{})
			return err
		},
		"CreateReviewSubmission": func(ctx context.Context, c *Client) error {
			_, err := c.CreateReviewSubmission(ctx, "app-1", PlatformIOS)
			return err
		},
		"UpdateReviewSubmission": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateReviewSubmission(ctx, "submission-1", ReviewSubmissionUpdateAttributes{})
			return err
		},
		"CreateReviewSubmissionItem": func(ctx context.Context, c *Client) error {
			_, err := c.CreateReviewSubmissionItem(ctx, "submission-1", ReviewSubmissionItemTypeAppStoreVersion, "version-1")
			return err
		},
		"UpdateReviewSubmissionItem": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateReviewSubmissionItem(ctx, "item-1", ReviewSubmissionItemUpdateAttributes{})
			return err
		},
		"UpdateAppScreenshot": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateAppScreenshot(ctx, "screenshot-1", true, "checksum")
			return err
		},
		"UpdateBuild": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateBuild(ctx, "build-1", BuildUpdateAttributes{})
			return err
		},
		"UpdateBuildUploadFile": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateBuildUploadFile(ctx, "file-1", BuildUploadFileUpdateRequest{})
			return err
		},
		"CreateBuildBetaNotification": func(ctx context.Context, c *Client) error {
			_, err := c.CreateBuildBetaNotification(ctx, "build-1")
			return err
		},
		"UpdateTerritoryAvailability": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateTerritoryAvailability(ctx, "availability-1", TerritoryAvailabilityUpdateAttributes{Available: &available})
			return err
		},
		"CreateCiWorkflow": func(ctx context.Context, c *Client) error {
			_, err := c.CreateCiWorkflow(ctx, payload)
			return err
		},
		"UpdateCiWorkflow": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateCiWorkflow(ctx, "workflow-1", payload)
			return err
		},
		"CreateGameCenterMatchmakingRuleSetTest": func(ctx context.Context, c *Client) error {
			_, err := c.CreateGameCenterMatchmakingRuleSetTest(ctx, payload)
			return err
		},
		"UpdateGameCenterScoreModeration": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateGameCenterScoreModeration(ctx, "score-1", true)
			return err
		},
		"UpdateGameCenterDetailPlayer": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateGameCenterDetailPlayer(ctx, "player-1", true, nil)
			return err
		},
		"UpdateBetaAppReviewDetail": func(ctx context.Context, c *Client) error {
			_, err := c.UpdateBetaAppReviewDetail(ctx, "detail-1", BetaAppReviewDetailUpdateAttributes{})
			return err
		},
		"CreateCiBuildRun": func(ctx context.Context, c *Client) error {
			_, err := c.CreateCiBuildRun(ctx, CiBuildRunCreateRequest{})
			return err
		},
		"CreateSubscriptionPriceTierEqualization": func(ctx context.Context, c *Client) error {
			_, err := c.CreateSubscriptionPriceTierEqualization(ctx, "sub-1", "pp-1", nil, SubscriptionPriceTierEqualizationQuery{})
			return err
		},
	}
	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			client := newTestClient(t, nil, &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader("not json")),
			})
			err := call(context.Background(), client)
			if !IsUnreadableSuccessResponse(err) {
				t.Fatalf("error = %v, want an unreadable success response", err)
			}
		})
	}
}
