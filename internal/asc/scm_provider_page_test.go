package asc

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestGetScmProvidersPreservesPage(t *testing.T) {
	const page = `{
		"data":[{"type":"scmProviders","id":"item-1","attributes":{"scmProviderType":{"kind":"GITHUB_CLOUD","isOnPremise":false},"url":null},
		"relationships":{"repositories":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/scmProviders/item-1/repositories"}}},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/scmProviders/item-1"}},
		{"type":"scmProviders","id":"item-2","attributes":{"scmProviderType":{"kind":"GITHUB_ENTERPRISE"}},
		"relationships":{"repositories":{"links":{"related":"https://api.appstoreconnect.apple.com/v1/scmProviders/item-2/repositories"}}},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/scmProviders/item-2"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/scmProviders"},
		"meta":{"paging":{"total":2,"limit":50}}
	}`
	client := newTestClient(t, nil, jsonResponse(http.StatusOK, page))
	got, err := client.GetScmProviders(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(got)
	if err != nil || !jsonEqual(encoded, []byte(page)) {
		t.Fatalf("page changed: %s, err: %v", encoded, err)
	}
}
