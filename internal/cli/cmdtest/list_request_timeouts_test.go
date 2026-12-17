package cmdtest

import (
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// Each page takes two thirds of the default request timeout, so the whole
// paginated read only succeeds when every request gets its own deadline.
func TestListCommandsGiveEachPageItsOwnRequestTimeout(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		setup      func(*testing.T)
		respond    func(*http.Request) string
		wantPaths  []string
		wantStdout []string
	}{
		{
			name:      "testflight testers list",
			args:      []string{"testflight", "testers", "list", "--app", "123456789", "--paginate", "--output", "json"},
			wantPaths: []string{"/v1/betaTesters", "/v1/betaTesters"},
		},
		{
			name:      "subscriptions offer-codes list",
			args:      []string{"subscriptions", "offers", "offer-codes", "list", "--subscription-id", "987654321", "--paginate", "--output", "json"},
			wantPaths: []string{"/v1/subscriptions/987654321/offerCodes", "/v1/subscriptions/987654321/offerCodes"},
		},
		{
			name:      "game-center achievements list",
			args:      []string{"game-center", "achievements", "list", "--app", "123456789", "--paginate", "--output", "json"},
			wantPaths: []string{"/v1/apps/123456789/gameCenterDetail", "/v1/gameCenterDetails/gc-1/gameCenterAchievements", "/v1/gameCenterDetails/gc-1/gameCenterAchievements"},
		},
		{
			name: "pre-orders enable",
			args: []string{"pre-orders", "enable", "--app", "123456789", "--territory", "USA", "--release-date", "2027-01-15", "--output", "json"},
			respond: func(req *http.Request) string {
				switch {
				case strings.HasSuffix(req.URL.Path, "/appAvailabilityV2"):
					return `{"data":{"type":"appAvailabilities","id":"availability-1"}}`
				case req.Method == http.MethodPatch:
					return `{"data":{"type":"territoryAvailabilities","id":"ta-usa","attributes":{"available":true,"preOrderEnabled":true,"releaseDate":"2027-01-15"}}}`
				case req.URL.Query().Get("cursor") == "next":
					return `{"data":[{"type":"territoryAvailabilities","id":"ta-usa","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{}}`
				default:
					return `{"data":[{"type":"territoryAvailabilities","id":"ta-gbr","relationships":{"territory":{"data":{"type":"territories","id":"GBR"}}}}],"links":{"next":"https://api.appstoreconnect.apple.com` + req.URL.Path + `?cursor=next"}}`
				}
			},
			wantPaths:  []string{"/v1/apps/123456789/appAvailabilityV2", "/v2/appAvailabilities/availability-1/territoryAvailabilities", "/v2/appAvailabilities/availability-1/territoryAvailabilities", "/v1/territoryAvailabilities/ta-usa"},
			wantStdout: []string{`"id":"ta-usa"`},
		},
		{
			name: "webhooks ensure",
			args: []string{"webhooks", "ensure", "--app", "123456789", "--url", "https://example.com/hook", "--events", "BUILD_UPLOAD_STATE_UPDATED", "--confirm", "--output", "json"},
			respond: func(req *http.Request) string {
				if req.URL.Query().Get("cursor") == "next" {
					return `{"data":[{"type":"webhooks","id":"webhook-2","attributes":{"enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"],"name":"hook","url":"https://example.com/hook"}}],"links":{}}`
				}
				return `{"data":[{"type":"webhooks","id":"webhook-1","attributes":{"enabled":true,"eventTypes":["BUILD_UPLOAD_STATE_UPDATED"],"name":"other","url":"https://example.com/other"}}],"links":{"next":"https://api.appstoreconnect.apple.com` + req.URL.Path + `?cursor=next"}}`
			},
			wantPaths:  []string{"/v1/apps/123456789/webhooks", "/v1/apps/123456789/webhooks"},
			wantStdout: []string{`"action":"unchanged"`, `"webhookId":"webhook-2"`},
		},
		{
			name: "ads change-history view",
			args: []string{"ads", "change-history", "view", "--detail-id", "Campaign.1.txn_1", "--limit", "1", "--paginate", "--output", "json"},
			setup: func(t *testing.T) {
				isolateAdsGuideEnv(t)
				t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
				t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")
				t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "AD_ACCOUNT")
				t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
			},
			respond: func(req *http.Request) string {
				if req.URL.Query().Get("offset") == "1" {
					return `{"pagination":{"totalCount":2,"offset":1,"pageSize":1},"result":[{"detailId":"Campaign.1.txn_1","details":[{"changes":[{"field":"page-2"}]}]}]}`
				}
				return `{"pagination":{"totalCount":2,"offset":0,"pageSize":1},"result":[{"detailId":"Campaign.1.txn_1","details":[{"changes":[{"field":"page-1"}]}]}]}`
			},
			wantPaths:  []string{"/v1/change-history/Campaign.1.txn_1", "/v1/change-history/Campaign.1.txn_1"},
			wantStdout: []string{`"field":"page-1"`, `"field":"page-2"`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			if tt.setup != nil {
				tt.setup(t)
			}
			t.Setenv("ASC_TIMEOUT", "")
			t.Setenv("ASC_TIMEOUT_SECONDS", "")
			t.Setenv("ASC_MAX_RETRIES", "0")

			var gotPaths []string
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				gotPaths = append(gotPaths, req.URL.Path)
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(asc.DefaultTimeout * 2 / 3):
				}
				if tt.respond != nil {
					return jsonResponse(http.StatusOK, tt.respond(req))
				}
				switch {
				case strings.HasSuffix(req.URL.Path, "/gameCenterDetail"):
					return jsonResponse(http.StatusOK, `{"data":{"type":"gameCenterDetails","id":"gc-1"}}`)
				case req.URL.Query().Get("cursor") == "next":
					return jsonResponse(http.StatusOK, `{"data":[{"type":"items","id":"page-2"}],"links":{}}`)
				default:
					return jsonResponse(http.StatusOK, `{"data":[{"type":"items","id":"page-1"}],"links":{"next":"https://api.appstoreconnect.apple.com`+req.URL.Path+`?cursor=next"}}`)
				}
			})

			d, stdoutBuf, stderrBuf := newTestDeps(t, stubClient(t, transport))
			d.HTTPTransport = func() http.RoundTripper { return transport }
			root := rootcmd.RootCommandWithDeps("1.2.3", d)
			if err := root.Parse(tt.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}
			var err error
			synctest.Test(t, func(*testing.T) { err = root.Run(context.Background()) })
			stdout, stderr := stdoutBuf.String(), stderrBuf.String()
			if err != nil {
				t.Fatalf("run error: %v (stderr %q)", err, stderr)
			}
			if !slices.Equal(gotPaths, tt.wantPaths) {
				t.Fatalf("request paths = %v, want %v", gotPaths, tt.wantPaths)
			}
			wantStdout := tt.wantStdout
			if wantStdout == nil {
				wantStdout = []string{`"id":"page-1"`, `"id":"page-2"`}
			}
			for _, want := range wantStdout {
				if !strings.Contains(stdout, want) {
					t.Fatalf("expected %s in output, got %q", want, stdout)
				}
			}
		})
	}
}
