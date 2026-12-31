package testflight

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLookupBuildGroupMembershipKeepsWhatItReadWhenTimeRunsOut(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bodies := map[string]string{
		"/v1/builds/b1/relationships/app": `{"data":{"type":"apps","id":"a1"}}`,
		"filter[app]":                     `{"data":[{"type":"betaGroups","id":"all","attributes":{"name":"Staff","isInternalGroup":true,"hasAccessToAllBuilds":true}}]}`,
		"filter[builds]":                  `{"data":[{"type":"betaGroups","id":"added","attributes":{"name":"QA"}}]}`,
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Path
		if key == "/v1/betaGroups/all/relationships/builds" {
			cancel()
			return
		}
		for _, filter := range []string{"filter[app]", "filter[builds]"} {
			if r.URL.Query().Has(filter) {
				key = filter
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, bodies[key])
	}))
	defer server.Close()

	result, _, err := lookupBuildGroupMembership(ctx, newBetaTesterCSVConflictClient(t, server), "b1", "", nil)
	if err == nil || result == nil || result.Complete || len(result.Groups) != 1 || result.Groups[0].ID != "added" || len(result.Failures) != 1 || result.Failures[0].GroupID != "all" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}
