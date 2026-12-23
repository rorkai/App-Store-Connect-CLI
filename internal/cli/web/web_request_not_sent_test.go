package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebWriteThatWasNeverSentIsNotAnUncertainOutcome(t *testing.T) {
	client := webcore.NewClient(&webcore.AuthSession{Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return nil, req.Context().Err()
	})}})
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()
	err := client.UpdateCIWorkflow(ctx, "team", "product", "workflow", json.RawMessage(`{}`))
	if err == nil {
		t.Fatal("expected the expired deadline to stop the write")
	}

	canceled, stop := context.WithCancel(context.Background())
	stop()
	cancelErr := client.UpdateCIWorkflow(canceled, "team", "product", "workflow", json.RawMessage(`{}`))

	for name, uncertain := range map[string]bool{
		"create":            webAppCreateOutcomeUnknown(err),
		"canceled create":   webAppCreateOutcomeUnknown(cancelErr),
		"change":            webChangeOutcomeUnknown(&webcore.ChangeRequestError{Err: err}),
		"custom app user":   webcore.IsCustomAppUserWriteUncertain(err),
		"next build number": isAmbiguousNextBuildNumberWriteFailure(err),
		"version alias":     isAmbiguousCIWriteFailure(err),
		"api key revoke":    isUnknownWebAPIKeyRevokeError(err),
		"sandbox delete":    strings.Contains(sandboxDeleteMutationError(err).Error(), "outcome unknown"),
		"review draft":      strings.Contains(webReviewMutationError(err, "web review drafts create").Error(), "may already have been applied"),
		"review reply":      strings.Contains(webReviewReplySendError("thread-1", "draft-1", err).Error(), "outcome is unknown"),
	} {
		if uncertain {
			t.Errorf("%s: a write that was never sent is reported as uncertain: %v", name, err)
		}
	}
}
