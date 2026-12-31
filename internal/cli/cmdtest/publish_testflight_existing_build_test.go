package cmdtest

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPublishTestflightExistingBuildIDSkipsUpload(t *testing.T) {
	// The build's app version is only reported, so a failed pre-release read
	// leaves it out of the receipt rather than stopping the distribution.
	for _, tc := range []struct {
		name              string
		preRelease        asctest.Responder
		wantVersion       string
		timeout           string
		configTimeout     string
		wantElapsed       time.Duration
		distributionDelay time.Duration
	}{
		{
			name:        "reports the build's app version",
			preRelease:  asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`),
			wantVersion: "1.2.3",
		},
		{
			name:       "distributes when the app version cannot be read",
			preRelease: asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'preReleaseVersions' for build 'build-1'"}]}`),
		},
		{
			name:        "bounds a stalled receipt lookup without wait",
			wantElapsed: 5 * time.Second,
		},
		{
			name:        "honors a shorter explicit timeout",
			timeout:     "1s",
			wantElapsed: time.Second,
		},
		{
			name:          "honors a shorter configured timeout",
			configTimeout: "2s",
			wantElapsed:   2 * time.Second,
		},
		{
			name:              "honors the remaining publish timeout",
			timeout:           "1s",
			distributionDelay: 750 * time.Millisecond,
			wantElapsed:       time.Second,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_TIMEOUT", tc.configTimeout)
			t.Setenv("ASC_TIMEOUT_SECONDS", "")
			t.Setenv("ASC_MAX_RETRIES", "0")

			reg := asctest.NewRegistry(t)
			if tc.timeout == "" && tc.configTimeout == "" {
				reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false,"externalBuildState":"IN_BETA_TESTING"}}}`))
			}
			reg.Register(asctest.GET("/v1/builds/build-1/app"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
			reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false,"publicLinkEnabled":true}}]}`))
			reg.Register(asctest.GET("/v1/betaGroups/group-1/relationships/builds", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.GET("/v1/builds/build-1"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
			preRelease := tc.preRelease
			if preRelease == nil {
				preRelease = func(req *http.Request) (*http.Response, error) {
					<-req.Context().Done()
					return nil, req.Context().Err()
				}
			}
			reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"), preRelease)
			reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`),
				func(req *http.Request) (*http.Response, error) {
					<-time.After(tc.distributionDelay)
					return asctest.JSON(http.StatusNoContent, "")(req)
				})

			args := []string{
				"publish", "testflight",
				"--app", "123",
				"--build-id", "build-1",
				"--group", "group-1",
			}
			if tc.timeout != "" {
				args = append(args, "--timeout", tc.timeout)
			}
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if err := req.Context().Err(); err != nil {
					return nil, err
				}
				return reg.RoundTrip(req)
			}))
			var stdout, stderr string
			var err error
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				stdout, stderr, err = runRootWithDeps(t, client, args...)
				if elapsed := time.Since(start); elapsed != tc.wantElapsed {
					t.Errorf("publish elapsed = %s, want %s", elapsed, tc.wantElapsed)
				}
			})
			if err != nil {
				t.Fatalf("run error: %v", err)
			}

			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			if !strings.Contains(stdout, `"uploaded":false`) {
				t.Fatalf("expected uploaded=false in output, got %q", stdout)
			}
			result := decodePublishTestFlightSubmitOutput(t, stdout)
			if result.BuildID != "build-1" || result.BuildVersion != tc.wantVersion || strings.Join(result.GroupIDs, ",") != "group-1" {
				t.Fatalf("receipt = %+v, want build-1 at app version %q added to group-1", result, tc.wantVersion)
			}
			if strings.Contains(stdout, `"notified":`) {
				t.Fatalf("expected notified to be omitted when --notify is not set, got %q", stdout)
			}
			if strings.Contains(stdout, `"notificationAction":`) {
				t.Fatalf("expected notificationAction to be omitted when --notify is not set, got %q", stdout)
			}
		})
	}
}

func TestPublishTestflightExistingBuildDoesNotRetryPostUploadPropagationError(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-1/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-1",
	}...)

	if runErr == nil || !strings.Contains(runErr.Error(), "failed to add groups") {
		t.Fatalf("expected existing-build relationship failure, got %v", runErr)
	}
	if requestCount := len(reg.Requests()); requestCount != 6 {
		t.Fatalf("request count = %d, want 6 including ownership, pre-release and membership reads, with no confirming GET or retry", requestCount)
	}
	if !strings.Contains(stdout, `"status":"failed"`) || !strings.Contains(stdout, `"failureCode":"beta_group_distribution_failed"`) || strings.Contains(stdout, `"status":"partial"`) || stderr != "" {
		t.Fatalf("existing-build failure must have a failed receipt without invented progress: stdout=%q stderr=%q", stdout, stderr)
	}
	if result := decodePublishTestFlightSubmitOutput(t, stdout); result.BuildVersion != "1.2.3" {
		t.Fatalf("failed receipt lost the build's app version: %+v", result)
	}
}

func TestPublishTestflightExistingBuildIDAllowsInternalGroup(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-internal/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	registerGroupTester(reg, "group-internal")

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--platform", "IOS",
		"--group", "group-internal",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"groupIds":["group-internal"]`) {
		t.Fatalf("expected internal group in output, got %q", stdout)
	}
	assertBuildsRequestOrder(t, reg,
		"GET /v1/apps/123/betaGroups",
		"GET /v1/builds/build-1/app",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/preReleaseVersion",
		"GET /v1/betaGroups/group-internal/relationships/builds",
		"POST /v1/builds/build-1/relationships/betaGroups",
		"GET /v1/betaGroups/group-internal/relationships/betaTesters",
	)
}

func TestPublishTestflightExistingBuildIDNotifyUsesBuildBetaNotificationsEndpoint(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false}}}`))
	reg.Register(asctest.POST("/v1/buildBetaNotifications").JSONBody(`{"data":{"type":"buildBetaNotifications","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"buildBetaNotifications","id":"notif-1"}}`))
	registerGroupTester(reg, "group-internal")

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-internal",
		"--notify",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 8 {
		t.Fatalf("expected group lookup, build and pre-release fetches, group assignment, build beta detail fetch, and beta notification; got %d requests", requestCount)
	}
	if !strings.Contains(stdout, `"groupIds":["group-internal"]`) {
		t.Fatalf("expected internal group in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notified":true`) {
		t.Fatalf("expected notified=true in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notificationAction":"manual"`) {
		t.Fatalf("expected notificationAction=manual in output, got %q", stdout)
	}
}

func TestPublishTestflightExistingBuildIDAddsInternalGroupWithAccessToAllBuilds(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-internal/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true,"hasAccessToAllBuilds":true}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.GET("/v1/betaGroups/group-internal/relationships/betaTesters", "limit=1"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-internal",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if requestCount := len(reg.Requests()); requestCount != 7 {
		t.Fatalf("expected group lookup, build and pre-release fetches, and group assignment; got %d requests", requestCount)
	}
	if !strings.Contains(stdout, `"buildId":"build-1"`) {
		t.Fatalf("expected build ID in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"groupIds":["group-internal"]`) {
		t.Fatalf("expected internal group in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"uploaded":false`) {
		t.Fatalf("expected uploaded=false in output, got %q", stdout)
	}
	if strings.Contains(stdout, `"notified":`) {
		t.Fatalf("expected notified to be omitted when --notify is not set, got %q", stdout)
	}
	if strings.Contains(stdout, `"notificationAction":`) {
		t.Fatalf("expected notificationAction to be omitted when --notify is not set, got %q", stdout)
	}
	if want := `asc testflight testers add --app "123" --email EMAIL --group "group-internal"`; !strings.Contains(stderr, want) {
		t.Fatalf("expected the empty group note %q, got %q", want, stderr)
	}
}

func TestPublishTestflightExistingBuildIDWithInternalAllBuildsGroupStillNotifies(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true,"hasAccessToAllBuilds":true}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false}}}`))
	reg.Register(asctest.POST("/v1/buildBetaNotifications").JSONBody(`{"data":{"type":"buildBetaNotifications","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"buildBetaNotifications","id":"notif-1"}}`))
	registerGroupTester(reg, "group-internal")

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-internal",
		"--notify",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 8 {
		t.Fatalf("expected group lookup, build and pre-release fetches, group assignment, build beta detail fetch, and beta notification; got %d requests", requestCount)
	}
	if !strings.Contains(stdout, `"groupIds":["group-internal"]`) {
		t.Fatalf("expected internal group in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notified":true`) {
		t.Fatalf("expected notified=true in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notificationAction":"manual"`) {
		t.Fatalf("expected notificationAction=manual in output, got %q", stdout)
	}
}

func TestPublishTestflightExistingBuildIDNotifySkipsManualNotificationWhenAutoNotifyEnabled(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true,"hasAccessToAllBuilds":true}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":true}}}`))
	registerGroupTester(reg, "group-internal")

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-internal",
		"--notify",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 7 {
		t.Fatalf("expected group lookup, build and pre-release fetches, group assignment, and build beta detail fetch; got %d requests", requestCount)
	}
	if !strings.Contains(stdout, `"groupIds":["group-internal"]`) {
		t.Fatalf("expected internal group in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notified":false`) {
		t.Fatalf("expected notified=false in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notificationAction":"auto_notify_enabled"`) {
		t.Fatalf("expected notificationAction=auto_notify_enabled in output, got %q", stdout)
	}
}

func TestPublishTestflightExistingBuildIDAddsInternalAndExternalGroupsWhenInternalHasAllBuilds(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false,"externalBuildState":"IN_BETA_TESTING"}}}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-internal/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true,"hasAccessToAllBuilds":true}},{"type":"betaGroups","id":"group-external","attributes":{"name":"External","isInternalGroup":false,"publicLinkEnabled":true}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-external/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"},{"type":"betaGroups","id":"group-external"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	registerGroupTester(reg, "group-internal")

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-internal,group-external",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if requestCount := len(reg.Requests()); requestCount != 9 {
		t.Fatalf("expected group lookup, build, pre-release and ownership fetches, membership reads, group assignment, and external state; got %d requests", requestCount)
	}
	if !strings.Contains(stdout, `"groupIds":["group-internal","group-external"]`) {
		t.Fatalf("expected internal and external groups in output, got %q", stdout)
	}
	if strings.Contains(stdout, `"notified":`) {
		t.Fatalf("expected notified to be omitted when --notify is not set, got %q", stdout)
	}
	if strings.Contains(stdout, `"notificationAction":`) {
		t.Fatalf("expected notificationAction to be omitted when --notify is not set, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestPublishTestflightExistingBuildAcceptsInternalGroupThatGetsAllBuilds(t *testing.T) {
	const (
		internalGroup = `{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true,"hasAccessToAllBuilds":true}}`
		otherGroup    = `{"type":"betaGroups","id":"group-other","attributes":{"name":"Other","isInternalGroup":true}}`
		refusal       = `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE","title":"The request entity is not processable.","detail":"%s"}]}`
		allBuilds     = "Builds cannot be assigned to this internal group"
	)
	for _, test := range []struct {
		name, groups, requested, firstPost, detail string
		retry                                      bool
		notify                                     bool
		wantErr                                    bool
	}{
		{name: "alone", groups: internalGroup, requested: "group-internal", firstPost: `{"type":"betaGroups","id":"group-internal"}`, detail: allBuilds},
		{name: "with another group", groups: internalGroup + "," + otherGroup, requested: "group-internal,group-other", firstPost: `{"type":"betaGroups","id":"group-internal"},{"type":"betaGroups","id":"group-other"}`, detail: allBuilds, retry: true},
		{name: "alone with a notification", groups: internalGroup, requested: "group-internal", firstPost: `{"type":"betaGroups","id":"group-internal"}`, detail: allBuilds, notify: true},
		{name: "refused for another reason", groups: internalGroup, requested: "group-internal", firstPost: `{"type":"betaGroups","id":"group-internal"}`, detail: "Build is not ready for this internal group.", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/build-1/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
			reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+test.groups+`]}`))
			reg.Register(asctest.GET("/v1/builds/build-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
			reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"), asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
			for _, id := range strings.Split(test.requested, ",") {
				if !test.notify {
					reg.Register(asctest.GET("/v1/betaGroups/"+id+"/relationships/builds", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
				}
				if !test.wantErr && !test.notify {
					registerGroupTester(reg, id)
				}
			}
			reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[`+test.firstPost+`]}`), asctest.JSON(http.StatusUnprocessableEntity, fmt.Sprintf(refusal, test.detail)))
			if test.retry {
				registerAddGroupsPost(reg, "group-other")
			}

			args := []string{"publish", "testflight", "--app", "123", "--build-id", "build-1", "--group", test.requested, "--output", "json"}
			if test.notify {
				args = append(args, "--notify")
			}
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if strings.Contains(stdout, `"notificationRecovery"`) != test.notify {
				t.Fatalf("stdout = %q, want an unresolved notification reported only when one was asked for", stdout)
			}
			if (err != nil) != (test.wantErr || test.notify) || strings.Contains(stdout, `"alreadyCoveredGroupIds":["group-internal"]`) == test.wantErr {
				t.Fatalf("stdout = %q, stderr = %q, err = %v", stdout, stderr, err)
			}
			if strings.Contains(stderr, `Internal group "Internal" (group-internal) has access to all builds`) == test.wantErr {
				t.Fatalf("stderr = %q", stderr)
			}
		})
	}
}

func TestPublishTestflightExistingBuildIDNotifyTreatsAutoNotifyConflictAsAlreadyEnabled(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true,"hasAccessToAllBuilds":true}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false}}}`))
	reg.Register(asctest.POST("/v1/buildBetaNotifications").JSONBody(`{"data":{"type":"buildBetaNotifications","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`),
		asctest.JSON(http.StatusConflict, `{"errors":[{"code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"There is a problem with the request entity","detail":"Auto-notify already enabled"}]}`))
	registerGroupTester(reg, "group-internal")

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-internal",
		"--notify",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"groupIds":["group-internal"]`) {
		t.Fatalf("expected internal group in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notified":false`) {
		t.Fatalf("expected notified=false in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notificationAction":"auto_notify_enabled"`) {
		t.Fatalf("expected notificationAction=auto_notify_enabled in output, got %q", stdout)
	}
	if requestCount := len(reg.Requests()); requestCount != 8 {
		t.Fatalf("expected 8 requests, got %d", requestCount)
	}
}

func TestPublishTestflightExistingBuildIDNotifyPreservesPartialSuccessMessageWhenNotificationFails(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true,"hasAccessToAllBuilds":true}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false}}}`))
	reg.Register(asctest.POST("/v1/buildBetaNotifications").JSONBody(`{"data":{"type":"buildBetaNotifications","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`),
		asctest.JSON(http.StatusServiceUnavailable, `{"errors":[{"code":"INTERNAL_ERROR","title":"Service unavailable","detail":"email delivery temporarily unavailable"}]}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-internal",
		"--notify",
	}...)

	if runErr == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(stdout, `"status":"partial"`) || !strings.Contains(stdout, `"failureStage":"notification"`) {
		t.Fatalf("expected partial notification receipt, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(runErr.Error(), `publish testflight: beta groups were added to build "build-1", but notifying testers failed`) {
		t.Fatalf("expected partial-success publish error, got %v", runErr)
	}
	if strings.Contains(runErr.Error(), "failed to add groups") {
		t.Fatalf("did not expect misleading add-groups wrapper, got %v", runErr)
	}
	if !strings.Contains(runErr.Error(), "Service unavailable: email delivery temporarily unavailable") {
		t.Fatalf("expected underlying notification error, got %v", runErr)
	}
	if requestCount := len(reg.Requests()); requestCount != 7 {
		t.Fatalf("expected 7 requests, got %d", requestCount)
	}
}

func TestPublishTestflightExistingBuildNumberResolvesAndWaits(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-42/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false,"externalBuildState":"IN_BETA_TESTING"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-42/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-42","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-42/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false,"publicLinkEnabled":true}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-1/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=42", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"PROCESSING"}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-42", "include=buildUpload"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"PROCESSING"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-42", "include=buildUpload"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-42/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`),
		asctest.JSON(http.StatusNoContent, ""))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-number", "42",
		"--group", "group-1",
		"--wait",
		"--poll-interval", "1ms",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"buildId":"build-42"`) {
		t.Fatalf("expected build ID in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"uploaded":false`) {
		t.Fatalf("expected uploaded=false in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"processingState":"VALID"`) {
		t.Fatalf("expected processingState VALID in output, got %q", stdout)
	}
	if got := decodePublishTestFlightSubmitOutput(t, stdout).BuildVersion; got != "1.2.3" {
		t.Fatalf("buildVersion = %q, want the build's app version 1.2.3", got)
	}
	assertBuildsRequestOrder(t, reg,
		"GET /v1/apps/123/betaGroups",
		"GET /v1/builds",
		"GET /v1/builds/build-42/app",
		"GET /v1/builds/build-42/preReleaseVersion",
		"GET /v1/builds/build-42",
		"GET /v1/builds/build-42",
		"GET /v1/betaGroups/group-1/relationships/builds",
		"POST /v1/builds/build-42/relationships/betaGroups",
		"GET /v1/builds/build-42/buildBetaDetail",
	)
}

func TestPublishTestflightExistingBuildRejectsAnotherPlatform(t *testing.T) {
	for _, tc := range []struct {
		name         string
		selector     []string
		lookup       func(*asctest.Registry)
		wantRequests []string
	}{
		{
			name:     "build number",
			selector: []string{"--build-number", "42"},
			lookup: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/builds", "filter[app]=123", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=42", "limit=200", "sort=-uploadedDate"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"VALID"}}]}`))
			},
			wantRequests: []string{"GET /v1/apps/123/betaGroups", "GET /v1/builds", "GET /v1/builds/build-42/app", "GET /v1/builds/build-42/preReleaseVersion"},
		},
		{
			name:     "build id",
			selector: []string{"--build-id", "build-42"},
			lookup: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/builds/build-42"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"VALID"}}}`))
			},
			wantRequests: []string{"GET /v1/apps/123/betaGroups", "GET /v1/builds/build-42/app", "GET /v1/builds/build-42", "GET /v1/builds/build-42/preReleaseVersion"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal","isInternalGroup":true}}]}`))
			tc.lookup(reg)
			reg.Register(asctest.GET("/v1/builds/build-42/app"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
			reg.Register(asctest.GET("/v1/builds/build-42/preReleaseVersion"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-42","attributes":{"platform":"MAC_OS"}}}`))

			args := append([]string{"publish", "testflight", "--app", "123"}, tc.selector...)
			args = append(args, "--platform", "IOS", "--group", "Internal", "--test-notes", "Fixture", "--locale", "en-US")
			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if err == nil || !strings.Contains(stdout, `"failureCode":"build_platform_unverified"`) {
				t.Fatalf("expected platform refusal, got stdout=%s err=%v", stdout, err)
			}
			assertBuildsRequestOrder(t, reg, tc.wantRequests...)
		})
	}
}

func TestPublishTestflightExistingBuildNumberNotifyUsesBuildBetaNotificationsEndpoint(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-42/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false,"externalBuildState":"IN_BETA_TESTING"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-42/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-42","attributes":{"platform":"IOS"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-42/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false,"publicLinkEnabled":true}}]}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-1/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=42", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"VALID"}}]}`))
	reg.Register(asctest.POST("/v1/builds/build-42/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.GET("/v1/builds/build-42/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-42","attributes":{"autoNotifyEnabled":false}}}`))
	reg.Register(asctest.POST("/v1/buildBetaNotifications").JSONBody(`{"data":{"type":"buildBetaNotifications","relationships":{"build":{"data":{"type":"builds","id":"build-42"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"buildBetaNotifications","id":"notif-42"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-number", "42",
		"--group", "group-1",
		"--notify",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 9 {
		t.Fatalf("expected group lookup, build lookup, ownership and platform checks, external group read, group assignment, build beta detail fetch, beta notification, and external state; got %d requests", requestCount)
	}
	if !strings.Contains(stdout, `"buildId":"build-42"`) {
		t.Fatalf("expected build ID in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notified":true`) {
		t.Fatalf("expected notified=true in output, got %q", stdout)
	}
	if !strings.Contains(stdout, `"notificationAction":"manual"`) {
		t.Fatalf("expected notificationAction=manual in output, got %q", stdout)
	}
}

func TestPublishTestflightExistingBuildNumberRejectsAmbiguousMatches(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal","isInternalGroup":true}}]}`))
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=6", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-new","attributes":{"version":"6","uploadedDate":"2026-12-08T09:52:53-08:00","processingState":"VALID"}},{"type":"builds","id":"build-old","attributes":{"version":"6","uploadedDate":"2024-08-03T20:03:13-07:00","processingState":"VALID"}}]}`))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "publish", "testflight", "--app", "123", "--build-number", "6", "--platform", "IOS", "--group", "Internal")
	if err == nil {
		t.Fatalf("expected ambiguity failure, got stdout=%s", stdout)
	}
	for _, want := range []string{
		`"status":"failed"`,
		`"failureStage":"build_lookup"`,
		`"failureCode":"build_lookup_failed"`,
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected %q in stdout, got %s", want, stdout)
		}
	}
	if !shared.IsAmbiguousSelection(err) {
		t.Fatalf("expected ambiguous selection error, got %v", err)
	}
	for _, want := range []string{"\n  build-new  ", "\n  build-old  ", "\nOr narrow the match with --version."} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q in error, got %v", want, err)
		}
	}
	assertBuildsRequestOrder(t, reg, "GET /v1/apps/123/betaGroups", "GET /v1/builds")
}

func TestPublishTestflightExistingBuildNumberWithoutMatchExitsNotFound(t *testing.T) {
	tests := []struct {
		name     string
		register func(*asctest.Registry)
		args     []string
	}{
		{
			name: "no build has the number",
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/builds", "filter[app]=123", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=42", "limit=200", "sort=-uploadedDate"),
					asctest.JSON(http.StatusOK, `{"data":[]}`))
			},
		},
		{
			name: "version has no pre-release version",
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/preReleaseVersions", "filter[app]=123", "filter[platform]=IOS", "filter[version]=6.1.2", "limit=200"),
					asctest.JSON(http.StatusOK, `{"data":[]}`))
			},
			args: []string{"--version", "6.1.2"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal","isInternalGroup":true}}]}`))
			tt.register(reg)

			args := append([]string{"publish", "testflight", "--app", "123", "--build-number", "42", "--platform", "IOS", "--group", "Internal"}, tt.args...)
			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), args...)
			if err == nil {
				t.Fatalf("expected lookup failure, got stdout=%s", stdout)
			}
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d (err=%v)", got, rootcmd.ExitNotFound, err)
			}
			if !strings.Contains(stdout, `"failureStage":"build_lookup"`) {
				t.Fatalf("expected build_lookup failure receipt, got %s", stdout)
			}
		})
	}
}

func TestPublishTestflightExistingBuildNumberFiltersByVersion(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal","isInternalGroup":true}}]}`))
	reg.Register(asctest.GET("/v1/preReleaseVersions", "filter[app]=123", "filter[platform]=IOS", "filter[version]=6.0.0", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"preReleaseVersions","id":"pr-600","attributes":{"version":"6.0.0","platform":"IOS"}}]}`))
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123", "filter[preReleaseVersion]=pr-600", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=6", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-600","attributes":{"version":"6","processingState":"VALID"}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-600/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/builds/build-600/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-600","attributes":{"version":"6.0.0","platform":"IOS"}}}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-1/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.POST("/v1/builds/build-600/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	registerGroupTester(reg, "group-1")

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "publish", "testflight", "--app", "123", "--build-number", "6", "--version", "6.0.0", "--platform", "IOS", "--group", "Internal")
	if err != nil {
		t.Fatalf("run error: %v (stderr=%q)", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"buildId":"build-600"`) {
		t.Fatalf("expected build-600 in stdout, got %s", stdout)
	}
	if got := decodePublishTestFlightSubmitOutput(t, stdout).BuildVersion; got != "6.0.0" {
		t.Fatalf("buildVersion = %q, want 6.0.0", got)
	}
}

func TestPublishTestflightExistingBuildProcessingBlocksBeforePost(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"PROCESSING"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))

	stdout, stderr, runErr := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-1",
	}...)

	if runErr == nil || !strings.Contains(runErr.Error(), "still processing") {
		t.Fatalf("expected processing preflight error, got %v", runErr)
	}
	for _, req := range reg.Requests() {
		if req.Method == http.MethodPost {
			t.Fatalf("unexpected POST during processing preflight: %s %s", req.Method, req.URL.Path)
		}
	}
	if !strings.Contains(stdout, `"failureStage":"build_processing"`) || !strings.Contains(stdout, `"processingState":"PROCESSING"`) || stderr != "" {
		t.Fatalf("unexpected receipt/stderr: stdout=%q stderr=%q", stdout, stderr)
	}
	hinted, ok := errors.AsType[*shared.HintedError](runErr)
	if !ok || !strings.Contains(hinted.Hint, "--wait") {
		t.Fatalf("expected --wait hint on error, got %+v (ok=%v)", hinted, ok)
	}
	if got := shared.JSONRecoveryHint(runErr); !strings.Contains(got, "--wait") {
		t.Fatalf("expected JSON recovery hint with --wait, got %q", got)
	}
}

func TestPublishTestflightExistingBuildWithWaitRetriesPropagation404(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false,"externalBuildState":"IN_BETA_TESTING"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
	reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false,"publicLinkEnabled":true}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1", "include=buildUpload"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.GET("/v1/betaGroups/group-1/relationships/builds", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"publish", "testflight",
		"--app", "123",
		"--build-id", "build-1",
		"--group", "group-1",
		"--wait",
		"--poll-interval", "1ms",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if !strings.Contains(stderr, "TestFlight build build-1 is still propagating; retrying beta-group assignment") {
		t.Fatalf("expected propagation retry diagnostic on stderr, got %q", stderr)
	}
	if strings.Contains(stderr, "Uploaded TestFlight build") {
		t.Fatalf("existing build diagnostic must not claim upload: %q", stderr)
	}
	if !strings.Contains(stdout, `"buildId":"build-1"`) || !strings.Contains(stdout, `"groupIds":["group-1"]`) {
		t.Fatalf("expected successful receipt, got %q", stdout)
	}
}

func TestPublishTestflightExistingBuild404IncludesDiagnosticHintsWithoutExtraReads(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		wantExit     int
		wantHint     string
		wantJSONHint string
	}{
		{
			name:         "build propagation 404",
			status:       http.StatusNotFound,
			wantExit:     rootcmd.ExitNotFound,
			body:         `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`,
			wantHint:     "--wait",
			wantJSONHint: "--wait",
		},
		{
			name:         "beta group 404",
			status:       http.StatusNotFound,
			wantExit:     rootcmd.ExitNotFound,
			body:         `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'betaGroups' with id 'group-1'"}]}`,
			wantHint:     "asc testflight groups list",
			wantJSONHint: "asc testflight groups list",
		},
		{
			name:         "missing beta app description 422",
			status:       http.StatusUnprocessableEntity,
			wantExit:     rootcmd.ExitHTTPUnprocessable,
			body:         `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE.MISSING_BETA_APP_DESCRIPTION","title":"The request entity is not processable.","detail":"A beta app description is required."}]}`,
			wantHint:     `asc testflight app-localizations list --app "123"`,
			wantJSONHint: "asc testflight app-localizations update --id LOCALIZATION_ID --description DESCRIPTION",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/build-1/app"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
			reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External","isInternalGroup":false}}]}`))
			reg.Register(asctest.GET("/v1/betaGroups/group-1/relationships/builds", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.GET("/v1/builds/build-1"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
			reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
			reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`),
				asctest.JSON(tc.status, tc.body))

			_, _, runErr := runRootWithDeps(t, stubClient(t, reg), []string{
				"publish", "testflight",
				"--app", "123",
				"--build-id", "build-1",
				"--group", "group-1",
			}...)
			if runErr == nil {
				t.Fatal("expected failure")
			}
			if got := rootcmd.ExitCodeFromError(runErr); got != tc.wantExit {
				t.Fatalf("exit code = %d, want %d", got, tc.wantExit)
			}
			var apiErr *asc.APIError
			if !errors.As(runErr, &apiErr) || apiErr.StatusCode != tc.status {
				t.Fatalf("expected HTTP %d APIError in chain, got %v", tc.status, runErr)
			}
			if len(reg.Requests()) != 6 {
				t.Fatalf("request count = %d, want 6 with no confirming GET or retry", len(reg.Requests()))
			}
			hinted, ok := errors.AsType[*shared.HintedError](runErr)
			if !ok || !strings.Contains(hinted.Hint, tc.wantHint) {
				t.Fatalf("hint = %+v (ok=%v), want %q", hinted, ok, tc.wantHint)
			}
			if got := shared.JSONRecoveryHint(runErr); !strings.Contains(got, tc.wantJSONHint) {
				t.Fatalf("json recovery hint = %q, want %q", got, tc.wantJSONHint)
			}
		})
	}
}

func TestPublishTestflightInternal404NamesMissingTestFlightRecord(t *testing.T) {
	tests := []struct {
		name         string
		detailStatus int
		detailBody   string
		wantHint     string
		rejectHint   string
	}{
		{
			name:         "build has no buildBetaDetail",
			detailStatus: http.StatusNotFound,
			detailBody:   `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'buildBetaDetails' with id 'build-1'"}]}`,
			wantHint:     "has no TestFlight record",
			rejectHint:   "still propagating",
		},
		{
			name:         "build has a buildBetaDetail",
			detailStatus: http.StatusOK,
			detailBody:   `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"internalBuildState":"IN_BETA_TESTING"}}}`,
			wantHint:     "--include buildBetaDetail,betaGroups",
			rejectHint:   "has no TestFlight record",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/build-1/app"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"123"}}`))
			reg.Register(asctest.GET("/v1/apps/123/betaGroups", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true}}]}`))
			reg.Register(asctest.GET("/v1/betaGroups/group-internal/relationships/builds", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.GET("/v1/builds/build-1"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`))
			reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`))
			reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-internal"}]}`),
				asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`))
			reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
				asctest.JSON(tc.detailStatus, tc.detailBody))

			_, _, runErr := runRootWithDeps(t, stubClient(t, reg), []string{
				"publish", "testflight",
				"--app", "123",
				"--build-id", "build-1",
				"--group", "group-internal",
			}...)

			hinted, ok := errors.AsType[*shared.HintedError](runErr)
			if !ok || !strings.Contains(hinted.Hint, tc.wantHint) || strings.Contains(hinted.Hint, tc.rejectHint) {
				t.Fatalf("hint = %+v (ok=%v, err=%v), want %q and not %q", hinted, ok, runErr, tc.wantHint, tc.rejectHint)
			}
			if got := shared.JSONRecoveryHint(runErr); strings.Contains(got, "no TestFlight record") != (tc.detailStatus == http.StatusNotFound) {
				t.Fatalf("JSON recovery hint = %q, want it to name a missing TestFlight record only when the read returns 404", got)
			}
		})
	}
}
