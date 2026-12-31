package cmdtest

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestVersionsListIncludeEmitsIncludeQuery(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "include=build,appStoreVersionSubmission"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS"}}],"included":[{"type":"builds","id":"build-1","attributes":{"version":"42"}}]}`))

	stdout, stderr, err := runCommand(t, []string{"versions", "list", "--app", "123456789", "--include", "build,appStoreVersionSubmission"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if requests := len(reg.Requests()); requests != 1 {
		t.Fatalf("expected 1 request, got %d", requests)
	}
	if !strings.Contains(stdout, `"id":"build-1"`) {
		t.Fatalf("expected included build in envelope output, got %q", stdout)
	}
}

func TestVersionsListRedactsIncludedReviewCredentialsByDefault(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "include=appStoreReviewDetail"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS"}}],"included":[`+
		includedAppStoreReviewDetailJSON()+`]}`))

	stdout, stderr, err := runCommand(t, []string{
		"versions", "list", "--app", "123456789",
		"--include", "appStoreReviewDetail", "--output", "json",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertNoSentinel(t, "stdout", appStoreDemoPasswordSentinel, stdout)
	assertNoSentinel(t, "stderr", appStoreDemoPasswordSentinel, stderr)
	if !strings.Contains(stdout, redactedDemoPasswordText) {
		t.Fatalf("expected redacted review credential, got %q", stdout)
	}
}

func TestVersionsListIncludesReviewCredentialsWithExplicitOptIn(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "include=appStoreReviewDetail"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS"}}],"included":[`+
		includedAppStoreReviewDetailJSON()+`]}`))

	stdout, stderr, err := runCommand(t, []string{
		"versions", "list", "--app", "123456789",
		"--include", "appStoreReviewDetail", "--output", "json",
		"--include-sensitive",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.Contains(stdout, appStoreDemoPasswordSentinel) {
		t.Fatalf("expected real review credential with --include-sensitive, got %q", stdout)
	}
	if !strings.Contains(stderr, includeSensitiveWarningText) {
		t.Fatalf("expected plaintext-secret warning, got %q", stderr)
	}
}

func TestVersionsListPaginateKeepsInclude(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "include=build,appStoreReviewDetail", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0","platform":"IOS"}}],"included":[{"type":"builds","id":"build-1","attributes":{"version":"42"}},`+includedAppStoreReviewDetailJSON()+`],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps/123456789/appStoreVersions?cursor=AQ&include=build%2CappStoreReviewDetail"}}`))
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "cursor=AQ", "include=build,appStoreReviewDetail"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-2","attributes":{"versionString":"1.1","platform":"IOS"}}],"included":[{"type":"builds","id":"build-2","attributes":{"version":"43"}}]}`))

	stdout, stderr, err := runCommand(t, []string{"versions", "list", "--app", "123456789", "--include", "build,appStoreReviewDetail", "--paginate"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if !strings.HasPrefix(stderr, hiddenDemoPasswordNoteText) || strings.Count(stderr, "\n") != 1 {
		t.Fatalf("expected only the hidden password note on stderr, got %q", stderr)
	}
	if requestCount := len(reg.Requests()); requestCount != 2 {
		t.Fatalf("expected 2 requests, got %d", requestCount)
	}
	for _, buildID := range []string{"build-1", "build-2"} {
		if !strings.Contains(stdout, `"id":"`+buildID+`"`) {
			t.Fatalf("expected included build %s in aggregated output, got %q", buildID, stdout)
		}
	}
	assertNoSentinel(t, "paginated stdout", appStoreDemoPasswordSentinel, stdout)
	if !strings.Contains(stdout, redactedDemoPasswordText) {
		t.Fatalf("expected paginated review credential to be redacted, got %q", stdout)
	}
}

func TestVersionsListRejectsInvalidIncludeUsage(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	asctest.NewRegistry(t).Install()

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "include with next",
			args:    []string{"versions", "list", "--next", "https://api.appstoreconnect.apple.com/v1/apps/123456789/appStoreVersions?cursor=AQ", "--include", "build"},
			wantErr: "--next cannot be combined with --include",
		},
		{
			name:    "repeated include flags",
			args:    []string{"versions", "list", "--app", "123456789", "--include", "build", "--include", "appStoreReviewDetail"},
			wantErr: `--include specified multiple times; pass one comma-separated list, for example --include "build,appStoreReviewDetail"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertUsageExit(t, test.args, test.wantErr)
		})
	}
}

func TestVersionsListRejectsUnsupportedInclude(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")

	asctest.NewRegistry(t).Install()

	tests := []struct {
		name  string
		value string
	}{
		{name: "unknown value", value: "notARelationship"},
		// The app store versions collection endpoint has no ageRatingDeclaration
		// relationship, unlike the single-version endpoint.
		{name: "single version only value", value: "ageRatingDeclaration"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := captureOutput(t, func() {
				code := cmd.Run([]string{"versions", "list", "--app", "123456789", "--include", test.value}, "1.2.3")
				if code != cmd.ExitUsage {
					t.Fatalf("exit code = %d, want %d", code, cmd.ExitUsage)
				}
			})

			if strings.TrimSpace(stdout) != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, "--include must be one of:") {
				t.Fatalf("expected include usage error, got %q", stderr)
			}
			if !strings.Contains(stderr, "appStoreVersionSubmission") {
				t.Fatalf("expected valid include values in error, got %q", stderr)
			}
			if strings.Contains(stderr, "ageRatingDeclaration") {
				t.Fatalf("ageRatingDeclaration is not supported by the collection endpoint, got %q", stderr)
			}
		})
	}
}

func TestVersionsListFields(t *testing.T) {
	const sparse = `{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.0"}}`
	var requests []string
	installScreenshotsListTestClient(t, func(w http.ResponseWriter, req *http.Request) {
		requests = append(requests, req.URL.RequestURI())
		writeScreenshotsListJSON(t, w, `{"data":[`+sparse+`],"links":{}}`)
	})

	base := []string{"versions", "list", "--app", "123456789", "--output", "json"}
	for _, args := range [][]string{{"--fields", "versionString", "--include", "build"}, {"--version-fields", "versionString"}} {
		stdout, stderr, err := runRootCommand(t, append(slices.Clone(base), args...))
		if err != nil || !strings.Contains(stdout, sparse) {
			t.Fatalf("%q: err = %v, stdout = %q, stderr = %q", args, err, stdout, stderr)
		}
	}
	want := []string{
		"/v1/apps/123456789/appStoreVersions?fields%5BappStoreVersions%5D=versionString%2Cbuild&include=build",
		"/v1/apps/123456789/appStoreVersions?fields%5BappStoreVersions%5D=versionString",
	}
	if !slices.Equal(requests, want) {
		t.Fatalf("requests = %q, want %q", requests, want)
	}

	assertUsageExit(t, append(slices.Clone(base), "--fields", ""), "--fields must not be empty")
	assertUsageExit(t, []string{"versions", "list", "--fields", "platform", "--next", "https://api.appstoreconnect.apple.com/v1/apps/123456789/appStoreVersions?cursor=AQ"}, "--next cannot be combined with --fields")
	assertUsageExit(t, append(slices.Clone(base), "--fields", "version"), "--fields must be one of: platform, versionString")
	assertUsageExit(t, append(slices.Clone(base), "--latest", "--fields", "platform,versionString"), "--latest compares platform and createdDate; add both to --fields")
}
