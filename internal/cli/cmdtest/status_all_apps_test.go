package cmdtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

const statusAllAppsOpenVersionStates = "filter[appVersionState]=ACCEPTED,DEVELOPER_REJECTED,IN_REVIEW,INVALID_BINARY,METADATA_REJECTED,PENDING_APPLE_RELEASE,PENDING_DEVELOPER_RELEASE,PREPARE_FOR_SUBMISSION,PROCESSING_FOR_DISTRIBUTION,READY_FOR_DISTRIBUTION,READY_FOR_REVIEW,REJECTED,WAITING_FOR_EXPORT_COMPLIANCE,WAITING_FOR_REVIEW"

const statusAllAppsOldLiveState = "filter[appStoreState]=READY_FOR_SALE"

const statusAllAppsOpenSubmissionStates = "filter[state]=READY_FOR_REVIEW,WAITING_FOR_REVIEW,IN_REVIEW,UNRESOLVED_ISSUES,CANCELING,COMPLETING"

func registerStatusAllAppsFacets(reg *asctest.Registry, appID, buildPlatform string, versions, builds, submissions, reviews asctest.Responder) {
	reg.Register(asctest.GET("/v1/apps/"+appID+"/appStoreVersions", statusAllAppsOpenVersionStates, "limit=200"), versions)
	reg.Register(asctest.GET("/v1/apps/"+appID+"/appStoreVersions", statusAllAppsOldLiveState, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(statusAllAppsBuildsRequest(appID, buildPlatform), builds)
	reg.Register(asctest.GET("/v1/apps/"+appID+"/reviewSubmissions", statusAllAppsOpenSubmissionStates, "limit=50"), submissions)
	if reviews != nil {
		reg.Register(asctest.GET("/v1/apps/"+appID+"/customerReviews",
			"filter[rating]=1,2",
			"sort=-createdDate",
			"fields[customerReviews]=rating,createdDate",
			"limit=200",
		), reviews)
	}
}

func statusAllAppsBuildsRequest(appID, platform string) asctest.Matcher {
	query := []string{
		"filter[app]=" + appID,
		"sort=-uploadedDate",
		"limit=1",
		"include=preReleaseVersion",
		"fields[builds]=version,processingState,uploadedDate,preReleaseVersion",
		"fields[preReleaseVersions]=version,platform",
	}
	if platform != "" {
		query = append(query, "filter[preReleaseVersion.platform]="+platform)
	}
	return asctest.GET("/v1/builds", query...)
}

func TestStatusAllAppsReportsEveryAppAndKeepsRowsWhenOneFacetFails(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "limit=200", "sort=name"), asctest.JSON(http.StatusOK, `{
		"data":[
			{"type":"apps","id":"app-1","attributes":{"name":"Alpha","bundleId":"com.example.alpha"}},
			{"type":"apps","id":"app-2","attributes":{"name":"Bravo","bundleId":"com.example.bravo"}}
		],
		"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps?cursor=Mg"}
	}`))
	reg.Register(asctest.GET("/v1/apps", "cursor=Mg"), asctest.JSON(http.StatusOK, `{
		"data":[{"type":"apps","id":"app-3","attributes":{"name":"Charlie","bundleId":"com.example.charlie"}}],
		"links":{"next":""}
	}`))

	registerStatusAllAppsFacets(reg, "app-1", "IOS",
		asctest.JSON(http.StatusOK, `{"data":[
			{"type":"appStoreVersions","id":"v-live","attributes":{"versionString":"1.0","platform":"IOS","appVersionState":"READY_FOR_DISTRIBUTION","createdDate":"2026-01-01T00:00:00Z"}},
			{"type":"appStoreVersions","id":"v-next","attributes":{"versionString":"1.1","platform":"IOS","appVersionState":"IN_REVIEW","createdDate":"2026-02-01T00:00:00Z"}}
		]}`),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"builds","id":"b-1","attributes":{"version":"42","processingState":"VALID","uploadedDate":"2026-02-01T00:00:00Z"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"pre-1"}}}}],
			"included":[{"type":"preReleaseVersions","id":"pre-1","attributes":{"version":"1.1","platform":"IOS"}}]
		}`),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"reviewSubmissions","id":"rs-1","attributes":{"state":"WAITING_FOR_REVIEW","platform":"IOS","submittedDate":"2026-02-02T00:00:00Z"}}]}`),
		asctest.JSON(http.StatusOK, `{"data":[
			{"type":"customerReviews","id":"r-1","attributes":{"rating":1,"createdDate":"2026-03-02T00:00:00Z"}},
			{"type":"customerReviews","id":"r-2","attributes":{"rating":2,"createdDate":"2026-03-01T12:00:00Z"}},
			{"type":"customerReviews","id":"r-3","attributes":{"rating":1,"createdDate":"2026-02-20T00:00:00Z"}}
		]}`),
	)
	registerStatusAllAppsFacets(reg, "app-2", "MAC_OS",
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"v-2","attributes":{"versionString":"2.0","platform":"MAC_OS","appVersionState":"REJECTED","createdDate":"2026-02-01T00:00:00Z"}}]}`),
		asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Builds are unavailable","detail":"Builds are unavailable"}]}`),
		asctest.JSON(http.StatusOK, `{"data":[]}`),
		asctest.JSON(http.StatusOK, `{"data":[]}`),
	)
	registerStatusAllAppsFacets(reg, "app-3", "",
		asctest.JSON(http.StatusOK, `{"data":[]}`),
		asctest.JSON(http.StatusOK, `{"data":[]}`),
		asctest.JSON(http.StatusOK, `{"data":[]}`),
		asctest.JSON(http.StatusOK, `{"data":[]}`),
	)

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "status", "--all-apps", "--reviews-since", "2026-03-01", "--output", "json")
	if err == nil || !strings.Contains(err.Error(), "1 of 3 apps") {
		t.Fatalf("expected partial-failure error naming 1 of 3 apps, got %v", err)
	}

	var report struct {
		AppCount     int    `json:"appCount"`
		ReviewsSince string `json:"reviewsSince"`
		Apps         []struct {
			ID          string `json:"id"`
			Platform    string `json:"platform"`
			NextVersion *struct {
				ID, Version, State string
			} `json:"nextVersion"`
			LiveVersion *struct {
				ID, Version, State string
			} `json:"liveVersion"`
			LatestBuild *struct {
				Version         string `json:"version"`
				BuildNumber     string `json:"buildNumber"`
				ProcessingState string `json:"processingState"`
			} `json:"latestBuild"`
			ReviewSubmission *struct {
				State string `json:"state"`
			} `json:"reviewSubmission"`
			LowStarReviews *struct {
				Count int `json:"count"`
			} `json:"lowStarReviews"`
			Errors []struct {
				Facet string `json:"facet"`
				Error string `json:"error"`
			} `json:"errors"`
		} `json:"apps"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("decode output %q: %v", stdout, err)
	}
	if report.AppCount != 3 || len(report.Apps) != 3 || report.ReviewsSince != "2026-03-01T00:00:00Z" {
		t.Fatalf("unexpected report: %s", stdout)
	}

	alpha := report.Apps[0]
	if alpha.ID != "app-1" || alpha.Platform != "IOS" ||
		alpha.NextVersion == nil || alpha.NextVersion.ID != "v-next" || alpha.NextVersion.State != "IN_REVIEW" ||
		alpha.LiveVersion == nil || alpha.LiveVersion.ID != "v-live" || alpha.LiveVersion.Version != "1.0" ||
		alpha.LatestBuild == nil || alpha.LatestBuild.Version != "1.1" || alpha.LatestBuild.BuildNumber != "42" || alpha.LatestBuild.ProcessingState != "VALID" ||
		alpha.ReviewSubmission == nil || alpha.ReviewSubmission.State != "WAITING_FOR_REVIEW" ||
		alpha.LowStarReviews == nil || alpha.LowStarReviews.Count != 2 || len(alpha.Errors) != 0 {
		t.Fatalf("unexpected Alpha row: %s", stdout)
	}

	bravo := report.Apps[1]
	if bravo.ID != "app-2" || bravo.NextVersion == nil || bravo.NextVersion.State != "REJECTED" || bravo.LatestBuild != nil ||
		bravo.LowStarReviews == nil || bravo.LowStarReviews.Count != 0 {
		t.Fatalf("unexpected Bravo row: %s", stdout)
	}
	if len(bravo.Errors) != 1 || bravo.Errors[0].Facet != "builds" || !strings.Contains(bravo.Errors[0].Error, "Builds are unavailable") {
		t.Fatalf("expected Bravo builds facet error, got %+v", bravo.Errors)
	}

	charlie := report.Apps[2]
	if charlie.ID != "app-3" || charlie.NextVersion != nil || charlie.LiveVersion != nil || charlie.LatestBuild != nil || charlie.ReviewSubmission != nil || len(charlie.Errors) != 0 {
		t.Fatalf("unexpected Charlie row: %s", stdout)
	}

	if got := len(reg.Requests()); got != 2+3*5 {
		t.Fatalf("expected 2 app pages plus 5 facet requests per app, got %d requests", got)
	}
}

func TestStatusAllAppsReportsEachPlatformOfAMultiPlatformApp(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "limit=200", "sort=name"), asctest.JSON(http.StatusOK, `{
		"data":[{"type":"apps","id":"app-1","attributes":{"name":"Alpha","bundleId":"com.example.alpha"}}]
	}`))
	reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", statusAllAppsOpenVersionStates, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[
		{"type":"appStoreVersions","id":"v-mac-next","attributes":{"versionString":"2.1","platform":"MAC_OS","appVersionState":"WAITING_FOR_REVIEW","createdDate":"2026-03-01T00:00:00Z"}},
		{"type":"appStoreVersions","id":"v-ios-live","attributes":{"versionString":"1.0","platform":"IOS","appVersionState":"READY_FOR_DISTRIBUTION","createdDate":"2026-01-01T00:00:00Z"}},
		{"type":"appStoreVersions","id":"v-ios-next","attributes":{"versionString":"1.1","platform":"IOS","appVersionState":"PREPARE_FOR_SUBMISSION","createdDate":"2026-02-01T00:00:00Z"}}
	]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", statusAllAppsOldLiveState, "limit=200"), asctest.JSON(http.StatusOK, `{"data":[
		{"type":"appStoreVersions","id":"v-ios-live","attributes":{"versionString":"1.0","platform":"IOS","appVersionState":"READY_FOR_DISTRIBUTION","appStoreState":"READY_FOR_SALE","createdDate":"2026-01-01T00:00:00Z"}},
		{"type":"appStoreVersions","id":"v-mac-live","attributes":{"versionString":"2.0","platform":"MAC_OS","appStoreState":"READY_FOR_SALE","createdDate":"2026-01-01T00:00:00Z"}}
	]}`))
	for _, platform := range []struct{ name, build, version string }{
		{name: "IOS", build: "42", version: "1.1"},
		{name: "MAC_OS", build: "7", version: "2.1"},
		{name: "TV_OS", build: "3", version: "1.0"},
	} {
		reg.Register(statusAllAppsBuildsRequest("app-1", platform.name), asctest.JSON(http.StatusOK, fmt.Sprintf(`{
			"data":[{"type":"builds","id":"b-%[1]s","attributes":{"version":"%[2]s","processingState":"VALID","uploadedDate":"2026-02-01T00:00:00Z"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"pre-%[1]s"}}}}],
			"included":[{"type":"preReleaseVersions","id":"pre-%[1]s","attributes":{"version":"%[3]s","platform":"%[1]s"}}]
		}`, platform.name, platform.build, platform.version)))
	}
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", statusAllAppsOpenSubmissionStates, "limit=50"), asctest.JSON(http.StatusOK, `{"data":[
		{"type":"reviewSubmissions","id":"rs-mac","attributes":{"state":"WAITING_FOR_REVIEW","platform":"MAC_OS","submittedDate":"2026-03-02T00:00:00Z"}},
		{"type":"reviewSubmissions","id":"rs-tv","attributes":{"state":"UNRESOLVED_ISSUES","platform":"TV_OS","submittedDate":"2026-03-03T00:00:00Z"}}
	]}`))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "status", "--all-apps", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	type facet struct {
		ID       string `json:"id"`
		Platform string `json:"platform"`
	}
	var report struct {
		AppCount int `json:"appCount"`
		Apps     []struct {
			ID               string `json:"id"`
			Platform         string `json:"platform"`
			NextVersion      *facet `json:"nextVersion"`
			LiveVersion      *facet `json:"liveVersion"`
			LatestBuild      *facet `json:"latestBuild"`
			ReviewSubmission *facet `json:"reviewSubmission"`
		} `json:"apps"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("decode output %q: %v", stdout, err)
	}
	if report.AppCount != 1 || len(report.Apps) != 3 {
		t.Fatalf("expected one app reported as IOS, MAC_OS, and TV_OS rows, got %s", stdout)
	}
	ios, mac, tv := report.Apps[0], report.Apps[1], report.Apps[2]
	if ios.ID != "app-1" || ios.Platform != "IOS" ||
		ios.NextVersion == nil || ios.NextVersion.ID != "v-ios-next" ||
		ios.LiveVersion == nil || ios.LiveVersion.ID != "v-ios-live" ||
		ios.LatestBuild == nil || ios.LatestBuild.ID != "b-IOS" ||
		ios.ReviewSubmission != nil {
		t.Fatalf("unexpected IOS row: %s", stdout)
	}
	if mac.ID != "app-1" || mac.Platform != "MAC_OS" ||
		mac.NextVersion == nil || mac.NextVersion.ID != "v-mac-next" ||
		mac.LiveVersion == nil || mac.LiveVersion.ID != "v-mac-live" ||
		mac.LatestBuild == nil || mac.LatestBuild.ID != "b-MAC_OS" ||
		mac.ReviewSubmission == nil || mac.ReviewSubmission.ID != "rs-mac" {
		t.Fatalf("unexpected MAC_OS row: %s", stdout)
	}
	if tv.ID != "app-1" || tv.Platform != "TV_OS" ||
		tv.NextVersion != nil || tv.LiveVersion != nil ||
		tv.LatestBuild == nil || tv.LatestBuild.ID != "b-TV_OS" ||
		tv.ReviewSubmission == nil || tv.ReviewSubmission.ID != "rs-tv" {
		t.Fatalf("unexpected TV_OS row: %s", stdout)
	}
	if got := len(reg.Requests()); got != 7 {
		t.Fatalf("expected apps, versions by new and by old state, one build request per platform, and submissions (7 requests), got %d", got)
	}
}

// A second run with the reported time must count the same reviews.
func TestStatusAllAppsReportsTheExactReviewsSince(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "limit=200", "sort=name"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "status", "--all-apps", "--reviews-since", "2026-03-01T00:00:00.900Z", "--output", "json")
	if err != nil || !strings.Contains(stdout, `"reviewsSince":"2026-03-01T00:00:00.9Z"`) {
		t.Fatalf("stdout=%q stderr=%q err=%v, want the fraction of the second kept", stdout, stderr, err)
	}
}

func TestStatusAllAppsTableShowsFacetErrorInRow(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps", "limit=200", "sort=name"), asctest.JSON(http.StatusOK, `{
		"data":[{"type":"apps","id":"app-1","attributes":{"name":"Alpha","bundleId":"com.example.alpha"}}]
	}`))
	registerStatusAllAppsFacets(reg, "app-1", "IOS",
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"v-1","attributes":{"versionString":"1.0","platform":"IOS","appVersionState":"PENDING_DEVELOPER_RELEASE","createdDate":"2026-01-01T00:00:00Z"}}]}`),
		asctest.JSON(http.StatusOK, `{"data":[]}`),
		asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden","detail":"Submissions are forbidden"}]}`),
		nil,
	)

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "status", "--all-apps", "--output", "table")
	if err == nil {
		t.Fatal("expected partial-failure error")
	}
	for _, want := range []string{"Alpha", "app-1", "1.0 PENDING_DEVELOPER_RELEASE", "reviewSubmission: ", "Submissions are forbidden"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("table output missing %q:\n%s", want, stdout)
		}
	}
}

func TestStatusAllAppsBoundsConcurrentRequests(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")

	const appCount = 12
	const workerLimit = 4

	synctest.Test(t, func(t *testing.T) {
		var (
			mu       sync.Mutex
			inFlight int
			peak     int
			requests int
		)
		release := make(chan struct{})
		respond := func(body string) *http.Response {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}
		}
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/v1/apps" {
				data := make([]string, 0, appCount)
				for i := range appCount {
					data = append(data, fmt.Sprintf(`{"type":"apps","id":"app-%d","attributes":{"name":"App %02d","bundleId":"com.example.%d"}}`, i, i, i))
				}
				return respond(fmt.Sprintf(`{"data":[%s]}`, strings.Join(data, ","))), nil
			}
			mu.Lock()
			requests++
			inFlight++
			peak = max(peak, inFlight)
			mu.Unlock()
			<-release
			mu.Lock()
			inFlight--
			mu.Unlock()
			return respond(`{"data":[]}`), nil
		})

		done := make(chan error, 1)
		go func() {
			_, _, err := runRootWithDeps(t, stubClient(t, transport), "status", "--all-apps", "--output", "json")
			done <- err
		}()

		synctest.Wait()
		mu.Lock()
		blocked := inFlight
		mu.Unlock()
		if blocked != workerLimit {
			t.Errorf("requests in flight while every worker is blocked = %d, want %d", blocked, workerLimit)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("run error: %v", err)
		}

		mu.Lock()
		defer mu.Unlock()
		if peak > workerLimit {
			t.Fatalf("peak concurrent facet requests = %d, want at most %d", peak, workerLimit)
		}
		if requests != appCount*4 {
			t.Fatalf("facet requests = %d, want %d", requests, appCount*4)
		}
	})
}

func TestStatusAllAppsUsageErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	runUsageExitCases(t, []usageExitCase{
		{
			name:    "RejectsAppWithAllApps",
			args:    []string{"status", "--all-apps", "--app", "app-1"},
			wantErr: "Error: --all-apps cannot be combined with --app",
			deps:    true,
		},
		{
			name:    "RejectsWatchWithAllApps",
			args:    []string{"status", "--all-apps", "--watch"},
			wantErr: "Error: --all-apps cannot be combined with --watch",
			deps:    true,
		},
		{
			name:    "RequiresAllAppsForReviewsSince",
			args:    []string{"status", "--app", "app-1", "--reviews-since", "2026-03-01"},
			wantErr: "Error: --reviews-since requires --all-apps",
			deps:    true,
		},
		{
			name:    "RejectsInvalidReviewsSince",
			args:    []string{"status", "--all-apps", "--reviews-since", "yesterday"},
			wantErr: "Error: --reviews-since must be an RFC3339 timestamp or YYYY-MM-DD date",
			deps:    true,
		},
	})
}
