package cmdtest

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// The relationship types each links command accepts, in the order the CLI
// prints them.
var (
	buildRelationshipTypeValues = []string{
		"app",
		"appStoreVersion",
		"betaBuildLocalizations",
		"buildBetaDetail",
		"diagnosticSignatures",
		"icons",
		"individualTesters",
		"preReleaseVersion",
	}
	betaGroupRelationshipTypeValues  = []string{"betaTesters", "builds"}
	betaTesterRelationshipTypeValues = []string{"apps", "betaGroups", "builds"}
	preReleaseRelationshipTypeValues = []string{"app", "builds"}
)

// notFoundBody renders Apple's 404 for a resource type and ID. Captured live
// from GET /v1/builds/999999999999/relationships/app on 2026-09-15.
func notFoundBody(resourceType, id string) string {
	return `{"errors":[{"id":"2f4a6c8e-0b1d-4e3f-8a9b-0c1d2e3f4a5b","status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '` + resourceType + `' with id '` + id + `'"}]}`
}

func TestLinksTypeUsageErrorsEnumerateValidValues(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name   string
		base   []string
		values []string
		deps   bool // the command is built on shared.Deps: run it on test deps
	}{
		{
			name:   "builds links view",
			base:   []string{"builds", "links", "view", "--build-id", "build-1"},
			values: buildRelationshipTypeValues,
			deps:   true,
		},
		{
			name:   "testflight groups links view",
			base:   []string{"testflight", "groups", "links", "view", "--group-id", "group-1"},
			values: betaGroupRelationshipTypeValues,
			deps:   true,
		},
		{
			name:   "testflight testers links view",
			base:   []string{"testflight", "testers", "links", "view", "--tester-id", "tester-1"},
			values: betaTesterRelationshipTypeValues,
			deps:   true,
		},
		{
			name:   "testflight pre-release links view",
			base:   []string{"testflight", "pre-release", "links", "view", "--id", "pr-1"},
			deps:   true,
			values: preReleaseRelationshipTypeValues,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cases := []struct {
				name       string
				args       []string
				wantPrefix string
			}{
				{
					name:       "missing type",
					args:       test.base,
					wantPrefix: "Error: --type is required; must be one of: " + strings.Join(test.values, ", "),
				},
				{
					name:       "invalid type",
					args:       append(append([]string{}, test.base...), "--type", "notARelationship"),
					wantPrefix: `Error: --type "notARelationship" is not a valid relationship type; must be one of: ` + strings.Join(test.values, ", "),
				},
			}

			for _, testCase := range cases {
				t.Run(testCase.name, func(t *testing.T) {
					var stdout, stderr string
					var runErr error
					if test.deps {
						stdout, stderr, runErr = runRootWithDeps(t, nil, testCase.args...)
					} else {
						root := RootCommand("1.2.3")
						root.FlagSet.SetOutput(io.Discard)
						stdout, stderr = captureOutput(t, func() {
							if err := root.Parse(testCase.args); err != nil {
								t.Fatalf("parse error: %v", err)
							}
							runErr = root.Run(context.Background())
						})
					}

					if got := cmd.ExitCodeFromError(runErr); got != cmd.ExitUsage {
						t.Fatalf("exit code = %d, want %d (%v)", got, cmd.ExitUsage, runErr)
					}
					if stdout != "" {
						t.Fatalf("stdout = %q, want empty", stdout)
					}
					if !strings.HasPrefix(stderr, testCase.wantPrefix) {
						t.Fatalf("stderr = %q, want prefix %q", stderr, testCase.wantPrefix)
					}
				})
			}
		})
	}
}

func TestLinksValidTypesReachTheirEndpoints(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		path         string
		resourceType string
		many         bool
		deps         bool // the command is built on shared.Deps: run it on test deps
	}{
		{name: "build app", args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "app", "--output", "json"}, path: "/v1/builds/build-1/relationships/app", resourceType: "apps", deps: true},
		{name: "build app store version", args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "appStoreVersion", "--output", "json"}, path: "/v1/builds/build-1/relationships/appStoreVersion", resourceType: "appStoreVersions", deps: true},
		{name: "build beta localizations", args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "betaBuildLocalizations", "--output", "json"}, path: "/v1/builds/build-1/relationships/betaBuildLocalizations", resourceType: "betaBuildLocalizations", many: true, deps: true},
		{name: "build beta detail", args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "buildBetaDetail", "--output", "json"}, path: "/v1/builds/build-1/relationships/buildBetaDetail", resourceType: "buildBetaDetails", deps: true},
		{name: "build diagnostic signatures", args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "diagnosticSignatures", "--output", "json"}, path: "/v1/builds/build-1/relationships/diagnosticSignatures", resourceType: "diagnosticSignatures", many: true, deps: true},
		{name: "build icons", args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "icons", "--output", "json"}, path: "/v1/builds/build-1/relationships/icons", resourceType: "buildIcons", many: true, deps: true},
		{name: "build individual testers", args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "individualTesters", "--output", "json"}, path: "/v1/builds/build-1/relationships/individualTesters", resourceType: "betaTesters", many: true, deps: true},
		{name: "build pre-release version", args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "preReleaseVersion", "--output", "json"}, path: "/v1/builds/build-1/relationships/preReleaseVersion", resourceType: "preReleaseVersions", deps: true},
		{name: "group beta testers", args: []string{"testflight", "groups", "links", "view", "--group-id", "group-1", "--type", "betaTesters", "--output", "json"}, path: "/v1/betaGroups/group-1/relationships/betaTesters", resourceType: "betaTesters", many: true, deps: true},
		{name: "group builds", args: []string{"testflight", "groups", "links", "view", "--group-id", "group-1", "--type", "builds", "--output", "json"}, path: "/v1/betaGroups/group-1/relationships/builds", resourceType: "builds", many: true, deps: true},
		{name: "tester apps", args: []string{"testflight", "testers", "links", "view", "--tester-id", "tester-1", "--type", "apps", "--output", "json"}, path: "/v1/betaTesters/tester-1/relationships/apps", resourceType: "apps", many: true, deps: true},
		{name: "tester beta groups", args: []string{"testflight", "testers", "links", "view", "--tester-id", "tester-1", "--type", "betaGroups", "--output", "json"}, path: "/v1/betaTesters/tester-1/relationships/betaGroups", resourceType: "betaGroups", many: true, deps: true},
		{name: "tester builds", args: []string{"testflight", "testers", "links", "view", "--tester-id", "tester-1", "--type", "builds", "--output", "json"}, path: "/v1/betaTesters/tester-1/relationships/builds", resourceType: "builds", many: true, deps: true},
		{name: "pre-release app", args: []string{"testflight", "pre-release", "links", "view", "--id", "pr-1", "--type", "app", "--output", "json"}, path: "/v1/preReleaseVersions/pr-1/relationships/app", resourceType: "apps", deps: true},
		{name: "pre-release builds", args: []string{"testflight", "pre-release", "links", "view", "--id", "pr-1", "--type", "builds", "--output", "json"}, path: "/v1/preReleaseVersions/pr-1/relationships/builds", resourceType: "builds", many: true, deps: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			server := newValidLinksServer(t, test.path, test.resourceType, test.many)
			stdout, stderr, runErr := runLinksCommand(t, test.deps, server, test.args)

			if runErr != nil {
				t.Fatalf("run error: %v", runErr)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			if !strings.Contains(stdout, `"id":"linkage-1"`) {
				t.Fatalf("stdout = %q, want linkage ID", stdout)
			}
		})
	}
}

func TestLinksNotFoundNamesMissingResource(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		path       string
		body       string
		wantErr    string
		wantPrefix string
		deps       bool // the command is built on shared.Deps: run it on test deps
	}{
		{
			name:    "builds links unknown build",
			args:    []string{"builds", "links", "view", "--build-id", "999999999999", "--type", "app", "--output", "json"},
			path:    "/v1/builds/999999999999/relationships/app",
			body:    notFoundBody("builds", "999999999999"),
			wantErr: `builds links view: build "999999999999" was not found; --build-id expects a build ID (list them with: asc builds list --app "APP_ID")`,
			deps:    true,
		},
		{
			name:       "builds links missing relationship",
			args:       []string{"builds", "links", "view", "--build-id", "build-1", "--type", "buildBetaDetail", "--output", "json"},
			path:       "/v1/builds/build-1/relationships/buildBetaDetail",
			body:       notFoundBody("buildBetaDetails", "build-1"),
			wantPrefix: `builds links view: buildBetaDetail relationship was not found for build "build-1"`,
			deps:       true,
		},
		{
			name:       "builds links missing icons relationship",
			args:       []string{"builds", "links", "view", "--build-id", "build-1", "--type", "icons", "--output", "json"},
			path:       "/v1/builds/build-1/relationships/icons",
			body:       notFoundBody("buildIcons", "build-1"),
			wantPrefix: `builds links view: icons relationship was not found for build "build-1"`,
			deps:       true,
		},
		{
			name:       "builds links missing individual testers relationship",
			args:       []string{"builds", "links", "view", "--build-id", "build-1", "--type", "individualTesters", "--output", "json"},
			path:       "/v1/builds/build-1/relationships/individualTesters",
			body:       notFoundBody("betaTesters", "build-1"),
			wantPrefix: `builds links view: individualTesters relationship was not found for build "build-1"`,
			deps:       true,
		},
		{
			name:    "builds links next url",
			args:    []string{"builds", "links", "view", "--type", "individualTesters", "--next", "https://api.appstoreconnect.apple.com/v1/builds/other-build/relationships/individualTesters?cursor=NEXT", "--output", "json"},
			path:    "/v1/builds/other-build/relationships/individualTesters",
			body:    notFoundBody("builds", "other-build"),
			wantErr: "builds links view: the build referenced by the requested page URL was not found",
			deps:    true,
		},
		{
			name:    "builds links unrelated not found keeps api message",
			args:    []string{"builds", "links", "view", "--build-id", "build-1", "--type", "app", "--output", "json"},
			path:    "/v1/builds/build-1/relationships/app",
			body:    notFoundBody("appStoreVersions", "version-1"),
			wantErr: "builds links view: The specified resource does not exist: There is no resource of type 'appStoreVersions' with id 'version-1'",
			deps:    true,
		},
		{
			name:    "testflight groups links unknown group",
			args:    []string{"testflight", "groups", "links", "view", "--group-id", "group-404", "--type", "betaTesters", "--output", "json"},
			deps:    true,
			path:    "/v1/betaGroups/group-404/relationships/betaTesters",
			body:    notFoundBody("betaGroups", "group-404"),
			wantErr: `testflight groups links view: group "group-404" was not found; --group-id expects a group ID (list them with: asc testflight groups list --app "APP_ID")`,
		},
		{
			name:       "testflight groups links missing relationship",
			args:       []string{"testflight", "groups", "links", "view", "--group-id", "group-1", "--type", "betaTesters", "--output", "json"},
			deps:       true,
			path:       "/v1/betaGroups/group-1/relationships/betaTesters",
			body:       notFoundBody("betaTesters", "group-1"),
			wantPrefix: `testflight groups links view: betaTesters relationship was not found for group "group-1"`,
		},
		{
			name:    "testflight testers links unknown tester",
			args:    []string{"testflight", "testers", "links", "view", "--tester-id", "tester-404", "--type", "apps", "--output", "json"},
			deps:    true,
			path:    "/v1/betaTesters/tester-404/relationships/apps",
			body:    notFoundBody("betaTesters", "tester-404"),
			wantErr: `testflight testers links view: tester "tester-404" was not found; --tester-id expects a tester ID (list them with: asc testflight testers list --app "APP_ID")`,
		},
		{
			name:       "testflight testers links missing relationship",
			args:       []string{"testflight", "testers", "links", "view", "--tester-id", "tester-1", "--type", "betaGroups", "--output", "json"},
			deps:       true,
			path:       "/v1/betaTesters/tester-1/relationships/betaGroups",
			body:       notFoundBody("betaGroups", "tester-1"),
			wantPrefix: `testflight testers links view: betaGroups relationship was not found for tester "tester-1"`,
		},
		{
			name:    "testflight pre-release links unknown version",
			args:    []string{"testflight", "pre-release", "links", "view", "--id", "pr-404", "--type", "app", "--output", "json"},
			deps:    true,
			path:    "/v1/preReleaseVersions/pr-404/relationships/app",
			body:    notFoundBody("preReleaseVersions", "pr-404"),
			wantErr: `testflight pre-release links view: pre-release version "pr-404" was not found; --id expects a pre-release version ID (list them with: asc testflight pre-release list --app "APP_ID")`,
		},
		{
			name:       "testflight pre-release links missing relationship",
			args:       []string{"testflight", "pre-release", "links", "view", "--id", "pr-1", "--type", "builds", "--output", "json"},
			deps:       true,
			path:       "/v1/preReleaseVersions/pr-1/relationships/builds",
			body:       notFoundBody("builds", "pr-1"),
			wantPrefix: `testflight pre-release links view: builds relationship was not found for pre-release version "pr-1"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			server := newNotFoundServer(t, test.path, test.body)
			stdout, _, runErr := runLinksCommand(t, test.deps, server, test.args)

			if runErr == nil {
				t.Fatal("expected not-found error")
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if got := cmd.ExitCodeFromError(runErr); got != cmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d (%v)", got, cmd.ExitNotFound, runErr)
			}
			if test.wantErr != "" && runErr.Error() != test.wantErr {
				t.Fatalf("error = %q, want %q", runErr, test.wantErr)
			}
			if test.wantPrefix != "" && !strings.HasPrefix(runErr.Error(), test.wantPrefix) {
				t.Fatalf("error = %q, want prefix %q", runErr, test.wantPrefix)
			}
		})
	}
}

func TestLinksPaginateLaterPageNotFoundBlamesPageURL(t *testing.T) {
	tests := []struct {
		name string
		args []string
		path string
		body string
		want string
		deps bool // the command is built on shared.Deps: run it on test deps
	}{
		{
			name: "builds links paginate",
			args: []string{"builds", "links", "view", "--build-id", "build-1", "--type", "individualTesters", "--paginate", "--output", "json"},
			path: "/v1/builds/build-1/relationships/individualTesters",
			body: notFoundBody("builds", "build-1"),
			want: "builds links view: page 2: the build referenced by the requested page URL was not found",
			deps: true,
		},
		{
			name: "testflight groups links paginate",
			args: []string{"testflight", "groups", "links", "view", "--group-id", "group-1", "--type", "betaTesters", "--paginate", "--output", "json"},
			deps: true,
			path: "/v1/betaGroups/group-1/relationships/betaTesters",
			body: notFoundBody("betaGroups", "group-1"),
			want: "testflight groups links view: page 2: the group referenced by the requested page URL was not found",
		},
		{
			name: "testflight testers links paginate",
			args: []string{"testflight", "testers", "links", "view", "--tester-id", "tester-1", "--type", "apps", "--paginate", "--output", "json"},
			deps: true,
			path: "/v1/betaTesters/tester-1/relationships/apps",
			body: notFoundBody("betaTesters", "tester-1"),
			want: "testflight testers links view: page 2: the tester referenced by the requested page URL was not found",
		},
		{
			name: "testflight pre-release links paginate",
			args: []string{"testflight", "pre-release", "links", "view", "--id", "pr-1", "--type", "builds", "--paginate", "--output", "json"},
			deps: true,
			path: "/v1/preReleaseVersions/pr-1/relationships/builds",
			body: notFoundBody("preReleaseVersions", "pr-1"),
			want: "testflight pre-release links view: page 2: the pre-release version referenced by the requested page URL was not found",
		},
		{
			name: "app-clips list paginate",
			args: []string{"app-clips", "list", "--app", "app-1", "--paginate", "--output", "json"},
			deps: true,
			path: "/v1/apps/app-1/appClips",
			body: notFoundBody("apps", "app-1"),
			want: "app-clips list: page 2: The specified resource does not exist: There is no resource of type 'apps' with id 'app-1'",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			server := newPaginatedNotFoundServer(t, test.path, test.body)
			stdout, _, runErr := runLinksCommand(t, test.deps, server, test.args)

			if runErr == nil {
				t.Fatal("expected not-found error")
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if got := cmd.ExitCodeFromError(runErr); got != cmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d (%v)", got, cmd.ExitNotFound, runErr)
			}
			if runErr.Error() != test.want {
				t.Fatalf("error = %q, want %q", runErr, test.want)
			}
		})
	}
}

// newPaginatedNotFoundServer serves one linkage page carrying a links.next URL
// and then 404s that next page, so a --paginate failure comes from the page URL
// rather than from the ID the command started with.
func newPaginatedNotFoundServer(t *testing.T, path, notFoundBody string) *httptest.Server {
	t.Helper()

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != path {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if req.URL.Query().Get("cursor") == "NEXT" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(notFoundBody))
			return
		}
		nextURL := "https://api.appstoreconnect.apple.com" + path + "?cursor=NEXT"
		_, _ = w.Write([]byte(`{"data":[{"type":"betaTesters","id":"linkage-1"}],"links":{"self":"` + server.URL + path + `","next":"` + nextURL + `"}}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func newValidLinksServer(t *testing.T, path, resourceType string, many bool) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != path {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if many {
			_, _ = fmt.Fprintf(w, `{"data":[{"type":%q,"id":"linkage-1"}],"links":{"next":null}}`, resourceType)
			return
		}
		_, _ = fmt.Fprintf(w, `{"data":{"type":%q,"id":"linkage-1"}}`, resourceType)
	}))
	t.Cleanup(server.Close)
	return server
}

// runLinksCommand runs args against server: on test deps when deps is set,
// through the shared client factory otherwise.
func runLinksCommand(t *testing.T, deps bool, server *httptest.Server, args []string) (string, string, error) {
	t.Helper()

	if deps {
		return runRootWithDeps(t, stubServerClient(t, server), args...)
	}
	setupAuth(t)
	useLinksServerClient(t, server)

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse(args); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	return stdout, stderr, runErr
}

// useLinksServerClient points the shared command client factory at the test
// server so the links commands exercise real transport and error parsing.
func useLinksServerClient(t *testing.T, server *httptest.Server) {
	t.Helper()

	client, err := asc.NewClientWithHTTPClient(
		"TEST_KEY",
		"TEST_ISSUER",
		os.Getenv("ASC_PRIVATE_KEY_PATH"),
		&http.Client{Transport: serverRoundTripper(t, server)},
	)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	restore := shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
		return client, nil
	})
	t.Cleanup(restore)
}
