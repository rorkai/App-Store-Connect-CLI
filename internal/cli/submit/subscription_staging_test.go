package submit

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestReviewSubscriptionVersionsRefuseANextPageOfAnotherParent(t *testing.T) {
	types := map[string]string{"subscriptions": "subscriptionVersions", "subscriptionGroups": "subscriptionGroupVersions"}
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
			const base = "https://api.appstoreconnect.apple.com"
			ownPath, otherPath := "/v1/"+collection+"/a/versions", "/v1/"+collection+"/b/versions?cursor=2"
			err := read(t, submitRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != ownPath {
					return submitJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":%q,"id":"of-b","attributes":{"state":"READY_FOR_REVIEW"}}],"links":{"self":%q}}`, types[collection], base+otherPath))
				}
				return submitJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":%q,"id":"of-a","attributes":{"state":"APPROVED"}}],"links":{"self":%q,"next":%q}}`, types[collection], base+ownPath, base+otherPath))
			}))
			if err == nil || !strings.Contains(err.Error(), "/b/versions") {
				t.Fatalf("error = %v, want the page of the other parent refused", err)
			}
		})
	}
}
