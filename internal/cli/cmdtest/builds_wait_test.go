package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestBuildsWaitByBuildIDPollsUntilValid(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds/build-1", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"PROCESSING","version":"42"}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","version":"42"}}}`))

	stdout, stderr, err := runCommandOnFakeClock(t, []string{"builds", "wait", "--build-id", "build-1", "--poll-interval", "1ms", "--timeout", "200ms"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.Contains(stdout, `"id":"build-1"`) {
		t.Fatalf("expected build output, got %q", stdout)
	}
	waitResult := parseBuildsWaitJSON(t, stdout)
	if waitResult.BuildID != "build-1" {
		t.Fatalf("expected buildId=build-1, got %q", waitResult.BuildID)
	}
	if waitResult.BuildNumber != "42" {
		t.Fatalf("expected buildNumber=42, got %q", waitResult.BuildNumber)
	}
	if waitResult.ProcessingState != "VALID" {
		t.Fatalf("expected processingState=VALID, got %q", waitResult.ProcessingState)
	}
	if strings.TrimSpace(waitResult.Elapsed) == "" {
		t.Fatalf("expected non-empty elapsed in output, got %q", waitResult.Elapsed)
	}
	if !strings.Contains(stderr, "Waiting for build build-1... (PROCESSING") {
		t.Fatalf("expected processing progress output, got %q", stderr)
	}
	if !strings.Contains(stderr, "Waiting for build build-1... (VALID") {
		t.Fatalf("expected terminal-state progress output, got %q", stderr)
	}
}

// A caller that passes the uploadId of asc builds upload must get its build,
// and an ID that is neither must be told where build IDs come from.
func TestBuildsWaitByBuildIDFollowsBuildUpload(t *testing.T) {
	missing := func(resource string) string {
		return `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '` + resource + `' with id 'upload-1'"}]}`
	}
	args := []string{"builds", "wait", "--build-id", "upload-1", "--poll-interval", "1ms", "--timeout", "200ms"}

	t.Run("upload", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
		reg := asctest.NewRegistry(t)
		reg.Install()
		reg.Register(asctest.GET("/v1/builds/upload-1", "include=buildUpload,preReleaseVersion"), asctest.JSON(http.StatusNotFound, missing("builds")))
		reg.Register(asctest.GET("/v1/buildUploads/upload-1", "include=build"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleVersion":"42","state":{"state":"PROCESSING"}}}}`))
		reg.Register(asctest.GET("/v1/buildUploads/upload-1", "include=build"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleVersion":"42","state":{"state":"COMPLETE","warnings":[{"code":"90000","description":"Example warning"}]}},"relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`))
		// Read once: the answer that ends the upload wait already is final.
		reg.Register(asctest.GET("/v1/builds/build-1"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","version":"42"}}}`))

		stdout, stderr, err := runCommandOnFakeClock(t, args)
		if err != nil {
			t.Fatalf("run error: %v", err)
		}
		if !strings.Contains(stdout, `"uploadWarnings":[{"code":"90000"`) || strings.Count(stderr, "reported 90000 (Example warning)") != 1 {
			t.Fatalf("upload warning lost or repeated, stdout=%q stderr=%q", stdout, stderr)
		}
		if got := parseBuildsWaitJSON(t, stdout); got.BuildID != "build-1" || got.ProcessingState != "VALID" {
			t.Fatalf("result = %+v, want build-1 VALID", got)
		}
	})

	t.Run("upload of another app", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
		reg := asctest.NewRegistry(t)
		reg.Install()
		reg.Register(asctest.GET("/v1/builds/upload-1/relationships/app"), asctest.JSON(http.StatusNotFound, missing("builds")))
		reg.Register(asctest.GET("/v1/builds/upload-1", "include=buildUpload,preReleaseVersion"), asctest.JSON(http.StatusNotFound, missing("builds")))
		reg.Register(asctest.GET("/v1/buildUploads/upload-1", "include=build"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"state":{"state":"COMPLETE"}},"relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`))
		reg.Register(asctest.GET("/v1/builds/build-1"),
			asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"PROCESSING"}}}`))
		reg.Register(asctest.GET("/v1/builds/build-1/relationships/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"200000002"}}`))

		_, _, err := runCommandOnFakeClock(t, append(args, "--app", "100000001"))
		if err == nil || !strings.Contains(err.Error(), `build "build-1" belongs to app "200000002", not "100000001"`) {
			t.Fatalf("error = %v, want the upload's build refused before its processing ends", err)
		}
	})

	t.Run("neither", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
		reg := asctest.NewRegistry(t)
		reg.Install()
		reg.Register(asctest.GET("/v1/builds/upload-1", "include=buildUpload,preReleaseVersion"), asctest.JSON(http.StatusNotFound, missing("builds")))
		reg.Register(asctest.GET("/v1/buildUploads/upload-1", "include=build"), asctest.JSON(http.StatusNotFound, missing("buildUploads")))

		_, _, err := runCommandOnFakeClock(t, args)
		if !asc.IsNotFound(err) {
			t.Fatalf("error = %v, want the build's 404", err)
		}
		if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "asc builds list --app APP_ID") {
			t.Fatalf("hint = %q, want how to find a build ID", hint)
		}
	})

	t.Run("upload lookup refused", func(t *testing.T) {
		setupAuth(t)
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
		reg := asctest.NewRegistry(t)
		reg.Install()
		reg.Register(asctest.GET("/v1/builds/upload-1", "include=buildUpload,preReleaseVersion"), asctest.JSON(http.StatusNotFound, missing("builds")))
		reg.Register(asctest.GET("/v1/buildUploads/upload-1", "include=build"),
			asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"This request is forbidden for security reasons"}]}`))

		_, _, err := runCommandOnFakeClock(t, args)
		if !errors.Is(err, asc.ErrForbidden) || asc.IsNotFound(err) {
			t.Fatalf("error = %v, want the upload lookup's 403", err)
		}
	})
}

// The builds list can show a new build before its own ID answers.
func TestBuildsWaitByAppKeepsWaitingWhileDiscoveredBuildIsNotReadable(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-1","attributes":{"uploadedDate":"2026-03-02T18:01:00Z","processingState":"PROCESSING","version":"42"}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`))
	reg.Register(asctest.GET("/v1/builds/build-1", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","version":"42"}}}`))

	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=42", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))

	stdout, _, err := runCommandOnFakeClock(t, []string{"builds", "wait", "--app", "123456789", "--latest", "--poll-interval", "1ms", "--timeout", "250ms"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if got := parseBuildsWaitJSON(t, stdout); got.BuildID != "build-1" || got.ProcessingState != "VALID" {
		t.Fatalf("result = %+v, want build-1 VALID", got)
	}
}

func TestBuildsWaitByAppAndBuildNumberResolvesThenWaits(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=42", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-42","attributes":{"processingState":"PROCESSING","version":"42"}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-42", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-42","attributes":{"processingState":"VALID","version":"42"}}}`))

	stdout, stderr, err := runCommandOnFakeClock(t, []string{
		"builds", "wait",
		"--app", "123456789",
		"--build-number", "42",
		"--platform", "IOS",
		"--poll-interval", "1ms",
		"--timeout", "200ms",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.Contains(stdout, `"id":"build-42"`) {
		t.Fatalf("expected build output, got %q", stdout)
	}
	waitResult := parseBuildsWaitJSON(t, stdout)
	if waitResult.BuildID != "build-42" {
		t.Fatalf("expected buildId=build-42, got %q", waitResult.BuildID)
	}
	if waitResult.BuildNumber != "42" {
		t.Fatalf("expected buildNumber=42, got %q", waitResult.BuildNumber)
	}
	if waitResult.ProcessingState != "VALID" {
		t.Fatalf("expected processingState=VALID, got %q", waitResult.ProcessingState)
	}
	if !strings.Contains(stderr, "Waiting for build build-42... (VALID") {
		t.Fatalf("expected wait progress output, got %q", stderr)
	}
}

func TestBuildsWaitByAppLatestDiscoversThenWaits(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/123456789/buildUploads", "limit=20", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-99","attributes":{"uploadedDate":"2026-03-02T18:01:00Z","processingState":"PROCESSING","version":"99"}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-99", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-99","attributes":{"processingState":"VALID","version":"99"}}}`))

	stdout, stderr, err := runCommandOnFakeClock(t, []string{
		"builds", "wait",
		"--app", "123456789",
		"--latest",
		"--poll-interval", "1ms",
		"--timeout", "250ms",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	waitResult := parseBuildsWaitJSON(t, stdout)
	if waitResult.BuildID != "build-99" {
		t.Fatalf("expected buildId=build-99, got %q", waitResult.BuildID)
	}
	if waitResult.BuildNumber != "99" {
		t.Fatalf("expected buildNumber=99, got %q", waitResult.BuildNumber)
	}
	if waitResult.ProcessingState != "VALID" {
		t.Fatalf("expected processingState=VALID, got %q", waitResult.ProcessingState)
	}
	if !strings.Contains(stderr, "Waiting for build discovery") {
		t.Fatalf("expected discovery progress output, got %q", stderr)
	}
	if !strings.Contains(stderr, "Waiting for build build-99... (VALID") {
		t.Fatalf("expected wait progress output, got %q", stderr)
	}
}

func TestBuildsWaitByAppWithSinceSkipsOlderMatch(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/preReleaseVersions", "filter[app]=123456789", "filter[platform]=IOS", "filter[version]=2.4.0", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"preReleaseVersions","id":"prv-24","attributes":{"version":"2.4.0","platform":"IOS"}}]}`))
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion]=prv-24", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=2", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-old","attributes":{"uploadedDate":"2026-03-02T17:59:00Z","processingState":"PROCESSING","version":"2"}}]}`))
	reg.Register(asctest.GET("/v1/apps/123456789/buildUploads", "filter[cfBundleShortVersionString]=2.4.0,2.4", "filter[cfBundleVersion]=2", "filter[platform]=IOS", "limit=20", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/preReleaseVersions", "filter[app]=123456789", "filter[platform]=IOS", "filter[version]=2.4.0", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"preReleaseVersions","id":"prv-24","attributes":{"version":"2.4.0","platform":"IOS"}}]}`))
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion]=prv-24", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=2", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-new","attributes":{"uploadedDate":"2026-03-02T18:01:00Z","processingState":"PROCESSING","version":"2"}}]}`))
	reg.Register(asctest.GET("/v1/builds/build-new", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-new","attributes":{"processingState":"VALID","version":"2"}}}`))

	stdout, _, err := runCommandOnFakeClock(t, []string{
		"builds", "wait",
		"--app", "123456789",
		"--version", "2.4.0",
		"--build-number", "2",
		"--platform", "IOS",
		"--since", "2026-03-02T18:00:00Z",
		"--poll-interval", "1ms",
		"--timeout", "250ms",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	waitResult := parseBuildsWaitJSON(t, stdout)
	if waitResult.BuildID != "build-new" {
		t.Fatalf("expected buildId=build-new, got %q", waitResult.BuildID)
	}
	if waitResult.BuildNumber != "2" {
		t.Fatalf("expected buildNumber=2, got %q", waitResult.BuildNumber)
	}
}

func TestBuildsWaitByBuildNumberSinceFiltersBeforeUniqueness(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=42", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{
				"data":[
					{"type":"builds","id":"build-new","attributes":{"uploadedDate":"2026-03-02T18:01:00Z","processingState":"PROCESSING","version":"42"}},
					{"type":"builds","id":"build-old","attributes":{"uploadedDate":"2026-03-02T17:59:00Z","processingState":"PROCESSING","version":"42"}}
				]
			}`))
	reg.Register(asctest.GET("/v1/builds/build-new", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-new","attributes":{"processingState":"VALID","version":"42"}}}`))

	stdout, stderr, err := runCommandOnFakeClock(t, []string{
		"builds", "wait",
		"--app", "123456789",
		"--build-number", "42",
		"--platform", "IOS",
		"--since", "2026-03-02T18:00:00Z",
		"--poll-interval", "1ms",
		"--timeout", "200ms",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	waitResult := parseBuildsWaitJSON(t, stdout)
	if waitResult.BuildID != "build-new" {
		t.Fatalf("expected buildId=build-new, got %q", waitResult.BuildID)
	}
	if waitResult.BuildNumber != "42" {
		t.Fatalf("expected buildNumber=42, got %q", waitResult.BuildNumber)
	}
	if waitResult.ProcessingState != "VALID" {
		t.Fatalf("expected processingState=VALID, got %q", waitResult.ProcessingState)
	}
	if strings.Contains(stderr, "Defaulting to IOS") {
		t.Fatalf("expected no implicit IOS default, got %q", stderr)
	}
	if !strings.Contains(stderr, "Waiting for build build-new... (VALID") {
		t.Fatalf("expected wait progress output, got %q", stderr)
	}
}

func TestBuildsWaitByBuildNumberRequiresUniqueMatch(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=42", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{
			"data":[
				{"type":"builds","id":"build-ios","attributes":{"uploadedDate":"2026-03-02T18:01:00Z","processingState":"PROCESSING","version":"42"}},
				{"type":"builds","id":"build-macos","attributes":{"uploadedDate":"2026-03-02T18:00:30Z","processingState":"PROCESSING","version":"42"}}
			]
		}`))

	stdout, stderr, runErr := runCommandOnFakeClock(t, []string{
		"builds", "wait",
		"--app", "123456789",
		"--build-number", "42",
		"--platform", "IOS",
		"--poll-interval", "1ms",
		"--timeout", "200ms",
	})

	if runErr == nil {
		t.Fatal("expected unique build-number lookup error")
	}
	if !strings.Contains(runErr.Error(), `2 builds match build number "42" for platform IOS for app 123456789; pass --build-id with one of:`) {
		t.Fatalf("expected ambiguity error, got %v", runErr)
	}
	if !strings.Contains(runErr.Error(), "build-ios") || !strings.Contains(runErr.Error(), "build-macos") {
		t.Fatalf("expected candidate build IDs in the ambiguity error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on ambiguity error, got %q", stdout)
	}
	if !isUsageClassError(runErr) {
		t.Fatalf("expected ambiguity to be a usage error, got %v", runErr)
	}
	assertUsageDiagnosticFirstLine(t, stderr, `2 builds match build number "42" for platform IOS for app 123456789; pass --build-id with one of:`)
}

func TestBuildsWaitByBuildNumberDiscoveryPollsUntilTimeout(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	requestCount := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		// Discovery also reads the app's build uploads to describe a timeout.
		if resp, ok := buildsWaitNoBuildUploads(req); ok {
			return resp, nil
		}
		requestCount++
		if req.Method != http.MethodGet {
			t.Errorf("expected GET, got %s", req.Method)
			return nil, errors.New("test transport assertion failed")
		}
		if req.URL.Path != "/v1/builds" {
			t.Errorf("expected path /v1/builds, got %s", req.URL.Path)
			return nil, errors.New("test transport assertion failed")
		}

		query := req.URL.Query()
		if query.Get("filter[app]") != "123456789" {
			t.Errorf("expected filter[app]=123456789, got %q", query.Get("filter[app]"))
			return nil, errors.New("test transport assertion failed")
		}
		if query.Get("filter[version]") != "42" {
			t.Errorf("expected filter[version]=42, got %q", query.Get("filter[version]"))
			return nil, errors.New("test transport assertion failed")
		}
		if query.Get("filter[preReleaseVersion.platform]") != "IOS" {
			t.Errorf("expected IOS platform filter, got %q", query.Get("filter[preReleaseVersion.platform]"))
			return nil, errors.New("test transport assertion failed")
		}

		body := `{"data":[]}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "wait",
			"--app", "123456789",
			"--build-number", "42",
			"--platform", "IOS",
			"--poll-interval", "1ms",
			"--timeout", "50ms",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
	})

	if runErr == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(runErr.Error(), "timed out resolving build selector") {
		t.Fatalf("expected selector timeout error, got %v", runErr)
	}
	if requestCount < 2 {
		t.Fatalf("expected multiple discovery polls, got %d", requestCount)
	}
	if strings.Contains(stderr, "Defaulting to IOS") {
		t.Fatalf("expected no implicit IOS default, got %q", stderr)
	}
	if !strings.Contains(stderr, "Waiting for build discovery") {
		t.Fatalf("expected discovery progress output, got %q", stderr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on timeout, got %q", stdout)
	}
}

func TestBuildsWaitByAppDiscoveryTimeoutReturnsError(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		// Discovery also reads the app's build uploads to describe a timeout.
		if resp, ok := buildsWaitNoBuildUploads(req); ok {
			return resp, nil
		}
		if req.URL.Path != "/v1/builds" {
			t.Fatalf("expected path /v1/builds, got %s", req.URL.Path)
		}
		body := `{"data":[]}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "wait",
			"--app", "123456789",
			"--latest",
			"--poll-interval", "1ms",
			"--timeout", "10ms",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
	})

	if runErr == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(runErr.Error(), "timed out resolving build selector") {
		t.Fatalf("expected timeout resolving selector error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on timeout, got %q", stdout)
	}
}

func TestBuildsWaitRequestTimeoutBudgetIsNotReportedAsOverallTimeout(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		requestPath string
		wrongText   string
	}{
		{
			name:        "processing",
			args:        []string{"builds", "wait", "--build-id", "build-1", "--poll-interval", "1ms", "--timeout", "5s"},
			requestPath: "/v1/builds/build-1",
			wrongText:   "timed out waiting for build",
		},
		{
			name:        "discovery",
			args:        []string{"builds", "wait", "--app", "123456789", "--latest", "--poll-interval", "1ms", "--timeout", "5s"},
			requestPath: "/v1/builds",
			wrongText:   "timed out resolving build selector",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_MAX_RETRIES", "0")

			originalTransport := http.DefaultTransport
			t.Cleanup(func() {
				http.DefaultTransport = originalTransport
			})

			requestCount := 0
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requestCount++
				if req.URL.Path != test.requestPath {
					t.Fatalf("request path = %q, want %q", req.URL.Path, test.requestPath)
				}
				return nil, context.DeadlineExceeded
			})

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(test.args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
			})

			if runErr == nil {
				t.Fatal("expected request-timeout budget error")
			}
			if !strings.Contains(runErr.Error(), "giving up after 6 consecutive transient App Store Connect errors") {
				t.Fatalf("expected consecutive-failure explanation, got %v", runErr)
			}
			if strings.Contains(runErr.Error(), test.wrongText) {
				t.Fatalf("request failures were reported as the overall timeout: %v", runErr)
			}
			if requestCount != 6 {
				t.Fatalf("request count = %d, want 6", requestCount)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, "transient App Store Connect error while waiting (5/5)") {
				t.Fatalf("expected tolerated-failure diagnostics, got %q", stderr)
			}
		})
	}
}

func TestBuildsWaitTerminalFailureStatesReturnError(t *testing.T) {
	for _, test := range []struct {
		state string
		flags []string
	}{
		{state: "INVALID", flags: []string{"--fail-on-invalid"}},
		{state: "FAILED"},
	} {
		t.Run(test.state, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/builds/build-1", "include=buildUpload,preReleaseVersion"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"`+test.state+`","version":"42"}}}`))
			reg.Register(asctest.GET("/v1/builds/build-1/app"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`))
			reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`))

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			args := append([]string{"builds", "wait", "--build-id", "build-1", "--poll-interval", "1ms", "--timeout", "100ms"}, test.flags...)
			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse(args); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
			})

			if runErr == nil {
				t.Fatalf("expected %s-state failure error", test.state)
			}
			if errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected runtime error, got usage error: %v", runErr)
			}
			if !strings.Contains(runErr.Error(), "build processing failed with state "+test.state) {
				t.Fatalf("expected %s failure, got %v", test.state, runErr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout on failure, got %q", stdout)
			}
			if !strings.Contains(stderr, "Waiting for build build-1... ("+test.state) {
				t.Fatalf("expected progress output on stderr, got %q", stderr)
			}
		})
	}
}

type buildsWaitJSONResult struct {
	Data struct {
		ID         string `json:"id"`
		Attributes struct {
			Version         string `json:"version"`
			ProcessingState string `json:"processingState"`
		} `json:"attributes"`
	} `json:"data"`
	BuildID         string `json:"buildId"`
	BuildNumber     string `json:"buildNumber"`
	ProcessingState string `json:"processingState"`
	Elapsed         string `json:"elapsed"`
}

// Build numbers repeat across versions, so a wait without --version must name
// the build it picked, and say so when that build cannot be a new upload.
func TestBuildsWaitNamesMatchedBuild(t *testing.T) {
	const (
		listed   = `{"data":[{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","version":"1","uploadedDate":"2026-03-21T10:00:00Z"}}]}`
		readBack = `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","version":"1","uploadedDate":"2026-03-21T10:00:00Z"ENCRYPTION}},"included":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.0","platform":"IOS"}}]}`
		found    = "Matched build 1 of version 1.0, uploaded 2026-03-21T10:00:00Z"
		older    = found + ". It was already finished when first seen; to wait for a newer upload, add --version or --since\n"
		held     = "Note: the build shows no export compliance answer, so TestFlight may hold it"
		upload   = "Waiting for build discovery... (build upload of version 1.0 is PROCESSING, 0s elapsed)\n"
	)
	for _, tt := range []struct {
		name       string
		missFirst  bool
		encryption string
		want       []string
		absent     []string
	}{
		{name: "final before the wait", want: []string{older, held}},
		{name: "appears during the wait", missFirst: true, encryption: `,"usesNonExemptEncryption":false`, want: []string{upload, found + "\n"}, absent: []string{held}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Install()
			list := asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion.platform]=IOS", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "filter[version]=1", "limit=200", "sort=-uploadedDate")
			if tt.missFirst {
				reg.Register(list, asctest.JSON(http.StatusOK, `{"data":[]}`))
				reg.Register(asctest.GET("/v1/apps/123456789/buildUploads", "filter[cfBundleVersion]=1", "filter[platform]=IOS", "limit=20", "sort=-uploadedDate"),
					asctest.JSON(http.StatusOK, `{"data":[{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0","cfBundleVersion":"1","platform":"IOS","state":{"state":"PROCESSING"}}}]}`))
			}
			reg.Register(list, asctest.JSON(http.StatusOK, listed))
			reg.Register(asctest.GET("/v1/builds/build-1", "include=buildUpload,preReleaseVersion"),
				asctest.JSON(http.StatusOK, strings.Replace(readBack, "ENCRYPTION", tt.encryption, 1)))

			stdout, stderr, err := runCommandOnFakeClock(t, []string{"builds", "wait", "--app", "123456789", "--build-number", "1", "--platform", "IOS"})
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !strings.Contains(stdout, `"version":"1.0"`) {
				t.Fatalf("expected the marketing version in the receipt, got %q", stdout)
			}
			for _, want := range tt.want {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr misses %q, got %q", want, stderr)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(stderr, absent) {
					t.Errorf("unexpected %q in stderr %q", absent, stderr)
				}
			}
		})
	}
}

// App Store Connect lists a build only after processing, so --latest can pick
// the previous build right after an upload.
func TestBuildsWaitLatestNamesNewerProcessingUpload(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Install()
	const attributes = `"attributes":{"processingState":"VALID","version":"45","uploadedDate":"2026-03-21T10:00:00Z"}`
	reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[processingState]=PROCESSING,FAILED,INVALID,VALID", "limit=200", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-45",`+attributes+`}]}`))
	reg.Register(asctest.GET("/v1/builds/build-45", "include=buildUpload,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-45","attributes":{"processingState":"VALID","version":"45"}}}`))
	reg.Register(asctest.GET("/v1/apps/123456789/buildUploads", "filter[state]=PROCESSING", "limit=20", "sort=-uploadedDate"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"buildUploads","id":"upload-46","attributes":{"cfBundleShortVersionString":"1.2","cfBundleVersion":"46","platform":"IOS","uploadedDate":"2026-03-22T10:00:00Z","state":{"state":"PROCESSING"}}}]}`))

	stdout, stderr, err := runCommandOnFakeClock(t, []string{"builds", "wait", "--app", "123456789", "--latest"})
	if err != nil || parseBuildsWaitJSON(t, stdout).BuildID != "build-45" {
		t.Fatalf("expected build-45, got error %v, stdout %q", err, stdout)
	}
	if want := `build 46 of version 1.2 was uploaded later and is still PROCESSING; wait for it with: asc builds wait --build-id "upload-46"`; !strings.Contains(stderr, want) {
		t.Fatalf("stderr misses %q, got %q", want, stderr)
	}
}

func parseBuildsWaitJSON(t *testing.T, stdout string) buildsWaitJSONResult {
	t.Helper()

	var parsed buildsWaitJSONResult
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("failed to parse builds wait output JSON %q: %v", stdout, err)
	}
	return parsed
}

// buildsWaitNoBuildUploads answers the build-upload lookup that build
// discovery makes on polls that find no build, with no uploads.
func buildsWaitNoBuildUploads(req *http.Request) (*http.Response, bool) {
	if req.URL.Path != "/v1/apps/123456789/buildUploads" {
		return nil, false
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}, true
}

func TestBuildsWaitReportsUploadWarningsWithoutFailing(t *testing.T) {
	const build = `"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","version":"42"}}`
	upload := func(warnings string) string {
		return `{` + build + `,"included":[{"type":"buildUploads","id":"upload-1","attributes":{"state":{"state":"COMPLETE","warnings":` + warnings + `}}}]}`
	}
	tests := []struct {
		name       string
		status     int
		body       string
		plainRead  bool
		wantStderr string
		wantJSON   string
	}{
		{
			name: "warning", status: http.StatusOK,
			body:       upload(`[{"code":"90000","description":"Example warning"}]`),
			wantStderr: "Warning: App Store Connect reported 90000 (Example warning)\n",
			wantJSON:   `"uploadWarnings":[{"code":"90000","description":"Example warning"}]`,
		},
		{name: "unexpected warning shape", status: http.StatusOK, body: upload(`"text"`)},
		{name: "include refused", status: http.StatusForbidden, body: `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR"}]}`, plainRead: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/builds/build-1", "include=buildUpload,preReleaseVersion"), asctest.JSON(tt.status, tt.body))
			if tt.plainRead {
				// The refusal is remembered: later polls ask only once each.
				reg.Register(asctest.GET("/v1/builds/build-1"), asctest.JSON(http.StatusOK, strings.Replace(`{`+build+`}`, "VALID", "PROCESSING", 1)))
				reg.Register(asctest.GET("/v1/builds/build-1"), asctest.JSON(http.StatusOK, `{`+build+`}`))
			}

			stdout, stderr, err := runCommandOnFakeClock(t, []string{"builds", "wait", "--build-id", "build-1"})
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if tt.wantJSON == "" {
				if strings.Contains(stdout, "uploadWarnings") || strings.Contains(stderr, "Warning:") {
					t.Fatalf("expected no warning, stdout=%q stderr=%q", stdout, stderr)
				}
				return
			}
			if !strings.Contains(stdout, tt.wantJSON) || !strings.Contains(stderr, tt.wantStderr) {
				t.Fatalf("missing warning, stdout=%q stderr=%q", stdout, stderr)
			}
		})
	}
}
