package submit

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestReviewSubscriptionVersionsRefuseANextPageOfAnotherParent(t *testing.T) {
	for collection, read := range map[string]func(*testing.T, http.RoundTripper) error{
		"subscriptions": func(t *testing.T, transport http.RoundTripper) error {
			_, _, err := ResolveReviewSubscriptionVersion(t.Context(), newSubmitTestClient(t, transport), "a")
			return err
		},
		"subscriptionGroups": func(t *testing.T, transport http.RoundTripper) error {
			_, err := LoadReviewSubscriptionGroupVersions(t.Context(), newSubmitTestClient(t, transport), []ReviewSubscriptionRecord{{GroupID: "a"}})
			return err
		},
	} {
		t.Run(collection, func(t *testing.T) {
			err := read(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/v1/"+collection+"/a/versions" {
					return submitJSONResponse(http.StatusOK, `{"data":[{"id":"of-b","attributes":{"state":"READY_FOR_REVIEW"}}]}`)
				}
				return submitJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"id":"of-a","attributes":{"state":"APPROVED"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/%s/b/versions?cursor=2"}}`, collection))
			}))
			if err == nil || !strings.Contains(err.Error(), "/b/versions") {
				t.Fatalf("error = %v, want the page of the other parent refused", err)
			}
		})
	}
}
