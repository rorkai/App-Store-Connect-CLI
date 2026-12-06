package asc

import (
	"context"
	"net/http"
	"testing"
)

func TestBuildBundlesGetEndpoints(t *testing.T) {
	ctx := context.Background()
	runEndpointRequestCases(t, http.MethodGet, http.StatusOK, []endpointRequestCase{
		{
			name: "TestGetBuildBundleAppClipDomainCacheStatus",
			path: "/v1/buildBundles/bundle-1/appClipDomainCacheStatus",
			body: `{"data":{"type":"appClipDomainStatuses","id":"status-1","attributes":{"domains":[]}}}`,
			call: func(c *Client) error { return discardResult(c.GetBuildBundleAppClipDomainCacheStatus(ctx, "bundle-1")) },
		},
		{
			name: "TestGetBuildBundleAppClipDomainDebugStatus",
			path: "/v1/buildBundles/bundle-1/appClipDomainDebugStatus",
			body: `{"data":{"type":"appClipDomainStatuses","id":"status-2","attributes":{"domains":[]}}}`,
			call: func(c *Client) error { return discardResult(c.GetBuildBundleAppClipDomainDebugStatus(ctx, "bundle-1")) },
		},
	})
}
