package cmdtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// These answers from App Store Connect do not say how to go on, so the
// command has to. App Store Connect sends the delete refusals with status 409,
// which its specification does not list.
func TestPurchaseCommandsNameTheNextStep(t *testing.T) {
	refusal := func(detail string) string {
		return `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"The request cannot be fulfilled","detail":"` + detail + `"}]}`
	}
	for _, tc := range []struct {
		name, request, body string
		status              int
		args                []string
		want                string
	}{
		{
			name: "refused subscription delete", request: "DELETE /v1/subscriptions/123", status: http.StatusConflict, body: refusal("You cannot delete the subscription."),
			args: []string{"subscriptions", "delete", "--id", "123", "--confirm"}, want: "Hint: Look at its state and versions with asc subscriptions view --id SUB_ID",
		},
		{
			name: "refused in-app purchase delete", request: "DELETE /v2/inAppPurchases/123", status: http.StatusConflict, body: refusal("You cannot delete the in-app purchase."),
			args: []string{"iap", "delete", "--id", "123", "--confirm"}, want: "Hint: Look at its state and versions with asc iap view --id IAP_ID",
		},
		{
			name: "grace period without the sandbox", request: "PATCH /v1/subscriptionGracePeriods/123", status: http.StatusConflict, body: refusal("Subscription grace period cannot be enabled in prod and disabled in sandbox"),
			args: []string{"subscriptions", "grace-periods", "update", "--id", "123", "--opt-in", "true"}, want: "Hint: Add --sandbox-opt-in true",
		},
		{
			name: "sandbox off while production is on", request: "PATCH /v1/subscriptionGracePeriods/123", status: http.StatusConflict, body: refusal("Subscription grace period cannot be enabled in prod and disabled in sandbox"),
			args: []string{"subscriptions", "grace-periods", "update", "--id", "123", "--sandbox-opt-in", "false"}, want: "pass --opt-in false with --sandbox-opt-in false",
		},
		{
			name: "new subscription without metadata", request: "POST /v1/subscriptions", status: http.StatusCreated, body: `{"data":{"type":"subscriptions","id":"123","attributes":{"name":"Pro","productId":"com.example.pro","state":"MISSING_METADATA"}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptions/123"}}`,
			args: []string{"subscriptions", "create", "--group-id", "1", "--reference-name", "Pro", "--product-id", "com.example.pro"}, want: "asc validate subscriptions --app APP_ID",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if got := req.Method + " " + req.URL.Path; got != tc.request {
					return nil, fmt.Errorf("unexpected request %s", got)
				}
				return jsonHTTPResponse(tc.status, tc.body), nil
			}))
			_, stderr, code := runWithDeps(t, client, tc.args...)
			if (code == 0) != (tc.status < 300) || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit=%d stderr=%q, want %q", code, stderr, tc.want)
			}
		})
	}
}
