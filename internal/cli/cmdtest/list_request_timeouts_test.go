package cmdtest

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// Each page takes two thirds of the default request timeout, so the whole
// paginated read only succeeds when every request gets its own deadline.
func TestListCommandsGiveEachPageItsOwnRequestTimeout(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantPaths []string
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_TIMEOUT", "")
			t.Setenv("ASC_TIMEOUT_SECONDS", "")
			t.Setenv("ASC_MAX_RETRIES", "0")

			var gotPaths []string
			client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
				gotPaths = append(gotPaths, req.URL.Path)
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(asc.DefaultTimeout * 2 / 3):
				}
				switch {
				case strings.HasSuffix(req.URL.Path, "/gameCenterDetail"):
					return jsonResponse(http.StatusOK, `{"data":{"type":"gameCenterDetails","id":"gc-1"}}`)
				case req.URL.Query().Get("cursor") == "next":
					return jsonResponse(http.StatusOK, `{"data":[{"type":"items","id":"page-2"}],"links":{}}`)
				default:
					return jsonResponse(http.StatusOK, `{"data":[{"type":"items","id":"page-1"}],"links":{"next":"https://api.appstoreconnect.apple.com`+req.URL.Path+`?cursor=next"}}`)
				}
			}))

			stdout, stderr, err := runAnalyticsOnFakeClock(t, client, tt.args...)
			if err != nil {
				t.Fatalf("run error: %v (stderr %q)", err, stderr)
			}
			if !slices.Equal(gotPaths, tt.wantPaths) {
				t.Fatalf("request paths = %v, want %v", gotPaths, tt.wantPaths)
			}
			if !strings.Contains(stdout, `"id":"page-1"`) || !strings.Contains(stdout, `"id":"page-2"`) {
				t.Fatalf("expected both pages in output, got %q", stdout)
			}
		})
	}
}
