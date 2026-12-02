package asc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestListEndpoints_UseNextURL(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		next string
		call func(*Client, string) error
	}{
		{
			name: "GetAppInfos",
			next: "https://api.appstoreconnect.apple.com/v1/apps/app-1/appInfos?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetAppInfos(ctx, "app-1", NextURL[AppInfoOption](next))
				return err
			},
		},
		{
			name: "GetSubscriptionOfferCodeOneTimeUseCodes",
			next: "https://api.appstoreconnect.apple.com/v1/subscriptionOfferCodes/123/oneTimeUseCodes?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetSubscriptionOfferCodeOneTimeUseCodes(ctx, "123", NextURL[SubscriptionOfferCodeOneTimeUseCodesOption](next))
				return err
			},
		},
		{
			name: "GetSubscriptionOfferCodePrices",
			next: "https://api.appstoreconnect.apple.com/v1/subscriptionOfferCodes/123/prices?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetSubscriptionOfferCodePrices(ctx, "123", NextURL[SubscriptionOfferCodePricesOption](next))
				return err
			},
		},
		{
			name: "GetBuilds",
			next: "https://api.appstoreconnect.apple.com/v1/builds?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetBuilds(ctx, "123", Limit[BuildsOption](5), WithBuildsSort("uploadedDate"), NextURL[BuildsOption](next))
				return err
			},
		},
		{
			name: "GetAppStoreVersions",
			next: "https://api.appstoreconnect.apple.com/v1/apps/123/appStoreVersions?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetAppStoreVersions(ctx, "123", NextURL[AppStoreVersionsOption](next))
				return err
			},
		},
		{
			name: "GetPreReleaseVersions",
			next: "https://api.appstoreconnect.apple.com/v1/preReleaseVersions?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetPreReleaseVersions(ctx, WithPreReleaseVersionsAppID("123"), NextURL[PreReleaseVersionsOption](next))
				return err
			},
		},
		{
			name: "GetBetaGroups",
			next: "https://api.appstoreconnect.apple.com/v1/apps/123/betaGroups?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetBetaGroups(ctx, "123", Limit[BetaGroupsOption](5), NextURL[BetaGroupsOption](next))
				return err
			},
		},
		{
			name: "GetBetaGroupBuilds",
			next: "https://api.appstoreconnect.apple.com/v1/betaGroups/group-1/builds?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetBetaGroupBuilds(ctx, "group-1", NextURL[BetaGroupBuildsOption](next))
				return err
			},
		},
		{
			name: "GetBetaGroupTesters",
			next: "https://api.appstoreconnect.apple.com/v1/betaGroups/group-1/betaTesters?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetBetaGroupTesters(ctx, "group-1", NextURL[BetaGroupTestersOption](next))
				return err
			},
		},
		{
			name: "GetBetaTesters",
			next: "https://api.appstoreconnect.apple.com/v1/betaTesters?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetBetaTesters(ctx, "123", Limit[BetaTestersOption](5), NextURL[BetaTestersOption](next))
				return err
			},
		},
		{
			name: "GetCiWorkflows",
			next: "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/workflows?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetCiWorkflows(ctx, "prod-1", NextURL[CiWorkflowsOption](next))
				return err
			},
		},
		{
			name: "GetBundleIDs",
			next: "https://api.appstoreconnect.apple.com/v1/bundleIds?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetBundleIDs(ctx, NextURL[BundleIDsOption](next))
				return err
			},
		},
		{
			name: "GetInAppPurchasesV2",
			next: "https://api.appstoreconnect.apple.com/v1/apps/123/inAppPurchasesV2?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetInAppPurchasesV2(ctx, "123", NextURL[IAPOption](next))
				return err
			},
		},
		{
			name: "GetBetaAppReviewDetails",
			next: "https://api.appstoreconnect.apple.com/v1/betaAppReviewDetails?cursor=abc",
			call: func(c *Client, next string) error {
				_, err := c.GetBetaAppReviewDetails(ctx, WithBetaAppReviewDetailsAppID("app-1"), NextURL[BetaAppReviewDetailsOption](next))
				return err
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			response := jsonResponse(http.StatusOK, `{"data":[]}`)
			client := newTestClient(t, func(req *http.Request) {
				if req.URL.String() != tt.next {
					t.Fatalf("expected next URL %q, got %q", tt.next, req.URL.String())
				}
				assertAuthorized(t, req)
			}, response)

			if err := tt.call(client, tt.next); err != nil {
				t.Fatalf("%s() error: %v", tt.name, err)
			}
		})
	}
}

type endpointRequestCase struct {
	name    string
	path    string
	query   map[string]string
	noQuery bool
	body    string
	call    func(*Client) error
}

func runEndpointRequestCases(t *testing.T, method string, status int, tests []endpointRequestCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newTestClient(t, func(req *http.Request) {
				if req.Method != method {
					t.Errorf("expected %s, got %s", method, req.Method)
				}
				if req.URL.Path != tt.path {
					t.Errorf("expected path %s, got %s", tt.path, req.URL.Path)
				}
				values := req.URL.Query()
				for key, want := range tt.query {
					if got := values.Get(key); got != want {
						t.Errorf("expected %s=%q, got %q", key, want, got)
					}
				}
				if tt.noQuery && req.URL.RawQuery != "" {
					t.Errorf("expected empty query string, got %q", req.URL.RawQuery)
				}
				assertAuthorized(t, req)
			}, jsonResponse(status, tt.body))

			if err := tt.call(client); err != nil {
				t.Fatalf("request error: %v", err)
			}
		})
	}
}

func discardResult[T any](_ T, err error) error {
	return err
}

func TestListEndpoints_SendRequest(t *testing.T) {
	ctx := context.Background()
	runEndpointRequestCases(t, http.MethodGet, http.StatusOK, []endpointRequestCase{
		{
			name:  "GetApps_WithSortAndLimit",
			path:  "/v1/apps",
			query: map[string]string{"sort": "-name", "limit": "10"},
			body:  `{"data":[{"type":"apps","id":"1","attributes":{"name":"Demo","bundleId":"com.example.demo","sku":"SKU1"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetApps(ctx, Limit[AppsOption](10), WithAppsSort("-name")))
			},
		},
		{
			name: "GetApps_WithFilters",
			path: "/v1/apps",
			query: map[string]string{
				"filter[bundleId]": "com.example.demo,com.example.other",
				"filter[name]":     "Demo App",
				"filter[sku]":      "SKU1,SKU2",
			},
			body: `{"data":[{"type":"apps","id":"1","attributes":{"name":"Demo","bundleId":"com.example.demo","sku":"SKU1"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetApps(
					ctx,
					WithAppsBundleIDs([]string{"com.example.demo", "com.example.other"}),
					WithAppsNames([]string{"Demo App"}),
					WithAppsSKUs([]string{"SKU1", "SKU2"}),
				))
			},
		},
		{
			name: "GetAppTags_WithFiltersAndSort",
			path: "/v1/apps/123/appTags",
			query: map[string]string{
				"filter[visibleInAppStore]": "true",
				"sort":                      "name",
				"limit":                     "5",
				"fields[appTags]":           "name,visibleInAppStore",
				"include":                   "territories",
				"fields[territories]":       "currency",
				"limit[territories]":        "25",
			},
			body: `{"data":[{"type":"appTags","id":"tag-1","attributes":{"name":"Games","visibleInAppStore":true}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppTags(
					ctx,
					"123",
					WithAppTagsVisibleInAppStore([]string{"true"}),
					WithAppTagsSort("name"),
					Limit[AppTagsOption](5),
					WithAppTagsFields([]string{"name", "visibleInAppStore"}),
					WithAppTagsInclude([]string{"territories"}),
					WithAppTagsTerritoryFields([]string{"currency"}),
					WithAppTagsTerritoryLimit(25),
				))
			},
		},
		{
			name:  "GetAppTagTerritories_WithFieldsAndLimit",
			path:  "/v1/appTags/tag-1/territories",
			query: map[string]string{"fields[territories]": "currency", "limit": "5"},
			body:  `{"data":[{"type":"territories","id":"USA","attributes":{"currency":"USD"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppTagTerritories(
					ctx,
					"tag-1",
					WithTerritoriesFields([]string{"currency"}),
					Limit[TerritoriesOption](5),
				))
			},
		},
		{
			name:  "GetAppTagTerritoriesRelationships_WithLimit",
			path:  "/v1/appTags/tag-1/relationships/territories",
			query: map[string]string{"limit": "5"},
			body:  `{"data":[{"type":"territories","id":"USA"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppTagTerritoriesRelationships(ctx, "tag-1", Limit[LinkagesOption](5)))
			},
		},
		{
			name:  "GetAppTagsRelationshipsForApp_WithLimit",
			path:  "/v1/apps/app-1/relationships/appTags",
			query: map[string]string{"limit": "5"},
			body:  `{"data":[{"type":"appTags","id":"tag-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppTagsRelationshipsForApp(ctx, "app-1", Limit[LinkagesOption](5)))
			},
		},
		{
			name:  "GetSubscriptionOfferCodeOneTimeUseCodes_WithLimit",
			path:  "/v1/subscriptionOfferCodes/123/oneTimeUseCodes",
			query: map[string]string{"limit": "5"},
			body:  `{"data":[{"type":"subscriptionOfferCodeOneTimeUseCodes","id":"1","attributes":{"numberOfCodes":5}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetSubscriptionOfferCodeOneTimeUseCodes(ctx, "123", Limit[SubscriptionOfferCodeOneTimeUseCodesOption](5)))
			},
		},
		{
			name:  "GetBuilds_WithSortAndLimit",
			path:  "/v1/builds",
			query: map[string]string{"filter[app]": "123", "sort": "-uploadedDate", "limit": "5"},
			body:  `{"data":[{"type":"builds","id":"1","attributes":{"version":"1.0","uploadedDate":"2026-01-20T00:00:00Z"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBuilds(ctx, "123", Limit[BuildsOption](5), WithBuildsSort("-uploadedDate")))
			},
		},
		{
			name: "GetAppStoreVersions_WithFilters",
			path: "/v1/apps/123/appStoreVersions",
			query: map[string]string{
				"filter[platform]":        "IOS",
				"filter[versionString]":   "1.0.0",
				"filter[appStoreState]":   "READY_FOR_REVIEW",
				"filter[appVersionState]": "READY_FOR_DISTRIBUTION",
				"limit":                   "5",
			},
			body: `{"data":[{"type":"appStoreVersions","id":"1","attributes":{"versionString":"1.0.0","platform":"IOS"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppStoreVersions(
					ctx,
					"123",
					Limit[AppStoreVersionsOption](5),
					WithAppStoreVersionsPlatforms([]string{"IOS"}),
					WithAppStoreVersionsVersionStrings([]string{"1.0.0"}),
					WithAppStoreVersionsStates([]string{"READY_FOR_REVIEW"}),
					WithAppStoreVersionsVersionStates([]string{"READY_FOR_DISTRIBUTION"}),
				))
			},
		},
		{
			name:  "GetBetaGroups_WithLimit",
			path:  "/v1/apps/123/betaGroups",
			query: map[string]string{"limit": "10"},
			body:  `{"data":[{"type":"betaGroups","id":"1","attributes":{"name":"Beta"}}]}`,
			call:  func(c *Client) error { return discardResult(c.GetBetaGroups(ctx, "123", Limit[BetaGroupsOption](10))) },
		},
		{
			name:  "GetBetaGroupBuilds_WithLimit",
			path:  "/v1/betaGroups/group-1/builds",
			query: map[string]string{"limit": "50"},
			body:  `{"data":[{"type":"builds","id":"build-1","attributes":{"version":"1.0","uploadedDate":"2026-01-20T00:00:00Z"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaGroupBuilds(ctx, "group-1", Limit[BetaGroupBuildsOption](50)))
			},
		},
		{
			name:  "GetBetaGroupTesters_WithLimit",
			path:  "/v1/betaGroups/group-1/betaTesters",
			query: map[string]string{"limit": "20"},
			body:  `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"tester@example.com"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaGroupTesters(ctx, "group-1", Limit[BetaGroupTestersOption](20)))
			},
		},
		{
			name: "GetBetaTesters_WithAppFilter",
			path: "/v1/betaTesters",
			query: map[string]string{
				"filter[apps]":       "123",
				"filter[email]":      "tester@example.com",
				"filter[betaGroups]": "",
				"limit":              "5",
			},
			body: `{"data":[{"type":"betaTesters","id":"1","attributes":{"email":"tester@example.com"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaTesters(
					ctx,
					"123",
					WithBetaTestersEmail("tester@example.com"),
					Limit[BetaTestersOption](5),
				))
			},
		},
		{
			name: "GetBetaTesters_WithNameAndIDFilters",
			path: "/v1/betaTesters",
			query: map[string]string{
				"filter[apps]":      "123",
				"filter[firstName]": "Ada",
				"filter[lastName]":  "Lovelace",
				"filter[id]":        "tester-1,tester-2",
				"filter[email]":     "",
			},
			body: `{"data":[{"type":"betaTesters","id":"1","attributes":{"firstName":"Ada","lastName":"Lovelace"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaTesters(
					ctx,
					"123",
					WithBetaTestersFirstName(" Ada "),
					WithBetaTestersLastName(" Lovelace "),
					WithBetaTestersIDs([]string{"tester-1", "tester-2"}),
				))
			},
		},
		{
			name: "GetBetaTesters_WithBuildFilter",
			path: "/v1/betaTesters",
			query: map[string]string{
				"filter[apps]":   "",
				"filter[builds]": "build-1",
				"filter[email]":  "tester@example.com",
			},
			body: `{"data":[{"type":"betaTesters","id":"1","attributes":{"email":"tester@example.com"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaTesters(
					ctx,
					"123",
					WithBetaTestersEmail("tester@example.com"),
					WithBetaTestersBuildID("build-1"),
				))
			},
		},
		{
			name:  "GetAppStoreVersionLocalizations_WithFilters",
			path:  "/v1/appStoreVersions/version-1/appStoreVersionLocalizations",
			query: map[string]string{"filter[locale]": "en-US", "limit": "10"},
			body:  `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppStoreVersionLocalizations(
					ctx,
					"version-1",
					WithAppStoreVersionLocalizationLocales([]string{"en-US"}),
					Limit[AppStoreVersionLocalizationsOption](10),
				))
			},
		},
		{
			name:  "GetBetaBuildLocalizations_WithFilters",
			path:  "/v1/builds/build-1/betaBuildLocalizations",
			query: map[string]string{"filter[locale]": "en-US", "limit": "5"},
			body:  `{"data":[{"type":"betaBuildLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaBuildLocalizations(
					ctx,
					"build-1",
					WithBetaBuildLocalizationLocales([]string{"en-US"}),
					Limit[BetaBuildLocalizationsOption](5),
				))
			},
		},
		{
			name:  "GetBetaAppLocalizations_WithFilters",
			path:  "/v1/betaAppLocalizations",
			query: map[string]string{"filter[app]": "app-1", "filter[locale]": "en-US", "limit": "5"},
			body:  `{"data":[{"type":"betaAppLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaAppLocalizations(
					ctx,
					WithBetaAppLocalizationAppIDs([]string{"app-1"}),
					WithBetaAppLocalizationLocales([]string{"en-US"}),
					Limit[BetaAppLocalizationsOption](5),
				))
			},
		},
		{
			name:  "GetAppInfoLocalizations_WithFilters",
			path:  "/v1/appInfos/app-info-1/appInfoLocalizations",
			query: map[string]string{"filter[locale]": "en-US", "limit": "5"},
			body:  `{"data":[{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppInfoLocalizations(
					ctx,
					"app-info-1",
					WithAppInfoLocalizationLocales([]string{"en-US"}),
					Limit[AppInfoLocalizationsOption](5),
				))
			},
		},
		{
			name: "GetAppInfos_WithCompoundReadOptions",
			path: "/v1/apps/app-1/appInfos",
			query: map[string]string{
				"include":                     "app,ageRatingDeclaration,appInfoLocalizations,primaryCategory",
				"limit[appInfoLocalizations]": "50",
			},
			body: `{"data":[{"type":"appInfos","id":"info-1"}],"included":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppInfos(
					ctx,
					"app-1",
					WithAppInfoInclude([]string{"app", "ageRatingDeclaration", "appInfoLocalizations", "primaryCategory"}),
					WithAppInfoLocalizationsIncludeLimit(50),
				))
			},
		},
		{
			name: "GetBuildUploads_WithFilters",
			path: "/v1/apps/app-1/buildUploads",
			query: map[string]string{
				"filter[cfBundleShortVersionString]": "1.0.0,1.0.1",
				"filter[cfBundleVersion]":            "100",
				"filter[platform]":                   "IOS,MAC_OS",
				"filter[state]":                      "UPLOADED,FAILED",
				"sort":                               "uploadedDate",
				"limit":                              "5",
			},
			body: `{"data":[{"type":"buildUploads","id":"UPLOAD_123","attributes":{"cfBundleShortVersionString":"1.0.0"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBuildUploads(
					ctx,
					"app-1",
					WithBuildUploadsCFBundleShortVersionStrings([]string{"1.0.0", "1.0.1"}),
					WithBuildUploadsCFBundleVersions([]string{"100"}),
					WithBuildUploadsPlatforms([]string{"ios", "mac_os"}),
					WithBuildUploadsStates([]string{"uploaded", "failed"}),
					WithBuildUploadsSort("uploadedDate"),
					Limit[BuildUploadsOption](5),
				))
			},
		},
		{
			name:  "GetCiProducts_WithAppFilterAndLimit",
			path:  "/v1/ciProducts",
			query: map[string]string{"filter[app]": "app-1", "limit": "25"},
			body:  `{"data":[{"type":"ciProducts","id":"prod-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiProducts(ctx, WithCiProductsAppID("app-1"), Limit[CiProductsOption](25)))
			},
		},
		{
			name:  "GetCiProductBuildRuns_WithLimit",
			path:  "/v1/ciProducts/prod-1/buildRuns",
			query: map[string]string{"limit": "50"},
			body:  `{"data":[{"type":"ciBuildRuns","id":"run-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiProductBuildRuns(ctx, "prod-1", Limit[CiBuildRunsOption](50)))
			},
		},
		{
			name:  "GetCiProductPrimaryRepositories_WithLimit",
			path:  "/v1/ciProducts/prod-1/primaryRepositories",
			query: map[string]string{"limit": "10"},
			body:  `{"data":[{"type":"scmRepositories","id":"repo-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiProductPrimaryRepositories(ctx, "prod-1", Limit[CiProductRepositoriesOption](10)))
			},
		},
		{
			name:  "GetCiProductAdditionalRepositories_WithLimit",
			path:  "/v1/ciProducts/prod-1/additionalRepositories",
			query: map[string]string{"limit": "5"},
			body:  `{"data":[{"type":"scmRepositories","id":"repo-2"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiProductAdditionalRepositories(ctx, "prod-1", Limit[CiProductRepositoriesOption](5)))
			},
		},
		{
			name:  "GetScmRepositoryGitReferencesRelationships_WithLimit",
			path:  "/v1/scmRepositories/repo-1/relationships/gitReferences",
			query: map[string]string{"limit": "5"},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetScmRepositoryGitReferencesRelationships(ctx, "repo-1", Limit[LinkagesOption](5)))
			},
		},
		{
			name:  "GetScmRepositoryPullRequestsRelationships_WithLimit",
			path:  "/v1/scmRepositories/repo-1/relationships/pullRequests",
			query: map[string]string{"limit": "20"},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetScmRepositoryPullRequestsRelationships(ctx, "repo-1", Limit[LinkagesOption](20)))
			},
		},
		{
			name:  "GetScmGitReferences_WithLimit",
			path:  "/v1/scmRepositories/repo-1/gitReferences",
			query: map[string]string{"limit": "100"},
			body:  `{"data":[{"type":"scmGitReferences","id":"ref-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetScmGitReferences(ctx, "  repo-1  ", Limit[ScmGitReferencesOption](100)))
			},
		},
		{
			name:  "GetCiBuildRuns_WithLimit",
			path:  "/v1/ciWorkflows/wf-1/buildRuns",
			query: map[string]string{"limit": "50"},
			body:  `{"data":[{"type":"ciBuildRuns","id":"run-1","attributes":{"number":1}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiBuildRuns(ctx, "wf-1", Limit[CiBuildRunsOption](50)))
			},
		},
		{
			name:  "GetCiBuildRuns_WithSort",
			path:  "/v1/ciWorkflows/wf-1/buildRuns",
			query: map[string]string{"sort": "-number"},
			body:  `{"data":[{"type":"ciBuildRuns","id":"run-1","attributes":{"number":1}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiBuildRuns(ctx, "wf-1", WithCiBuildRunsSort("-number")))
			},
		},
		{
			name:  "GetCiBuildRunBuilds_WithLimit",
			path:  "/v1/ciBuildRuns/run-1/builds",
			query: map[string]string{"limit": "10"},
			body:  `{"data":[{"type":"builds","id":"build-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiBuildRunBuilds(ctx, "run-1", Limit[CiBuildRunBuildsOption](10)))
			},
		},
		{
			name:  "GetCiBuildActionArtifacts_WithLimit",
			path:  "/v1/ciBuildActions/action-1/artifacts",
			query: map[string]string{"limit": "20"},
			body:  `{"data":[{"type":"ciArtifacts","id":"art-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiBuildActionArtifacts(ctx, "action-1", Limit[CiArtifactsOption](20)))
			},
		},
		{
			name:  "GetCiBuildActionTestResults_WithLimit",
			path:  "/v1/ciBuildActions/action-1/testResults",
			query: map[string]string{"limit": "30"},
			body:  `{"data":[{"type":"ciTestResults","id":"test-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiBuildActionTestResults(ctx, "action-1", Limit[CiTestResultsOption](30)))
			},
		},
		{
			name:  "GetCiBuildActionIssues_WithLimit",
			path:  "/v1/ciBuildActions/action-1/issues",
			query: map[string]string{"limit": "40"},
			body:  `{"data":[{"type":"ciIssues","id":"issue-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiBuildActionIssues(ctx, "action-1", Limit[CiIssuesOption](40)))
			},
		},
		{
			name:  "GetCiMacOsVersionXcodeVersions_WithLimit",
			path:  "/v1/ciMacOsVersions/macos-1/xcodeVersions",
			query: map[string]string{"limit": "20"},
			body:  `{"data":[{"type":"ciXcodeVersions","id":"xcode-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiMacOsVersionXcodeVersions(ctx, "macos-1", Limit[CiXcodeVersionsOption](20)))
			},
		},
		{
			name:  "GetCiXcodeVersionMacOsVersions_WithLimit",
			path:  "/v1/ciXcodeVersions/xcode-1/macOsVersions",
			query: map[string]string{"limit": "15"},
			body:  `{"data":[{"type":"ciMacOsVersions","id":"macos-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiXcodeVersionMacOsVersions(ctx, "xcode-1", Limit[CiMacOsVersionsOption](15)))
			},
		},
		{
			name:  "GetBundleIDs_WithIdentifierFilter",
			path:  "/v1/bundleIds",
			query: map[string]string{"filter[identifier]": "com.example.app"},
			body:  `{"data":[{"type":"bundleIds","id":"bid-1","attributes":{"identifier":"com.example.app"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBundleIDs(ctx, WithBundleIDsFilterIdentifier("com.example.app")))
			},
		},
		{
			name:  "GetInAppPurchasesV2_WithLimit",
			path:  "/v1/apps/123/inAppPurchasesV2",
			query: map[string]string{"limit": "10"},
			body:  `{"data":[{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro","productId":"com.example.pro","inAppPurchaseType":"CONSUMABLE"}}]}`,
			call:  func(c *Client) error { return discardResult(c.GetInAppPurchasesV2(ctx, "123", Limit[IAPOption](10))) },
		},
		{
			name:  "GetInAppPurchasesV2_WithProductIDAndNameFilters",
			path:  "/v1/apps/123/inAppPurchasesV2",
			query: map[string]string{"filter[productId]": "com.example.pro", "filter[name]": "Pro"},
			body:  `{"data":[{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro","productId":"com.example.pro","inAppPurchaseType":"CONSUMABLE"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchasesV2(
					ctx,
					"123",
					WithIAPProductIDs([]string{"com.example.pro"}),
					WithIAPNames([]string{"Pro"}),
				))
			},
		},
		{
			name:  "GetInAppPurchasesV2_WithNextURLIgnoresLocalFilters",
			path:  "/v1/apps/123/inAppPurchasesV2",
			query: map[string]string{"cursor": "abc", "filter[productId]": "", "filter[name]": ""},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetInAppPurchasesV2(
					ctx,
					"123",
					WithIAPProductIDs([]string{"com.example.pro"}),
					WithIAPNames([]string{"Pro"}),
					NextURL[IAPOption]("https://api.appstoreconnect.apple.com/v1/apps/123/inAppPurchasesV2?cursor=abc"),
				))
			},
		},
		{
			name:  "GetBundleIDs_WithLimit",
			path:  "/v1/bundleIds",
			query: map[string]string{"limit": "10"},
			body:  `{"data":[{"type":"bundleIds","id":"b1","attributes":{"name":"Demo","identifier":"com.example.demo","platform":"IOS"}}]}`,
			call:  func(c *Client) error { return discardResult(c.GetBundleIDs(ctx, Limit[BundleIDsOption](10))) },
		},
		{
			name: "GetMerchantIDs_WithFilters",
			path: "/v1/merchantIds",
			query: map[string]string{
				"filter[name]":         "Example",
				"filter[identifier]":   "merchant.com.example",
				"sort":                 "name",
				"fields[merchantIds]":  "name,identifier",
				"fields[certificates]": "certificateType,serialNumber",
				"include":              "certificates",
				"limit[certificates]":  "10",
				"limit":                "5",
			},
			body: `{"data":[{"type":"merchantIds","id":"m1","attributes":{"name":"Example","identifier":"merchant.com.example"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetMerchantIDs(
					ctx,
					WithMerchantIDsFilterName("Example"),
					WithMerchantIDsFilterIdentifier("merchant.com.example"),
					WithMerchantIDsSort("name"),
					WithMerchantIDsFields([]string{"name", "identifier"}),
					WithMerchantIDsCertificateFields([]string{"certificateType", "serialNumber"}),
					WithMerchantIDsInclude([]string{"certificates"}),
					WithMerchantIDsCertificatesLimit(10),
					Limit[MerchantIDsOption](5),
				))
			},
		},
		{
			name: "GetMerchantIDCertificates_WithLimit",
			path: "/v1/merchantIds/m1/certificates",
			query: map[string]string{
				"filter[displayName]":     "Cert Name",
				"filter[certificateType]": "PASS_TYPE_ID",
				"filter[serialNumber]":    "SN123",
				"filter[id]":              "c1",
				"sort":                    "serialNumber",
				"fields[certificates]":    "serialNumber",
				"fields[passTypeIds]":     "identifier",
				"include":                 "passTypeId",
				"limit":                   "5",
			},
			body: `{"data":[{"type":"certificates","id":"c1","attributes":{"name":"Cert","certificateType":"APPLE_PAY"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetMerchantIDCertificates(
					ctx,
					"m1",
					WithMerchantIDCertificatesFilterDisplayName("Cert Name"),
					WithMerchantIDCertificatesFilterCertificateTypes("PASS_TYPE_ID"),
					WithMerchantIDCertificatesFilterSerialNumbers("SN123"),
					WithMerchantIDCertificatesFilterIDs("c1"),
					WithMerchantIDCertificatesSort("serialNumber"),
					WithMerchantIDCertificatesFields([]string{"serialNumber"}),
					WithMerchantIDCertificatesPassTypeFields([]string{"identifier"}),
					WithMerchantIDCertificatesInclude([]string{"passTypeId"}),
					Limit[MerchantIDCertificatesOption](5),
				))
			},
		},
		{
			name:  "GetMerchantIDCertificatesRelationships_WithLimit",
			path:  "/v1/merchantIds/m1/relationships/certificates",
			query: map[string]string{"limit": "5"},
			body:  `{"data":[{"type":"certificates","id":"c1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetMerchantIDCertificatesRelationships(ctx, "m1", Limit[LinkagesOption](5)))
			},
		},
		{
			name: "GetBundleIDCapabilities_SendsRequest",
			path: "/v1/bundleIds/b1/bundleIdCapabilities",
			body: `{"data":[{"type":"bundleIdCapabilities","id":"cap1","attributes":{"capabilityType":"ICLOUD"}}]}`,
			call: func(c *Client) error { return discardResult(c.GetBundleIDCapabilities(ctx, "b1")) },
		},
		{
			name:  "GetDevices_WithFilter",
			path:  "/v1/devices",
			query: map[string]string{"filter[platform]": "IOS,MAC_OS"},
			body:  `{"data":[{"type":"devices","id":"d1","attributes":{"name":"Device","udid":"UDID","platform":"IOS","status":"ENABLED"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetDevices(ctx, WithDevicesPlatforms([]string{"IOS", "MAC_OS"})))
			},
		},
		{
			name: "GetProfiles_WithFilter",
			path: "/v1/profiles",
			query: map[string]string{
				"filter[profileType]":  "IOS_APP_DEVELOPMENT,IOS_APP_STORE",
				"filter[profileState]": "ACTIVE,INVALID",
				"limit":                "5",
			},
			body: `{"data":[{"type":"profiles","id":"p1","attributes":{"name":"Profile","profileType":"IOS_APP_DEVELOPMENT"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetProfiles(
					ctx,
					WithProfilesTypes([]string{"IOS_APP_DEVELOPMENT", "IOS_APP_STORE"}),
					WithProfilesStates([]string{"ACTIVE", "INVALID"}),
					Limit[ProfilesOption](5),
				))
			},
		},
		{
			name:  "GetSubscriptions_WithProductIDAndNameFilters",
			path:  "/v1/subscriptionGroups/group-1/subscriptions",
			query: map[string]string{"filter[productId]": "com.example.sub.monthly", "filter[name]": "Monthly"},
			body:  `{"data":[{"type":"subscriptions","id":"sub-1","attributes":{"name":"Monthly","productId":"com.example.sub.monthly"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetSubscriptions(
					ctx,
					"group-1",
					WithSubscriptionsProductIDs([]string{"com.example.sub.monthly"}),
					WithSubscriptionsNames([]string{"Monthly"}),
				))
			},
		},
		{
			name:  "GetSubscriptions_WithNextURLIgnoresLocalFilters",
			path:  "/v1/subscriptionGroups/group-1/subscriptions",
			query: map[string]string{"cursor": "abc", "filter[productId]": "", "filter[name]": ""},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetSubscriptions(
					ctx,
					"group-1",
					WithSubscriptionsProductIDs([]string{"com.example.sub.monthly"}),
					WithSubscriptionsNames([]string{"Monthly"}),
					NextURL[SubscriptionsOption]("https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/subscriptions?cursor=abc"),
				))
			},
		},
		{
			name: "GetUsers_WithFiltersAndLimit",
			path: "/v1/users",
			query: map[string]string{
				"filter[username]": "user@example.com",
				"filter[roles]":    "DEVELOPER,APP_MANAGER",
				"limit":            "5",
			},
			body: `{"data":[{"type":"users","id":"user-1","attributes":{"username":"user@example.com","firstName":"Jane","lastName":"Doe","roles":["ADMIN"],"allAppsVisible":true,"provisioningAllowed":false}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetUsers(
					ctx,
					WithUsersEmail("user@example.com"),
					WithUsersRoles([]string{"developer", " app_manager "}),
					Limit[UsersOption](5),
				))
			},
		},
		{
			name: "GetUserVisibleApps_SendsRequest",
			path: "/v1/users/user-1/visibleApps",
			body: `{"data":[{"type":"apps","id":"app-1","attributes":{"name":"Demo","bundleId":"com.example.demo","sku":"SKU1"}}]}`,
			call: func(c *Client) error { return discardResult(c.GetUserVisibleApps(ctx, "user-1")) },
		},
		{
			name:  "GetUserVisibleAppsRelationships_SendsRequest",
			path:  "/v1/users/user-1/relationships/visibleApps",
			query: map[string]string{"limit": "7"},
			body:  `{"data":[{"type":"apps","id":"app-1"}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetUserVisibleAppsRelationships(ctx, "user-1", Limit[LinkagesOption](7)))
			},
		},
		{
			name:  "GetBetaAppReviewDetails_WithAppFilter",
			path:  "/v1/betaAppReviewDetails",
			query: map[string]string{"filter[app]": "app-1", "limit": "10"},
			body:  `{"data":[{"type":"betaAppReviewDetails","id":"detail-1","attributes":{"contactEmail":"dev@example.com"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetBetaAppReviewDetails(ctx, WithBetaAppReviewDetailsAppID("app-1"), Limit[BetaAppReviewDetailsOption](10)))
			},
		},
		{
			name: "GetDevices_WithFilters",
			path: "/v1/devices",
			query: map[string]string{
				"filter[udid]":     "UDID1,UDID2",
				"filter[platform]": "IOS",
				"filter[status]":   "ENABLED",
			},
			body: `{"data":[{"type":"devices","id":"device-1","attributes":{"udid":"UDID1","platform":"IOS","status":"ENABLED"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetDevices(
					ctx,
					WithDevicesUDIDs([]string{"UDID1", "UDID2"}),
					WithDevicesPlatforms([]string{"ios"}),
					WithDevicesFilterStatuses([]string{"enabled"}),
				))
			},
		},
		{
			name: "GetDevices_WithFiltersAndLimit",
			path: "/v1/devices",
			query: map[string]string{
				"filter[name]":     "My iPhone",
				"filter[platform]": "IOS",
				"filter[status]":   "ENABLED",
				"filter[udid]":     "UDID-1,UDID-2",
				"filter[id]":       "device-1",
				"sort":             "-name",
				"fields[devices]":  "name,udid",
				"limit":            "5",
			},
			body: `{"data":[{"type":"devices","id":"device-1","attributes":{"name":"My iPhone","platform":"IOS","udid":"UDID-1","status":"ENABLED"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetDevices(
					ctx,
					WithDevicesNames([]string{"My iPhone"}),
					WithDevicesPlatforms([]string{"IOS"}),
					WithDevicesStatus("ENABLED"),
					WithDevicesUDIDs([]string{"UDID-1", "UDID-2"}),
					WithDevicesIDs([]string{"device-1"}),
					WithDevicesSort("-name"),
					WithDevicesFields([]string{"name", "udid"}),
					Limit[DevicesOption](5),
				))
			},
		},
		{
			name: "GetAccessibilityDeclarations_WithFilters",
			path: "/v1/apps/app-1/accessibilityDeclarations",
			query: map[string]string{
				"filter[deviceFamily]":              "IPHONE,IPAD",
				"filter[state]":                     "DRAFT",
				"fields[accessibilityDeclarations]": "deviceFamily,state",
				"limit":                             "2",
			},
			body: `{"data":[{"type":"accessibilityDeclarations","id":"decl-1","attributes":{"deviceFamily":"IPHONE","state":"DRAFT"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAccessibilityDeclarations(
					ctx,
					"app-1",
					WithAccessibilityDeclarationsDeviceFamilies([]string{"iphone", "ipad"}),
					WithAccessibilityDeclarationsStates([]string{"draft"}),
					WithAccessibilityDeclarationsFields([]string{"deviceFamily", "state"}),
					Limit[AccessibilityDeclarationsOption](2),
				))
			},
		},
		{
			name: "GetAppStoreReviewAttachmentsForReviewDetail_WithFilters",
			path: "/v1/appStoreReviewDetails/detail-1/appStoreReviewAttachments",
			query: map[string]string{
				"fields[appStoreReviewAttachments]": "fileName,fileSize",
				"fields[appStoreReviewDetails]":     "contactEmail,notes",
				"include":                           "appStoreReviewDetail",
				"limit":                             "5",
			},
			body: `{"data":[{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf","fileSize":123}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppStoreReviewAttachmentsForReviewDetail(
					ctx,
					"detail-1",
					WithAppStoreReviewAttachmentsFields([]string{"fileName", "fileSize"}),
					WithAppStoreReviewAttachmentReviewDetailFields([]string{"contactEmail", "notes"}),
					WithAppStoreReviewAttachmentsInclude([]string{"appStoreReviewDetail"}),
					Limit[AppStoreReviewAttachmentsOption](5),
				))
			},
		},
		{
			name: "GetAppEncryptionDeclarationsForApp",
			path: "/v1/appEncryptionDeclarations",
			query: map[string]string{
				"filter[app]":                               "app-1",
				"filter[builds]":                            "build-1,build-2",
				"fields[appEncryptionDeclarations]":         "appDescription,exempt",
				"fields[appEncryptionDeclarationDocuments]": "fileName,fileSize",
				"include":       "app,builds",
				"limit":         "5",
				"limit[builds]": "10",
			},
			body: `{"data":[{"type":"appEncryptionDeclarations","id":"decl-1","attributes":{"appDescription":"Uses TLS"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppEncryptionDeclarations(
					ctx,
					"app-1",
					WithAppEncryptionDeclarationsBuildIDs([]string{"build-1", "build-2"}),
					WithAppEncryptionDeclarationsFields([]string{"appDescription", "exempt"}),
					WithAppEncryptionDeclarationsDocumentFields([]string{"fileName", "fileSize"}),
					WithAppEncryptionDeclarationsInclude([]string{"app", "builds"}),
					Limit[AppEncryptionDeclarationsOption](5),
					WithAppEncryptionDeclarationsBuildLimit(10),
				))
			},
		},
		{
			name: "GetAppEncryptionDeclarationsForAppResource",
			path: "/v1/apps/app-1/appEncryptionDeclarations",
			query: map[string]string{
				"filter[app]":                               "",
				"filter[builds]":                            "build-1,build-2",
				"fields[appEncryptionDeclarations]":         "appDescription,exempt",
				"fields[appEncryptionDeclarationDocuments]": "fileName,fileSize",
				"include":       "appEncryptionDeclarationDocument",
				"limit":         "5",
				"limit[builds]": "10",
			},
			body: `{"data":[{"type":"appEncryptionDeclarations","id":"decl-1","attributes":{"appDescription":"Uses TLS"}}]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppEncryptionDeclarationsForApp(
					ctx,
					"app-1",
					WithAppEncryptionDeclarationsBuildIDs([]string{"build-1", "build-2"}),
					WithAppEncryptionDeclarationsFields([]string{"appDescription", "exempt"}),
					WithAppEncryptionDeclarationsDocumentFields([]string{"fileName", "fileSize"}),
					WithAppEncryptionDeclarationsInclude([]string{"appEncryptionDeclarationDocument"}),
					Limit[AppEncryptionDeclarationsOption](5),
					WithAppEncryptionDeclarationsBuildLimit(10),
				))
			},
		},
		{
			name: "GetDiagnosticSignaturesForBuild",
			path: "/v1/builds/build-1/diagnosticSignatures",
			query: map[string]string{
				"filter[diagnosticType]":       "HANGS",
				"fields[diagnosticSignatures]": "diagnosticType,signature",
				"limit":                        "50",
			},
			body: `{"data":[{"type":"diagnosticSignatures","id":"diag-1"}],"links":{"self":"https://example.com"}}`,
			call: func(c *Client) error {
				return discardResult(c.GetDiagnosticSignaturesForBuild(
					ctx,
					"build-1",
					WithDiagnosticSignaturesDiagnosticTypes([]string{"HANGS"}),
					WithDiagnosticSignaturesFields([]string{"diagnosticType", "signature"}),
					Limit[DiagnosticSignaturesOption](50),
				))
			},
		},
		{
			name:  "GetAndroidToIosAppMappingDetails",
			path:  "/v1/apps/app-1/androidToIosAppMappingDetails",
			query: map[string]string{"fields[androidToIosAppMappingDetails]": "packageName", "limit": "20"},
			body:  `{"data":[{"type":"androidToIosAppMappingDetails","id":"map-1"}],"links":{"self":"https://example.com"}}`,
			call: func(c *Client) error {
				return discardResult(c.GetAndroidToIosAppMappingDetails(
					ctx,
					"app-1",
					WithAndroidToIosAppMappingDetailsFields([]string{"packageName"}),
					Limit[AndroidToIosAppMappingDetailsOption](20),
				))
			},
		},
		{
			name:    "ListBetaGroupsGlobal_NoOptions",
			path:    "/v1/betaGroups",
			noQuery: true,
			body:    `{"data":[]}`,
			call:    func(c *Client) error { return discardResult(c.ListBetaGroups(ctx)) },
		},
		{
			name:  "ListBetaBuildLocalizationsGlobal_WithLocaleFilter",
			path:  "/v1/betaBuildLocalizations",
			query: map[string]string{"filter[locale]": "en-US,ja"},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.ListBetaBuildLocalizations(ctx, WithBetaBuildLocalizationLocales([]string{"en-US", "ja"})))
			},
		},
		{
			name:  "ListBetaBuildLocalizationsGlobal_WithBuildFilter",
			path:  "/v1/betaBuildLocalizations",
			query: map[string]string{"filter[build]": "build-1,build-2"},
			body:  `{"data":[]}`,
			call: func(c *Client) error {
				return discardResult(c.ListBetaBuildLocalizations(ctx, WithBetaBuildLocalizationBuildIDs([]string{"build-1", "build-2"})))
			},
		},
		{
			name: "ListReviewSubmissionsGlobal_WithFilters",
			path: "/v1/reviewSubmissions",
			query: map[string]string{
				"filter[app]":      "app-1",
				"filter[platform]": "IOS",
				"filter[state]":    "READY_FOR_REVIEW",
			},
			body: `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions"}}`,
			call: func(c *Client) error {
				return discardResult(c.ListReviewSubmissions(
					ctx,
					WithReviewSubmissionsApps([]string{"app-1"}),
					WithReviewSubmissionsPlatforms([]string{"IOS"}),
					WithReviewSubmissionsStates([]string{"READY_FOR_REVIEW"}),
				))
			},
		},
	})
}

func TestGetEndpoints_SendRequest(t *testing.T) {
	ctx := context.Background()
	runEndpointRequestCases(t, http.MethodGet, http.StatusOK, []endpointRequestCase{
		{
			name: "GetApp",
			path: "/v1/apps/123",
			body: `{"data":{"type":"apps","id":"123","attributes":{"name":"Demo","bundleId":"com.example.demo","sku":"SKU1"}}}`,
			call: func(c *Client) error { return discardResult(c.GetApp(ctx, "123")) },
		},
		{
			name: "GetAppStoreVersion_WithCompoundReadOptions",
			path: "/v1/appStoreVersions/1",
			query: map[string]string{
				"include":                             "appStoreVersionLocalizations,build,appStoreReviewDetail",
				"limit[appStoreVersionLocalizations]": "50",
			},
			body: `{"data":{"type":"appStoreVersions","id":"1"},"included":[]}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppStoreVersion(
					ctx,
					"1",
					WithAppStoreVersionInclude([]string{"appStoreVersionLocalizations", "build", "appStoreReviewDetail"}),
					WithAppStoreVersionLocalizationsIncludeLimit(50),
				))
			},
		},
		{
			name: "GetAppStoreVersionBuild",
			path: "/v1/appStoreVersions/1/build",
			body: `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"1.0.0","uploadedDate":"2026-01-20T00:00:00Z"}}}`,
			call: func(c *Client) error { return discardResult(c.GetAppStoreVersionBuild(ctx, "1")) },
		},
		{
			name: "GetAppStoreVersionSubmissionForVersion",
			path: "/v1/appStoreVersions/VERSION_123/appStoreVersionSubmission",
			body: `{"data":{"type":"appStoreVersionSubmissions","id":"SUBMIT_123","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"VERSION_123"}}}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppStoreVersionSubmissionForVersion(ctx, "VERSION_123"))
			},
		},
		{
			name: "GetBuildAppStoreVersion_ByBuildID",
			path: "/v1/builds/123/appStoreVersion",
			body: `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0"}}}`,
			call: func(c *Client) error { return discardResult(c.GetBuildAppStoreVersion(ctx, "123")) },
		},
		{
			name: "GetAppStoreVersionLocalization_ByID",
			path: "/v1/appStoreVersionLocalizations/loc-1",
			body: `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}}`,
			call: func(c *Client) error { return discardResult(c.GetAppStoreVersionLocalization(ctx, "loc-1")) },
		},
		{
			name: "GetBetaBuildLocalization_ByID",
			path: "/v1/betaBuildLocalizations/loc-1",
			body: `{"data":{"type":"betaBuildLocalizations","id":"loc-1","attributes":{"locale":"en-US"}}}`,
			call: func(c *Client) error { return discardResult(c.GetBetaBuildLocalization(ctx, "loc-1")) },
		},
		{
			name: "GetAgeRatingDeclarationForAppInfo",
			path: "/v1/appInfos/info-1/ageRatingDeclaration",
			body: `{"data":{"type":"ageRatingDeclarations","id":"age-1","attributes":{"gambling":false}}}`,
			call: func(c *Client) error { return discardResult(c.GetAgeRatingDeclarationForAppInfo(ctx, "info-1")) },
		},
		{
			name: "GetCustomerReview_SendsRequest",
			path: "/v1/customerReviews/review-1",
			body: `{"data":{"type":"customerReviews","id":"review-1","attributes":{"rating":5,"title":"Great","body":"Nice","reviewerNickname":"Tester","createdDate":"2026-01-20T00:00:00Z","territory":"US"}}}`,
			call: func(c *Client) error { return discardResult(c.GetCustomerReview(ctx, "review-1")) },
		},
		{
			name: "GetCiProductApp",
			path: "/v1/ciProducts/prod-1/app",
			body: `{"data":{"type":"apps","id":"app-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetCiProductApp(ctx, "prod-1")) },
		},
		{
			name: "GetScmRepository",
			path: "/v1/scmRepositories/repo-1",
			body: `{"data":{"type":"scmRepositories","id":"repo-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetScmRepository(ctx, "  repo-1  ")) },
		},
		{
			name:  "GetCiBuildRun_WithIncludeAndFields",
			path:  "/v1/ciBuildRuns/run-1",
			query: map[string]string{"include": "workflow,pullRequest", "fields[ciBuildRuns]": "workflow,pullRequest"},
			body:  `{"data":{"type":"ciBuildRuns","id":"run-1","attributes":{"number":1}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetCiBuildRun(
					ctx,
					"run-1",
					WithCiBuildRunInclude("workflow", "pullRequest"),
					WithCiBuildRunFields("workflow", "pullRequest"),
				))
			},
		},
		{
			name: "GetCiBuildActionBuildRun",
			path: "/v1/ciBuildActions/action-1/buildRun",
			body: `{"data":{"type":"ciBuildRuns","id":"run-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetCiBuildActionBuildRun(ctx, "action-1")) },
		},
		{
			name: "GetCiArtifact",
			path: "/v1/ciArtifacts/art-1",
			body: `{"data":{"type":"ciArtifacts","id":"art-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetCiArtifact(ctx, "art-1")) },
		},
		{
			name: "GetCiTestResult",
			path: "/v1/ciTestResults/test-1",
			body: `{"data":{"type":"ciTestResults","id":"test-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetCiTestResult(ctx, "test-1")) },
		},
		{
			name: "GetCiIssue",
			path: "/v1/ciIssues/issue-1",
			body: `{"data":{"type":"ciIssues","id":"issue-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetCiIssue(ctx, "issue-1")) },
		},
		{
			name: "GetCiMacOsVersion",
			path: "/v1/ciMacOsVersions/macos-1",
			body: `{"data":{"type":"ciMacOsVersions","id":"macos-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetCiMacOsVersion(ctx, "macos-1")) },
		},
		{
			name: "GetCiXcodeVersion",
			path: "/v1/ciXcodeVersions/xcode-1",
			body: `{"data":{"type":"ciXcodeVersions","id":"xcode-1"}}`,
			call: func(c *Client) error { return discardResult(c.GetCiXcodeVersion(ctx, "xcode-1")) },
		},
		{
			name: "GetMerchantID_SendsRequest",
			path: "/v1/merchantIds/m1",
			query: map[string]string{
				"fields[merchantIds]":  "name",
				"fields[certificates]": "certificateType",
				"include":              "certificates",
				"limit[certificates]":  "5",
			},
			body: `{"data":{"type":"merchantIds","id":"m1","attributes":{"name":"Example","identifier":"merchant.com.example"}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetMerchantID(
					ctx,
					"m1",
					WithMerchantIDsFields([]string{"name"}),
					WithMerchantIDsCertificateFields([]string{"certificateType"}),
					WithMerchantIDsInclude([]string{"certificates"}),
					WithMerchantIDsCertificatesLimit(5),
				))
			},
		},
		{
			name: "GetInAppPurchaseV2",
			path: "/v2/inAppPurchases/iap-1",
			body: `{"data":{"type":"inAppPurchases","id":"iap-1","attributes":{"name":"Pro","productId":"com.example.pro","inAppPurchaseType":"CONSUMABLE"}}}`,
			call: func(c *Client) error { return discardResult(c.GetInAppPurchaseV2(ctx, "iap-1")) },
		},
		{
			name:  "GetUser_WithInclude",
			path:  "/v1/users/user-1",
			query: map[string]string{"include": "visibleApps"},
			body:  `{"data":{"type":"users","id":"user-1","attributes":{"username":"user@example.com","firstName":"Jane","lastName":"Doe","roles":["ADMIN"],"allAppsVisible":true,"provisioningAllowed":false}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetUser(ctx, "user-1", WithUsersInclude([]string{"visibleApps"})))
			},
		},
		{
			name:  "GetDevice_WithFields",
			path:  "/v1/devices/device-1",
			query: map[string]string{"fields[devices]": "name,udid"},
			body:  `{"data":{"type":"devices","id":"device-1","attributes":{"name":"My iPhone","platform":"IOS","udid":"UDID-1","status":"ENABLED"}}}`,
			call:  func(c *Client) error { return discardResult(c.GetDevice(ctx, "device-1", []string{"name", "udid"})) },
		},
		{
			name:  "GetAccessibilityDeclaration_WithFields",
			path:  "/v1/accessibilityDeclarations/decl-1",
			query: map[string]string{"fields[accessibilityDeclarations]": "deviceFamily,state"},
			body:  `{"data":{"type":"accessibilityDeclarations","id":"decl-1","attributes":{"deviceFamily":"IPHONE"}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetAccessibilityDeclaration(ctx, "decl-1", []string{"deviceFamily", "state"}))
			},
		},
		{
			name: "GetAppStoreReviewAttachment_WithFields",
			path: "/v1/appStoreReviewAttachments/att-1",
			query: map[string]string{
				"fields[appStoreReviewAttachments]": "fileName,fileSize",
				"include":                           "appStoreReviewDetail",
			},
			body: `{"data":{"type":"appStoreReviewAttachments","id":"att-1","attributes":{"fileName":"review.pdf"}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppStoreReviewAttachment(
					ctx,
					"att-1",
					WithAppStoreReviewAttachmentsFields([]string{"fileName", "fileSize"}),
					WithAppStoreReviewAttachmentsInclude([]string{"appStoreReviewDetail"}),
				))
			},
		},
		{
			name: "GetAppEncryptionDeclaration",
			path: "/v1/appEncryptionDeclarations/decl-1",
			query: map[string]string{
				"fields[appEncryptionDeclarations]":         "appDescription,exempt",
				"fields[appEncryptionDeclarationDocuments]": "fileName,fileSize",
				"include":       "appEncryptionDeclarationDocument",
				"limit[builds]": "20",
			},
			body: `{"data":{"type":"appEncryptionDeclarations","id":"decl-1","attributes":{"appDescription":"Uses TLS"}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppEncryptionDeclaration(
					ctx,
					"decl-1",
					WithAppEncryptionDeclarationsFields([]string{"appDescription", "exempt"}),
					WithAppEncryptionDeclarationsDocumentFields([]string{"fileName", "fileSize"}),
					WithAppEncryptionDeclarationsInclude([]string{"appEncryptionDeclarationDocument"}),
					WithAppEncryptionDeclarationsBuildLimit(20),
				))
			},
		},
		{
			name:  "GetAppEncryptionDeclarationDocument",
			path:  "/v1/appEncryptionDeclarationDocuments/doc-1",
			query: map[string]string{"fields[appEncryptionDeclarationDocuments]": "fileName,fileSize"},
			body:  `{"data":{"type":"appEncryptionDeclarationDocuments","id":"doc-1","attributes":{"fileName":"export.pdf"}}}`,
			call: func(c *Client) error {
				return discardResult(c.GetAppEncryptionDeclarationDocument(ctx, "doc-1", []string{"fileName", "fileSize"}))
			},
		},
		{
			name:  "GetAndroidToIosAppMappingDetail",
			path:  "/v1/androidToIosAppMappingDetails/map-1",
			query: map[string]string{"fields[androidToIosAppMappingDetails]": "packageName", "limit": ""},
			body:  `{"data":{"type":"androidToIosAppMappingDetails","id":"map-1"},"links":{"self":"https://example.com"}}`,
			call: func(c *Client) error {
				return discardResult(c.GetAndroidToIosAppMappingDetail(
					ctx,
					"map-1",
					WithAndroidToIosAppMappingDetailsFields([]string{"packageName"}),
					Limit[AndroidToIosAppMappingDetailsOption](20),
				))
			},
		},
		{
			name: "GetPromotedPurchase_SendsRequest",
			path: "/v1/promotedPurchases/promo-1",
			body: `{"data":{"type":"promotedPurchases","id":"promo-1","attributes":{"visibleForAllUsers":true,"enabled":false}}}`,
			call: func(c *Client) error { return discardResult(c.GetPromotedPurchase(ctx, "promo-1")) },
		},
	})
}

func TestDeleteEndpoints_SendRequest(t *testing.T) {
	ctx := context.Background()
	runEndpointRequestCases(t, http.MethodDelete, http.StatusNoContent, []endpointRequestCase{
		{
			name: "DeleteAppStoreVersionLocalization_SendsRequest",
			path: "/v1/appStoreVersionLocalizations/loc-1",
			call: func(c *Client) error { return c.DeleteAppStoreVersionLocalization(ctx, "loc-1") },
		},
		{
			name: "DeleteBetaBuildLocalization_SendsRequest",
			path: "/v1/betaBuildLocalizations/loc-1",
			call: func(c *Client) error { return c.DeleteBetaBuildLocalization(ctx, "loc-1") },
		},
		{
			name: "DeleteAppScreenshotSet",
			path: "/v1/appScreenshotSets/SET_123",
			call: func(c *Client) error { return c.DeleteAppScreenshotSet(ctx, "SET_123") },
		},
		{
			name: "DeleteAppScreenshot",
			path: "/v1/appScreenshots/SHOT_123",
			call: func(c *Client) error { return c.DeleteAppScreenshot(ctx, "SHOT_123") },
		},
		{
			name: "DeleteAppPreviewSet",
			path: "/v1/appPreviewSets/SET_123",
			call: func(c *Client) error { return c.DeleteAppPreviewSet(ctx, "SET_123") },
		},
		{
			name: "DeleteAppPreview",
			path: "/v1/appPreviews/PREVIEW_123",
			call: func(c *Client) error { return c.DeleteAppPreview(ctx, "PREVIEW_123") },
		},
		{
			name: "DeleteAppStoreVersionSubmission",
			path: "/v1/appStoreVersionSubmissions/SUBMIT_123",
			call: func(c *Client) error { return c.DeleteAppStoreVersionSubmission(ctx, "SUBMIT_123") },
		},
	})
}

func TestGetEndpoints_ReturnsAPIError(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client) error
	}{
		{
			name: "apps",
			call: func(c *Client) error {
				_, err := c.GetApps(context.Background())
				return err
			},
		},
		{
			name: "builds",
			call: func(c *Client) error {
				_, err := c.GetBuilds(context.Background(), "123")
				return err
			},
		},
		{
			name: "feedback",
			call: func(c *Client) error {
				_, err := c.GetFeedback(context.Background(), "123")
				return err
			},
		},
		{
			name: "crashes",
			call: func(c *Client) error {
				_, err := c.GetCrashes(context.Background(), "123")
				return err
			},
		},
		{
			name: "reviews",
			call: func(c *Client) error {
				_, err := c.GetReviews(context.Background(), "123")
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := jsonResponse(http.StatusForbidden, `{"errors":[{"code":"FORBIDDEN","title":"Forbidden","detail":"not allowed"}]}`)
			client := newTestClient(t, nil, response)
			err := tt.call(client)
			if err == nil {
				t.Fatal("expected error")
			}
			if !errors.Is(err, ErrForbidden) {
				t.Fatalf("expected forbidden error, got %v", err)
			}
		})
	}
}

func TestGetEndpoints_ReturnsParseError(t *testing.T) {
	tests := []struct {
		name string
		call func(*Client) error
	}{
		{
			name: "apps",
			call: func(c *Client) error {
				_, err := c.GetApps(context.Background())
				return err
			},
		},
		{
			name: "builds",
			call: func(c *Client) error {
				_, err := c.GetBuilds(context.Background(), "123")
				return err
			},
		},
		{
			name: "feedback",
			call: func(c *Client) error {
				_, err := c.GetFeedback(context.Background(), "123")
				return err
			},
		},
		{
			name: "crashes",
			call: func(c *Client) error {
				_, err := c.GetCrashes(context.Background(), "123")
				return err
			},
		},
		{
			name: "reviews",
			call: func(c *Client) error {
				_, err := c.GetReviews(context.Background(), "123")
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := jsonResponse(http.StatusOK, `{"data":[}`)
			client := newTestClient(t, nil, response)
			err := tt.call(client)
			if err == nil {
				t.Fatal("expected error")
			}
			if _, ok := errors.AsType[*json.SyntaxError](err); !ok {
				t.Fatalf("expected JSON parse error, got %v", err)
			}
		})
	}
}
