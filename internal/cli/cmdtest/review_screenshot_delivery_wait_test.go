package cmdtest

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
)

// Once a review screenshot is committed, one failed status check must not fail
// the command: App Store Connect still finishes processing the file.
func TestReviewScreenshotCreateKeepsWaitingAfterFailedStatusCheck(t *testing.T) {
	tests := []struct {
		name         string
		resourceType string
		args         []string
	}{
		{"in-app purchase", "inAppPurchaseAppStoreReviewScreenshots", []string{"iap", "review-screenshots", "create", "--iap-id", "9000000001"}},
		{"subscription", "subscriptionAppStoreReviewScreenshots", []string{"subscriptions", "review", "screenshots", "create", "--subscription-id", "8000000001"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_MAX_RETRIES", "0")
			imagePath := filepath.Join(t.TempDir(), "review.png")
			writeReviewScreenshotPNG(t, imagePath)
			size := len(reviewScreenshotPNG(t))
			checksum := reviewScreenshotFileMD5(t, imagePath)

			statusChecks := 0
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				screenshotPath := "/v1/" + test.resourceType + "/shot-1"
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/appStoreReviewScreenshot":
					return jsonResponse(http.StatusOK, `{"data":null}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/"+test.resourceType:
					return jsonResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":%q,"id":"shot-1","attributes":{"fileName":"review.png","fileSize":%d,"uploadOperations":[{"method":"PUT","url":"https://upload.example.com/upload/shot-1","length":%d,"offset":0}]}}}`, test.resourceType, size, size))
				case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodPatch && req.URL.Path == screenshotPath:
					return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":%q,"id":"shot-1","attributes":{"fileName":"review.png"}}}`, test.resourceType))
				case req.Method == http.MethodGet && req.URL.Path == screenshotPath:
					statusChecks++
					if statusChecks == 1 {
						return jsonResponse(http.StatusServiceUnavailable, `{"errors":[{"status":"503","code":"SERVICE_UNAVAILABLE"}]}`)
					}
					return jsonResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":%q,"id":"shot-1","attributes":{"fileName":"review.png","sourceFileChecksum":%q,"assetDeliveryState":{"state":"COMPLETE"}}}}`, test.resourceType, checksum))
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
					return jsonResponse(http.StatusNotFound, `{}`)
				}
			})
			installDefaultTransport(t, transport)

			var stdout, stderr string
			var err error
			args := append(test.args, "--file", imagePath, "--output", "json")
			client := stubClient(t, transport)
			synctest.Test(t, func(t *testing.T) { stdout, stderr, err = runRootWithDeps(t, client, args...) })
			if err != nil {
				t.Fatalf("run error: %v (stderr=%q)", err, stderr)
			}
			if !strings.Contains(stdout, `"state":"COMPLETE"`) {
				t.Fatalf("stdout = %q, want the delivered screenshot", stdout)
			}
		})
	}
}
