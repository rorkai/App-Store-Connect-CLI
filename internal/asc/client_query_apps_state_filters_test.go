package asc

import (
	"context"
	"net/http"
	"testing"
)

func TestGetApps_OmitsStateFiltersWhenUnset(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[]}`)
	client := newTestClient(t, func(req *http.Request) {
		values := req.URL.Query()
		if _, ok := values["filter[appStoreVersions.appVersionState]"]; ok {
			t.Fatalf("expected no appVersionState filter, got %v", values)
		}
		if _, ok := values["filter[reviewSubmissions.state]"]; ok {
			t.Fatalf("expected no reviewSubmissions state filter, got %v", values)
		}
	}, response)

	if _, err := client.GetApps(
		context.Background(),
		WithAppsVersionStates(nil),
		WithAppsReviewSubmissionStates([]string{"   "}),
	); err != nil {
		t.Fatalf("GetApps() error: %v", err)
	}
}
