package cmdtest

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Catches items printed without saying what they are: an empty Item Type
// column in tables, and JSON without a word about --include.
func TestReviewItemsListSaysWhatItemsAre(t *testing.T) {
	const (
		path      = "/v1/reviewSubmissions/sub-1/items"
		all       = "appStoreVersion,appCustomProductPageVersion,appAssetLibraryImage,appAssetLibraryVideo,appStoreVersionExperiment,appEvent,backgroundAssetVersion,gameCenterAchievementVersion,gameCenterActivityVersion,gameCenterChallengeVersion,gameCenterLeaderboardSetVersion,gameCenterLeaderboardVersion,inAppPurchaseVersion,subscriptionVersion,subscriptionGroupVersion,retentionMessageVersion"
		bare      = `{"data":[{"type":"reviewSubmissionItems","id":"item-1","attributes":{"state":"READY_FOR_REVIEW"}}]}`
		withEvent = `{"data":[{"type":"reviewSubmissionItems","id":"item-1","attributes":{"state":"READY_FOR_REVIEW"},"relationships":{"appEvent":{"data":{"type":"appEvents","id":"event-1"}}}}]}`
	)
	t.Run("table reads V2 experiments on their own", func(t *testing.T) {
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
		var includes []string
		client := newAppEventsTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			include := req.URL.Query().Get("include")
			includes = append(includes, include)
			if include == "appStoreVersionExperimentV2" {
				return jsonResponse(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"item-1","relationships":{"appStoreVersionExperimentV2":{"data":{"type":"appStoreVersionExperiments","id":"experiment-1"}}}}]}`)
			}
			return jsonResponse(http.StatusOK, bare)
		}))
		stdout, stderr, err := runRootWithDeps(t, func() (*asc.Client, error) { return client, nil }, "review", "items", "list", "--submission", "sub-1", "--output", "table")
		if err != nil || stderr != "" || len(includes) != 2 || includes[0] != all || !strings.Contains(stdout, "experiment-1") {
			t.Fatalf("err=%v includes=%v stdout=%q stderr=%q", err, includes, stdout, stderr)
		}
	})
	t.Run("interrupted V2 read is not a listing", func(t *testing.T) {
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		client := newAppEventsTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Query().Get("include") == "appStoreVersionExperimentV2" {
				cancel()
				return nil, ctx.Err()
			}
			return jsonResponse(http.StatusOK, bare)
		}))
		stdout, stderr, err := runStatusWithContext(t, ctx, func() (*asc.Client, error) { return client, nil }, "review", "items", "list", "--submission", "sub-1", "--output", "table")
		if !errors.Is(err, context.Canceled) || stdout != "" {
			t.Fatalf("err=%v stdout=%q stderr=%q, want context.Canceled and no listing", err, stdout, stderr)
		}
	})
	for _, tc := range []struct {
		name       string
		args       []string
		include    string
		body       string
		wantStdout string
		wantStderr string
	}{
		{"table asks for the targets", []string{"--output", "table"}, all, withEvent, "event-1", ""},
		{"JSON names the missing includes", []string{"--output", "json"}, "", bare, `"id":"item-1"`, "use --output table, or --include " + all + "\n"},
		{"JSON leaves out what was asked for", []string{"--include", "appEvent", "--output", "json"}, "appEvent", withEvent, "event-1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			var query []string
			if tc.include != "" {
				query = append(query, "include="+tc.include)
			}
			reg.Register(asctest.GET(path, query...), asctest.JSON(http.StatusOK, tc.body))
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), append([]string{"review", "items", "list", "--submission", "sub-1"}, tc.args...)...)
			if err != nil || !strings.Contains(stdout, tc.wantStdout) {
				t.Fatalf("err=%v stdout=%q stderr=%q", err, stdout, stderr)
			}
			if !strings.Contains(stderr, tc.wantStderr) || (tc.wantStderr == "" && stderr != "") {
				t.Fatalf("stderr=%q want %q", stderr, tc.wantStderr)
			}
		})
	}
}
