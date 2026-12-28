package cmdtest

import (
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// App Store Connect answers these reads with 200 and "data": null when the
// purchase exists and the related resource does not.
func TestPurchaseViewWithoutRelatedResourceDoesNotPrintAnEmptyOne(t *testing.T) {
	for _, test := range []struct {
		name, path, wantStderr string
		args                   []string
	}{
		{
			name:       "review screenshot",
			path:       "/v2/inAppPurchases/9000000001/appStoreReviewScreenshot",
			args:       []string{"iap", "review-screenshots", "view", "--iap-id", "9000000001"},
			wantStderr: "asc iap review-screenshots create --iap-id 9000000001",
		},
		{
			name:       "hosted content",
			path:       "/v2/inAppPurchases/9000000001/content",
			args:       []string{"iap", "content", "view", "--iap-id", "9000000001"},
			wantStderr: "no content hosted by Apple",
		},
		{
			name:       "promoted purchase of an in-app purchase",
			path:       "/v2/inAppPurchases/9000000001/promotedPurchase",
			args:       []string{"iap", "promoted-purchases", "view", "--iap-id", "9000000001"},
			wantStderr: "asc iap promoted-purchases create",
		},
		{
			name:       "promoted purchase of a subscription",
			path:       "/v1/subscriptions/8000000001/promotedPurchase",
			args:       []string{"subscriptions", "promoted-purchases", "view", "--subscription-id", "8000000001"},
			wantStderr: "asc subscriptions promoted-purchases create",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			installDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != test.path {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"data":null,"links":{"self":"https://api.appstoreconnect.apple.com` + test.path + `"}}`)),
				}, nil
			}))

			for output, want := range map[string]string{
				"json":  `{"data":null,"links":{"self":"https://api.appstoreconnect.apple.com` + test.path + `"}}` + "\n",
				"table": "",
			} {
				stdout, stderr, err := runRootCommand(t, append(slices.Clone(test.args), "--output", output))
				if err != nil || stdout != want {
					t.Fatalf("%s: err = %v, stdout = %q, want %q", output, err, stdout, want)
				}
				if !strings.Contains(stderr, test.wantStderr) {
					t.Fatalf("%s: stderr = %q, want %q", output, stderr, test.wantStderr)
				}
			}
		})
	}
}
