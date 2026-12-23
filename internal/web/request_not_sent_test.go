package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDeadlineWhileWaitingForATurnIsNotAnUncertainWrite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the write must not reach the server")
	}))
	defer server.Close()
	client := testWebClient(server)
	client.minRequestInterval = time.Hour
	client.nextAllowedAt = time.Now().Add(time.Hour)
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()

	_, err := client.CreateReviewIAPSubmissionItem(ctx, "submission-1", "version-1")
	if err == nil || strings.Contains(err.Error(), "may have been created") {
		t.Errorf("review item error = %v, want a plain failure", err)
	}
	if isAmbiguousDeveloperPortalWriteFailure(err) {
		t.Errorf("Developer Portal write is reported as uncertain: %v", err)
	}
	if isAmbiguousAppDistributionWriteFailure(err) {
		t.Errorf("app distribution write is reported as uncertain: %v", err)
	}
	if taxErr := transactionTaxOperationError("report generation", err); strings.Contains(taxErr.Error(), "outcome is unknown") || !errors.Is(taxErr, context.DeadlineExceeded) {
		t.Errorf("transaction tax error = %v, want a plain failure that keeps the deadline", taxErr)
	}
}
