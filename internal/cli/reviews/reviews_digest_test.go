package reviews

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestReviewsDigestUsesReadSequenceTimeout(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")

	var (
		resolveTimeoutCalls atomic.Int32
		timeoutCalls        atomic.Int32
		requestCount        atomic.Int32
		missingDeadline     atomic.Int32
	)

	transport := reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestCount.Add(1)
		if _, ok := req.Context().Deadline(); !ok {
			missingDeadline.Add(1)
		}
		switch req.URL.Path {
		case "/v1/apps/app-1/customerReviews":
			return reviewJSONResponse(http.StatusOK, `{"data":[{"type":"customerReviews","id":"r1","attributes":{"rating":5,"title":"Great","body":"Works","createdDate":"2026-10-20T10:00:00Z","territory":"USA"}}]}`)
		case "/v1/apps/app-1/appStoreVersions":
			return reviewJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"v1","attributes":{"versionString":"1.0","platform":"IOS"}}]}`)
		case "/v1/appStoreVersions/v1/customerReviews":
			return reviewJSONResponse(http.StatusOK, `{"data":[{"type":"customerReviews","id":"r1","attributes":{"createdDate":"2026-10-20T10:00:00Z"}}]}`)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
			return reviewJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","title":"Not Found"}]}`)
		}
	})

	d, stdout, stderr := newReviewTestDeps(newReviewDetailsTestClient(t, transport))
	d.ResolveTimeout = func(setting shared.TimeoutSetting, defaultTimeout time.Duration) time.Duration {
		resolveTimeoutCalls.Add(1)
		return defaultTimeout
	}
	d.Timeout = func(parent context.Context) (context.Context, context.CancelFunc) {
		timeoutCalls.Add(1)
		return context.WithTimeout(parent, 5*time.Second)
	}

	if err := newReviewsDigestCommand(d).ParseAndRun(context.Background(), []string{"--app", "app-1", "--since", "2026-10-16", "--output", "json"}); err != nil {
		t.Fatalf("ParseAndRun() error = %v, stderr = %q", err, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("expected empty stderr, got %q", stderr.String())
	}
	if stdout.Len() == 0 {
		t.Fatal("expected digest JSON on stdout")
	}
	if resolveTimeoutCalls.Load() == 0 {
		t.Fatal("expected ReadSequenceTimeout to check ResolveTimeout")
	}
	if gotRequests := requestCount.Load(); gotRequests != 3 {
		t.Fatalf("request count = %d, want 3", gotRequests)
	}
	if gotTimeouts := timeoutCalls.Load(); gotTimeouts != requestCount.Load() {
		t.Fatalf("per-request timeout calls = %d, want %d", gotTimeouts, requestCount.Load())
	}
	if missingDeadline.Load() != 0 {
		t.Fatalf("requests missing deadline = %d, want 0", missingDeadline.Load())
	}
}

func TestCollectReviewDigestVersionsBoundedConcurrencyAndDeterministicAssignment(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	synctest.Test(t, func(t *testing.T) {
		var (
			inFlight           atomic.Int32
			maxInFlight        atomic.Int32
			versions2Requested atomic.Int32
		)
		fourConcurrent := make(chan struct{})
		var closeFour sync.Once
		v2Finished := make(chan struct{})
		var closeV2 sync.Once

		transport := reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/v1/apps/app-1/appStoreVersions" {
				if req.URL.Query().Get("cursor") == "versions2" {
					versions2Requested.Add(1)
					return reviewJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","title":"Unexpected Page 2"}]}`)
				}
				return reviewJSONResponse(http.StatusOK, `{"data":[
					{"type":"appStoreVersions","id":"v1","attributes":{"versionString":"1.0","platform":"IOS"}},
					{"type":"appStoreVersions","id":"v2","attributes":{"versionString":"2.0","platform":"IOS"}},
					{"type":"appStoreVersions","id":"v3","attributes":{"versionString":"3.0","platform":"IOS"}},
					{"type":"appStoreVersions","id":"v4","attributes":{"versionString":"4.0","platform":"IOS"}},
					{"type":"appStoreVersions","id":"v5","attributes":{"versionString":"5.0","platform":"IOS"}},
					{"type":"appStoreVersions","id":"v6","attributes":{"versionString":"6.0","platform":"IOS"}}
				],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps/app-1/appStoreVersions?cursor=versions2"}}`)
			}

			if strings.HasPrefix(req.URL.Path, "/v1/appStoreVersions/") && strings.HasSuffix(req.URL.Path, "/customerReviews") {
				cur := inFlight.Add(1)
				defer inFlight.Add(-1)
				for {
					prev := maxInFlight.Load()
					if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
						break
					}
				}
				if cur >= reviewDigestVersionWorkers {
					closeFour.Do(func() { close(fourConcurrent) })
				}

				versionID := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/v1/appStoreVersions/"), "/customerReviews")
				switch versionID {
				case "v1":
					select {
					case <-fourConcurrent:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					select {
					case <-v2Finished:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					return reviewJSONResponse(http.StatusOK, `{"data":[{"type":"customerReviews","id":"r1","attributes":{"createdDate":"2026-10-20T10:00:00Z"}}]}`)
				case "v2":
					select {
					case <-fourConcurrent:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					closeV2.Do(func() { close(v2Finished) })
					return reviewJSONResponse(http.StatusOK, `{"data":[{"type":"customerReviews","id":"r1","attributes":{"createdDate":"2026-10-20T10:00:00Z"}},{"type":"customerReviews","id":"r2","attributes":{"createdDate":"2026-10-19T10:00:00Z"}}]}`)
				case "v3", "v4":
					select {
					case <-fourConcurrent:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					return reviewJSONResponse(http.StatusOK, `{"data":[]}`)
				case "v5":
					return reviewJSONResponse(http.StatusOK, `{"data":[{"type":"customerReviews","id":"r3","attributes":{"createdDate":"2026-10-18T10:00:00Z"}}]}`)
				case "v6":
					return reviewJSONResponse(http.StatusOK, `{"data":[{"type":"customerReviews","id":"r3","attributes":{"createdDate":"2026-10-18T10:00:00Z"}}]}`)
				}
			}

			t.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
			return reviewJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","title":"Not Found"}]}`)
		})

		client, err := newReviewDetailsTestClient(t, transport)()
		if err != nil {
			t.Fatalf("new client: %v", err)
		}

		cursor := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)
		reviews := []asc.CustomerReviewDigestReview{
			{ID: "r1", Rating: 5, Answered: true},
			{ID: "r2", Rating: 1, Answered: false},
			{ID: "r3", Rating: 3, Answered: false},
		}

		groups, unassigned, err := collectReviewDigestVersions(t.Context(), client, "app-1", cursor, reviews)
		if err != nil {
			t.Fatalf("collectReviewDigestVersions() error = %v (maxInFlight=%d)", err, maxInFlight.Load())
		}
		if unassigned != 0 {
			t.Fatalf("unassigned = %d, want 0", unassigned)
		}
		if got := maxInFlight.Load(); got != reviewDigestVersionWorkers {
			t.Fatalf("max in-flight version scans = %d, want %d", got, reviewDigestVersionWorkers)
		}
		if versions2Requested.Load() != 0 {
			t.Fatalf("expected early stop before appStoreVersions page 2, got %d requests", versions2Requested.Load())
		}

		want := []asc.CustomerReviewDigestVersion{
			{VersionID: "v1", Version: "1.0", Platform: "IOS", Count: 1, AverageRating: 5, Unanswered: 0},
			{VersionID: "v2", Version: "2.0", Platform: "IOS", Count: 1, AverageRating: 1, Unanswered: 1},
			{VersionID: "v5", Version: "5.0", Platform: "IOS", Count: 1, AverageRating: 3, Unanswered: 1},
		}
		if !reflect.DeepEqual(groups, want) {
			t.Fatalf("groups = %+v, want %+v", groups, want)
		}
	})
}

func TestCollectReviewDigestVersionsStopsOnceEveryReviewIsAssigned(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")

	const versionReviewsNext = "https://api.appstoreconnect.apple.com/v1/appStoreVersions/v2/customerReviews?cursor=page2"
	tests := []struct {
		name string
		// versionCount versions are listed on one page, v1 first.
		versionCount int
		// reviewPages maps a version to its first customerReviews page; others are empty.
		reviewPages map[string]string
		// waitVersion answers only after every other scan is idle.
		waitVersion  string
		reviews      []asc.CustomerReviewDigestReview
		wantGroups   []asc.CustomerReviewDigestVersion
		wantRequests []string
	}{
		{
			name:         "split reviews skip a later version's next page",
			versionCount: 2,
			reviewPages: map[string]string{
				"v1": `{"data":[{"type":"customerReviews","id":"r1","attributes":{"createdDate":"2026-10-20T10:00:00Z"}}]}`,
				"v2": `{"data":[{"type":"customerReviews","id":"r2","attributes":{"createdDate":"2026-10-19T10:00:00Z"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/appStoreVersions/v2/customerReviews","next":"` + versionReviewsNext + `"}}`,
			},
			waitVersion: "v2",
			reviews: []asc.CustomerReviewDigestReview{
				{ID: "r1", Rating: 5, Answered: true},
				{ID: "r2", Rating: 1},
			},
			wantGroups: []asc.CustomerReviewDigestVersion{
				{VersionID: "v1", Version: "1.0", Platform: "IOS", Count: 1, AverageRating: 5},
				{VersionID: "v2", Version: "2.0", Platform: "IOS", Count: 1, AverageRating: 1, Unanswered: 1},
			},
			wantRequests: []string{"v1", "v2"},
		},
		{
			name:         "slow first version bounds speculative scans",
			versionCount: 10,
			reviewPages: map[string]string{
				"v1": `{"data":[{"type":"customerReviews","id":"r1","attributes":{"createdDate":"2026-10-20T10:00:00Z"}}]}`,
			},
			waitVersion: "v1",
			reviews:     []asc.CustomerReviewDigestReview{{ID: "r1", Rating: 4, Answered: true}},
			wantGroups: []asc.CustomerReviewDigestVersion{
				{VersionID: "v1", Version: "1.0", Platform: "IOS", Count: 1, AverageRating: 4},
			},
			wantRequests: []string{"v1", "v2", "v3", "v4"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				versions := make([]string, test.versionCount)
				for i := range versions {
					versions[i] = fmt.Sprintf(`{"type":"appStoreVersions","id":"v%d","attributes":{"versionString":"%d.0","platform":"IOS"}}`, i+1, i+1)
				}
				var (
					mu        sync.Mutex
					requested []string
				)
				transport := reviewRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == "/v1/apps/app-1/appStoreVersions" {
						return reviewJSONResponse(http.StatusOK, `{"data":[`+strings.Join(versions, ",")+`]}`)
					}
					versionID, ok := strings.CutPrefix(req.URL.Path, "/v1/appStoreVersions/")
					versionID, isReviews := strings.CutSuffix(versionID, "/customerReviews")
					if !ok || !isReviews {
						t.Errorf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
						return reviewJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","title":"Not Found"}]}`)
					}
					if req.URL.Query().Get("cursor") == "page2" {
						t.Errorf("unexpected next page request: %s", req.URL.RequestURI())
						return reviewJSONResponse(http.StatusInternalServerError, `{"errors":[{"status":"500","title":"Unexpected Page 2"}]}`)
					}
					mu.Lock()
					requested = append(requested, versionID)
					mu.Unlock()
					if versionID == test.waitVersion {
						synctest.Wait()
					}
					if body, ok := test.reviewPages[versionID]; ok {
						return reviewJSONResponse(http.StatusOK, body)
					}
					return reviewJSONResponse(http.StatusOK, `{"data":[]}`)
				})

				client, err := newReviewDetailsTestClient(t, transport)()
				if err != nil {
					t.Fatalf("new client: %v", err)
				}
				cursor := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)
				groups, unassigned, err := collectReviewDigestVersions(t.Context(), client, "app-1", cursor, test.reviews)
				if err != nil {
					t.Fatalf("collectReviewDigestVersions() error = %v", err)
				}
				if unassigned != 0 {
					t.Fatalf("unassigned = %d, want 0", unassigned)
				}
				if !reflect.DeepEqual(groups, test.wantGroups) {
					t.Fatalf("groups = %+v, want %+v", groups, test.wantGroups)
				}
				slices.Sort(requested)
				if !reflect.DeepEqual(requested, test.wantRequests) {
					t.Fatalf("version scans = %v, want %v", requested, test.wantRequests)
				}
			})
		})
	}
}
