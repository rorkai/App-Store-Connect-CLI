package cmdtest

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

const buildsInfoWaitBuild78 = `{"data":[{"type":"builds","id":"build-78","attributes":{"version":"78","uploadedDate":"2026-09-30T10:05:00Z","processingState":"PROCESSING"}}],"links":{}}`

// buildsInfoWaitAPI answers the build-number lookup with no builds until it
// has been asked emptyPolls times, then with build-78.
func buildsInfoWaitAPI(t *testing.T, emptyPolls int, upload string) (http.RoundTripper, func() int) {
	t.Helper()

	var mu sync.Mutex
	lookups := 0
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, ""
		switch req.URL.Path {
		case "/v1/builds":
			query := req.URL.Query()
			if query.Get("filter[app]") != "123456789" || query.Get("filter[version]") != "78" {
				t.Errorf("unexpected build lookup query %q", req.URL.RawQuery)
			}
			mu.Lock()
			lookups++
			found := lookups > emptyPolls
			mu.Unlock()
			body = buildsWaitPendingEmptyCollection
			if found {
				body = buildsInfoWaitBuild78
			}
		case "/v1/preReleaseVersions":
			body = `{"data":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.0.12","platform":"IOS"}}],"links":{}}`
		case "/v1/apps/123456789/buildUploads":
			body = upload
		case "/v1/builds/build-78/preReleaseVersion":
			body = `{"data":{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.0.12","platform":"IOS"}}}`
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL.String())
			status, body = http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"not found"}]}`
		}
		return &http.Response{
			StatusCode: status,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}, nil
	})
	return rt, func() int {
		mu.Lock()
		defer mu.Unlock()
		return lookups
	}
}

func TestBuildsInfoWaitShowsBuildOnceVisible(t *testing.T) {
	setupBuildsWaitPendingTest(t)
	api, lookups := buildsInfoWaitAPI(t, 2, buildsWaitPendingUploadProcessing)

	stdout, stderr, code := runBuildsWaitPending(t, api, []string{
		"builds", "info",
		"--app", "123456789",
		"--build-number", "78",
		"--platform", "IOS",
		"--wait",
		"--timeout", "1m",
		"--poll-interval", "20ms",
		"--output", "json",
	})

	if code != cmd.ExitSuccess {
		t.Fatalf("exit code = %d, want 0; stderr=%q", code, stderr)
	}
	if got := lookups(); got != 3 {
		t.Fatalf("build lookups = %d, want 3 (two empty polls, then the build)", got)
	}
	if !strings.Contains(stdout, `"id":"build-78"`) || !strings.Contains(stdout, `"id":"prv-1"`) {
		t.Fatalf("expected build-78 with its pre-release version on stdout, got %q", stdout)
	}
	if strings.Count(stderr, "Waiting for build discovery...") != 2 {
		t.Fatalf("expected two discovery progress lines on stderr, got %q", stderr)
	}
}

func TestBuildsInfoWaitTimeoutReportsUploadAndWaitCommand(t *testing.T) {
	setupBuildsWaitPendingTest(t)
	api, _ := buildsInfoWaitAPI(t, 1<<30, buildsWaitPendingUploadComplete)

	stdout, stderr, code := runBuildsWaitPending(t, api, []string{
		"builds", "info",
		"--app", "123456789",
		"--build-number", "78",
		"--version", "1.0.12",
		"--platform", "IOS",
		"--wait",
		"--timeout", "200ms",
		"--poll-interval", "20ms",
	})

	if code != cmd.ExitNotFound {
		t.Fatalf("exit code = %d, want %d; stderr=%q", code, cmd.ExitNotFound, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	want := "Error: builds info: timed out after 200ms waiting for a matching build to appear; " +
		`build upload "upload-78" (version 1.0.12, build 78, IOS) is COMPLETE and not yet visible as a build; ` +
		"a just-uploaded build may still be processing; wait for it with `asc builds wait --app 123456789 --build-number 78 --version 1.0.12 --platform IOS`\n"
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr missing %q, got %q", want, stderr)
	}
}
