package builds

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestBuildsDsymsCommandGivesEachDownloadFreshTimeout(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_TIMEOUT", "2s")

	apiCalls := 0
	client := newBuildsWaitTestClient(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v1/builds/build-1" {
			return nil, fmt.Errorf("unexpected App Store Connect path: %s", req.URL.Path)
		}
		apiCalls++
		if apiCalls == 1 {
			return buildsWaitJSONResponse(http.StatusOK, `{
				"data":{"type":"builds","id":"build-1","attributes":{"version":"42"}}
			}`)
		}
		if apiCalls == 2 {
			return buildsWaitJSONResponse(http.StatusOK, `{
				"data":{"type":"builds","id":"build-1","attributes":{"version":"42"}},
				"included":[
					{"type":"buildBundles","id":"bundle-1","attributes":{"bundleId":"com.example.app","dSYMUrl":"https://downloads.example/one.zip"}},
					{"type":"buildBundles","id":"bundle-2","attributes":{"bundleId":"com.example.extension","dSYMUrl":"https://downloads.example/two.zip"}}
				]
			}`)
		}
		return nil, fmt.Errorf("unexpected App Store Connect request %d", apiCalls)
	})

	var downloadDeadlines []time.Time
	downloads := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		deadline, ok := req.Context().Deadline()
		if !ok {
			return nil, fmt.Errorf("dSYM download has no deadline")
		}
		downloadDeadlines = append(downloadDeadlines, deadline)
		if len(downloadDeadlines) == 1 {
			time.Sleep(15 * time.Millisecond)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(strings.NewReader("symbols")),
			Request:    req,
		}, nil
	})

	d, _ := newBuildsTestDeps(func() (*asc.Client, error) { return client, nil })
	d.HTTPTransport = func() http.RoundTripper { return downloads }
	cmd := newBuildsDsymsCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--build-id", "build-1",
		"--output-dir", t.TempDir(),
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	var execErr error
	synctest.Test(t, func(t *testing.T) { execErr = cmd.Exec(t.Context(), nil) })
	if execErr != nil {
		t.Fatalf("BuildsDsymsCommand.Exec() error: %v", execErr)
	}

	if len(downloadDeadlines) != 2 {
		t.Fatalf("download requests = %d, want 2", len(downloadDeadlines))
	}
	if delta := downloadDeadlines[1].Sub(downloadDeadlines[0]); delta != 15*time.Millisecond {
		t.Fatalf("second download deadline advanced by %v, want 15ms from a fresh timeout", delta)
	}
}

// App Store Connect can report symbols and still offer no download, so both a
// plain run and a wait must point to the archive instead of only finding none.
func TestBuildsDsymsPointsToArchiveWhenSymbolsHaveNoDownload(t *testing.T) {
	const advice = "look in the dSYMs folder of the .xcarchive"
	for _, wait := range []bool{false, true} {
		t.Run(fmt.Sprintf("wait=%t", wait), func(t *testing.T) {
			client := newBuildsWaitTestClient(t, func(req *http.Request) (*http.Response, error) {
				return buildsWaitJSONResponse(http.StatusOK, `{
					"data":{"type":"builds","id":"build-1","attributes":{"version":"42"}},
					"included":[{"type":"buildBundles","id":"bundle-1","attributes":{"bundleId":"com.example.app","includesSymbols":true}}]
				}`)
			})
			d, stderr := newBuildsTestDeps(func() (*asc.Client, error) { return client, nil })
			args := []string{"--build-id", "build-1", "--output-dir", t.TempDir(), "--output", "json"}
			if wait {
				args = append(args, "--wait", "--timeout", "3m", "--poll-interval", "1m")
			}
			var err error
			synctest.Test(t, func(t *testing.T) { err = newBuildsDsymsCommand(d).ParseAndRun(t.Context(), args) })
			if (err != nil) != wait {
				t.Fatalf("unexpected result %v", err)
			}
			if got := strings.Count(stderr.String(), advice); got != 1 {
				t.Fatalf("expected the archive advice once, got %d in %q", got, stderr.String())
			}
		})
	}
}
