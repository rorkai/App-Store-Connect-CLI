package asc

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestCiActionResourcePages(t *testing.T) {
	for _, tc := range []struct {
		page  string
		fetch func(*Client) (any, error)
	}{
		{`{
		"data":[{"type":"ciBuildActions","id":"item-1","attributes":{"issueCounts":null},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciBuildActions/item-1"}},
		{"type":"ciBuildActions","id":"item-2","attributes":{"issueCounts":{"errors":0}},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciBuildActions/item-2"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciBuildRuns/run/actions"},
		"meta":{"paging":{"total":2,"limit":50}}
	}`, func(c *Client) (any, error) { return c.GetCiBuildActions(t.Context(), "run") }},
		{`{
		"data":[{"type":"ciIssues","id":"item-1","attributes":{"fileSource":null,"issueType":"WARNING"},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciIssues/item-1"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciBuildActions/action/issues"},
		"meta":{"paging":{"total":1,"limit":50}}
	}`, func(c *Client) (any, error) { return c.GetCiBuildActionIssues(t.Context(), "action") }},
		{`{
		"data":[{"type":"ciArtifacts","id":"item-1","attributes":{"fileType":"LOG_BUNDLE","fileSize":0},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciArtifacts/item-1"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciBuildActions/action/artifacts"},
		"meta":{"paging":{"total":1,"limit":50}}
	}`, func(c *Client) (any, error) { return c.GetCiBuildActionArtifacts(t.Context(), "action") }},
		{`{
		"data":[{"type":"ciTestResults","id":"item-1","attributes":{"message":null,"destinationTestResults":[{"duration":0,"status":"SKIPPED"}]},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciTestResults/item-1"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciBuildActions/action/testResults"},
		"meta":{"paging":{"total":1,"limit":50}}
	}`, func(c *Client) (any, error) { return c.GetCiBuildActionTestResults(t.Context(), "action") }},
	} {
		page := tc.page
		got, err := tc.fetch(newTestClient(t, nil, jsonResponse(http.StatusOK, page)))
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(got)
		if err != nil || !jsonEqual(encoded, []byte(page)) {
			t.Fatalf("page changed: %s, err: %v", encoded, err)
		}
	}
}
