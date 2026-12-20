package web

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWebPathSegmentsAreEscaped(t *testing.T) {
	var seen []string
	client := &Client{
		httpClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.Method+" "+r.URL.EscapedPath())
			var body string
			switch {
			case r.Method == http.MethodGet && strings.Contains(r.URL.EscapedPath(), "/bundleIds/"):
				body = `{"data":{"id":"id/1","type":"bundleIds","relationships":{"bundleIdCapabilities":{"data":[]}}}}`
			case r.Method == http.MethodPatch && strings.Contains(r.URL.EscapedPath(), "/bundleIds/"):
				body = `{}`
			case strings.Contains(r.URL.EscapedPath(), "/app-info/") && strings.HasSuffix(r.URL.EscapedPath(), "/in-app-events"):
				body = `{"results":[]}`
			case strings.Contains(r.URL.EscapedPath(), "/app-info/"):
				body = `{"results":[{"adamId":"123"}]}`
			case strings.Contains(r.URL.EscapedPath(), "/actors/"):
				body = `{"data":{"id":"actor/1","type":"actors","attributes":{"roles":["ADMIN"]}}}`
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL.String())
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    r,
			}, nil
		})},
	}

	if _, err := client.SyncAppClipBundleIDCapability(context.Background(), AppClipBundleIDCapabilitySyncRequest{
		BundleID:       "id/1?x=2",
		ParentBundleID: "parent-1",
		Capability:     "APP_GROUPS",
		Enabled:        true,
	}); err != nil {
		t.Fatalf("SyncAppClipBundleIDCapability() error = %v", err)
	}
	if _, err := client.GetAnalyticsAppInfo(context.Background(), "app/1?y=2"); err != nil {
		t.Fatalf("GetAnalyticsAppInfo() error = %v", err)
	}
	if _, err := client.GetAnalyticsInAppEvents(context.Background(), "app/1?y=2"); err != nil {
		t.Fatalf("GetAnalyticsInAppEvents() error = %v", err)
	}
	if _, err := client.getActor(context.Background(), "actor/1?z=2"); err != nil {
		t.Fatalf("getActor() error = %v", err)
	}

	want := []string{
		"GET /iris/v1/bundleIds/id%2F1%3Fx=2",
		"PATCH /iris/v1/bundleIds/id%2F1%3Fx=2",
		"GET /analytics/api/v1/app-info/app%2F1%3Fy=2",
		"GET /analytics/api/v1/app-info/app%2F1%3Fy=2/in-app-events",
		"GET /olympus/v1/actors/actor%2F1%3Fz=2",
	}
	if len(seen) != len(want) {
		t.Fatalf("requests = %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("request[%d] = %q, want %q", i, seen[i], want[i])
		}
	}
}
