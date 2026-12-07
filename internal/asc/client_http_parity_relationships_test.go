package asc

import (
	"context"
	"net/http"
	"testing"
)

func runSimpleGetTest(t *testing.T, expectedPath string, call func(*Client) error) {
	t.Helper()

	response := jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != expectedPath {
			t.Fatalf("expected path %s, got %s", expectedPath, req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	if err := call(client); err != nil {
		t.Fatalf("request error: %v", err)
	}
}

func TestParityRelatedGETs(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name string
		path string
		call func(*Client) error
	}{
		{
			name: "GetBuildBetaAppReviewSubmission",
			path: "/v1/builds/build-1/betaAppReviewSubmission",
			call: func(client *Client) error {
				_, err := client.GetBuildBetaAppReviewSubmission(ctx, "build-1")
				return err
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runSimpleGetTest(t, test.path, test.call)
		})
	}
}
