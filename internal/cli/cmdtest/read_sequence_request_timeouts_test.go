package cmdtest

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// Each request takes two thirds of the default request timeout, so a command
// that issues several reads only succeeds when every request gets its own
// deadline. Some of these commands read concurrently, so request order is not
// checked.
func TestReadSequenceCommandsGiveEachRequestItsOwnTimeout(t *testing.T) {
	const nextPage = "?cursor=next"
	tests := []struct {
		name       string
		args       []string
		respond    func(*http.Request) string
		wantPaths  []string
		wantStdout []string
	}{
		{
			name: "age-rating audit",
			args: []string{"age-rating", "audit", "--paginate", "--output", "json"},
			respond: func(req *http.Request) string {
				switch {
				case req.URL.Path == "/v1/apps" && req.URL.Query().Get("cursor") == "next":
					return `{"data":[{"type":"apps","id":"app-2","attributes":{"name":"Two","bundleId":"com.example.two"}}],"links":{}}`
				case req.URL.Path == "/v1/apps":
					return `{"data":[{"type":"apps","id":"app-1","attributes":{"name":"One","bundleId":"com.example.one"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps` + nextPage + `"}}`
				case strings.HasSuffix(req.URL.Path, "/appInfos"):
					appID := strings.Split(req.URL.Path, "/")[3]
					return `{"data":[{"type":"appInfos","id":"info-` + appID + `","attributes":{"state":"READY_FOR_DISTRIBUTION"}}],"links":{}}`
				default:
					return `{"data":{"type":"ageRatingDeclarations","id":"declaration","attributes":{"socialMedia":false,"messagingAndChat":false}}}`
				}
			},
			wantPaths: []string{
				"/v1/appInfos/info-app-1/ageRatingDeclaration",
				"/v1/appInfos/info-app-2/ageRatingDeclaration",
				"/v1/apps",
				"/v1/apps",
				"/v1/apps/app-1/appInfos",
				"/v1/apps/app-2/appInfos",
			},
			wantStdout: []string{`"appId":"app-1"`, `"appId":"app-2"`},
		},
		{
			name: "review history",
			args: []string{"review", "history", "--app", "123456789", "--paginate", "--output", "json"},
			respond: func(req *http.Request) string {
				switch {
				case strings.HasSuffix(req.URL.Path, "/items"):
					return `{"data":[],"links":{}}`
				case req.URL.Query().Get("cursor") == "next":
					return `{"data":[{"type":"reviewSubmissions","id":"submission-2","attributes":{"platform":"IOS","state":"COMPLETE","submittedDate":"2026-02-01T00:00:00Z"}}],"links":{}}`
				default:
					return `{"data":[{"type":"reviewSubmissions","id":"submission-1","attributes":{"platform":"IOS","state":"COMPLETE","submittedDate":"2026-01-01T00:00:00Z"}}],"links":{"next":"https://api.appstoreconnect.apple.com` + req.URL.Path + nextPage + `"}}`
				}
			},
			wantPaths: []string{
				"/v1/apps/123456789/reviewSubmissions",
				"/v1/apps/123456789/reviewSubmissions",
				"/v1/reviewSubmissions/submission-1/items",
				"/v1/reviewSubmissions/submission-2/items",
			},
			wantStdout: []string{`"submissionId":"submission-1"`, `"submissionId":"submission-2"`},
		},
		{
			name: "apps info list by bundle ID",
			args: []string{"apps", "info", "list", "--app", "com.example.app", "--output", "json"},
			respond: func(req *http.Request) string {
				if req.URL.Path == "/v1/apps" {
					return `{"data":[{"type":"apps","id":"123456789","attributes":{"name":"Example","bundleId":"com.example.app"}}],"links":{}}`
				}
				return `{"data":[{"type":"appInfos","id":"info-1","attributes":{"state":"READY_FOR_DISTRIBUTION"}}],"links":{}}`
			},
			wantPaths:  []string{"/v1/apps", "/v1/apps/123456789/appInfos"},
			wantStdout: []string{`"id":"info-1"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_TIMEOUT", "")
			t.Setenv("ASC_TIMEOUT_SECONDS", "")
			t.Setenv("ASC_MAX_RETRIES", "0")

			var mu sync.Mutex
			var gotPaths []string
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				gotPaths = append(gotPaths, req.URL.Path)
				mu.Unlock()
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(asc.DefaultTimeout * 2 / 3):
				}
				return jsonResponse(http.StatusOK, tt.respond(req))
			}))

			d, stdoutBuf, stderrBuf := newTestDeps(t, client)
			root := rootcmd.RootCommandWithDeps("1.2.3", d)
			if err := root.Parse(tt.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			var err error
			synctest.Test(t, func(*testing.T) { err = root.Run(context.Background()) })
			stdout := stdoutBuf.String()
			if err != nil {
				t.Fatalf("run error: %v (stderr %q)", err, stderrBuf.String())
			}
			slices.Sort(gotPaths)
			if !slices.Equal(gotPaths, tt.wantPaths) {
				t.Fatalf("request paths = %v, want %v", gotPaths, tt.wantPaths)
			}
			for _, want := range tt.wantStdout {
				if !strings.Contains(stdout, want) {
					t.Fatalf("expected %s in output, got %q", want, stdout)
				}
			}
		})
	}
}
