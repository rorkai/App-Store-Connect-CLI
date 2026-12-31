package cmdtest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestAnalyticsHierarchyListCommands(t *testing.T) {
	setupAnalyticsResourceIDAuth(t)

	tests := []struct {
		name       string
		args       []string
		wantPath   string
		wantQuery  url.Values
		body       string
		wantCode   int
		wantStderr string
	}{
		{
			name:      "reports list forwards filters and limit",
			args:      []string{"analytics", "reports", "list", "--request-id", "REQ-1", "--category", "app_usage,COMMERCE", "--name", "App Sessions", "--limit", "5"},
			wantPath:  "/v1/analyticsReportRequests/REQ-1/reports",
			wantQuery: url.Values{"filter[category]": {"APP_USAGE,COMMERCE"}, "filter[name]": {"App Sessions"}, "limit": {"5"}},
			body:      `{"data":[{"type":"analyticsReports","id":"REP-1","attributes":{"name":"App Sessions","category":"APP_USAGE"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/analyticsReportRequests/REQ-1/reports"}}`,
		},
		{
			name:      "instances list forwards filters and limit",
			args:      []string{"analytics", "instances", "list", "--report-id", "REP-1", "--granularity", "daily,WEEKLY", "--processing-date", "2024-01-20,2024-01-21", "--limit", "10"},
			wantPath:  "/v1/analyticsReports/REP-1/instances",
			wantQuery: url.Values{"filter[granularity]": {"DAILY,WEEKLY"}, "filter[processingDate]": {"2024-01-20,2024-01-21"}, "limit": {"10"}},
			body:      `{"data":[{"type":"analyticsReportInstances","id":"INS-1","attributes":{"granularity":"DAILY","processingDate":"2024-01-20"}}],"links":{}}`,
		},
		{
			name:      "segments list forwards limit",
			args:      []string{"analytics", "segments", "list", "--instance-id", "INS-1", "--limit", "2"},
			wantPath:  "/v1/analyticsReportInstances/INS-1/segments",
			wantQuery: url.Values{"limit": {"2"}},
			body:      `{"data":[{"type":"analyticsReportSegments","id":"SEG-1","attributes":{"checksum":"abc","sizeInBytes":12,"url":"https://example.com/seg.gz"}}],"links":{}}`,
		},
		{
			name:      "requests list keeps the page size with paginate",
			args:      []string{"analytics", "requests", "list", "--app", "123456789", "--limit", "50", "--paginate"},
			wantPath:  "/v1/apps/123456789/analyticsReportRequests",
			wantQuery: url.Values{"limit": {"50"}},
			body:      `{"data":[{"type":"analyticsReportRequests","id":"REQ-1","attributes":{"accessType":"ONGOING"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/123456789/analyticsReportRequests?limit=50"}}`,
		},
		{
			name:      "segments list continues the instance it names",
			args:      []string{"analytics", "segments", "list", "--instance-id", "INS-1", "--next", "https://api.appstoreconnect.apple.com/v1/analyticsReportInstances/INS-1/segments?cursor=AQ"},
			wantPath:  "/v1/analyticsReportInstances/INS-1/segments",
			wantQuery: url.Values{"cursor": {"AQ"}},
			body:      `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/analyticsReportInstances/INS-1/segments?cursor=AQ"}}`,
		},
		{
			name:       "reports list requires request id",
			args:       []string{"analytics", "reports", "list", "--category", "APP_USAGE"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: --request-id is required",
		},
		{
			name:       "reports list rejects unknown category",
			args:       []string{"analytics", "reports", "list", "--request-id", "REQ-1", "--category", "SALES"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: analytics reports list: --category must be a comma-separated list of: APP_USAGE, APP_STORE_ENGAGEMENT, COMMERCE, FRAMEWORK_USAGE, PERFORMANCE",
		},
		{
			name:       "instances list requires report id",
			args:       []string{"analytics", "instances", "list", "--granularity", "DAILY"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: --report-id is required",
		},
		{
			name:       "instances list rejects malformed processing date",
			args:       []string{"analytics", "instances", "list", "--report-id", "REP-1", "--processing-date", "2024-01-20,01/21/2024"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: analytics instances list: --processing-date must be in YYYY-MM-DD format",
		},
		{
			name:       "segments list requires instance id",
			args:       []string{"analytics", "segments", "list"},
			wantCode:   rootcmd.ExitUsage,
			wantStderr: "Error: --instance-id is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests++
				if req.Method != http.MethodGet || req.URL.Path != test.wantPath {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				if got := req.URL.Query(); got.Encode() != test.wantQuery.Encode() {
					t.Errorf("query = %q, want %q", got.Encode(), test.wantQuery.Encode())
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, test.body)
			}))
			t.Cleanup(server.Close)

			stdout, stderr, code := runWithDeps(t, stubServerClient(t, server), append(test.args, "--output", "json")...)
			if code != test.wantCode {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, test.wantCode, stderr)
			}
			if test.wantCode != rootcmd.ExitSuccess {
				if requests != 0 {
					t.Fatalf("expected no request before validation, got %d", requests)
				}
				if line, _, _ := strings.Cut(stderr, "\n"); line != test.wantStderr {
					t.Fatalf("stderr first line = %q, want %q", line, test.wantStderr)
				}
				return
			}
			if requests != 1 || stderr != "" {
				t.Fatalf("requests = %d, stderr = %q", requests, stderr)
			}
			assertAnalyticsViewJSONEqual(t, stdout, test.body)
		})
	}
}

func TestAnalyticsRequestsListChecksThatTheRequestBelongsToTheApp(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	const request = `{"type":"analyticsReportRequests","id":"` + analyticsUsageExitRequestID + `","attributes":{"accessType":"ONGOING","stoppedDueToInactivity":false}}`
	for _, test := range []struct {
		name     string
		app      string
		listed   string
		wantCode int
	}{
		{"own request", "123456789", request, rootcmd.ExitSuccess},
		{"app link", "https://api.appstoreconnect.apple.com/v1/apps/123456789", request, rootcmd.ExitSuccess},
		{"request of another app", "123456789", "", rootcmd.ExitNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/analyticsReportRequests/"+analyticsUsageExitRequestID), asctest.JSON(http.StatusOK, `{"data":`+request+`,"links":{}}`))
			reg.Register(asctest.GET("/v1/apps/123456789/analyticsReportRequests", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+test.listed+`],"links":{}}`))
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "analytics", "requests", "list", "--app", test.app, "--request-id", analyticsUsageExitRequestID, "--output", "json")
			if code != test.wantCode || strings.Contains(stdout, analyticsUsageExitRequestID) != (test.wantCode == rootcmd.ExitSuccess) {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q, want exit %d", code, stdout, stderr, test.wantCode)
			}
		})
	}
}

func TestAnalyticsRequestsNamesRequestWhenAppHasNone(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	const want = "asc analytics request --app 123456789 --access-type ONE_TIME_SNAPSHOT"
	for _, test := range []struct {
		query []string
		args  []string
		links string
		note  bool
	}{
		{nil, nil, `{}`, true},
		{[]string{"limit=200"}, []string{"--paginate"}, `{}`, true},
		{[]string{"filter[accessType]=ONGOING"}, []string{"--access-type", "ONGOING"}, `{}`, false},
		{nil, nil, `{"next":"https://api.appstoreconnect.apple.com/v1/apps/123456789/analyticsReportRequests?cursor=AQ"}`, false},
	} {
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.GET("/v1/apps/123456789/analyticsReportRequests", test.query...), asctest.JSON(http.StatusOK, `{"data":[],"links":`+test.links+`}`))
		stdout, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"analytics", "requests", "--app", "123456789", "--output", "json"}, test.args...)...)
		if code != rootcmd.ExitSuccess || !strings.HasPrefix(stdout, `{"data":[]`) || strings.Contains(stderr, want) != test.note {
			t.Errorf("%v: exit = %d, stdout = %q, stderr = %q", test.args, code, stdout, stderr)
		}
	}
}
