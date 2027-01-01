package cmdtest

import (
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// App Store Connect answers PATCH /v1/appStoreVersions/{id}/relationships/build
// with "The specified pre-release build could not be added." both when the
// version is in review and when the build already ships with another version.
// Titles and details are the ones App Store Connect sends for each case.
func TestVersionsAttachBuildConflictNamesTheBlocker(t *testing.T) {
	const (
		inReviewBody     = `{"errors":[{"status":"409","code":"STATE_ERROR","title":"A relationship value is not acceptable for the current resource state.","detail":"The specified pre-release build could not be added.","source":{"pointer":"/data"}}]}`
		missingBuildBody = `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"There is no resource of type 'build' with id 'build-1'","source":{"pointer":"/data"}}]}`
		invalidIDBody    = `{"errors":[{"status":"409","code":"ENTITY_ERROR.INVALID_ID","title":"The provided entity id is invalid","detail":"The provided entity id 'build-1' does not exist","source":{"pointer":"/data/id"}}]}`
		usedBuildBody    = `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"The specified pre-release build could not be added.","source":{"pointer":"/data"}}]}`
	)
	version := func(versionString, state string) string {
		return `{"data":{"type":"appStoreVersions","id":"version-2","attributes":{"platform":"IOS","versionString":"` + versionString + `","appStoreState":"` + state + `","appVersionState":"` + state + `"}}}`
	}
	// A versionString is Apple data, so the suggested command quotes it;
	// Windows shells have no neutral quoting for $( so it falls back to a
	// placeholder there.
	unsafeVersionFlag := `'1.0 $(touch pwned)'`
	if runtime.GOOS == "windows" {
		unsafeVersionFlag = "VERSION"
	}
	tests := []struct {
		name          string
		body          string
		versionString string
		state         string
		holder        string
		holderStatus  int
		missingBuild  bool
		wantStderr    string
		wantJSON      string
	}{
		{
			name:       "version in review",
			wantJSON:   "asc review submissions-list --app APP_ID",
			body:       inReviewBody,
			state:      "WAITING_FOR_REVIEW",
			wantStderr: "Hint: Version 1.0.1 (IOS) is WAITING_FOR_REVIEW, and App Store Connect changes a version's build only while it is PREPARE_FOR_SUBMISSION, DEVELOPER_REJECTED, REJECTED, METADATA_REJECTED, INVALID_BINARY. To change the build of a version in review, cancel its review submission first",
		},
		{
			name:       "version waiting for release",
			wantJSON:   "choose Cancel This Release on the version's page",
			body:       inReviewBody,
			state:      "PENDING_DEVELOPER_RELEASE",
			wantStderr: "Hint: Version 1.0.1 (IOS) is approved and waiting for release, so its build cannot change. To change or drop it instead, you may be able to choose Cancel This Release on the version's page in App Store Connect.\n",
		},
		{
			name:       "build already ships with another version",
			wantJSON:   "asc builds list --app APP_ID --version VERSION",
			body:       usedBuildBody,
			state:      "PREPARE_FOR_SUBMISSION",
			holder:     `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.0.0","appVersionState":"READY_FOR_DISTRIBUTION"}}}`,
			wantStderr: "Hint: Build build-1 is already the build of version 1.0.0 (READY_FOR_DISTRIBUTION, id version-1), and a build ships with one version only. Attach a build no version uses yet (`asc builds list --app APP_ID --version 1.0.1`), or upload a new build for 1.0.1.\n",
		},
		{
			name:          "version string with shell syntax is quoted in the suggested command",
			wantJSON:      "asc builds list --app APP_ID --version VERSION",
			body:          usedBuildBody,
			versionString: "1.0 $(touch pwned)",
			state:         "PREPARE_FOR_SUBMISSION",
			holder:        `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.0.0","appVersionState":"READY_FOR_DISTRIBUTION"}}}`,
			wantStderr:    "(`asc builds list --app APP_ID --version " + unsafeVersionFlag + "`), or upload a new build for 1.0 $(touch pwned).\n",
		},
		{
			// Apple answers the attach and the holder read with 409 when no
			// build has the ID, and only GET /v1/builds/{id} with 404.
			name:         "build ID that names no build",
			wantJSON:     "--build-id takes the build's ID, not its build number",
			body:         missingBuildBody,
			state:        "PREPARE_FOR_SUBMISSION",
			holder:       invalidIDBody,
			holderStatus: http.StatusConflict,
			missingBuild: true,
			wantStderr:   "Hint: No build has this --build-id. --build-id takes the build's ID, not its build number: find it with asc builds list --app APP_ID --version VERSION --output json and pass data[].id, or select the build with --app APP_ID --version VERSION --build-number BUILD_NUMBER.\n",
		},
		{
			name:       "editable version and an unused build keep Apple's error",
			body:       usedBuildBody,
			state:      "PREPARE_FOR_SUBMISSION",
			holder:     `{"data":null}`,
			wantStderr: "Error: versions attach-build: The provided entity includes a relationship with an invalid value: The specified pre-release build could not be added.\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			for range 2 {
				reg.Register(asctest.GET("/v1/appStoreVersions/version-2/relationships/build"), asctest.JSON(http.StatusOK, `{"data":null}`))
				reg.Register(asctest.PATCH("/v1/appStoreVersions/version-2/relationships/build"), asctest.JSON(http.StatusConflict, test.body))
				versionString := test.versionString
				if versionString == "" {
					versionString = "1.0.1"
				}
				reg.Register(asctest.GET("/v1/appStoreVersions/version-2"), asctest.JSON(http.StatusOK, version(versionString, test.state)))
				if test.holder != "" {
					holderStatus := test.holderStatus
					if holderStatus == 0 {
						holderStatus = http.StatusOK
					}
					reg.Register(asctest.GET("/v1/builds/build-1/appStoreVersion"), asctest.JSON(holderStatus, test.holder))
				}
				if test.missingBuild {
					reg.Register(asctest.GET("/v1/builds/build-1"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`))
				}
			}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "versions", "attach-build", "--version-id", "version-2", "--build-id", "build-1")

			if code != cmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitConflict, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, "The specified pre-release build could not be added.") && !test.missingBuild {
				t.Fatalf("stderr %q dropped Apple's detail", stderr)
			}
			if !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want it to contain %q", stderr, test.wantStderr)
			}
			stdout, stderr, code = runWithDeps(t, stubClient(t, reg), "--error-format", "json",
				"versions", "attach-build", "--version-id", "version-2", "--build-id", "build-1")
			if code != cmd.ExitConflict || stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			want := test.wantJSON
			if want == "" {
				want = "Read the current state"
			}
			checkStateRecoveryHint(t, stderr, cmd.ExitConflict, http.StatusConflict,
				[]string{want}, []string{"version-2", "build-1", "1.0.1", "pwned", "pre-release build could not be added"})
		})
	}
}

// An app ID passed as --version-id reaches PATCH
// /v1/appStoreVersions/{id}/relationships/build, which App Store Connect
// answers with 404.
func TestVersionsAttachBuildMissingVersionIDNamesTheDiscoveryCommand(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/appStoreVersions/123456789/relationships/build"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND"}]}`))
	reg.Register(asctest.PATCH("/v1/appStoreVersions/123456789/relationships/build"), asctest.JSON(http.StatusNotFound,
		`{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'appStoreVersions' with id '123456789'"}]}`))

	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "versions", "attach-build", "--version-id", "123456789", "--build-id", "build-1")

	if code != cmd.ExitNotFound || stdout != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	const want = `Hint: --version-id expects an App Store version ID, not an app ID (list them with: asc versions list --app "APP_ID")`
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want it to contain %q", stderr, want)
	}
}
