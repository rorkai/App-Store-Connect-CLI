package cmdtest

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

// A wait that outlives a token asc cannot renew ends like a timeout and names
// the token, instead of failing like a wrong key.
func TestWaitsEndWithUnrenewableToken(t *testing.T) {
	const processing = `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"PROCESSING"},"relationships":{"app":{"data":{"type":"apps","id":"123456789"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"version-1"}}}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/builds/build-1"}}`
	const running = `{"data":{"type":"ciBuildRuns","id":"run-1","attributes":{"number":7,"executionProgress":"RUNNING"}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/ciBuildRuns/run-1"}}`
	t.Setenv("ASC_APP_ID", "com.example.app")
	typedApp, _ := shared.ShellQuote("@env:ASC_APP_ID")
	const inReview = `{"data":[{"type":"builds","id":"build-0","attributes":{"version":"41"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/builds"}}`
	asctest.SwapDefaultTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := `{"data":[],"links":{"self":"` + req.URL.String() + `"}}`
		if req.URL.Query().Get("filter[bundleId]") != "" {
			// The token ends while this lookup runs.
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		if req.URL.Query().Get("filter[betaAppReviewSubmission.betaReviewState]") != "" {
			body = inReview
		} else if strings.Contains(req.URL.Path, "/ciBuildRuns/") {
			body = running
		} else if strings.HasSuffix(req.URL.Path, "/builds/build-1") {
			body = processing
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))

	for _, test := range []struct {
		name string
		left time.Duration
		args []string
		code int
		want string
	}{
		{"builds wait", 20 * time.Minute, []string{"builds", "wait", "--build-id", "build-1", "--timeout", "30m"}, cmd.ExitError, `build "build-1" is PROCESSING; processing has not finished; resume with: asc builds wait --build-id build-1`},
		{"report pending", 20 * time.Minute, []string{"builds", "wait", "--build-id", "build-1", "--timeout", "30m", "--report-pending"}, cmd.ExitPending, "resume with: asc builds wait --build-id build-1"},
		{"token about to end", 3 * time.Second, []string{"builds", "wait", "--build-id", "build-1", "--timeout", "30m", "--report-pending"}, cmd.ExitPending, "resume with: asc builds wait --build-id build-1"},
		{"nothing visible", 20 * time.Minute, []string{"builds", "wait", "--app", "123456789", "--build-number", "42", "--platform", "IOS", "--timeout", "30m", "--report-pending", "--output", "table"}, cmd.ExitPending, "resume with: asc builds wait --app 123456789"},
		{"configured app not resolved", 3 * time.Second, []string{"builds", "wait", "--build-number", "42", "--timeout", "30m", "--report-pending"}, cmd.ExitPending, "resume with: asc builds wait --build-number 42"},
		{"typed app not resolved", 3 * time.Second, []string{"builds", "wait", "--app", "@env:ASC_APP_ID", "--latest", "--timeout", "30m", "--report-pending"}, cmd.ExitPending, "resume with: asc builds wait --app " + typedApp + " --latest"},
		{"xcode cloud", 20 * time.Minute, []string{"xcode-cloud", "status", "--run-id", "run-1", "--wait", "--timeout", "30m"}, cmd.ExitError, "last status: RUNNING"},
		{"builds info app lookup", 20 * time.Second, []string{"builds", "info", "--app", "com.example.app", "--latest", "--wait", "--timeout", "30m"}, cmd.ExitAuth, "the token in ASC_BEARER_TOKEN expires at"},
		{"beta review slot", 22 * time.Minute, []string{"testflight", "review", "submit", "--build-id", "build-1", "--confirm", "--wait", "--timeout", "30m"}, cmd.ExitError, "nothing was submitted: build build-0 (build number 41)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				end := time.Now().Add(test.left)
				token := signedTestToken(t, end)
				stdout, stderr, err := runRootWithDeps(t, func() (*asc.Client, error) {
					return asc.NewClientFromBearerToken(t.Context(), token, nil, 0)
				}, test.args...)
				if code := cmd.ExitCodeFromError(err); code != test.code || err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("exit code = %d, error = %v; want %d and %q", code, err, test.code, test.want)
				}
				if strings.Contains(stdout, `"appId":"com.`) {
					t.Fatalf("stdout = %s; want no appId for an app that was not resolved", stdout)
				}
				reason := "the token in ASC_BEARER_TOKEN expires at " + end.UTC().Format(time.RFC3339)
				if !strings.HasPrefix(stderr, "Note: this wait can end early: "+reason) || strings.Count(strings.ToLower(strings.SplitN(stderr, "\n", 2)[1]+err.Error()), strings.ToLower(reason)) != 1 || !strings.Contains(stderr, "ASC_BEARER_TOKEN_COMMAND") {
					t.Fatalf("stderr = %q, error = %v; want the token end named once at the start and once at the end", stderr, err)
				}
				if hint := string(shared.JSONRecoveryHint(err)) + errfmt.JSONBearerTokenRecoveryHint(err); !strings.Contains(hint, "ASC_BEARER_TOKEN_COMMAND") {
					t.Fatalf("JSON hint = %q, want the way to a new token", hint)
				}
				if time.Now().After(end) {
					t.Fatalf("the wait ended at %s, after its token", time.Now())
				}
			})
		})
	}

	t.Run("publish and upload", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client, err := asc.NewClientFromBearerToken(t.Context(), signedTestToken(t, time.Now().Add(20*time.Minute)), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			d, _, stderr := newTestDeps(t, nil)
			_, err = d.WaitForBuildProcessingWithDetails(t.Context(), client, "", "build-1", 30*time.Second)
			if cmd.ExitCodeFromError(err) != cmd.ExitError || err == nil || !strings.Contains(err.Error(), `build "build-1" to finish processing: the token in ASC_BEARER_TOKEN expires at`) || strings.Count(stderr.String(), "Note:") != 1 {
				t.Fatalf("error = %v, stderr = %q", err, stderr)
			}
		})
	})
}
