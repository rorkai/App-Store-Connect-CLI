package shared

import (
	"context"
	"net/http"
	"testing"
)

func TestFindUniqueBundleIDCountsResourceRepeatedAcrossPagesOnce(t *testing.T) {
	item := `{"type":"bundleIds","id":"bundle-1","attributes":{"identifier":"com.example.app","platform":"IOS"}}`
	client := newAppResolutionTestClient(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("cursor") == "2" {
			return appResolutionJSONResponse(`{"data":[` + item + `],"links":{}}`)
		}
		return appResolutionJSONResponse(`{"data":[` + item + `],"links":{"next":"https://api.appstoreconnect.apple.com/v1/bundleIds?cursor=2"}}`)
	})

	resp, err := FindUniqueBundleID(context.Background(), client, "com.example.app", "--bundle")
	if err != nil {
		t.Fatalf("FindUniqueBundleID: %v", err)
	}
	if resp.Data.ID != "bundle-1" {
		t.Fatalf("ID = %q, want bundle-1", resp.Data.ID)
	}
}
