package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestTestFlightMetricsAppTestersSinglePageWarnsOnMorePages(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath)
	t.Setenv("ASC_KEY_ID", "TEST_KEY")
	t.Setenv("ASC_ISSUER_ID", "TEST_ISSUER")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-123/metrics/betaTesterUsages", "groupBy=betaTesters"),
		asctest.JSON(http.StatusOK, `{"data":[{"id":"usage-1"}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps/app-123/metrics/betaTesterUsages?page=2"}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "metrics", "app-testers", "--app", "app-123")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.Contains(stdout, `"usage-1"`) {
		t.Fatalf("expected metric data in stdout, got %q", stdout)
	}
	wantWarning := "Warning: showing 1 results; more pages exist (use --paginate or --next where supported)\n"
	if stderr != wantWarning {
		t.Fatalf("stderr = %q, want %q", stderr, wantWarning)
	}
}

func TestTestFlightMetricsGroupTestersSinglePageWarnsWithPagingTotal(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups/group-1/metrics/betaTesterUsages", "groupBy=betaTesters"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appsBetaTesterUsages","dataPoints":[{"start":"2026-08-01T00:00:00Z","end":"2026-08-02T00:00:00Z","values":{"sessionCount":12}}],"dimensions":{"betaTesters":{"data":{"type":"betaTesters","id":"tester-1"}}}}],"links":{"next":"https://api.example.test/v1/betaGroups/group-1/metrics/betaTesterUsages?cursor=next"},"meta":{"paging":{"total":7,"limit":1}}}`))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "metrics", "group-testers", "--group", "group-1")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.Contains(stdout, `"tester-1"`) {
		t.Fatalf("expected metric data in stdout, got %q", stdout)
	}
	wantWarning := "Warning: showing 1 of 7 results; more pages exist (use --paginate or --next where supported)\n"
	if stderr != wantWarning {
		t.Fatalf("stderr = %q, want %q", stderr, wantWarning)
	}
}

func TestTestFlightMetricsResolveTestersMergesIncludedAcrossPages(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath)
	t.Setenv("ASC_KEY_ID", "TEST_KEY")
	t.Setenv("ASC_ISSUER_ID", "TEST_ISSUER")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)

	secondURL := "https://api.appstoreconnect.apple.com/v1/apps/app-123/metrics/betaTesterUsages?page=2"

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-123/metrics/betaTesterUsages", "groupBy=betaTesters", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"dataPoints":[{"start":"2026-05-20","end":"2026-08-18","values":{"sessionCount":3}}],"dimensions":{"betaTesters":{"data":"tester-1"}}}],"included":[{"type":"betaTesters","id":"tester-1","attributes":{"firstName":"Ada","lastName":"Lovelace","email":"ada@example.com","state":"INSTALLED"}}],"links":{"next":"`+secondURL+`"}}`))
	reg.Register(asctest.GET("/v1/apps/app-123/metrics/betaTesterUsages", "page=2"),
		asctest.JSON(http.StatusOK, `{"data":[{"dataPoints":[{"start":"2026-05-20","end":"2026-08-18","values":{"sessionCount":9}}],"dimensions":{"betaTesters":{"data":"tester-2"}}}],"included":[{"type":"betaTesters","id":"tester-2","attributes":{"firstName":"Grace","lastName":"Hopper","email":"grace@example.com","state":"INVITED"}}],"links":{"next":""}}`))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "metrics", "app-testers", "--app", "app-123", "--paginate", "--resolve-testers")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if callCount := len(reg.Requests()); callCount != 2 {
		t.Fatalf("expected exactly 2 metric page fetches, got %d", callCount)
	}
	for _, want := range []string{`"ada@example.com"`, `"grace@example.com"`, `"tester-1"`, `"tester-2"`} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected %s in resolved output, got %q", want, stdout)
		}
	}
}

func TestTestFlightMetricsGroupTestersKeepsToTheGroup(t *testing.T) {
	const host = "https://api.appstoreconnect.apple.com"
	const appPage = host + "/v1/apps/123/metrics/betaTesterUsages?cursor=2"
	const groupPath = "/v1/betaGroups/group-1/metrics/betaTesterUsages"
	page := asctest.JSON(http.StatusOK, `{"data":[],"links":{"next":"`+appPage+`"}}`)

	for _, args := range [][]string{{"--group", "group-1", "--next", appPage}, {"--next", appPage}} {
		reg := asctest.NewRegistry(t)
		_, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"testflight", "metrics", "group-testers"}, args...)...)
		if code != 2 || !strings.Contains(stderr, "--next must be a URL of /v1/betaGroups/ID/metrics/betaTesterUsages") || len(reg.Requests()) != 0 {
			t.Fatalf("%v: exit=%d stderr=%q requests=%d, want a usage error before any request", args, code, stderr, len(reg.Requests()))
		}
	}
	for _, test := range []struct {
		args  []string
		query []string
	}{
		{[]string{"--group", "group-1"}, []string{"groupBy=betaTesters", "limit=200"}},
		{[]string{"--next", host + groupPath + "?cursor=1"}, []string{"cursor=1"}},
	} {
		reg := asctest.NewRegistry(t)
		reg.Register(asctest.GET(groupPath, test.query...), page)
		stdout, stderr, code := runWithDeps(t, stubClient(t, reg), append([]string{"testflight", "metrics", "group-testers", "--paginate"}, test.args...)...)
		if code == 0 || stdout != "" || !strings.Contains(stderr, "rejected scoped pagination URL path") {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q, want the app-wide page refused", test.args, code, stdout, stderr)
		}
	}
}

func TestTestFlightMetricsGroupTestersPaginates(t *testing.T) {
	page := func(tester, next string) asctest.Responder {
		return asctest.JSON(http.StatusOK, `{"data":[{"dataPoints":[{"values":{"sessionCount":1}}],"dimensions":{"betaTesters":{"data":"`+tester+`"}}}],"links":{"next":"`+next+`"}}`)
	}
	const path = "/v1/betaGroups/group-1/metrics/betaTesterUsages"
	const next = "https://api.appstoreconnect.apple.com" + path + "?cursor=2"
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET(path, "groupBy=betaTesters", "period=P30D", "limit=200"), page("tester-1", next))
	reg.Register(asctest.GET(path, "cursor=2"), page("tester-2", ""))
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), "testflight", "metrics", "group-testers", "--group", "group-1", "--period", "P30D", "--paginate")
	if err != nil || stderr != "" || !strings.Contains(stdout, `"tester-1"`) || !strings.Contains(stdout, `"tester-2"`) {
		t.Fatalf("stdout=%s stderr=%s err=%v", stdout, stderr, err)
	}
}
