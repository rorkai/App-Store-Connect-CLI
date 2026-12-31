package asc

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestCiPagesKeepResourceLinks(t *testing.T) {
	for _, tc := range []struct {
		page  string
		fetch func(*Client) (any, error)
	}{
		{`{
		"data":[{"type":"ciMacOsVersions","id":"item-1","attributes":{"version":"1"},
		"relationships":{"xcodeVersions":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/ciMacOsVersions/item-1/xcodeVersions"}}},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciMacOsVersions/item-1"}},
		{"type":"ciMacOsVersions","id":"item-2","attributes":{"version":"2"},
		"relationships":{"xcodeVersions":{"data":[]}},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciMacOsVersions/item-2"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciMacOsVersions"},
		"meta":{"paging":{"total":2,"limit":50}}
	}`, func(c *Client) (any, error) { return c.GetCiMacOsVersions(t.Context()) }},
		{`{
		"data":[{"type":"ciXcodeVersions","id":"item-1","attributes":{"version":"1"},
		"relationships":{"macOsVersions":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/ciXcodeVersions/item-1/macOsVersions"}}},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciXcodeVersions/item-1"}},
		{"type":"ciXcodeVersions","id":"item-2","attributes":{"version":"2"},
		"relationships":{"macOsVersions":{"data":[]}},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciXcodeVersions/item-2"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciXcodeVersions"},
		"meta":{"paging":{"total":2,"limit":50}}
	}`, func(c *Client) (any, error) { return c.GetCiXcodeVersions(t.Context()) }},
		{`{
		"data":[{"type":"ciProducts","id":"item-1","attributes":{"name":"App"},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciProducts/item-1"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciProducts"},
		"meta":{"paging":{"total":1,"limit":50}}
	}`, func(c *Client) (any, error) { return c.GetCiProducts(t.Context()) }},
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
