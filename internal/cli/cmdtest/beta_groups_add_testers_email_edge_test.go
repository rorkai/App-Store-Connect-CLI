package cmdtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestBetaGroupsAddTestersMergesTesterAndEmailWithoutDuplicates(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups/group-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=tester@example.com", "limit=2"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-1"}]}`))
	reg.Register(asctest.POST("/v1/betaGroups/group-1/relationships/betaTesters").JSONBody(`{"data":[{"type":"betaTesters","id":"tester-1"}]}`),
		asctest.JSON(http.StatusNoContent, ""))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg),
		"testflight", "groups", "add-testers",
		"--group", "group-1",
		"--tester", "tester-1",
		"--email", "tester@example.com",
	)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.Contains(stdout, `"action":"added"`) || !strings.Contains(stdout, `"testerIds":["tester-1"]`) {
		t.Fatalf("expected an added receipt for the deduped tester, got %q", stdout)
	}
	if !strings.Contains(stderr, "Successfully added 1 tester(s) to group group-1") {
		t.Fatalf("expected deduped success message, got %q", stderr)
	}
}

func TestBetaGroupsAddTestersEmailPartialLookupFailureDoesNotMutate(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups/group-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=valid@example.com,missing@example.com", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-valid","attributes":{"email":"valid@example.com"}}]}`))

	stdout, _, runErr := runRootWithDeps(t, stubClient(t, reg),
		"testflight", "groups", "add-testers",
		"--group", "group-1",
		"--email", "valid@example.com,missing@example.com",
	)

	if runErr == nil {
		t.Fatal("expected lookup failure, got nil")
	}
	if !strings.Contains(runErr.Error(), `tester email "missing@example.com" not found for app "app-1"`) {
		t.Fatalf("expected missing email error, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on failure, got %q", stdout)
	}
}

func TestBetaGroupsAddTestersAmbiguousEmailListsIDsWithoutPersonalData(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups/group-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=dup@example.com", "limit=2"),
		asctest.JSON(http.StatusOK, `{"data":[
			{"type":"betaTesters","id":"tester-1","attributes":{"email":"dup@example.com","firstName":"Private","lastName":"One"}},
			{"type":"betaTesters","id":"tester-2","attributes":{"email":"dup@example.com","firstName":"Private","lastName":"Two"}}
		]}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"testflight", "groups", "add-testers",
		"--group", "group-1",
		"--email", "dup@example.com",
	)
	if code != cmd.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, cmd.ExitUsage)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	for _, want := range []string{`Error: groups add-testers: 2 testers match email "dup@example.com"; pass --tester with one of:`, "tester-1", "tester-2"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q: %s", want, stderr)
		}
	}
	for _, privateValue := range []string{"Private One", "Private Two"} {
		if strings.Contains(stderr, privateValue) {
			t.Fatalf("stderr must not expose tester name %q: %s", privateValue, stderr)
		}
	}
	if strings.Count(stderr, "dup@example.com") != 1 {
		t.Fatalf("selected email should appear only in the ambiguity header: %s", stderr)
	}
	if requests := len(reg.Requests()); requests != 2 {
		t.Fatalf("requests = %d, want 2 (no POST)", requests)
	}
}

func TestBetaGroupsAddTestersSingleEmailSampleFailsClosed(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups/group-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=sample@example.com", "limit=2"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaTesters","id":"tester-1","attributes":{"email":"sample@example.com"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps/app-1/betaTesters?cursor=next"}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"testflight", "groups", "add-testers",
		"--group", "group-1",
		"--email", "sample@example.com",
	)
	if code != cmd.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, cmd.ExitUsage)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	for _, want := range []string{"sample matches", "tester-1"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q: %s", want, stderr)
		}
	}
	if requests := len(reg.Requests()); requests != 2 {
		t.Fatalf("requests = %d, want 2 (no POST)", requests)
	}
}

func TestBetaGroupsAddTestersBatchesAndDeduplicatesEmails(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	uniqueEmails := make([]string, 0, 21)
	for i := 1; i <= 21; i++ {
		if i == 1 {
			uniqueEmails = append(uniqueEmails, "User1@Example.com")
			continue
		}
		uniqueEmails = append(uniqueEmails, fmt.Sprintf("user%d@example.com", i))
	}
	inputEmails := append([]string{}, uniqueEmails[:2]...)
	inputEmails = append(inputEmails, "user1@example.com", "USER2@EXAMPLE.COM")
	inputEmails = append(inputEmails, uniqueEmails[2:]...)

	buildTesterItems := func(start, end int) string {
		items := make([]string, 0, end-start+1)
		for i := start; i <= end; i++ {
			items = append(items, fmt.Sprintf(`{"type":"betaTesters","id":"tester-%d","attributes":{"email":"user%d@example.com"}}`, i, i))
		}
		return strings.Join(items, ",")
	}
	postItems := make([]string, 0, 21)
	for i := 1; i <= 21; i++ {
		postItems = append(postItems, fmt.Sprintf(`{"type":"betaTesters","id":"tester-%d"}`, i))
	}

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups/group-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]="+strings.Join(uniqueEmails[:20], ","), "limit=200"),
		asctest.JSON(http.StatusOK, fmt.Sprintf(`{"data":[%s],"links":{"next":"https://api.appstoreconnect.apple.com/v1/betaTesters?cursor=chunk1-page2"}}`, buildTesterItems(1, 10))))
	reg.Register(asctest.GET("/v1/betaTesters", "cursor=chunk1-page2", "filter[apps]=app-1", "filter[email]="+strings.Join(uniqueEmails[:20], ",")),
		asctest.JSON(http.StatusOK, fmt.Sprintf(`{"data":[%s],"links":{}}`, buildTesterItems(10, 20))))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]="+uniqueEmails[20], "limit=200"),
		asctest.JSON(http.StatusOK, fmt.Sprintf(`{"data":[%s],"links":{}}`, buildTesterItems(21, 21))))
	reg.Register(asctest.POST("/v1/betaGroups/group-1/relationships/betaTesters").JSONBody(fmt.Sprintf(`{"data":[%s]}`, strings.Join(postItems, ","))),
		asctest.JSON(http.StatusNoContent, ""))

	stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg),
		"testflight", "groups", "add-testers",
		"--group", "group-1",
		"--email", strings.Join(inputEmails, ","),
	)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if !strings.Contains(stdout, `"action":"added"`) || !strings.Contains(stdout, `"tester-21"`) {
		t.Fatalf("expected added receipt for all 21 testers, got %q", stdout)
	}
	if !strings.Contains(stderr, "Successfully added 21 tester(s) to group group-1") {
		t.Fatalf("expected success message for 21 testers, got %q", stderr)
	}
	if requests := len(reg.Requests()); requests != 5 {
		t.Fatalf("requests = %d, want 5 (1 app + 2 chunk1 pages + 1 chunk2 + 1 POST)", requests)
	}
}

func TestBetaGroupsAddTestersBatchedEmailWithDistinctIDsAcrossPagesIsAmbiguous(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/betaGroups/group-1/app"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaTesters", "filter[apps]=app-1", "filter[email]=dup@example.com,solo@example.com", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[
			{"type":"betaTesters","id":"tester-1","attributes":{"email":"dup@example.com"}},
			{"type":"betaTesters","id":"tester-3","attributes":{"email":"solo@example.com"}}
		],"links":{"next":"https://api.appstoreconnect.apple.com/v1/betaTesters?cursor=page2"}}`))
	reg.Register(asctest.GET("/v1/betaTesters", "cursor=page2", "filter[apps]=app-1", "filter[email]=dup@example.com,solo@example.com"),
		asctest.JSON(http.StatusOK, `{"data":[
			{"type":"betaTesters","id":"tester-1","attributes":{"email":"dup@example.com"}},
			{"type":"betaTesters","id":"tester-2","attributes":{"email":"dup@example.com"}}
		],"links":{}}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg),
		"testflight", "groups", "add-testers",
		"--group", "group-1",
		"--email", "dup@example.com,solo@example.com",
	)
	if code != cmd.ExitUsage {
		t.Fatalf("exit code = %d, want %d", code, cmd.ExitUsage)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, `2 testers match email "dup@example.com"`) || strings.Count(stderr, "tester-1") != 1 || !strings.Contains(stderr, "tester-2") {
		t.Fatalf("expected ambiguity over the two distinct tester IDs, got: %s", stderr)
	}
	if requests := len(reg.Requests()); requests != 3 {
		t.Fatalf("requests = %d, want 3 (no POST)", requests)
	}
}
