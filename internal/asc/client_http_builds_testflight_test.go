package asc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestGetBuilds_WithVersionFilter(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-42","attributes":{"version":"42","uploadedDate":"2026-01-20T00:00:00Z"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		// Version filtering requires /v1/builds endpoint.
		if req.URL.Path != "/v1/builds" {
			t.Fatalf("expected path /v1/builds, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[app]") != "123" {
			t.Fatalf("expected filter[app]=123, got %q", values.Get("filter[app]"))
		}
		if values.Get("filter[version]") != "42" {
			t.Fatalf("expected filter[version]=42, got %q", values.Get("filter[version]"))
		}
		if values.Get("limit") != "1" {
			t.Fatalf("expected limit=1, got %q", values.Get("limit"))
		}
		assertAuthorized(t, req)
	}, response)

	builds, err := client.GetBuilds(context.Background(), "123", WithBuildsVersion("42"), Limit[BuildsOption](1))
	if err != nil {
		t.Fatalf("GetBuilds() error: %v", err)
	}
	if len(builds.Data) != 1 {
		t.Fatalf("expected 1 build, got %d", len(builds.Data))
	}
	if builds.Data[0].ID != "build-42" {
		t.Fatalf("expected build ID build-42, got %s", builds.Data[0].ID)
	}
}

func TestGetBuilds_WithProcessingStateFilter(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-processing","attributes":{"version":"42","processingState":"PROCESSING","uploadedDate":"2026-01-20T00:00:00Z"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		// Processing-state filtering requires /v1/builds endpoint.
		if req.URL.Path != "/v1/builds" {
			t.Fatalf("expected path /v1/builds, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[app]") != "123" {
			t.Fatalf("expected filter[app]=123, got %q", values.Get("filter[app]"))
		}
		if values.Get("filter[processingState]") != "PROCESSING,FAILED" {
			t.Fatalf("expected filter[processingState]=PROCESSING,FAILED, got %q", values.Get("filter[processingState]"))
		}
		assertAuthorized(t, req)
	}, response)

	builds, err := client.GetBuilds(context.Background(), "123", WithBuildsProcessingStates([]string{"processing", "FAILED"}))
	if err != nil {
		t.Fatalf("GetBuilds() error: %v", err)
	}
	if len(builds.Data) != 1 {
		t.Fatalf("expected 1 build, got %d", len(builds.Data))
	}
	if builds.Data[0].ID != "build-processing" {
		t.Fatalf("expected build ID build-processing, got %s", builds.Data[0].ID)
	}
}

func TestGetBuilds_WithBetaReviewStateFilter(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-review","attributes":{"version":"42"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds" {
			t.Fatalf("expected path /v1/builds, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[app]") != "123" {
			t.Fatalf("expected filter[app]=123, got %q", values.Get("filter[app]"))
		}
		if got := values.Get("filter[betaAppReviewSubmission.betaReviewState]"); got != "WAITING_FOR_REVIEW,IN_REVIEW" {
			t.Fatalf("expected active beta review states, got %q", got)
		}
		assertAuthorized(t, req)
	}, response)

	builds, err := client.GetBuilds(context.Background(), "123", WithBuildsBetaReviewStates([]string{"waiting_for_review", "IN_REVIEW"}))
	if err != nil {
		t.Fatalf("GetBuilds() error: %v", err)
	}
	if len(builds.Data) != 1 || builds.Data[0].ID != "build-review" {
		t.Fatalf("expected active review build, got %+v", builds.Data)
	}
}

func TestGetBuilds_WithPreReleaseVersion(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-1","attributes":{"version":"1.0","uploadedDate":"2026-01-20T00:00:00Z"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		// When filtering by preReleaseVersion, we use /v1/builds endpoint
		if req.URL.Path != "/v1/builds" {
			t.Fatalf("expected path /v1/builds, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[app]") != "123" {
			t.Fatalf("expected filter[app]=123, got %q", values.Get("filter[app]"))
		}
		if values.Get("filter[preReleaseVersion]") != "prv-456" {
			t.Fatalf("expected filter[preReleaseVersion]=prv-456, got %q", values.Get("filter[preReleaseVersion]"))
		}
		if values.Get("sort") != "-uploadedDate" {
			t.Fatalf("expected sort=-uploadedDate, got %q", values.Get("sort"))
		}
		if values.Get("limit") != "1" {
			t.Fatalf("expected limit=1, got %q", values.Get("limit"))
		}
		assertAuthorized(t, req)
	}, response)

	builds, err := client.GetBuilds(
		context.Background(), "123",
		Limit[BuildsOption](1),
		WithBuildsSort("-uploadedDate"),
		WithBuildsPreReleaseVersion("prv-456"),
	)
	if err != nil {
		t.Fatalf("GetBuilds() error: %v", err)
	}
	if len(builds.Data) != 1 {
		t.Fatalf("expected 1 build, got %d", len(builds.Data))
	}
	if builds.Data[0].ID != "build-1" {
		t.Fatalf("expected build ID build-1, got %s", builds.Data[0].ID)
	}
}

func TestGetBuilds_WithMultiplePreReleaseVersions(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-2","attributes":{"version":"2.0","uploadedDate":"2026-01-21T00:00:00Z"}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds" {
			t.Fatalf("expected path /v1/builds, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[app]") != "123" {
			t.Fatalf("expected filter[app]=123, got %q", values.Get("filter[app]"))
		}
		if values.Get("filter[preReleaseVersion]") != "prv-1,prv-2" {
			t.Fatalf("expected filter[preReleaseVersion]=prv-1,prv-2, got %q", values.Get("filter[preReleaseVersion]"))
		}
		assertAuthorized(t, req)
	}, response)

	builds, err := client.GetBuilds(context.Background(), "123", WithBuildsPreReleaseVersions([]string{"prv-1", "prv-2"}))
	if err != nil {
		t.Fatalf("GetBuilds() error: %v", err)
	}
	if len(builds.Data) != 1 {
		t.Fatalf("expected 1 build, got %d", len(builds.Data))
	}
	if builds.Data[0].ID != "build-2" {
		t.Fatalf("expected build ID build-2, got %s", builds.Data[0].ID)
	}
}

func TestGetBuilds_WithPreReleasePlatforms(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-ios"}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds" {
			t.Fatalf("expected path /v1/builds, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[app]") != "123" {
			t.Fatalf("expected filter[app]=123, got %q", values.Get("filter[app]"))
		}
		if values.Get("filter[preReleaseVersion.platform]") != "IOS,MAC_OS" {
			t.Fatalf(
				"expected filter[preReleaseVersion.platform]=IOS,MAC_OS, got %q",
				values.Get("filter[preReleaseVersion.platform]"),
			)
		}
		assertAuthorized(t, req)
	}, response)

	builds, err := client.GetBuilds(context.Background(), "123", WithBuildsPreReleaseVersionPlatforms([]string{"ios", "MAC_OS"}))
	if err != nil {
		t.Fatalf("GetBuilds() error: %v", err)
	}
	if len(builds.Data) != 1 {
		t.Fatalf("expected 1 build, got %d", len(builds.Data))
	}
	if builds.Data[0].ID != "build-ios" {
		t.Fatalf("expected build ID build-ios, got %s", builds.Data[0].ID)
	}
}

func TestGetBuilds_WithExpiredFilter(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-1","attributes":{"version":"1.0","uploadedDate":"2026-01-20T00:00:00Z","expired":false}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		// Expired filtering requires /v1/builds endpoint.
		if req.URL.Path != "/v1/builds" {
			t.Fatalf("expected path /v1/builds, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[app]") != "123" {
			t.Fatalf("expected filter[app]=123, got %q", values.Get("filter[app]"))
		}
		if values.Get("filter[expired]") != "false" {
			t.Fatalf("expected filter[expired]=false, got %q", values.Get("filter[expired]"))
		}
		assertAuthorized(t, req)
	}, response)

	builds, err := client.GetBuilds(context.Background(), "123", WithBuildsExpired(false))
	if err != nil {
		t.Fatalf("GetBuilds() error: %v", err)
	}
	if len(builds.Data) != 1 {
		t.Fatalf("expected 1 build, got %d", len(builds.Data))
	}
	if builds.Data[0].ID != "build-1" {
		t.Fatalf("expected build ID build-1, got %s", builds.Data[0].ID)
	}
}

func TestGetAppStoreVersionsDecodesDownloadable(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"downloadable":false}},{"type":"appStoreVersions","id":"version-2","attributes":{"downloadable":true}},{"type":"appStoreVersions","id":"version-3","attributes":{"downloadable":null}}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/apps/123/appStoreVersions" {
			t.Fatalf("expected path /v1/apps/123/appStoreVersions, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	versions, err := client.GetAppStoreVersions(context.Background(), "123")
	if err != nil {
		t.Fatalf("GetAppStoreVersions() error: %v", err)
	}
	if len(versions.Data) != 3 {
		t.Fatalf("expected 3 versions, got %d", len(versions.Data))
	}

	want := []struct {
		set   bool
		value bool
	}{
		{set: true, value: false},
		{set: true, value: true},
		{set: false},
	}
	for i, expected := range want {
		got := versions.Data[i].Attributes.Downloadable
		if (got != nil) != expected.set {
			t.Fatalf("version %d downloadable presence = %v, want %v", i, got != nil, expected.set)
		}
		if got != nil && *got != expected.value {
			t.Fatalf("version %d downloadable = %v, want %v", i, *got, expected.value)
		}
	}
}

func TestGetPreReleaseVersions_WithFilters(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"preReleaseVersions","id":"1","attributes":{"version":"1.0.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/preReleaseVersions/1"}}],"included":[{"type":"apps","id":"app-1"}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/preReleaseVersions"},"meta":{"paging":{"total":1,"limit":5}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/preReleaseVersions" {
			t.Fatalf("expected path /v1/preReleaseVersions, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[app]") != "123" {
			t.Fatalf("expected filter[app]=123, got %q", values.Get("filter[app]"))
		}
		if values.Get("filter[platform]") != "IOS" {
			t.Fatalf("expected filter[platform]=IOS, got %q", values.Get("filter[platform]"))
		}
		if values.Get("filter[version]") != "1.0.0" {
			t.Fatalf("expected filter[version]=1.0.0, got %q", values.Get("filter[version]"))
		}
		if values.Get("limit") != "5" {
			t.Fatalf("expected limit=5, got %q", values.Get("limit"))
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetPreReleaseVersions(
		context.Background(),
		WithPreReleaseVersionsAppID("123"),
		Limit[PreReleaseVersionsOption](5),
		WithPreReleaseVersionsPlatform("ios"),
		WithPreReleaseVersionsVersion("1.0.0"),
	)
	if err != nil {
		t.Fatalf("GetPreReleaseVersions() error: %v", err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal pre-release versions response: %v", err)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatalf("unmarshal pre-release versions envelope: %v", err)
	}
	if len(envelope["included"]) == 0 {
		t.Fatal("expected included resources to be preserved")
	}
	if total := ParsePagingTotal(envelope["meta"]); total != 1 {
		t.Fatalf("expected paging total 1, got %d", total)
	}
	if len(result.Data) != 1 || len(result.Data[0].Relationships) == 0 {
		t.Fatalf("expected resource relationships to be preserved: %#v", result.Data)
	}
	if len(result.Data[0].Links) == 0 {
		t.Fatalf("expected resource links to be preserved: %#v", result.Data[0])
	}
}

func TestGetPreReleaseVersion(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.0.0","platform":"IOS"},"relationships":{"builds":{"data":[{"type":"builds","id":"build-1"}]}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/preReleaseVersions/pr-1"}},"included":[{"type":"builds","id":"build-1"}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/preReleaseVersions/pr-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/preReleaseVersions/pr-1" {
			t.Fatalf("expected path /v1/preReleaseVersions/pr-1, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetPreReleaseVersion(context.Background(), "pr-1")
	if err != nil {
		t.Fatalf("GetPreReleaseVersion() error: %v", err)
	}
	if len(result.Data.Relationships) == 0 || len(result.Data.Links) == 0 {
		t.Fatalf("expected resource relationships and links to be preserved: %#v", result.Data)
	}
	if len(result.Included) == 0 {
		t.Fatal("expected top-level included resources to be preserved")
	}
}

func TestCreateAppStoreVersion(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"1.0.0","platform":"IOS"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreVersions" {
			t.Fatalf("expected path /v1/appStoreVersions, got %s", req.URL.Path)
		}
		var payload AppStoreVersionCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeAppStoreVersions {
			t.Fatalf("unexpected resource type: %s", payload.Data.Type)
		}
		if payload.Data.Attributes.VersionString != "1.0.0" || payload.Data.Attributes.Platform != PlatformIOS {
			t.Fatalf("unexpected attributes: %+v", payload.Data.Attributes)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.App == nil {
			t.Fatalf("expected app relationship")
		}
		if payload.Data.Relationships.App.Data.Type != ResourceTypeApps || payload.Data.Relationships.App.Data.ID != "APP_123" {
			t.Fatalf("unexpected app relationship: %+v", payload.Data.Relationships.App.Data)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.CreateAppStoreVersion(context.Background(), "APP_123", AppStoreVersionCreateAttributes{
		Platform:      PlatformIOS,
		VersionString: "1.0.0",
	})
	if err != nil {
		t.Fatalf("CreateAppStoreVersion() error: %v", err)
	}
	if result.Data.ID != "VERSION_123" {
		t.Fatalf("expected version ID VERSION_123, got %s", result.Data.ID)
	}
}

func TestAttachBuildToVersion(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, ``)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/appStoreVersions/1/relationships/build" {
			t.Fatalf("expected path /v1/appStoreVersions/1/relationships/build, got %s", req.URL.Path)
		}
		var body AppStoreVersionBuildRelationshipUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if body.Data.Type != ResourceTypeBuilds || body.Data.ID != "BUILD_123" {
			t.Fatalf("unexpected request payload: %+v", body.Data)
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.AttachBuildToVersion(context.Background(), "1", "BUILD_123"); err != nil {
		t.Fatalf("AttachBuildToVersion() error: %v", err)
	}
}

func TestAddBetaGroupsToBuild_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, ``)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/build-1/relationships/betaGroups" {
			t.Fatalf("expected path /v1/builds/build-1/relationships/betaGroups, got %s", req.URL.Path)
		}
		var payload RelationshipRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if len(payload.Data) != 2 {
			t.Fatalf("expected 2 relationships, got %d", len(payload.Data))
		}
		if payload.Data[0].Type != ResourceTypeBetaGroups || payload.Data[0].ID != "group-1" {
			t.Fatalf("unexpected relationship[0]: %+v", payload.Data[0])
		}
		if payload.Data[1].Type != ResourceTypeBetaGroups || payload.Data[1].ID != "group-2" {
			t.Fatalf("unexpected relationship[1]: %+v", payload.Data[1])
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.AddBetaGroupsToBuildWithNotify(context.Background(), "build-1", []string{"group-1", "group-2"}, false); err != nil {
		t.Fatalf("AddBetaGroupsToBuildWithNotify() error: %v", err)
	}
}

func TestAddBetaGroupsToBuildWithNotify_SendsBuildBetaNotificationWhenAutoNotifyDisabled(t *testing.T) {
	responses := []*http.Response{
		jsonResponse(http.StatusNoContent, ``),
		jsonResponse(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false}}}`),
		jsonResponse(http.StatusCreated, `{"data":{"type":"buildBetaNotifications","id":"notif-1"}}`),
	}
	requestCount := 0
	client := newTestClient(t, func(req *http.Request) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost {
				t.Fatalf("expected POST, got %s", req.Method)
			}
			if req.URL.Path != "/v1/builds/build-1/relationships/betaGroups" {
				t.Fatalf("expected path /v1/builds/build-1/relationships/betaGroups, got %s", req.URL.Path)
			}
			if req.URL.RawQuery != "" {
				t.Fatalf("expected no query string, got %q", req.URL.RawQuery)
			}
			var payload RelationshipRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("failed to decode request: %v", err)
			}
			if len(payload.Data) != 1 {
				t.Fatalf("expected 1 relationship, got %d", len(payload.Data))
			}
			if payload.Data[0].Type != ResourceTypeBetaGroups || payload.Data[0].ID != "group-1" {
				t.Fatalf("unexpected relationship: %+v", payload.Data[0])
			}
			assertAuthorized(t, req)
		case 2:
			if req.Method != http.MethodGet {
				t.Fatalf("expected GET, got %s", req.Method)
			}
			if req.URL.Path != "/v1/builds/build-1/buildBetaDetail" {
				t.Fatalf("expected path /v1/builds/build-1/buildBetaDetail, got %s", req.URL.Path)
			}
			assertAuthorized(t, req)
		case 3:
			if req.Method != http.MethodPost {
				t.Fatalf("expected POST, got %s", req.Method)
			}
			if req.URL.Path != "/v1/buildBetaNotifications" {
				t.Fatalf("expected path /v1/buildBetaNotifications, got %s", req.URL.Path)
			}
			var payload BuildBetaNotificationCreateRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("failed to decode request: %v", err)
			}
			if payload.Data.Type != ResourceTypeBuildBetaNotifications {
				t.Fatalf("expected type buildBetaNotifications, got %q", payload.Data.Type)
			}
			if payload.Data.Relationships.Build.Data.Type != ResourceTypeBuilds || payload.Data.Relationships.Build.Data.ID != "build-1" {
				t.Fatalf("unexpected build relationship: %+v", payload.Data.Relationships.Build.Data)
			}
			assertAuthorized(t, req)
		default:
			t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
		}
	}, responses...)

	action, err := client.AddBetaGroupsToBuildWithNotify(context.Background(), "build-1", []string{"group-1"}, true)
	if err != nil {
		t.Fatalf("AddBetaGroupsToBuildWithNotify() error: %v", err)
	}
	if action != BuildBetaGroupsNotificationActionManual {
		t.Fatalf("expected manual notification action, got %q", action)
	}
	if requestCount != 3 {
		t.Fatalf("expected 3 requests, got %d", requestCount)
	}
}

func TestAddBetaGroupsToBuildWithNotify_SkipsBuildBetaNotificationWhenAutoNotifyEnabled(t *testing.T) {
	responses := []*http.Response{
		jsonResponse(http.StatusNoContent, ``),
		jsonResponse(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":true}}}`),
	}
	requestCount := 0
	client := newTestClient(t, func(req *http.Request) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost {
				t.Fatalf("expected POST, got %s", req.Method)
			}
			if req.URL.Path != "/v1/builds/build-1/relationships/betaGroups" {
				t.Fatalf("expected path /v1/builds/build-1/relationships/betaGroups, got %s", req.URL.Path)
			}
			if req.URL.RawQuery != "" {
				t.Fatalf("expected no query string, got %q", req.URL.RawQuery)
			}
			var payload RelationshipRequest
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("failed to decode request: %v", err)
			}
			if len(payload.Data) != 1 {
				t.Fatalf("expected 1 relationship, got %d", len(payload.Data))
			}
			if payload.Data[0].Type != ResourceTypeBetaGroups || payload.Data[0].ID != "group-1" {
				t.Fatalf("unexpected relationship: %+v", payload.Data[0])
			}
			assertAuthorized(t, req)
		case 2:
			if req.Method != http.MethodGet {
				t.Fatalf("expected GET, got %s", req.Method)
			}
			if req.URL.Path != "/v1/builds/build-1/buildBetaDetail" {
				t.Fatalf("expected path /v1/builds/build-1/buildBetaDetail, got %s", req.URL.Path)
			}
			assertAuthorized(t, req)
		default:
			t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
		}
	}, responses...)

	action, err := client.AddBetaGroupsToBuildWithNotify(context.Background(), "build-1", []string{"group-1"}, true)
	if err != nil {
		t.Fatalf("AddBetaGroupsToBuildWithNotify() error: %v", err)
	}
	if action != BuildBetaGroupsNotificationActionAutoNotifyEnabled {
		t.Fatalf("expected auto-notify-enabled action, got %q", action)
	}
	if requestCount != 2 {
		t.Fatalf("expected 2 requests, got %d", requestCount)
	}
}

func TestAddBetaGroupsToBuildWithNotify_BuildBetaDetailFailureExplainsGroupsAlreadyAdded(t *testing.T) {
	responses := []*http.Response{
		jsonResponse(http.StatusNoContent, ``),
		jsonResponse(http.StatusConflict, `{"errors":[{"code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"Temporary outage","detail":"try again later"}]}`),
	}
	requestCount := 0
	client := newTestClient(t, func(req *http.Request) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/builds/build-1/relationships/betaGroups" {
				t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
			}
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/builds/build-1/buildBetaDetail" {
				t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
			}
		default:
			t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
		}
	}, responses...)

	_, err := client.AddBetaGroupsToBuildWithNotify(context.Background(), "build-1", []string{"group-1"}, true)
	if err == nil {
		t.Fatal("expected error")
	}
	var partialErr *BuildBetaGroupsPartialError
	if !errors.As(err, &partialErr) {
		t.Fatalf("expected BuildBetaGroupsPartialError, got %T", err)
	}
	if partialErr.BuildID != "build-1" {
		t.Fatalf("expected buildID build-1, got %q", partialErr.BuildID)
	}
	if partialErr.Step != "checking notification state" {
		t.Fatalf("expected step checking notification state, got %q", partialErr.Step)
	}
	if partialErr.Unwrap() == nil {
		t.Fatal("expected partial error to unwrap underlying error")
	}
	if !strings.Contains(err.Error(), `beta groups were added to build "build-1", but checking notification state failed`) {
		t.Fatalf("expected partial-success detail fetch error, got %v", err)
	}
	if !strings.Contains(err.Error(), "Temporary outage: try again later") {
		t.Fatalf("expected underlying API error, got %v", err)
	}
	if requestCount != 2 {
		t.Fatalf("expected 2 requests, got %d", requestCount)
	}
}

func TestAddBetaGroupsToBuildWithNotify_NotificationFailureExplainsGroupsAlreadyAdded(t *testing.T) {
	responses := []*http.Response{
		jsonResponse(http.StatusNoContent, ``),
		jsonResponse(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false}}}`),
		jsonResponse(http.StatusServiceUnavailable, `{"errors":[{"code":"INTERNAL_ERROR","title":"Service unavailable","detail":"email delivery temporarily unavailable"}]}`),
	}
	requestCount := 0
	client := newTestClient(t, func(req *http.Request) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/builds/build-1/relationships/betaGroups" {
				t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
			}
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/builds/build-1/buildBetaDetail" {
				t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
			}
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/buildBetaNotifications" {
				t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
			}
		default:
			t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
		}
	}, responses...)

	_, err := client.AddBetaGroupsToBuildWithNotify(context.Background(), "build-1", []string{"group-1"}, true)
	if err == nil {
		t.Fatal("expected error")
	}
	var partialErr *BuildBetaGroupsPartialError
	if !errors.As(err, &partialErr) {
		t.Fatalf("expected BuildBetaGroupsPartialError, got %T", err)
	}
	if partialErr.BuildID != "build-1" {
		t.Fatalf("expected buildID build-1, got %q", partialErr.BuildID)
	}
	if partialErr.Step != "notifying testers" {
		t.Fatalf("expected step notifying testers, got %q", partialErr.Step)
	}
	if partialErr.Unwrap() == nil {
		t.Fatal("expected partial error to unwrap underlying error")
	}
	if !strings.Contains(err.Error(), `beta groups were added to build "build-1", but notifying testers failed`) {
		t.Fatalf("expected partial-success notify error, got %v", err)
	}
	if !strings.Contains(err.Error(), "Service unavailable: email delivery temporarily unavailable") {
		t.Fatalf("expected underlying API error, got %v", err)
	}
	if requestCount != 3 {
		t.Fatalf("expected 3 requests, got %d", requestCount)
	}
}

func TestAddBetaGroupsToBuildWithNotify_TreatsAutoNotifyConflictAsAlreadyEnabled(t *testing.T) {
	responses := []*http.Response{
		jsonResponse(http.StatusNoContent, ``),
		jsonResponse(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false}}}`),
		jsonResponse(http.StatusConflict, `{"errors":[{"code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"There is a problem with the request entity","detail":"Auto-notify already enabled"}]}`),
	}
	requestCount := 0
	client := newTestClient(t, func(req *http.Request) {
		requestCount++
		switch requestCount {
		case 1:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/builds/build-1/relationships/betaGroups" {
				t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
			}
		case 2:
			if req.Method != http.MethodGet || req.URL.Path != "/v1/builds/build-1/buildBetaDetail" {
				t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
			}
		case 3:
			if req.Method != http.MethodPost || req.URL.Path != "/v1/buildBetaNotifications" {
				t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
			}
		default:
			t.Fatalf("unexpected request %d: %s %s", requestCount, req.Method, req.URL.String())
		}
	}, responses...)

	action, err := client.AddBetaGroupsToBuildWithNotify(context.Background(), "build-1", []string{"group-1"}, true)
	if err != nil {
		t.Fatalf("AddBetaGroupsToBuildWithNotify() error: %v", err)
	}
	if action != BuildBetaGroupsNotificationActionAutoNotifyEnabled {
		t.Fatalf("expected auto-notify-enabled action, got %q", action)
	}
	if requestCount != 3 {
		t.Fatalf("expected 3 requests, got %d", requestCount)
	}
}

func TestRemoveBetaGroupsFromBuild_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, ``)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodDelete {
			t.Fatalf("expected DELETE, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/build-1/relationships/betaGroups" {
			t.Fatalf("expected path /v1/builds/build-1/relationships/betaGroups, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		if len(body) == 0 {
			t.Fatalf("expected request body for delete")
		}
		var payload RelationshipRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if len(payload.Data) != 1 {
			t.Fatalf("expected 1 relationship, got %d", len(payload.Data))
		}
		if payload.Data[0].Type != ResourceTypeBetaGroups || payload.Data[0].ID != "group-1" {
			t.Fatalf("unexpected relationship: %+v", payload.Data[0])
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.RemoveBetaGroupsFromBuild(context.Background(), "build-1", []string{"group-1"}); err != nil {
		t.Fatalf("RemoveBetaGroupsFromBuild() error: %v", err)
	}
}

func TestGetBetaTesters_RejectsGroupAndBuildConflict(t *testing.T) {
	// API only allows one relationship filter; group + build must be rejected.
	response := jsonResponse(http.StatusOK, `{"data":[]}`)
	client := newTestClient(t, func(req *http.Request) {
		t.Fatal("request should not be made when conflicting filters are provided")
	}, response)

	_, err := client.GetBetaTesters(
		context.Background(),
		"123",
		WithBetaTestersGroupIDs([]string{"group-1"}),
		WithBetaTestersBuildID("build-1"),
	)
	if err == nil {
		t.Fatal("expected error when both group and build filters are set, got nil")
	}
	if !strings.Contains(err.Error(), "--group cannot be combined with --build-id") {
		t.Fatalf("expected conflicting filter error, got %q", err.Error())
	}
}

func TestGetBuild_ByID(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"123","attributes":{"version":"1.0","uploadedDate":"2026-01-20T00:00:00Z","expired":false,"lsMinimumSystemVersion":"13.0","computedMinMacOsVersion":"13.0","computedMinVisionOsVersion":"1.0","iconAssetToken":{"templateUrl":"https://example.com/{w}x{h}.png","width":1024,"height":1024},"buildAudienceType":"APP_STORE_ELIGIBLE"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/123" {
			t.Fatalf("expected path /v1/builds/123, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetBuild(context.Background(), "123")
	if err != nil {
		t.Fatalf("GetBuild() error: %v", err)
	}
	encoded, err := json.Marshal(result.Data.Attributes)
	if err != nil {
		t.Fatalf("marshal build attributes: %v", err)
	}
	for _, field := range []string{"lsMinimumSystemVersion", "computedMinMacOsVersion", "computedMinVisionOsVersion", "iconAssetToken", "buildAudienceType"} {
		if !strings.Contains(string(encoded), `"`+field+`"`) {
			t.Errorf("expected decoded build attributes to preserve %s: %s", field, encoded)
		}
	}
	if result.Data.Attributes.LSMinimumSystemVersion != "13.0" || result.Data.Attributes.ComputedMinMacOSVersion != "13.0" || result.Data.Attributes.ComputedMinVisionOSVersion != "1.0" {
		t.Fatalf("unexpected decoded minimum OS versions: %#v", result.Data.Attributes)
	}
	if result.Data.Attributes.IconAssetToken == nil || result.Data.Attributes.IconAssetToken.Width != 1024 {
		t.Fatalf("unexpected decoded icon asset token: %#v", result.Data.Attributes.IconAssetToken)
	}
	if result.Data.Attributes.BuildAudienceType != BuildAudienceTypeAppStoreEligible {
		t.Fatalf("unexpected build audience type: %q", result.Data.Attributes.BuildAudienceType)
	}
	if !strings.Contains(string(encoded), `"expired":false`) {
		t.Fatalf("expected explicit expired=false to survive decode and encode: %s", encoded)
	}
}

func TestBuildAttributesPreservesExpiredPresence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		input    string
		contains string
		excludes string
		known    bool
		value    bool
	}{
		{name: "explicit false", input: `{"version":"1","uploadedDate":"2026-01-20T00:00:00Z","expired":false}`, contains: `"expired":false`, known: true},
		{name: "explicit true", input: `{"version":"1","uploadedDate":"2026-01-20T00:00:00Z","expired":true}`, contains: `"expired":true`, known: true, value: true},
		{name: "absent", input: `{"version":"1","uploadedDate":"2026-01-20T00:00:00Z"}`, excludes: `"expired"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attrs BuildAttributes
			if err := json.Unmarshal([]byte(tc.input), &attrs); err != nil {
				t.Fatalf("unmarshal build attributes: %v", err)
			}
			encoded, err := json.Marshal(attrs)
			if err != nil {
				t.Fatalf("marshal build attributes: %v", err)
			}
			if tc.contains != "" && !strings.Contains(string(encoded), tc.contains) {
				t.Fatalf("expected %q in %s", tc.contains, encoded)
			}
			if tc.excludes != "" && strings.Contains(string(encoded), tc.excludes) {
				t.Fatalf("did not expect %q in %s", tc.excludes, encoded)
			}
			expired, known := attrs.ExpiredValue()
			if known != tc.known || expired != tc.value {
				t.Fatalf("ExpiredValue() = (%t, %t), want (%t, %t)", expired, known, tc.value, tc.known)
			}
		})
	}
}

func TestExpireBuild_SendsPatch(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"123","attributes":{"version":"1.0","uploadedDate":"2026-01-20T00:00:00Z","expired":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/123" {
			t.Fatalf("expected path /v1/builds/123, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload struct {
			Data struct {
				Type       string `json:"type"`
				ID         string `json:"id"`
				Attributes struct {
					Expired bool `json:"expired"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != "builds" {
			t.Fatalf("expected type builds, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "123" {
			t.Fatalf("expected id 123, got %q", payload.Data.ID)
		}
		if !payload.Data.Attributes.Expired {
			t.Fatalf("expected expired true")
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.ExpireBuild(context.Background(), "123"); err != nil {
		t.Fatalf("ExpireBuild() error: %v", err)
	}
}

func TestUpdateBuild_SendsPatch(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-99","attributes":{"version":"2.0","uploadedDate":"2026-03-18T00:00:00Z","usesNonExemptEncryption":false}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/build-99" {
			t.Fatalf("expected path /v1/builds/build-99, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload struct {
			Data struct {
				Type       string `json:"type"`
				ID         string `json:"id"`
				Attributes struct {
					UsesNonExemptEncryption *bool `json:"usesNonExemptEncryption"`
				} `json:"attributes"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != "builds" {
			t.Fatalf("expected type builds, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "build-99" {
			t.Fatalf("expected id build-99, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes.UsesNonExemptEncryption == nil || *payload.Data.Attributes.UsesNonExemptEncryption != false {
			t.Fatalf("expected usesNonExemptEncryption=false")
		}
		assertAuthorized(t, req)
	}, response)

	enc := false
	resp, err := client.UpdateBuild(context.Background(), "build-99", BuildUpdateAttributes{UsesNonExemptEncryption: &enc})
	if err != nil {
		t.Fatalf("UpdateBuild() error: %v", err)
	}
	if resp.Data.ID != "build-99" {
		t.Fatalf("expected build-99, got %q", resp.Data.ID)
	}
}

func TestUpdateBuild_EmptyBuildIDReturnsError(t *testing.T) {
	client := newTestClient(t, func(req *http.Request) {
		t.Fatal("should not make HTTP request for empty buildID")
	}, jsonResponse(http.StatusOK, `{}`))

	_, err := client.UpdateBuild(context.Background(), "", BuildUpdateAttributes{})
	if err == nil {
		t.Fatal("expected error for empty buildID")
	}
}

func TestUpdateBuild_RefetchesCurrentStateAfterPatchError(t *testing.T) {
	requestCount := 0
	client := newTestClient(
		t, func(req *http.Request) {
			requestCount++
			switch requestCount {
			case 1:
				if req.Method != http.MethodPatch {
					t.Fatalf("expected PATCH, got %s", req.Method)
				}
				if req.URL.Path != "/v1/builds/build-99" {
					t.Fatalf("expected path /v1/builds/build-99, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
			case 2:
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				if req.URL.Path != "/v1/builds/build-99" {
					t.Fatalf("expected path /v1/builds/build-99, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
			default:
				t.Fatalf("unexpected request count %d", requestCount)
			}
		},
		jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"Build update conflict","detail":"The request could not be completed."}]}`),
		jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-99","attributes":{"version":"2.0","uploadedDate":"2026-03-18T00:00:00Z","usesNonExemptEncryption":false}}}`),
	)

	enc := false
	resp, err := client.UpdateBuild(context.Background(), "build-99", BuildUpdateAttributes{UsesNonExemptEncryption: &enc})
	if err != nil {
		t.Fatalf("UpdateBuild() error: %v", err)
	}
	if resp == nil {
		t.Fatal("expected response")
		return
	}
	if resp.Data.Attributes.UsesNonExemptEncryption == nil || *resp.Data.Attributes.UsesNonExemptEncryption != false {
		t.Fatalf("expected usesNonExemptEncryption=false, got %+v", resp.Data.Attributes.UsesNonExemptEncryption)
	}
	if requestCount != 2 {
		t.Fatalf("expected PATCH then GET, got %d requests", requestCount)
	}
}

func TestUpdateBuild_ReturnsOriginalErrorWhenCurrentStateDoesNotMatch(t *testing.T) {
	requestCount := 0
	client := newTestClient(
		t, func(req *http.Request) {
			requestCount++
			switch requestCount {
			case 1:
				if req.Method != http.MethodPatch {
					t.Fatalf("expected PATCH, got %s", req.Method)
				}
				if req.URL.Path != "/v1/builds/build-99" {
					t.Fatalf("expected path /v1/builds/build-99, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
			case 2:
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				if req.URL.Path != "/v1/builds/build-99" {
					t.Fatalf("expected path /v1/builds/build-99, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
			default:
				t.Fatalf("unexpected request count %d", requestCount)
			}
		},
		jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"Build update conflict","detail":"The request could not be completed."}]}`),
		jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-99","attributes":{"version":"2.0","uploadedDate":"2026-03-18T00:00:00Z","usesNonExemptEncryption":true}}}`),
	)

	enc := false
	resp, err := client.UpdateBuild(context.Background(), "build-99", BuildUpdateAttributes{UsesNonExemptEncryption: &enc})
	if err == nil {
		t.Fatal("expected error")
	}
	if resp != nil {
		t.Fatalf("expected nil response, got %+v", resp)
	}
	if !strings.Contains(err.Error(), "Build update conflict") {
		t.Fatalf("expected original PATCH error, got %v", err)
	}
	if requestCount != 2 {
		t.Fatalf("expected PATCH then GET, got %d requests", requestCount)
	}
}

func TestUpdateBuild_DoesNotTreatNonConflictErrorAsNoOp(t *testing.T) {
	requestCount := 0
	client := newTestClient(
		t, func(req *http.Request) {
			requestCount++
			switch requestCount {
			case 1:
				if req.Method != http.MethodPatch {
					t.Fatalf("expected PATCH, got %s", req.Method)
				}
				if req.URL.Path != "/v1/builds/build-99" {
					t.Fatalf("expected path /v1/builds/build-99, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
			case 2:
				if req.Method != http.MethodGet {
					t.Fatalf("expected GET, got %s", req.Method)
				}
				if req.URL.Path != "/v1/builds/build-99" {
					t.Fatalf("expected path /v1/builds/build-99, got %s", req.URL.Path)
				}
				assertAuthorized(t, req)
			default:
				t.Fatalf("unexpected request count %d", requestCount)
			}
		},
		jsonResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden","detail":"not allowed"}]}`),
		jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-99","attributes":{"version":"2.0","uploadedDate":"2026-03-18T00:00:00Z","usesNonExemptEncryption":false}}}`),
	)

	enc := false
	resp, err := client.UpdateBuild(context.Background(), "build-99", BuildUpdateAttributes{UsesNonExemptEncryption: &enc})
	if err == nil {
		t.Fatal("expected error")
	}
	if resp != nil {
		t.Fatalf("expected nil response, got %+v", resp)
	}
	if !strings.Contains(err.Error(), "Forbidden") {
		t.Fatalf("expected original PATCH error, got %v", err)
	}
	if requestCount != 1 {
		t.Fatalf("expected only PATCH request, got %d requests", requestCount)
	}
}

func TestCreateBetaGroup_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"betaGroups","id":"bg1","attributes":{"name":"Beta"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaGroups" {
			t.Fatalf("expected path /v1/betaGroups, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BetaGroupCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaGroups {
			t.Fatalf("expected type betaGroups, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Name != "Beta" {
			t.Fatalf("expected name Beta, got %q", payload.Data.Attributes.Name)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.App == nil {
			t.Fatalf("expected app relationship to be set")
		}
		if payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("expected app id app-1, got %q", payload.Data.Relationships.App.Data.ID)
		}
		var rawPayload struct {
			Data struct {
				Attributes map[string]any `json:"attributes"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &rawPayload); err != nil {
			t.Fatalf("decode raw body error: %v", err)
		}
		for _, field := range []string{"createdDate", "publicLinkId", "publicLink", "iosBuildsAvailableForAppleSiliconMac", "iosBuildsAvailableForAppleVision"} {
			if _, ok := rawPayload.Data.Attributes[field]; ok {
				t.Errorf("response-only field %s leaked into create payload: %s", field, body)
			}
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateBetaGroupWithAttributes(context.Background(), "app-1", BetaGroupCreateAttributes{
		Name: "Beta",
	}, nil, nil); err != nil {
		t.Fatalf("CreateBetaGroup() error: %v", err)
	}
}

func TestGetBetaGroup_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"betaGroups","id":"bg1","attributes":{"name":"Beta Testers","isInternalGroup":true,"publicLinkId":"public-1","iosBuildsAvailableForAppleSiliconMac":true,"iosBuildsAvailableForAppleVision":false}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaGroups/bg1" {
			t.Fatalf("expected path /v1/betaGroups/bg1, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetBetaGroup(context.Background(), "bg1")
	if err != nil {
		t.Fatalf("GetBetaGroup() error: %v", err)
	}
	if result.Data.Attributes.PublicLinkID != "public-1" {
		t.Fatalf("expected public link ID public-1, got %q", result.Data.Attributes.PublicLinkID)
	}
	if result.Data.Attributes.IOSBuildsAvailableForAppleSiliconMac == nil ||
		!*result.Data.Attributes.IOSBuildsAvailableForAppleSiliconMac {
		t.Fatal("expected Apple Silicon Mac availability to be true")
	}
	if result.Data.Attributes.IOSBuildsAvailableForAppleVision == nil ||
		*result.Data.Attributes.IOSBuildsAvailableForAppleVision {
		t.Fatal("expected Apple Vision availability to be false")
	}
}

func TestGetBetaTester_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"betaTesters","id":"bt1","attributes":{"email":"tester@example.com","firstName":"Test","lastName":"User","state":"INVITED","inviteType":"EMAIL","appDevices":[{"model":"iPhone17,1","platform":"IOS","osVersion":"18.0","appBuildVersion":"42"}]}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaTesters/bt1" {
			t.Fatalf("expected path /v1/betaTesters/bt1, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	tester, err := client.GetBetaTester(context.Background(), "bt1")
	if err != nil {
		t.Fatalf("GetBetaTester() error: %v", err)
	}
	if tester.Data.ID != "bt1" {
		t.Fatalf("expected tester id bt1, got %q", tester.Data.ID)
	}
	if tester.Data.Attributes.Email != "tester@example.com" {
		t.Fatalf("expected tester email tester@example.com, got %q", tester.Data.Attributes.Email)
	}
	if tester.Data.Attributes.State != BetaTesterStateInvited {
		t.Fatalf("expected state %q, got %q", BetaTesterStateInvited, tester.Data.Attributes.State)
	}
	if tester.Data.Attributes.InviteType != BetaInviteTypeEmail {
		t.Fatalf("expected invite type %q, got %q", BetaInviteTypeEmail, tester.Data.Attributes.InviteType)
	}
	encoded, err := json.Marshal(tester.Data.Attributes)
	if err != nil {
		t.Fatalf("marshal beta tester attributes: %v", err)
	}
	if !strings.Contains(string(encoded), `"appDevices"`) {
		t.Fatalf("expected decoded beta tester attributes to preserve appDevices: %s", encoded)
	}
	if len(tester.Data.Attributes.AppDevices) != 1 || tester.Data.Attributes.AppDevices[0].AppBuildVersion != "42" {
		t.Fatalf("unexpected decoded app devices: %#v", tester.Data.Attributes.AppDevices)
	}
}

func TestUpdateBetaGroup_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"betaGroups","id":"bg1","attributes":{"name":"Updated Beta Testers","publicLinkEnabled":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaGroups/bg1" {
			t.Fatalf("expected path /v1/betaGroups/bg1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BetaGroupUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaGroups {
			t.Fatalf("expected type betaGroups, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "bg1" {
			t.Fatalf("expected id bg1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil {
			t.Fatalf("expected attributes to be set")
		}
		if payload.Data.Attributes.Name != "Updated Beta Testers" {
			t.Fatalf("expected name Updated Beta Testers, got %q", payload.Data.Attributes.Name)
		}
		assertAuthorized(t, req)
	}, response)

	req := BetaGroupUpdateRequest{
		Data: BetaGroupUpdateData{
			Type:       ResourceTypeBetaGroups,
			ID:         "bg1",
			Attributes: &BetaGroupUpdateAttributes{Name: "Updated Beta Testers"},
		},
	}
	if _, err := client.UpdateBetaGroup(context.Background(), "bg1", req); err != nil {
		t.Fatalf("UpdateBetaGroup() error: %v", err)
	}
}

func TestBetaDeletionEndpoints_SendsRequest(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		path string
		call func(*Client) error
	}{
		{
			name: "DeleteBetaGroup",
			path: "/v1/betaGroups/bg1",
			call: func(c *Client) error {
				return c.DeleteBetaGroup(ctx, "bg1")
			},
		},
		{
			name: "DeleteBetaTester",
			path: "/v1/betaTesters/bt-1",
			call: func(c *Client) error {
				return c.DeleteBetaTester(ctx, "bt-1")
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			response := jsonResponse(http.StatusNoContent, "")
			client := newTestClient(t, func(req *http.Request) {
				if req.Method != http.MethodDelete {
					t.Fatalf("expected DELETE, got %s", req.Method)
				}
				if req.URL.Path != tt.path {
					t.Fatalf("expected path %s, got %s", tt.path, req.URL.Path)
				}
				assertAuthorized(t, req)
			}, response)

			if err := tt.call(client); err != nil {
				t.Fatalf("%s() error: %v", tt.name, err)
			}
		})
	}
}

func TestBetaGroupTesterRelationshipEndpoints_SendsRequest(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name         string
		method       string
		path         string
		resourceType ResourceType
		ids          []string
		call         func(*Client) error
	}{
		{
			name:         "AddBetaTestersToGroup",
			method:       http.MethodPost,
			path:         "/v1/betaGroups/bg1/relationships/betaTesters",
			resourceType: ResourceTypeBetaTesters,
			ids:          []string{"tester-1", "tester-2"},
			call: func(c *Client) error {
				return c.AddBetaTestersToGroup(ctx, "bg1", []string{"tester-1", "tester-2"})
			},
		},
		{
			name:         "RemoveBetaTestersFromGroup",
			method:       http.MethodDelete,
			path:         "/v1/betaGroups/bg1/relationships/betaTesters",
			resourceType: ResourceTypeBetaTesters,
			ids:          []string{"tester-1"},
			call: func(c *Client) error {
				return c.RemoveBetaTestersFromGroup(ctx, "bg1", []string{"tester-1"})
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			response := jsonResponse(http.StatusNoContent, "")
			client := newTestClient(t, func(req *http.Request) {
				if req.Method != tt.method {
					t.Fatalf("expected %s, got %s", tt.method, req.Method)
				}
				if req.URL.Path != tt.path {
					t.Fatalf("expected path %s, got %s", tt.path, req.URL.Path)
				}
				var payload struct {
					Data []ResourceData `json:"data"`
				}
				if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
					t.Fatalf("failed to decode request: %v", err)
				}
				if len(payload.Data) != len(tt.ids) {
					t.Fatalf("expected %d relationships, got %d", len(tt.ids), len(payload.Data))
				}
				for i, id := range tt.ids {
					if payload.Data[i].Type != tt.resourceType {
						t.Fatalf("expected relationship type %q at index %d, got %q", tt.resourceType, i, payload.Data[i].Type)
					}
					if payload.Data[i].ID != id {
						t.Fatalf("expected relationship id %q at index %d, got %q", id, i, payload.Data[i].ID)
					}
				}
				assertAuthorized(t, req)
			}, response)

			if err := tt.call(client); err != nil {
				t.Fatalf("%s() error: %v", tt.name, err)
			}
		})
	}
}

func TestCreateBetaTester_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"betaTesters","id":"bt1","attributes":{"email":"tester@example.com"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaTesters" {
			t.Fatalf("expected path /v1/betaTesters, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BetaTesterCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaTesters {
			t.Fatalf("expected type betaTesters, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Email != "tester@example.com" {
			t.Fatalf("expected email tester@example.com, got %q", payload.Data.Attributes.Email)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.BetaGroups == nil {
			t.Fatalf("expected betaGroups relationship to be set")
		}
		if len(payload.Data.Relationships.BetaGroups.Data) != 2 {
			t.Fatalf("expected 2 beta group relationships, got %d", len(payload.Data.Relationships.BetaGroups.Data))
		}
		if payload.Data.Relationships.BetaGroups.Data[0].ID != "group-1" {
			t.Fatalf("expected group-1, got %q", payload.Data.Relationships.BetaGroups.Data[0].ID)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateBetaTester(context.Background(), "tester@example.com", "Test", "User", []string{"group-1", "group-2"}, nil); err != nil {
		t.Fatalf("CreateBetaTester() error: %v", err)
	}
}

func TestBetaGroupTesterRelationshipMethods_ErrorResponse(t *testing.T) {
	ctx := context.Background()
	errorBody := `{"errors":[{"code":"BAD_REQUEST","title":"Bad Request","detail":"nope"}]}`

	tests := []struct {
		name string
		call func(*Client) error
	}{
		{
			name: "AddBetaTestersToGroup",
			call: func(c *Client) error {
				return c.AddBetaTestersToGroup(ctx, "bg1", []string{"tester-1"})
			},
		},
		{
			name: "RemoveBetaTestersFromGroup",
			call: func(c *Client) error {
				return c.RemoveBetaTestersFromGroup(ctx, "bg1", []string{"tester-1"})
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newTestClient(t, nil, jsonResponse(http.StatusBadRequest, errorBody))
			if err := test.call(client); err == nil {
				t.Fatalf("expected error")
			} else if !errors.Is(err, ErrBadRequest) {
				t.Fatalf("expected bad request error, got %v", err)
			}
		})
	}
}

func TestBetaTesterRelationshipEndpoints_SendsRequest(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name         string
		method       string
		path         string
		resourceType ResourceType
		ids          []string
		call         func(*Client) error
	}{
		{
			name:         "AddBetaTesterToGroups",
			method:       http.MethodPost,
			path:         "/v1/betaTesters/bt-1/relationships/betaGroups",
			resourceType: ResourceTypeBetaGroups,
			ids:          []string{"group-1", "group-2"},
			call: func(c *Client) error {
				return c.AddBetaTesterToGroups(ctx, "bt-1", []string{"group-1", "group-2"})
			},
		},
		{
			name:         "RemoveBetaTesterFromGroups",
			method:       http.MethodDelete,
			path:         "/v1/betaTesters/bt-1/relationships/betaGroups",
			resourceType: ResourceTypeBetaGroups,
			ids:          []string{"group-1", "group-2"},
			call: func(c *Client) error {
				return c.RemoveBetaTesterFromGroups(ctx, "bt-1", []string{"group-1", "group-2"})
			},
		},
		{
			name:         "RemoveBetaTesterFromApps",
			method:       http.MethodDelete,
			path:         "/v1/betaTesters/bt-1/relationships/apps",
			resourceType: ResourceTypeApps,
			ids:          []string{"app-1", "app-2"},
			call: func(c *Client) error {
				return c.RemoveBetaTesterFromApps(ctx, "bt-1", []string{"app-1", "app-2"})
			},
		},
		{
			name:         "AddBuildsToBetaTester",
			method:       http.MethodPost,
			path:         "/v1/betaTesters/bt-1/relationships/builds",
			resourceType: ResourceTypeBuilds,
			ids:          []string{"build-1", "build-2"},
			call: func(c *Client) error {
				return c.AddBuildsToBetaTester(ctx, "bt-1", []string{"build-1", "build-2"})
			},
		},
		{
			name:         "RemoveBuildsFromBetaTester",
			method:       http.MethodDelete,
			path:         "/v1/betaTesters/bt-1/relationships/builds",
			resourceType: ResourceTypeBuilds,
			ids:          []string{"build-1", "build-2"},
			call: func(c *Client) error {
				return c.RemoveBuildsFromBetaTester(ctx, "bt-1", []string{"build-1", "build-2"})
			},
		},
		{
			name:         "RemoveBetaTestersFromApp",
			method:       http.MethodDelete,
			path:         "/v1/apps/app-1/relationships/betaTesters",
			resourceType: ResourceTypeBetaTesters,
			ids:          []string{"tester-1", "tester-2"},
			call: func(c *Client) error {
				return c.RemoveBetaTestersFromApp(ctx, "app-1", []string{"tester-1", "tester-2"})
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			response := jsonResponse(http.StatusNoContent, "")
			client := newTestClient(t, func(req *http.Request) {
				if req.Method != tt.method {
					t.Fatalf("expected %s, got %s", tt.method, req.Method)
				}
				if req.URL.Path != tt.path {
					t.Fatalf("expected path %s, got %s", tt.path, req.URL.Path)
				}
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatalf("read body error: %v", err)
				}
				var payload struct {
					Data []ResourceData `json:"data"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Fatalf("decode body error: %v", err)
				}
				if len(payload.Data) != len(tt.ids) {
					t.Fatalf("expected %d relationships, got %d", len(tt.ids), len(payload.Data))
				}
				for i, id := range tt.ids {
					if payload.Data[i].Type != tt.resourceType {
						t.Fatalf("expected relationship type %q at index %d, got %q", tt.resourceType, i, payload.Data[i].Type)
					}
					if payload.Data[i].ID != id {
						t.Fatalf("expected relationship id %q at index %d, got %q", id, i, payload.Data[i].ID)
					}
				}
				assertAuthorized(t, req)
			}, response)

			if err := tt.call(client); err != nil {
				t.Fatalf("%s() error: %v", tt.name, err)
			}
		})
	}
}

func TestCreateBetaTesterInvitation_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"betaTesterInvitations","id":"invite-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaTesterInvitations" {
			t.Fatalf("expected path /v1/betaTesterInvitations, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BetaTesterInvitationCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaTesterInvitations {
			t.Fatalf("expected type betaTesterInvitations, got %q", payload.Data.Type)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.App == nil {
			t.Fatalf("expected app relationship to be set")
		}
		if payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("expected app id app-1, got %q", payload.Data.Relationships.App.Data.ID)
		}
		if payload.Data.Relationships.BetaTester == nil || payload.Data.Relationships.BetaTester.Data.ID != "tester-1" {
			t.Fatalf("expected beta tester id tester-1")
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateBetaTesterInvitation(context.Background(), "app-1", "tester-1"); err != nil {
		t.Fatalf("CreateBetaTesterInvitation() error: %v", err)
	}
}

func TestCreateBetaBuildLocalization_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"betaBuildLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaBuildLocalizations" {
			t.Fatalf("expected path /v1/betaBuildLocalizations, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BetaBuildLocalizationCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaBuildLocalizations {
			t.Fatalf("expected type betaBuildLocalizations, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Locale != "en-US" {
			t.Fatalf("expected locale en-US, got %q", payload.Data.Attributes.Locale)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.Build == nil {
			t.Fatalf("expected build relationship")
		}
		if payload.Data.Relationships.Build.Data.ID != "build-1" {
			t.Fatalf("expected build id build-1, got %q", payload.Data.Relationships.Build.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	whatsNew := "Test the new feature"
	attrs := BetaBuildLocalizationCreateAttributes{
		Locale:   "en-US",
		WhatsNew: &whatsNew,
	}
	if _, err := client.CreateBetaBuildLocalization(context.Background(), "build-1", attrs); err != nil {
		t.Fatalf("CreateBetaBuildLocalization() error: %v", err)
	}
}

func TestUpdateBetaBuildLocalization_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"betaBuildLocalizations","id":"loc-1","attributes":{"whatsNew":"Updated"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaBuildLocalizations/loc-1" {
			t.Fatalf("expected path /v1/betaBuildLocalizations/loc-1, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BetaBuildLocalizationUpdateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaBuildLocalizations {
			t.Fatalf("expected type betaBuildLocalizations, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "loc-1" {
			t.Fatalf("expected id loc-1, got %q", payload.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	whatsNew := "Updated"
	attrs := BetaBuildLocalizationUpdateAttributes{
		WhatsNew: &whatsNew,
	}
	if _, err := client.UpdateBetaBuildLocalization(context.Background(), "loc-1", attrs); err != nil {
		t.Fatalf("UpdateBetaBuildLocalization() error: %v", err)
	}
}

func TestCreateBetaAppLocalization_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"betaAppLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaAppLocalizations" {
			t.Fatalf("expected path /v1/betaAppLocalizations, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload BetaAppLocalizationCreateRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaAppLocalizations {
			t.Fatalf("expected type betaAppLocalizations, got %q", payload.Data.Type)
		}
		if payload.Data.Attributes.Locale != "en-US" {
			t.Fatalf("expected locale en-US, got %q", payload.Data.Attributes.Locale)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.App == nil {
			t.Fatalf("expected app relationship")
		}
		if payload.Data.Relationships.App.Data.ID != "app-1" {
			t.Fatalf("expected app id app-1, got %q", payload.Data.Relationships.App.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	attrs := BetaAppLocalizationAttributes{
		Locale:        "en-US",
		Description:   "Test details",
		FeedbackEmail: "tester@example.com",
	}
	if _, err := client.CreateBetaAppLocalization(context.Background(), "app-1", attrs.CreateAttributes()); err != nil {
		t.Fatalf("CreateBetaAppLocalization() error: %v", err)
	}
}

func TestCreateBuildUpload(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"buildUploads","id":"UPLOAD_123","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"123","platform":"IOS"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/buildUploads" {
			t.Fatalf("expected path /v1/buildUploads, got %s", req.URL.Path)
		}
		if !strings.Contains(req.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("expected Content-Type application/json")
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.CreateBuildUpload(context.Background(), BuildUploadCreateRequest{
		Data: BuildUploadCreateData{
			Type: ResourceTypeBuildUploads,
			Attributes: BuildUploadAttributes{
				CFBundleShortVersionString: "1.0.0",
				CFBundleVersion:            "123",
				Platform:                   PlatformIOS,
			},
			Relationships: &BuildUploadRelationships{
				App: &Relationship{
					Data: ResourceData{Type: ResourceTypeApps, ID: "APP_123"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateBuildUpload() error: %v", err)
	}
	if result.Data.ID != "UPLOAD_123" {
		t.Fatalf("expected upload ID UPLOAD_123, got %s", result.Data.ID)
	}
}

func TestGetBuildUpload(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"UPLOAD_123","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"123","platform":"IOS"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/buildUploads/UPLOAD_123" {
			t.Fatalf("expected path /v1/buildUploads/UPLOAD_123, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.GetBuildUpload(context.Background(), "UPLOAD_123")
	if err != nil {
		t.Fatalf("GetBuildUpload() error: %v", err)
	}
	if result.Data.ID != "UPLOAD_123" {
		t.Fatalf("expected upload ID UPLOAD_123, got %s", result.Data.ID)
	}
}

func TestCreateBuildUploadFile(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"buildUploadFiles","id":"FILE_123","attributes":{"fileName":"app.ipa","fileSize":1024000,"uti":"com.apple.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://example.com/upload","length":1024000,"offset":0}]}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/buildUploadFiles" {
			t.Fatalf("expected path /v1/buildUploadFiles, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	result, err := client.CreateBuildUploadFile(context.Background(), BuildUploadFileCreateRequest{
		Data: BuildUploadFileCreateData{
			Type: ResourceTypeBuildUploadFiles,
			Attributes: BuildUploadFileAttributes{
				FileName:  "app.ipa",
				FileSize:  1024000,
				UTI:       UTIIPA,
				AssetType: AssetTypeAsset,
			},
			Relationships: &BuildUploadFileRelationships{
				BuildUpload: &Relationship{
					Data: ResourceData{Type: ResourceTypeBuildUploads, ID: "UPLOAD_123"},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateBuildUploadFile() error: %v", err)
	}
	if result.Data.ID != "FILE_123" {
		t.Fatalf("expected file ID FILE_123, got %s", result.Data.ID)
	}
}

func TestUpdateBuildUploadFile(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"FILE_123","attributes":{"uploaded":true}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/buildUploadFiles/FILE_123" {
			t.Fatalf("expected path /v1/buildUploadFiles/FILE_123, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	uploaded := true
	result, err := client.UpdateBuildUploadFile(context.Background(), "FILE_123", BuildUploadFileUpdateRequest{
		Data: BuildUploadFileUpdateData{
			Type: ResourceTypeBuildUploadFiles,
			ID:   "FILE_123",
			Attributes: &BuildUploadFileUpdateAttributes{
				Uploaded: &uploaded,
			},
		},
	})
	if err != nil {
		t.Fatalf("UpdateBuildUploadFile() error: %v", err)
	}
	if result.Data.ID != "FILE_123" {
		t.Fatalf("expected file ID FILE_123, got %s", result.Data.ID)
	}
}

func TestAddIndividualTestersToBuild(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, "")
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/BUILD_123/relationships/individualTesters" {
			t.Fatalf("expected path /v1/builds/BUILD_123/relationships/individualTesters, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload RelationshipRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if len(payload.Data) != 2 {
			t.Fatalf("expected 2 data entries, got %d", len(payload.Data))
		}
		if payload.Data[0].Type != ResourceTypeBetaTesters || payload.Data[0].ID != "TESTER_1" {
			t.Fatalf("unexpected first tester linkage: %+v", payload.Data[0])
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.AddIndividualTestersToBuild(context.Background(), "BUILD_123", []string{"TESTER_1", "TESTER_2"}); err != nil {
		t.Fatalf("AddIndividualTestersToBuild() error: %v", err)
	}
}

func TestRemoveIndividualTestersFromBuild(t *testing.T) {
	response := jsonResponse(http.StatusNoContent, "")
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodDelete {
			t.Fatalf("expected DELETE, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/BUILD_123/relationships/individualTesters" {
			t.Fatalf("expected path /v1/builds/BUILD_123/relationships/individualTesters, got %s", req.URL.Path)
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read body error: %v", err)
		}
		var payload RelationshipRequest
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body error: %v", err)
		}
		if len(payload.Data) != 1 || payload.Data[0].ID != "TESTER_1" {
			t.Fatalf("unexpected relationship payload: %+v", payload.Data)
		}
		assertAuthorized(t, req)
	}, response)

	if err := client.RemoveIndividualTestersFromBuild(context.Background(), "BUILD_123", []string{"TESTER_1"}); err != nil {
		t.Fatalf("RemoveIndividualTestersFromBuild() error: %v", err)
	}
}

func TestGetBuildBetaUsagesMetrics_WithLimit(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"value":"1"}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/builds/build-1/metrics/betaBuildUsages" {
			t.Fatalf("expected path /v1/builds/build-1/metrics/betaBuildUsages, got %s", req.URL.Path)
		}
		if req.URL.Query().Get("limit") != "7" {
			t.Fatalf("expected limit=7, got %q", req.URL.Query().Get("limit"))
		}
		assertAuthorized(t, req)
	}, response)

	resp, err := client.GetBuildBetaUsagesMetrics(context.Background(), "build-1", Limit[BetaBuildUsagesOption](7))
	if err != nil {
		t.Fatalf("GetBuildBetaUsagesMetrics() error: %v", err)
	}
	if len(resp.Data) == 0 {
		t.Fatalf("expected response data")
	}
}

func TestGetBetaTesterUsagesMetrics_WithFilters(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"value":"1"}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaTesters/tester-1/metrics/betaTesterUsages" {
			t.Fatalf("expected path /v1/betaTesters/tester-1/metrics/betaTesterUsages, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("period") != "P30D" {
			t.Fatalf("expected period=P30D, got %q", values.Get("period"))
		}
		if values.Get("filter[apps]") != "app-1" {
			t.Fatalf("expected filter[apps]=app-1, got %q", values.Get("filter[apps]"))
		}
		if values.Get("limit") != "20" {
			t.Fatalf("expected limit=20, got %q", values.Get("limit"))
		}
		assertAuthorized(t, req)
	}, response)

	resp, err := client.GetBetaTesterUsagesMetrics(
		context.Background(), "tester-1",
		WithBetaTesterUsagesPeriod("P30D"),
		WithBetaTesterUsagesAppID("app-1"),
		Limit[BetaTesterUsagesOption](20),
	)
	if err != nil {
		t.Fatalf("GetBetaTesterUsagesMetrics() error: %v", err)
	}
	if len(resp.Data) == 0 {
		t.Fatalf("expected response data")
	}
}

func TestGetAppBetaTesterUsagesMetrics_WithPeriodAndLimit(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"value":"1"}]}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/apps/app-1/metrics/betaTesterUsages" {
			t.Fatalf("expected path /v1/apps/app-1/metrics/betaTesterUsages, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("period") != "P90D" {
			t.Fatalf("expected period=P90D, got %q", values.Get("period"))
		}
		if values.Get("limit") != "12" {
			t.Fatalf("expected limit=12, got %q", values.Get("limit"))
		}
		if values.Get("filter[apps]") != "" {
			t.Fatalf("expected filter[apps] to be empty, got %q", values.Get("filter[apps]"))
		}
		assertAuthorized(t, req)
	}, response)

	resp, err := client.GetAppBetaTesterUsagesMetrics(
		context.Background(), "app-1",
		WithBetaTesterUsagesPeriod("P90D"),
		Limit[BetaTesterUsagesOption](12),
	)
	if err != nil {
		t.Fatalf("GetAppBetaTesterUsagesMetrics() error: %v", err)
	}
	if len(resp.Data) == 0 {
		t.Fatalf("expected response data")
	}
}

func TestBuildUploadMethods_ErrorResponse(t *testing.T) {
	ctx := context.Background()
	errorBody := `{"errors":[{"code":"BAD_REQUEST","title":"Bad Request","detail":"nope"}]}`

	tests := []struct {
		name string
		call func(*Client) error
	}{
		{
			name: "CreateBuildUpload",
			call: func(c *Client) error {
				_, err := c.CreateBuildUpload(ctx, BuildUploadCreateRequest{
					Data: BuildUploadCreateData{
						Type: ResourceTypeBuildUploads,
						Attributes: BuildUploadAttributes{
							CFBundleShortVersionString: "1.0.0",
							CFBundleVersion:            "123",
							Platform:                   PlatformIOS,
						},
						Relationships: &BuildUploadRelationships{
							App: &Relationship{
								Data: ResourceData{Type: ResourceTypeApps, ID: "APP_123"},
							},
						},
					},
				})
				return err
			},
		},
		{
			name: "GetBuildUpload",
			call: func(c *Client) error {
				_, err := c.GetBuildUpload(ctx, "UPLOAD_123")
				return err
			},
		},
		{
			name: "CreateBuildUploadFile",
			call: func(c *Client) error {
				_, err := c.CreateBuildUploadFile(ctx, BuildUploadFileCreateRequest{
					Data: BuildUploadFileCreateData{
						Type: ResourceTypeBuildUploadFiles,
						Attributes: BuildUploadFileAttributes{
							FileName:  "app.ipa",
							FileSize:  1024000,
							UTI:       UTIIPA,
							AssetType: AssetTypeAsset,
						},
						Relationships: &BuildUploadFileRelationships{
							BuildUpload: &Relationship{
								Data: ResourceData{Type: ResourceTypeBuildUploads, ID: "UPLOAD_123"},
							},
						},
					},
				})
				return err
			},
		},
		{
			name: "UpdateBuildUploadFile",
			call: func(c *Client) error {
				uploaded := true
				_, err := c.UpdateBuildUploadFile(ctx, "FILE_123", BuildUploadFileUpdateRequest{
					Data: BuildUploadFileUpdateData{
						Type: ResourceTypeBuildUploadFiles,
						ID:   "FILE_123",
						Attributes: &BuildUploadFileUpdateAttributes{
							Uploaded: &uploaded,
						},
					},
				})
				return err
			},
		},
		{
			name: "DeleteAppStoreVersionSubmission",
			call: func(c *Client) error {
				return c.DeleteAppStoreVersionSubmission(ctx, "SUBMIT_123")
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := newTestClient(t, nil, jsonResponse(http.StatusBadRequest, errorBody))
			if err := test.call(client); err == nil {
				t.Fatalf("expected error")
			} else if !errors.Is(err, ErrBadRequest) {
				t.Fatalf("expected bad request error, got %v", err)
			}
		})
	}
}

func TestUpdateBetaAppReviewDetail_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"betaAppReviewDetails","id":"detail-1","attributes":{"contactEmail":"dev@example.com"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaAppReviewDetails/detail-1" {
			t.Fatalf("expected path /v1/betaAppReviewDetails/detail-1, got %s", req.URL.Path)
		}
		var payload BetaAppReviewDetailUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaAppReviewDetails {
			t.Fatalf("expected type betaAppReviewDetails, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "detail-1" {
			t.Fatalf("expected id detail-1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || payload.Data.Attributes.ContactEmail == nil {
			t.Fatalf("expected contact email attribute")
		}
		assertAuthorized(t, req)
	}, response)

	email := "dev@example.com"
	if _, err := client.UpdateBetaAppReviewDetail(context.Background(), "detail-1", BetaAppReviewDetailUpdateAttributes{
		ContactEmail: &email,
	}); err != nil {
		t.Fatalf("UpdateBetaAppReviewDetail() error: %v", err)
	}
}

func TestGetBetaAppReviewSubmissions_WithBuildFilter(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{
		"data":[{
			"type":"betaAppReviewSubmissions",
			"id":"submission-1",
			"attributes":{"betaReviewState":"IN_REVIEW"},
			"relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}
		}],
		"included":[{"type":"builds","id":"build-1","attributes":{"version":"42"}}]
	}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaAppReviewSubmissions" {
			t.Fatalf("expected path /v1/betaAppReviewSubmissions, got %s", req.URL.Path)
		}
		values := req.URL.Query()
		if values.Get("filter[build]") != "build-1" {
			t.Fatalf("expected filter[build]=build-1, got %q", values.Get("filter[build]"))
		}
		if values.Get("include") != "build" {
			t.Fatalf("expected include=build, got %q", values.Get("include"))
		}
		assertAuthorized(t, req)
	}, response)

	submissions, err := client.GetBetaAppReviewSubmissions(
		context.Background(),
		WithBetaAppReviewSubmissionsBuildIDs([]string{"build-1"}),
		WithBetaAppReviewSubmissionsIncludeBuild(),
	)
	if err != nil {
		t.Fatalf("GetBetaAppReviewSubmissions() error: %v", err)
	}
	if len(submissions.Data) != 1 {
		t.Fatalf("expected one submission, got %d", len(submissions.Data))
	}
	var relationships struct {
		Build Relationship `json:"build"`
	}
	if err := json.Unmarshal(submissions.Data[0].Relationships, &relationships); err != nil {
		t.Fatalf("decode build relationship: %v", err)
	}
	if relationships.Build.Data.Type != ResourceTypeBuilds || relationships.Build.Data.ID != "build-1" {
		t.Fatalf("expected build-1 relationship, got %+v", relationships.Build.Data)
	}
	var included []Resource[BuildAttributes]
	if err := json.Unmarshal(submissions.Included, &included); err != nil {
		t.Fatalf("decode included build: %v", err)
	}
	if len(included) != 1 || included[0].ID != "build-1" || included[0].Attributes.Version != "42" {
		t.Fatalf("expected included build-1 version 42, got %+v", included)
	}
}

func TestCreateBetaAppReviewSubmission_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"betaAppReviewSubmissions","id":"submission-1"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaAppReviewSubmissions" {
			t.Fatalf("expected path /v1/betaAppReviewSubmissions, got %s", req.URL.Path)
		}
		var payload BetaAppReviewSubmissionCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaAppReviewSubmissions {
			t.Fatalf("expected type betaAppReviewSubmissions, got %q", payload.Data.Type)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.Build == nil {
			t.Fatalf("expected build relationship")
		}
		if payload.Data.Relationships.Build.Data.ID != "build-1" {
			t.Fatalf("expected build id build-1, got %q", payload.Data.Relationships.Build.Data.ID)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateBetaAppReviewSubmission(context.Background(), "build-1"); err != nil {
		t.Fatalf("CreateBetaAppReviewSubmission() error: %v", err)
	}
}

func TestGetBuildBetaDetail(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":true,"internalBuildState":"PROCESSING","externalBuildState":"READY_FOR_TESTING"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/buildBetaDetails/detail-1" {
			t.Fatalf("expected path /v1/buildBetaDetails/detail-1, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	detail, err := client.GetBuildBetaDetail(context.Background(), "detail-1")
	if err != nil {
		t.Fatalf("GetBuildBetaDetail() error: %v", err)
	}
	if detail.Data.Attributes.InternalBuildState != "PROCESSING" {
		t.Fatalf("expected internalBuildState to remain available in responses, got %q", detail.Data.Attributes.InternalBuildState)
	}
	if detail.Data.Attributes.ExternalBuildState != "READY_FOR_TESTING" {
		t.Fatalf("expected externalBuildState to remain available in responses, got %q", detail.Data.Attributes.ExternalBuildState)
	}
}

func TestCreateBetaRecruitmentCriteria_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusCreated, `{"data":{"type":"betaRecruitmentCriteria","id":"criteria-1","attributes":{"lastModifiedDate":"2026-01-21T00:00:00Z"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPost {
			t.Fatalf("expected POST, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaRecruitmentCriteria" {
			t.Fatalf("expected path /v1/betaRecruitmentCriteria, got %s", req.URL.Path)
		}
		var payload BetaRecruitmentCriteriaCreateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaRecruitmentCriteria {
			t.Fatalf("expected type betaRecruitmentCriteria, got %q", payload.Data.Type)
		}
		if payload.Data.Relationships == nil || payload.Data.Relationships.BetaGroup == nil {
			t.Fatalf("expected betaGroup relationship")
		}
		if payload.Data.Relationships.BetaGroup.Data.ID != "group-1" {
			t.Fatalf("expected group id group-1, got %q", payload.Data.Relationships.BetaGroup.Data.ID)
		}
		if payload.Data.Attributes.DeviceFamilyOSVersionFilters == nil || len(payload.Data.Attributes.DeviceFamilyOSVersionFilters) != 2 {
			t.Fatalf("expected 2 device family filters")
		}
		if payload.Data.Attributes.DeviceFamilyOSVersionFilters[0].DeviceFamily != DeviceFamilyIPhone {
			t.Fatalf("expected device family IPHONE, got %q", payload.Data.Attributes.DeviceFamilyOSVersionFilters[0].DeviceFamily)
		}
		if payload.Data.Attributes.DeviceFamilyOSVersionFilters[0].MinimumOsInclusive != "26" {
			t.Fatalf("expected min os 26, got %q", payload.Data.Attributes.DeviceFamilyOSVersionFilters[0].MinimumOsInclusive)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.CreateBetaRecruitmentCriteria(context.Background(), "group-1", []DeviceFamilyOsVersionFilter{
		{DeviceFamily: DeviceFamilyIPhone, MinimumOsInclusive: "26"},
		{DeviceFamily: DeviceFamilyIPad, MinimumOsInclusive: "26"},
	}); err != nil {
		t.Fatalf("CreateBetaRecruitmentCriteria() error: %v", err)
	}
}

func TestUpdateBetaRecruitmentCriteria_SendsRequest(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":{"type":"betaRecruitmentCriteria","id":"criteria-1","attributes":{"lastModifiedDate":"2026-01-21T00:00:00Z"}}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodPatch {
			t.Fatalf("expected PATCH, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaRecruitmentCriteria/criteria-1" {
			t.Fatalf("expected path /v1/betaRecruitmentCriteria/criteria-1, got %s", req.URL.Path)
		}
		var payload BetaRecruitmentCriteriaUpdateRequest
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if payload.Data.Type != ResourceTypeBetaRecruitmentCriteria {
			t.Fatalf("expected type betaRecruitmentCriteria, got %q", payload.Data.Type)
		}
		if payload.Data.ID != "criteria-1" {
			t.Fatalf("expected id criteria-1, got %q", payload.Data.ID)
		}
		if payload.Data.Attributes == nil || len(payload.Data.Attributes.DeviceFamilyOSVersionFilters) != 1 {
			t.Fatalf("expected 1 device family filter")
		}
		if payload.Data.Attributes.DeviceFamilyOSVersionFilters[0].DeviceFamily != DeviceFamilyMac {
			t.Fatalf("expected device family MAC, got %q", payload.Data.Attributes.DeviceFamilyOSVersionFilters[0].DeviceFamily)
		}
		assertAuthorized(t, req)
	}, response)

	if _, err := client.UpdateBetaRecruitmentCriteria(context.Background(), "criteria-1", []DeviceFamilyOsVersionFilter{
		{DeviceFamily: DeviceFamilyMac, MinimumOsInclusive: "26"},
	}); err != nil {
		t.Fatalf("UpdateBetaRecruitmentCriteria() error: %v", err)
	}
}

func TestGetBetaGroupPublicLinkUsages(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"dataPoints":[{"start":"2026-08-01T00:00:00Z","end":"2026-08-02T00:00:00Z","values":{"viewCount":120,"acceptedCount":45,"notRelevantRatio":0.25}}]}],"links":{"self":"https://api.example.test/metrics"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaGroups/group-1/metrics/publicLinkUsages" {
			t.Fatalf("expected path /v1/betaGroups/group-1/metrics/publicLinkUsages, got %s", req.URL.Path)
		}
		assertAuthorized(t, req)
	}, response)

	metrics, err := client.GetBetaGroupPublicLinkUsages(context.Background(), "group-1")
	if err != nil {
		t.Fatalf("GetBetaGroupPublicLinkUsages() error: %v", err)
	}
	if len(metrics.Data) != 1 || len(metrics.Data[0].DataPoints) != 1 {
		t.Fatalf("unexpected decoded metrics: %+v", metrics)
	}
	values := metrics.Data[0].DataPoints[0].Values
	if values.ViewCount == nil || *values.ViewCount != 120 || values.AcceptedCount == nil || *values.AcceptedCount != 45 || values.NotRelevantRatio == nil || *values.NotRelevantRatio != 0.25 {
		t.Fatalf("unexpected decoded values: %+v", values)
	}
}

func TestBetaGroupPublicLinkUsagesKeepsUnknownValuesInJSON(t *testing.T) {
	var response BetaGroupPublicLinkUsagesResponse
	if err := json.Unmarshal([]byte(`{"data":[{"dataPoints":[{"values":{"futureCount":7}}]}],"links":{}}`), &response); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	encoded, err := json.Marshal(&response)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if !strings.Contains(string(encoded), `"futureCount":7`) {
		t.Fatalf("expected unknown value to survive, got %s", encoded)
	}
}

func TestGetBetaGroupTesterUsages(t *testing.T) {
	response := jsonResponse(http.StatusOK, `{"data":[{"type":"appsBetaTesterUsages","dataPoints":[{"start":"2026-08-01T00:00:00Z","end":"2026-08-02T00:00:00Z","values":{"sessionCount":12,"crashCount":1,"feedbackCount":2}}],"dimensions":{"betaTesters":{"data":{"type":"betaTesters","id":"tester-1"}}}}],"links":{"self":"https://api.example.test/metrics"}}`)
	client := newTestClient(t, func(req *http.Request) {
		if req.Method != http.MethodGet {
			t.Fatalf("expected GET, got %s", req.Method)
		}
		if req.URL.Path != "/v1/betaGroups/group-1/metrics/betaTesterUsages" {
			t.Fatalf("expected path /v1/betaGroups/group-1/metrics/betaTesterUsages, got %s", req.URL.Path)
		}
		if req.URL.Query().Get("groupBy") != "betaTesters" {
			t.Fatalf("expected groupBy=betaTesters, got %q", req.URL.Query().Get("groupBy"))
		}
		assertAuthorized(t, req)
	}, response)

	metrics, err := client.GetBetaGroupTesterUsages(context.Background(), "group-1")
	if err != nil {
		t.Fatalf("GetBetaGroupTesterUsages() error: %v", err)
	}
	if len(metrics.Data) != 1 || len(metrics.Data[0].DataPoints) != 1 || metrics.Data[0].Dimensions == nil || metrics.Data[0].Dimensions.BetaTesters == nil || metrics.Data[0].Dimensions.BetaTesters.Data == nil || metrics.Data[0].Dimensions.BetaTesters.Data.ID != "tester-1" {
		t.Fatalf("unexpected decoded metrics: %+v", metrics)
	}
}

func TestBetaGroupTesterUsageDimensionDataAcceptsSchemaString(t *testing.T) {
	var response BetaGroupTesterUsagesResponse
	if err := json.Unmarshal([]byte(`{"data":[{"dimensions":{"betaTesters":{"data":"tester-1"}}}],"links":{}}`), &response); err != nil {
		t.Fatalf("unexpected schema-shaped response error: %v", err)
	}
	if response.Data[0].Dimensions.BetaTesters.Data.ID != "tester-1" {
		t.Fatalf("unexpected tester ID: %+v", response.Data[0].Dimensions.BetaTesters.Data)
	}
}
