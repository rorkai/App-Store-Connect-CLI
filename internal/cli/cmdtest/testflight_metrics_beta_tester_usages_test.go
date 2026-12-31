package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestTestFlightMetricsAppTestersValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "invalid period",
			args:    []string{"testflight", "metrics", "app-testers", "--app", "APP_ID", "--period", "P1D"},
			wantErr: "--period must be one of: P7D, P30D, P90D, P365D",
		},
		{
			name:    "group-testers invalid period",
			args:    []string{"testflight", "metrics", "group-testers", "--group", "GROUP_ID", "--period", "P1D"},
			wantErr: "Error: --period must be one of: P7D, P30D, P90D, P365D",
		},
		{
			name:    "group-testers blank period",
			args:    []string{"testflight", "metrics", "group-testers", "--group", "GROUP_ID", "--period", ""},
			wantErr: "Error: --period must be one of: P7D, P30D, P90D, P365D",
		},
		{
			name:    "unsupported dimension",
			args:    []string{"testflight", "metrics", "app-testers", "--app", "APP_ID", "--group-by", "builds"},
			wantErr: "--group-by must be one of: testers",
		},
		{
			name:    "limit out of range",
			args:    []string{"testflight", "metrics", "app-testers", "--app", "APP_ID", "--limit", "500"},
			wantErr: "Error: testflight metrics app-testers: --limit must be between 1 and 200",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExitWithDeps(t, nil, test.args, test.wantErr)
		})
	}
}

func TestTestFlightMetricsGroupTestersSendsPeriod(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups/group-1/metrics/betaTesterUsages", "groupBy=betaTesters", "period=P30D"),
		asctest.JSON(http.StatusOK, `{"data":[{"dataPoints":[{"start":"2026-08-01T00:00:00Z","end":"2026-08-31T00:00:00Z","values":{"sessionCount":12,"crashCount":1,"feedbackCount":2}}],"dimensions":{"betaTesters":{"data":"tester-1"}}}],"links":{"self":"https://api.example.test/v1/betaGroups/group-1/metrics/betaTesterUsages"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "metrics", "group-testers", "--group", "group-1", "--period", "P30D", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"tester-1"`) || !strings.Contains(stdout, `"sessionCount":12`) {
		t.Fatalf("expected the tester's usage in output, got %q", stdout)
	}
}

func TestTestFlightMetricsAppTestersNextWithoutApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "key.p8")
	writeECDSAPEM(t, keyPath)
	t.Setenv("ASC_KEY_ID", "TEST_KEY")
	t.Setenv("ASC_ISSUER_ID", "TEST_ISSUER")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)

	nextURL := "https://api.appstoreconnect.apple.com/v1/apps/app-123/metrics/betaTesterUsages?limit=2"

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-123/metrics/betaTesterUsages", "limit=2"),
		asctest.JSON(http.StatusOK, `{"data":[{"id":"usage-1"}],"links":{"next":""}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "metrics", "app-testers", "--next", nextURL)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, "\"usage-1\"") {
		t.Fatalf("expected usage in output, got %q", stdout)
	}
}

func TestTestFlightMetricsAppTestersPaginate(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "key.p8")
	writeECDSAPEM(t, keyPath)
	t.Setenv("ASC_KEY_ID", "TEST_KEY")
	t.Setenv("ASC_ISSUER_ID", "TEST_ISSUER")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)

	firstURL := "https://api.appstoreconnect.apple.com/v1/apps/app-123/metrics/betaTesterUsages?limit=2"
	secondURL := "https://api.appstoreconnect.apple.com/v1/apps/app-123/metrics/betaTesterUsages?page=2"

	tests := []struct {
		name       string
		firstPage  string
		secondPage string
		wantStdout string
	}{
		{
			name:       "merges data and included across pages",
			firstPage:  `{"data":[{"id":"usage-1"}],"included":[{"type":"betaTesters","id":"tester-1"}],"links":{"next":"` + secondURL + `"},"meta":{"paging":{"total":2,"limit":1}}}`,
			secondPage: `{"data":[{"id":"usage-2"}],"included":[{"type":"betaTesters","id":"tester-1"},{"type":"betaTesters","id":"tester-2"}],"links":{"next":""},"meta":{"paging":{"total":2,"limit":1}}}`,
			wantStdout: `{"data":[{"id":"usage-1"},{"id":"usage-2"}],"links":{},"included":[{"type":"betaTesters","id":"tester-1"},{"type":"betaTesters","id":"tester-2"}]}`,
		},
		{
			name:       "empty pages print an empty data array",
			firstPage:  `{"data":[],"links":{"next":"` + secondURL + `"}}`,
			secondPage: `{"data":[],"links":{"next":""}}`,
			wantStdout: `{"data":[],"links":{}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/apps/app-123/metrics/betaTesterUsages", "limit=2"),
				asctest.JSON(http.StatusOK, tt.firstPage))
			reg.Register(asctest.GET("/v1/apps/app-123/metrics/betaTesterUsages", "page=2"),
				asctest.JSON(http.StatusOK, tt.secondPage))

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "metrics", "app-testers", "--paginate", "--next", firstURL, "--output", "json")
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
			if strings.TrimSpace(stdout) != tt.wantStdout {
				t.Fatalf("stdout = %s, want %s", stdout, tt.wantStdout)
			}
		})
	}
}
