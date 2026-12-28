package cmdtest

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// App Store Connect answers these reads with 200 and "data": null when the
// purchase exists and the related resource does not.
func TestPurchaseViewWithoutRelatedResourceDoesNotPrintAnEmptyOne(t *testing.T) {
	for _, test := range []struct {
		name, path, wantHint string
		args                 []string
	}{
		{
			name:     "review screenshot",
			path:     "/v2/inAppPurchases/9000000001/appStoreReviewScreenshot",
			args:     []string{"iap", "review-screenshots", "view", "--iap-id", "9000000001"},
			wantHint: "asc iap review-screenshots create --iap-id IAP_ID",
		},
		{
			name:     "hosted content",
			path:     "/v2/inAppPurchases/9000000001/content",
			args:     []string{"iap", "content", "view", "--iap-id", "9000000001"},
			wantHint: "no content hosted by Apple",
		},
		{
			name:     "promoted purchase of an in-app purchase",
			path:     "/v2/inAppPurchases/9000000001/promotedPurchase",
			args:     []string{"iap", "promoted-purchases", "view", "--iap-id", "9000000001"},
			wantHint: "asc iap promoted-purchases create",
		},
		{
			name:     "promoted purchase of a subscription",
			path:     "/v1/subscriptions/8000000001/promotedPurchase",
			args:     []string{"subscriptions", "promoted-purchases", "view", "--subscription-id", "8000000001"},
			wantHint: "asc subscriptions promoted-purchases create",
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

			stdout, _, err := runRootCommand(t, append(test.args, "--output", "json"))
			if err == nil || stdout != "" {
				t.Fatalf("err = %v, stdout = %q, want an error and no output", err, stdout)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, test.wantHint) {
				t.Fatalf("hint = %q, want %q", hint, test.wantHint)
			}
		})
	}
}
