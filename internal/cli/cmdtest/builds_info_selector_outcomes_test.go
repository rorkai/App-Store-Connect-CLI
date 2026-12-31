package cmdtest

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func runBuildsInfoSelector(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	var code int
	stdout, stderr := captureOutput(t, func() {
		code = cmd.Run(append([]string{"builds", "info"}, args...), "1.2.3")
	})
	return code, stdout, stderr
}

const emptyCollectionBody = `{"data":[],"links":{}}`

var (
	buildsByNumberIOS42      = asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion.platform]=IOS", "filter[version]=42", "limit=200", "sort=-uploadedDate")
	buildsByNumber42AnyTrain = asctest.GET("/v1/builds", "filter[app]=123456789", "filter[version]=42", "include=preReleaseVersion", "limit=5", "sort=-uploadedDate")
	preReleaseVersionIOS123  = asctest.GET("/v1/preReleaseVersions", "filter[app]=123456789", "filter[platform]=IOS", "filter[version]=1.2.3", "limit=200")
	emptyCollectionResponder = asctest.JSON(http.StatusOK, emptyCollectionBody)
)

func TestRun_BuildsInfoSelectorNotFoundReturnsExitNotFound(t *testing.T) {
	preReleaseVersion := `{"data":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.2.3","platform":"IOS"}}],"links":{}}`
	tests := []struct {
		name        string
		register    func(reg *asctest.Registry)
		args        []string
		wantStderr  []string
		waitCommand string
	}{
		{
			name: "latest with no builds",
			register: func(reg *asctest.Registry) {
				reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "limit=200", "sort=-uploadedDate"), emptyCollectionResponder)
			},
			args:        []string{"--app", "123456789", "--latest", "--output", "json"},
			wantStderr:  []string{"no builds found for app 123456789", "--app"},
			waitCommand: "asc builds wait --app 123456789 --latest",
		},
		{
			name: "latest version without pre-release version",
			register: func(reg *asctest.Registry) {
				reg.Register(preReleaseVersionIOS123, emptyCollectionResponder)
			},
			args:        []string{"--app", "123456789", "--latest", "--version", "1.2.3", "--platform", "IOS", "--output", "json"},
			wantStderr:  []string{`no pre-release version found for version "1.2.3" on platform IOS`, "--version", "--platform"},
			waitCommand: "asc builds wait --app 123456789 --latest --version 1.2.3 --platform IOS",
		},
		{
			name: "latest version with no matching builds",
			register: func(reg *asctest.Registry) {
				reg.Register(preReleaseVersionIOS123, asctest.JSON(http.StatusOK, preReleaseVersion))
				reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion]=prv-1", "limit=1", "sort=-uploadedDate"), emptyCollectionResponder)
			},
			args:        []string{"--app", "123456789", "--latest", "--version", "1.2.3", "--platform", "IOS", "--output", "json"},
			wantStderr:  []string{`no builds found for app 123456789 matching --version "1.2.3" and --platform IOS`},
			waitCommand: "asc builds wait --app 123456789 --latest --version 1.2.3 --platform IOS",
		},
		{
			name: "build number with no match",
			register: func(reg *asctest.Registry) {
				reg.Register(buildsByNumberIOS42, emptyCollectionResponder)
				reg.Register(buildsByNumber42AnyTrain, emptyCollectionResponder)
			},
			args:        []string{"--app", "123456789", "--build-number", "42", "--platform", "IOS", "--output", "json"},
			wantStderr:  []string{`no build found for app 123456789 with build number "42" for platform IOS`, "--build-number"},
			waitCommand: "asc builds wait --app 123456789 --build-number 42 --platform IOS",
		},
		{
			name: "build number on another platform",
			register: func(reg *asctest.Registry) {
				reg.Register(buildsByNumberIOS42, emptyCollectionResponder)
				reg.Register(buildsByNumber42AnyTrain, asctest.JSON(http.StatusOK, `{"data":[{"type":"builds","id":"build-mac","attributes":{"version":"42","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-mac"}}}}],"included":[{"type":"preReleaseVersions","id":"prv-mac","attributes":{"version":"2.0","platform":"MAC_OS"}}],"links":{}}`))
			},
			args: []string{"--app", "123456789", "--build-number", "42", "--platform", "IOS", "--output", "json"},
			wantStderr: []string{
				`no build found for app 123456789 with build number "42" for platform IOS`,
				"version 2.0  platform MAC_OS  VALID  --build-id build-mac",
			},
			waitCommand: "asc builds wait --app 123456789 --build-number 42 --platform IOS",
		},
		{
			name: "build number of the same version on another platform",
			register: func(reg *asctest.Registry) {
				reg.Register(preReleaseVersionIOS123, asctest.JSON(http.StatusOK, `{"data":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.2.3","platform":"IOS"}},{"type":"preReleaseVersions","id":"prv-vision","attributes":{"version":"1.2.3","platform":"VISION_OS"}}],"links":{}}`))
				reg.Register(asctest.GET("/v1/builds", "filter[app]=123456789", "filter[preReleaseVersion]=prv-1", "filter[version]=42", "limit=200", "sort=-uploadedDate"), emptyCollectionResponder)
				reg.Register(buildsByNumber42AnyTrain, emptyCollectionResponder)
			},
			args:        []string{"--app", "123456789", "--build-number", "42", "--version", "1.2.3", "--platform", "IOS", "--output", "json"},
			wantStderr:  []string{`no build found for app 123456789 with build number "42" for version "1.2.3" and platform IOS`},
			waitCommand: "asc builds wait --app 123456789 --build-number 42 --version 1.2.3 --platform IOS",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Install()
			test.register(reg)

			code, stdout, stderr := runBuildsInfoSelector(t, test.args...)

			if code != cmd.ExitNotFound {
				t.Fatalf("expected exit code %d, got %d (stderr %q)", cmd.ExitNotFound, code, stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			for _, want := range test.wantStderr {
				if !strings.Contains(stderr, want) {
					t.Fatalf("expected stderr to contain %q, got %q", want, stderr)
				}
			}
			assertBuildsWaitHint(t, stderr, test.waitCommand)
			if strings.Contains(stderr, "USAGE") {
				t.Fatalf("expected no usage page for a not-found result, got %q", stderr)
			}
		})
	}
}

func assertBuildsWaitHint(t *testing.T, stderr, waitCommand string) {
	t.Helper()
	want := "a just-uploaded build may still be processing; wait for it with `" + waitCommand + "`"
	if !strings.Contains(stderr, want) {
		t.Fatalf("expected stderr to contain %q, got %q", want, stderr)
	}
}

func TestRun_BuildsInfoBuildNumberAmbiguousReturnsExitUsage(t *testing.T) {
	builds := `{"data":[
		{"type":"builds","id":"build-a","attributes":{"version":"42","uploadedDate":"2026-03-13T00:00:00Z","processingState":"VALID","expired":false}},
		{"type":"builds","id":"build-b","attributes":{"version":"42","uploadedDate":"2026-03-12T00:00:00Z","processingState":"VALID","expired":false}}
	],"links":{}}`
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(buildsByNumberIOS42, asctest.JSON(http.StatusOK, builds))

	code, stdout, stderr := runBuildsInfoSelector(t, "--app", "123456789", "--build-number", "42", "--platform", "IOS", "--output", "json")

	if code != cmd.ExitUsage {
		t.Fatalf("expected exit code %d, got %d (stderr %q)", cmd.ExitUsage, code, stderr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	assertUsageDiagnosticFirstLine(t, stderr, `2 builds match build number "42" for platform IOS for app 123456789; pass --build-id with one of:`)
}

func TestRun_BuildsInfoDirectIDNotFoundJSONRecovery(t *testing.T) {
	const rejected = "fixture-missing-build-id"
	const lookup = "asc builds list --app APP_ID --paginate --output json"
	for _, test := range []struct {
		name     string
		args     []string
		request  asctest.Matcher
		wantHint bool
	}{
		{
			name:     "direct",
			args:     []string{"--build-id", rejected},
			request:  asctest.GET("/v1/builds/" + rejected),
			wantHint: true,
		},
		{
			name:     "direct with include",
			args:     []string{"--id", rejected, "--include", "betaGroups"},
			request:  asctest.GET("/v1/builds/"+rejected, "include=preReleaseVersion,betaGroups"),
			wantHint: true,
		},
		{
			name:    "app collection not found",
			args:    []string{"--app", "123456789", "--latest"},
			request: asctest.GET("/v1/builds", "filter[app]=123456789", "limit=200", "sort=-uploadedDate"),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("DO_NOT_TRACK", "1")
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(test.request, asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","detail":"private-provider-detail"}]}`))
			if test.wantHint {
				for _, lookup := range []asctest.Matcher{
					asctest.GET("/v1/buildUploads/"+rejected, "include=build"),
					asctest.GET("/v1/preReleaseVersions/" + rejected),
					asctest.GET("/v1/appStoreVersions/" + rejected),
				} {
					reg.Register(lookup, asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`))
				}
			}

			var code int
			stdout, stderr := captureOutput(t, func() {
				code = cmd.Run(append([]string{"--error-format=json", "builds", "info"}, test.args...), "1.2.3")
			})
			if code != cmd.ExitNotFound || stdout != "" || strings.Contains(stderr, rejected) || strings.Contains(stderr, "private-provider-detail") {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			var envelope struct {
				Error struct {
					Type   string `json:"type"`
					Hint   string `json:"hint"`
					Status int    `json:"http_status"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatal(err)
			}
			failure := envelope.Error
			if failure.Type != "resource_not_found" || failure.Status != http.StatusNotFound ||
				strings.Contains(failure.Hint, lookup) != test.wantHint ||
				strings.Contains(failure.Hint, "data[].id") != test.wantHint {
				t.Fatalf("unexpected error: %+v", failure)
			}
		})
	}
}
