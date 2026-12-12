package asc

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestGetScmGitReferencesPreservesPage(t *testing.T) {
	const page = `{
		"data":[{"type":"scmGitReferences","id":"item-1","attributes":{"isDeleted":false},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/scmGitReferences/item-1"}},
		{"type":"scmGitReferences","id":"item-2","attributes":{"name":"main"},
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/scmGitReferences/item-2"}}],
		"links":{"self":"https://api.appstoreconnect.apple.com/v1/scmRepositories/repo/gitReferences"},
		"meta":{"paging":{"total":2,"limit":50}}
	}`
	client := newTestClient(t, nil, jsonResponse(http.StatusOK, page))
	got, err := client.GetScmGitReferences(t.Context(), "repo")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(got)
	if err != nil || !jsonEqual(encoded, []byte(page)) {
		t.Fatalf("page changed: %s, err: %v", encoded, err)
	}
}
