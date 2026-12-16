package cmdtest

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestAlternativeDistributionPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"alternative-distribution", "domains", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/alternativeDistributionDomains?cursor=AQ&limit=200",
			dataType: "alternativeDistributionDomains",
			deps:     true,
		},
		{
			args:     []string{"alternative-distribution", "keys", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/alternativeDistributionKeys?cursor=AQ&limit=200",
			dataType: "alternativeDistributionKeys",
			deps:     true,
		},
		{
			args:     []string{"alternative-distribution", "packages", "versions", "list", "--package-id", "pkg-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/alternativeDistributionPackages/pkg-1/versions?cursor=AQ&limit=200",
			dataType: "alternativeDistributionPackageVersions",
			deps:     true,
		},
		{
			args:     []string{"alternative-distribution", "packages", "versions", "deltas", "--version-id", "ver-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/alternativeDistributionPackageVersions/ver-1/deltas?cursor=AQ&limit=200",
			dataType: "alternativeDistributionPackageDeltas",
			deps:     true,
		},
		{
			args:     []string{"alternative-distribution", "packages", "versions", "variants", "--version-id", "ver-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/alternativeDistributionPackageVersions/ver-1/variants?cursor=AQ&limit=200",
			dataType: "alternativeDistributionPackageVariants",
			deps:     true,
		},
	})
}

func TestAnalyticsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"analytics", "requests"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/123456789/analyticsReportRequests?cursor=AQ&limit=200",
			dataType: "analyticsReportRequests",
			deps:     true,
		},
		{
			args:     []string{"analytics", "requests", "--app", "123456789"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/123456789/analyticsReportRequests?cursor=AQ&limit=200",
			dataType: "analyticsReportRequests",
			deps:     true,
		},
		{
			args:     []string{"analytics", "instances", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/analyticsReportInstances/instance-1/relationships/segments?cursor=AQ&limit=200",
			dataType: "analyticsReportSegments",
			deps:     true,
		},
		{
			args:     []string{"analytics", "reports", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/analyticsReports/report-1/relationships/instances?cursor=AQ&limit=200",
			dataType: "analyticsReportInstances",
			deps:     true,
		},
	})
}

func TestAnalyticsReportsRelationshipsAcceptsPrefixedReportID(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const reportID = "r39-11111111-1111-1111-1111-111111111111"
	const expectedPath = "/v1/analyticsReports/" + reportID + "/relationships/instances"

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET(expectedPath), asctest.JSON(http.StatusOK, `{"data":[{"type":"analyticsReportInstances","id":"inst-1"}],"links":{}}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), "analytics", "reports", "links", "--report-id", reportID)

	if runErr != nil {
		t.Fatalf("run error: %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"inst-1"`) {
		t.Fatalf("expected output to contain instance ID, got %q", stdout)
	}
}

func TestAnalyticsViewPaginateFromNextFollowsReportPages(t *testing.T) {
	t.Run("cursor only", func(t *testing.T) {
		testAnalyticsViewPaginateFromNext(t)
	})
	t.Run("with matching request id", func(t *testing.T) {
		testAnalyticsViewPaginateFromNext(t, "--request-id", analyticsUsageExitRequestID)
	})
}

func testAnalyticsViewPaginateFromNext(t *testing.T, requestArgs ...string) {
	t.Helper()
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const (
		reportsURL         = "https://api.appstoreconnect.apple.com/v1/analyticsReportRequests/" + analyticsUsageExitRequestID + "/reports"
		firstReportsURL    = reportsURL + "?cursor=AQ&limit=200"
		secondReportsURL   = reportsURL + "?cursor=BQ&limit=200"
		firstInstancesURL  = "https://api.appstoreconnect.apple.com/v1/analyticsReports/analytics-report-next-1/instances?limit=200"
		secondInstancesURL = "https://api.appstoreconnect.apple.com/v1/analyticsReports/analytics-report-next-2/instances?limit=200"
	)

	bodies := map[string]string{
		firstReportsURL:    `{"data":[{"type":"analyticsReports","id":"analytics-report-next-1","attributes":{"name":"Retention","category":"APP_USAGE","granularity":"DAILY"}}],"links":{"first":"` + reportsURL + `","prev":"` + reportsURL + `?cursor=9w","next":"` + secondReportsURL + `"}}`,
		secondReportsURL:   `{"data":[{"type":"analyticsReports","id":"analytics-report-next-2","attributes":{"name":"Acquisition","category":"APP_STORE","granularity":"DAILY"}}],"links":{"next":""}}`,
		firstInstancesURL:  `{"data":[{"type":"analyticsReportInstances","id":"analytics-instance-next-1","attributes":{"reportDate":"2024-01-01","processingDate":"2024-01-02T00:00:00Z","granularity":"DAILY","version":"1"}}],"links":{"next":""}}`,
		secondInstancesURL: `{"data":[{"type":"analyticsReportInstances","id":"analytics-instance-next-2","attributes":{"reportDate":"2024-01-03","processingDate":"2024-01-04T00:00:00Z","granularity":"DAILY","version":"1"}}],"links":{"next":""}}`,
	}

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/analyticsReportRequests/"+analyticsUsageExitRequestID+"/reports", "cursor=AQ", "limit=200"), asctest.JSON(http.StatusOK, bodies[firstReportsURL]))
	reg.Register(asctest.GET("/v1/analyticsReportRequests/"+analyticsUsageExitRequestID+"/reports", "cursor=BQ", "limit=200"), asctest.JSON(http.StatusOK, bodies[secondReportsURL]))
	reg.Register(asctest.GET("/v1/analyticsReports/analytics-report-next-1/instances", "limit=200"), asctest.JSON(http.StatusOK, bodies[firstInstancesURL]))
	reg.Register(asctest.GET("/v1/analyticsReports/analytics-report-next-2/instances", "limit=200"), asctest.JSON(http.StatusOK, bodies[secondInstancesURL]))
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), append([]string{"analytics", "view", "--paginate", "--next", firstReportsURL}, requestArgs...)...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	requests := reg.Requests()
	if requestCount := len(requests); requestCount != 4 {
		t.Fatalf("request count = %d, want 4", requestCount)
	}
	seen := make(map[string]int, len(requests))
	for _, req := range requests {
		seen[req.URL.String()]++
	}
	for url, count := range seen {
		if count != 1 {
			t.Fatalf("%s fetched %d times, want 1", url, count)
		}
	}
	for _, link := range []string{
		`"first":"` + reportsURL + `"`,
		`"prev":"` + reportsURL + `?cursor=9w"`,
	} {
		if !strings.Contains(stdout, link) {
			t.Fatalf("expected output to contain %q, got %q", link, stdout)
		}
	}
	for _, id := range []string{
		"analytics-report-next-1",
		"analytics-report-next-2",
		"analytics-instance-next-1",
		"analytics-instance-next-2",
	} {
		if !strings.Contains(stdout, `"id":"`+id+`"`) {
			t.Fatalf("expected output to contain %q, got %q", id, stdout)
		}
	}
}

func TestBundleIDsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"bundle-ids", "list"}, wantErr: "bundle-ids list: --next", deps: true},
		{args: []string{"bundle-ids", "capabilities", "list"}, wantErr: "bundle-ids capabilities list: --next", deps: true},
		{args: []string{"bundle-ids", "profiles", "list"}, wantErr: "bundle-ids profiles list: --next", deps: true},
	})
}

func TestBundleIDsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"bundle-ids", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/bundleIds?cursor=AQ&limit=200",
			dataType: "bundleIds",
			deps:     true,
		},
		{
			args:     []string{"bundle-ids", "capabilities", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/bundleIds/bundle-1/bundleIdCapabilities?cursor=AQ",
			dataType: "bundleIdCapabilities",
			deps:     true,
		},
		{
			args:     []string{"bundle-ids", "profiles", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/bundleIds/bundle-1/profiles?cursor=AQ&limit=200",
			dataType: "profiles",
			deps:     true,
		},
	})
}

func TestIAPListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"iap", "offer-codes", "custom-codes", "list"}, wantErr: "iap offer-codes custom-codes list: --next"},
		{args: []string{"iap", "offer-codes", "one-time-codes", "list"}, wantErr: "iap offer-codes one-time-codes list: --next"},
		{args: []string{"iap", "pricing", "price-points", "list"}, wantErr: "iap pricing price-points list: --next"},
		{args: []string{"iap", "pricing", "schedules", "automatic-prices"}, wantErr: "iap pricing schedules automatic-prices: --next"},
		{args: []string{"iap", "pricing", "schedules", "manual-prices"}, wantErr: "iap pricing schedules manual-prices: --next"},
		{args: []string{"iap", "pricing", "availabilities", "available-territories"}, wantErr: "iap pricing availabilities available-territories: --next"},
	})
}

func TestIAPListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"iap", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/inAppPurchasesV2?cursor=AQ&limit=200",
			dataType: "inAppPurchases",
		},
		{
			args:     []string{"iap", "offer-codes", "custom-codes", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/inAppPurchaseOfferCodes/offer-1/customCodes?cursor=AQ&limit=200",
			dataType: "inAppPurchaseOfferCodeCustomCodes",
		},
		{
			args:     []string{"iap", "offer-codes", "one-time-codes", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/inAppPurchaseOfferCodes/offer-1/oneTimeUseCodes?cursor=AQ&limit=200",
			dataType: "inAppPurchaseOfferCodeOneTimeUseCodes",
		},
		{
			args:     []string{"iap", "offer-codes", "prices"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/inAppPurchaseOfferCodes/offer-1/prices?cursor=AQ&fields%5BinAppPurchaseOfferPrices%5D=territory%2CpricePoint&include=territory%2CpricePoint&limit=200",
			dataType: "inAppPurchaseOfferPrices",
		},
		{
			args:     []string{"iap", "pricing", "price-points", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/inAppPurchases/iap-1/pricePoints?cursor=AQ&limit=200",
			dataType: "inAppPurchasePricePoints",
		},
		{
			args:     []string{"iap", "pricing", "schedules", "automatic-prices"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/inAppPurchasePriceSchedules/schedule-1/automaticPrices?cursor=AQ&limit=200",
			dataType: "inAppPurchasePrices",
		},
		{
			args:     []string{"iap", "pricing", "schedules", "manual-prices"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/inAppPurchasePriceSchedules/schedule-1/manualPrices?cursor=AQ&limit=200",
			dataType: "inAppPurchasePrices",
		},
		{
			args:     []string{"iap", "pricing", "availabilities", "available-territories"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/inAppPurchaseAvailabilities/availability-1/availableTerritories?cursor=AQ&limit=200",
			dataType: "territories",
		},
	})
}

func TestSandboxReviewsPromotedListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"sandbox", "list"}, wantErr: "sandbox list: --next", deps: true},
		{args: []string{"subscriptions", "promoted-purchases", "list"}, wantErr: "subscriptions promoted-purchases list: --next", deps: true},
		{args: []string{"reviews", "list"}, wantErr: "reviews list: --next", deps: true},
		{args: []string{"reviews", "summarizations"}, wantErr: "reviews summarizations: --next", deps: true},
	})
}

func TestSandboxReviewsPromotedListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"sandbox", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v2/sandboxTesters?cursor=AQ&limit=200",
			dataType: "sandboxTesters",
			deps:     true,
		},
		{
			args:     []string{"reviews", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/customerReviews?cursor=AQ&limit=200",
			dataType: "customerReviews",
		},
		{
			args:     []string{"reviews", "summarizations"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/customerReviewSummarizations?cursor=AQ&limit=200",
			dataType: "customerReviewSummarizations",
		},
	})
}

func TestPromotedPurchasesListPaginateFromNextWithoutApp(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const firstURL = "https://api.appstoreconnect.apple.com/v1/apps/app-1/promotedPurchases?cursor=AQ&limit=200"
	const secondURL = "https://api.appstoreconnect.apple.com/v1/apps/app-1/promotedPurchases?cursor=BQ&limit=200"

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/app-1/promotedPurchases", "cursor=AQ", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"promotedPurchases","id":"promo-next-1","relationships":{"subscription":{"data":{"type":"subscriptions","id":"sub-next-1"}}}}],"links":{"next":"`+secondURL+`"}}`))
	reg.Register(asctest.GET("/v1/apps/app-1/promotedPurchases", "cursor=BQ", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"promotedPurchases","id":"promo-next-2","relationships":{"subscription":{"data":{"type":"subscriptions","id":"sub-next-2"}}}}],"links":{"next":""}}`))

	stdout, stderr, err := runCommand(t, []string{"subscriptions", "promoted-purchases", "list", "--paginate", "--next", firstURL})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"promo-next-1"`) || !strings.Contains(stdout, `"id":"promo-next-2"`) {
		t.Fatalf("expected paginated promoted purchases in output, got %q", stdout)
	}
}

func TestSubscriptionsListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"subscriptions", "pricing", "price-points", "list"}, wantErr: "subscriptions pricing price-points list: --next"},
		{args: []string{"subscriptions", "pricing", "availability", "available-territories"}, wantErr: "subscriptions pricing availability available-territories: --next"},
		{args: []string{"subscriptions", "groups", "list"}, wantErr: "subscriptions groups list: --next"},
		{args: []string{"subscriptions", "offers", "introductory", "list"}, wantErr: "subscriptions offers introductory list: --next"},
		{args: []string{"subscriptions", "list"}, wantErr: "subscriptions list: --next"},
		{args: []string{"subscriptions", "offers", "offer-codes", "custom-codes", "list"}, wantErr: "subscriptions offers offer-codes custom-codes list: --next"},
		{args: []string{"subscriptions", "offers", "offer-codes", "one-time-codes", "list"}, wantErr: "subscriptions offers offer-codes one-time-codes list: --next"},
		{args: []string{"subscriptions", "offers", "offer-codes", "prices"}, wantErr: "subscriptions offers offer-codes prices: --next"},
		{args: []string{"subscriptions", "pricing", "prices", "list"}, wantErr: "subscriptions pricing prices list: --next"},
		{args: []string{"subscriptions", "offers", "promotional", "list"}, wantErr: "subscriptions offers promotional list: --next"},
		{args: []string{"subscriptions", "offers", "promotional", "prices"}, wantErr: "subscriptions offers promotional prices: --next"},
	})
}

func TestSubscriptionsListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"subscriptions", "pricing", "availability", "available-territories"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptionAvailabilities/avail-1/availableTerritories?cursor=AQ&limit=200",
			dataType: "territories",
		},
		{
			args:     []string{"subscriptions", "offers", "introductory", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptions/sub-1/introductoryOffers?cursor=AQ&limit=200",
			dataType: "subscriptionIntroductoryOffers",
		},
		{
			args:     []string{"subscriptions", "offers", "offer-codes", "custom-codes", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptionOfferCodes/offer-1/customCodes?cursor=AQ&limit=200",
			dataType: "subscriptionOfferCodeCustomCodes",
		},
		{
			args:     []string{"subscriptions", "offers", "offer-codes", "one-time-codes", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptionOfferCodes/offer-1/oneTimeUseCodes?cursor=AQ&limit=200",
			dataType: "subscriptionOfferCodeOneTimeUseCodes",
		},
		{
			args:     []string{"subscriptions", "offers", "offer-codes", "prices"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptionOfferCodes/offer-1/prices?cursor=AQ&limit=200",
			dataType: "subscriptionOfferCodePrices",
		},
		{
			args:     []string{"subscriptions", "pricing", "prices", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptions/sub-1/prices?cursor=AQ&limit=200",
			dataType: "subscriptionPrices",
		},
		{
			args:     []string{"subscriptions", "offers", "promotional", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptions/sub-1/promotionalOffers?cursor=AQ&limit=200",
			dataType: "subscriptionPromotionalOffers",
		},
		{
			args:     []string{"subscriptions", "offers", "promotional", "prices"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptionPromotionalOffers/offer-1/prices?cursor=AQ&limit=200",
			dataType: "subscriptionPromotionalOfferPrices",
		},
		{
			args:     []string{"subscriptions", "groups", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/subscriptionGroups?cursor=AQ&limit=200",
			dataType: "subscriptionGroups",
			env:      map[string]string{"ASC_APP_ID": "ambient-app"},
		},
		{
			args:     []string{"subscriptions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/subscriptionGroups/group-1/subscriptions?cursor=AQ&limit=200",
			dataType: "subscriptions",
			env:      map[string]string{"ASC_APP_ID": "ambient-app"},
		},
	})
}

func TestTestFlightListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"testflight", "testers", "apps", "list"}, wantErr: "testflight testers apps list: --next", deps: true},
		{args: []string{"testflight", "testers", "groups", "list"}, wantErr: "testflight testers groups list: --next", deps: true},
		{args: []string{"testflight", "testers", "builds", "list"}, wantErr: "testflight testers builds list: --next", deps: true},
		{args: []string{"testflight", "testers", "metrics"}, wantErr: "testflight testers metrics: --next", deps: true},
		{args: []string{"testflight", "metrics", "app-testers"}, wantErr: "testflight metrics app-testers: --next", deps: true},
		{args: []string{"testflight", "review", "view"}, wantErr: "testflight review view: --next", deps: true},
	})
}

func TestTestFlightListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"testflight", "groups", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaGroups?cursor=AQ&limit=200",
			dataType: "betaGroups",
		},
		{
			args:     []string{"testflight", "testers", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaTesters?cursor=AQ&limit=200",
			dataType: "betaTesters",
		},
		{
			args:     []string{"testflight", "groups", "links", "view", "--group-id", "group-1", "--type", "betaTesters"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaGroups/group-1/relationships/betaTesters?cursor=AQ&limit=200",
			dataType: "betaTesters",
		},
		{
			args:     []string{"testflight", "testers", "links", "view", "--tester-id", "tester-1", "--type", "apps"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaTesters/tester-1/relationships/apps?cursor=AQ&limit=200",
			dataType: "apps",
		},
		{
			args:     []string{"testflight", "testers", "apps", "list", "--tester-id", "tester-1"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaTesters/tester-1/apps?cursor=AQ&limit=200",
			dataType: "apps",
		},
		{
			args:     []string{"testflight", "testers", "groups", "list", "--tester-id", "tester-1"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaTesters/tester-1/betaGroups?cursor=AQ&limit=200",
			dataType: "betaGroups",
		},
		{
			args:     []string{"testflight", "testers", "builds", "list", "--tester-id", "tester-1"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaTesters/tester-1/builds?cursor=AQ&limit=200",
			dataType: "builds",
		},
		{
			args:     []string{"testflight", "agreements", "list"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaLicenseAgreements?cursor=AQ&limit=200",
			dataType: "betaLicenseAgreements",
		},
		{
			args:       []string{"testflight", "testers", "metrics"},
			deps:       true,
			firstURL:   "https://api.appstoreconnect.apple.com/v1/betaTesters/tester-1/metrics/betaTesterUsages?cursor=AQ&limit=2",
			dataType:   "betaTesterUsages",
			singlePage: true,
		},
		{
			args:       []string{"testflight", "review", "view"},
			deps:       true,
			firstURL:   "https://api.appstoreconnect.apple.com/v1/betaAppReviewDetails?cursor=AQ&limit=2",
			dataType:   "betaAppReviewDetails",
			singlePage: true,
		},
		{
			args:       []string{"testflight", "review", "view"},
			deps:       true,
			firstURL:   "https://api.appstoreconnect.apple.com/v1/buildBetaDetails?cursor=AQ&limit=2",
			dataType:   "buildBetaDetails",
			singlePage: true,
		},
		{
			args:       []string{"testflight", "recruitment", "options"},
			deps:       true,
			firstURL:   "https://api.appstoreconnect.apple.com/v1/betaRecruitmentCriterionOptions?cursor=AQ&limit=2",
			dataType:   "betaRecruitmentCriterionOptions",
			singlePage: true,
		},
		{
			args:     []string{"testflight", "review", "submissions", "list", "--build-id", "build-1"},
			deps:     true,
			firstURL: "https://api.appstoreconnect.apple.com/v1/betaAppReviewSubmissions?cursor=AQ&limit=200",
			dataType: "betaAppReviewSubmissions",
		},
	})
}

func TestWebhooksListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"webhooks", "list"}, wantErr: "webhooks list: --next", deps: true},
		{args: []string{"webhooks", "deliveries", "links"}, wantErr: "webhooks deliveries links: --next", deps: true},
	})
}

func TestWebhooksListRejectsNextQueryFlagConflicts(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	const nextURL = "https://api.appstoreconnect.apple.com/v1/apps/app-2/webhooks?cursor=AQ"
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "limit after next",
			args:    []string{"webhooks", "list", "--next", nextURL, "--limit", "5"},
			wantErr: "webhooks list: --next cannot be combined with --limit",
		},
		{
			name:    "out of range limit before next",
			args:    []string{"webhooks", "list", "--limit", "201", "--next", nextURL},
			wantErr: "webhooks list: --limit must be between 1 and 200",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clientFactoryCalled := false
			client := func() (*asc.Client, error) {
				clientFactoryCalled = true
				return nil, errors.New("client factory must not run during validation")
			}

			assertUsageExitWithDeps(t, client, test.args, test.wantErr)
			if clientFactoryCalled {
				t.Fatal("client factory ran before --next conflict validation")
			}
		})
	}
}

func TestWebhooksListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"webhooks", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/apps/app-1/webhooks?cursor=AQ&limit=200",
			dataType: "webhooks",
			deps:     true,
		},
		{
			args:     []string{"webhooks", "deliveries", "--webhook-id", "wh-1"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/webhooks/wh-1/deliveries?cursor=AQ&limit=200",
			dataType: "webhookDeliveries",
			deps:     true,
		},
		{
			args:     []string{"webhooks", "deliveries", "links"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/webhooks/wh-1/relationships/deliveries?cursor=AQ&limit=200",
			dataType: "webhookDeliveries",
			deps:     true,
		},
	})
}

func TestWebhookDeliveriesPaginateFromNextWithoutWebhookID(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const firstURL = "https://api.appstoreconnect.apple.com/v1/webhooks/wh-1/deliveries?cursor=AQ&limit=200"
	const secondURL = "https://api.appstoreconnect.apple.com/v1/webhooks/wh-1/deliveries?cursor=BQ&limit=200"

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/webhooks/wh-1/deliveries", "cursor=AQ", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"webhookDeliveries","id":"del-next-1"}],"links":{"next":"`+secondURL+`"}}`))
	reg.Register(asctest.GET("/v1/webhooks/wh-1/deliveries", "cursor=BQ", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"webhookDeliveries","id":"del-next-2"}],"links":{"next":""}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "webhooks", "deliveries", "--next", firstURL, "--paginate")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"del-next-1"`) || !strings.Contains(stdout, `"id":"del-next-2"`) {
		t.Fatalf("expected combined paginated webhook deliveries in output, got %q", stdout)
	}
}

func TestXcodeCloudListsRejectsInvalidNextURL(t *testing.T) {
	runInvalidNextURLCases(t, []invalidNextURLCase{
		{args: []string{"xcode-cloud", "build-runs", "list"}, wantErr: "xcode-cloud build-runs list: --next", deps: true},
		{args: []string{"xcode-cloud", "build-runs", "builds"}, wantErr: "xcode-cloud build-runs builds: --next", deps: true},
		{args: []string{"xcode-cloud", "issues", "list"}, wantErr: "xcode-cloud issues list: --next", deps: true},
		{args: []string{"xcode-cloud", "test-results", "list"}, wantErr: "xcode-cloud test-results list: --next", deps: true},
		{args: []string{"xcode-cloud", "artifacts", "list"}, wantErr: "xcode-cloud artifacts list: --next", deps: true},
		{args: []string{"xcode-cloud", "products", "list"}, wantErr: "xcode-cloud products list: --next", deps: true},
		{args: []string{"xcode-cloud", "products", "build-runs"}, wantErr: "xcode-cloud products build-runs: --next", deps: true},
		{args: []string{"xcode-cloud", "products", "workflows"}, wantErr: "xcode-cloud products workflows: --next", deps: true},
		{args: []string{"xcode-cloud", "products", "primary-repositories"}, wantErr: "xcode-cloud products primary-repositories: --next", deps: true},
		{args: []string{"xcode-cloud", "products", "additional-repositories"}, wantErr: "xcode-cloud products additional-repositories: --next", deps: true},
		{args: []string{"xcode-cloud", "macos-versions", "list"}, wantErr: "xcode-cloud macos-versions list: --next", deps: true},
		{args: []string{"xcode-cloud", "xcode-versions", "list"}, wantErr: "xcode-cloud xcode-versions list: --next", deps: true},
		{args: []string{"xcode-cloud", "macos-versions", "xcode-versions"}, wantErr: "xcode-cloud macos-versions xcode-versions: --next", deps: true},
		{args: []string{"xcode-cloud", "xcode-versions", "macos-versions"}, wantErr: "xcode-cloud xcode-versions macos-versions: --next", deps: true},
		{args: []string{"xcode-cloud", "scm", "providers", "list"}, wantErr: "xcode-cloud scm providers list: --next", deps: true},
		{args: []string{"xcode-cloud", "scm", "repositories", "list"}, wantErr: "xcode-cloud scm repositories list: --next", deps: true},
		{args: []string{"xcode-cloud", "scm", "providers", "repositories"}, wantErr: "xcode-cloud scm providers repositories: --next", deps: true},
		{args: []string{"xcode-cloud", "scm", "repositories", "git-references"}, wantErr: "xcode-cloud scm repositories git-references: --next", deps: true},
		{args: []string{"xcode-cloud", "scm", "repositories", "pull-requests"}, wantErr: "xcode-cloud scm repositories pull-requests: --next", deps: true},
		{args: []string{"xcode-cloud", "scm", "repositories", "links", "git-references"}, wantErr: "xcode-cloud scm repositories links git-references: --next", deps: true},
		{args: []string{"xcode-cloud", "scm", "repositories", "links", "pull-requests"}, wantErr: "xcode-cloud scm repositories links pull-requests: --next", deps: true},
		{args: []string{"xcode-cloud", "workflows", "list"}, wantErr: "xcode-cloud workflows list: --next", deps: true},
		{args: []string{"xcode-cloud", "actions", "list"}, wantErr: "xcode-cloud actions list: --next", deps: true},
	})
}

func TestXcodeCloudListsPaginateFromNext(t *testing.T) {
	runPaginateFromNextCases(t, []paginateFromNextCase{
		{
			args:     []string{"xcode-cloud", "build-runs", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciWorkflows/workflow-1/buildRuns?cursor=AQ&limit=200",
			dataType: "ciBuildRuns",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "build-runs", "builds"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciBuildRuns/run-1/builds?cursor=AQ&limit=200",
			dataType: "builds",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "issues", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciBuildActions/action-1/issues?cursor=AQ&limit=200",
			dataType: "ciIssues",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "test-results", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciBuildActions/action-1/testResults?cursor=AQ&limit=200",
			dataType: "ciTestResults",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "artifacts", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciBuildActions/action-1/artifacts?cursor=AQ&limit=200",
			dataType: "ciArtifacts",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "products", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciProducts?cursor=AQ&limit=200",
			dataType: "ciProducts",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "products", "build-runs"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/buildRuns?cursor=AQ&limit=200",
			dataType: "ciBuildRuns",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "products", "workflows"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/workflows?cursor=AQ&limit=200",
			dataType: "ciWorkflows",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "products", "primary-repositories"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/primaryRepositories?cursor=AQ&limit=200",
			dataType: "scmRepositories",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "products", "additional-repositories"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciProducts/prod-1/additionalRepositories?cursor=AQ&limit=200",
			dataType: "scmRepositories",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "macos-versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciMacOsVersions?cursor=AQ&limit=200",
			dataType: "ciMacOsVersions",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "xcode-versions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciXcodeVersions?cursor=AQ&limit=200",
			dataType: "ciXcodeVersions",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "macos-versions", "xcode-versions"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciMacOsVersions/macos-1/xcodeVersions?cursor=AQ&limit=200",
			dataType: "ciXcodeVersions",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "xcode-versions", "macos-versions"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciXcodeVersions/xcode-1/macOsVersions?cursor=AQ&limit=200",
			dataType: "ciMacOsVersions",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "scm", "providers", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/scmProviders?cursor=AQ&limit=200",
			dataType: "scmProviders",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "scm", "repositories", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/scmRepositories?cursor=AQ&limit=200",
			dataType: "scmRepositories",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "scm", "providers", "repositories"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/scmProviders/provider-1/repositories?cursor=AQ&limit=200",
			dataType: "scmRepositories",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "scm", "repositories", "git-references"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/scmRepositories/repo-1/gitReferences?cursor=AQ&limit=200",
			dataType: "scmGitReferences",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "scm", "repositories", "pull-requests"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/scmRepositories/repo-1/pullRequests?cursor=AQ&limit=200",
			dataType: "scmPullRequests",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "scm", "repositories", "links", "git-references"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/scmRepositories/repo-1/relationships/gitReferences?cursor=AQ&limit=200",
			dataType: "scmGitReferences",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "scm", "repositories", "links", "pull-requests"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/scmRepositories/repo-1/relationships/pullRequests?cursor=AQ&limit=200",
			dataType: "scmPullRequests",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "workflows", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciProducts/product-1/workflows?cursor=AQ&limit=200",
			dataType: "ciWorkflows",
			deps:     true,
		},
		{
			args:     []string{"xcode-cloud", "actions", "list"},
			firstURL: "https://api.appstoreconnect.apple.com/v1/ciBuildRuns/run-1/actions?cursor=AQ&limit=200",
			dataType: "ciBuildActions",
			deps:     true,
		},
	})
}
