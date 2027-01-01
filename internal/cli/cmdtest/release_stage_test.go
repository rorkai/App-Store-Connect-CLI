package cmdtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestReleaseStageUsageErrors(t *testing.T) {
	staleMetadataDir := t.TempDir()
	writeMetadataScopeFile(t, filepath.Join(staleMetadataDir, "version", "1.2", "en-US.json"), `{"description":"Local description"}`)
	runUsageExitCases(t, []usageExitCase{
		{
			// The version check must fail before ensure_version can create
			// the App Store version; nil deps fail any request.
			name:    "MetadataDirWithoutRequestedVersionDir",
			args:    []string{"release", "stage", "--app", "APP_123", "--version", "1.2.3", "--build-id", "BUILD_123", "--metadata-dir", staleMetadataDir, "--confirm"},
			wantErr: "under version/ in --metadata-dir",
			deps:    true,
		},
		{
			name:    "MissingMetadataSource",
			args:    []string{"release", "stage", "--app", "APP_123", "--version", "1.2.3", "--build-id", "BUILD_123", "--dry-run"},
			wantErr: "exactly one of --metadata-dir or --copy-metadata-from is required",
			deps:    true,
		},
		{
			name:    "InvalidCopyFieldsValue",
			args:    []string{"release", "stage", "--app", "APP_123", "--version", "1.2.3", "--build-id", "BUILD_123", "--copy-metadata-from", "1.2.2", "--copy-fields", "description,notAField", "--dry-run"},
			wantErr: "--copy-fields must be one of",
			deps:    true,
		},
	})
}

// TestReleaseStage_DryRunCopyMetadataFromVersion: with no version of the
// requested string, the plan creates one. Before planning that, it reads the
// platform's versions; a live version does not block a create, and a failed
// read leaves the plan as it was but warns on stderr that the check did not run.
func TestReleaseStage_DryRunCopyMetadataFromVersion(t *testing.T) {
	tests := []struct {
		name       string
		listing    asctest.Responder
		wantStderr string
	}{
		{name: "live version", listing: asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_122","attributes":{"platform":"IOS","versionString":"1.2.2","appVersionState":"READY_FOR_DISTRIBUTION","appStoreState":"READY_FOR_SALE","createdDate":"2026-10-03T18:45:51-08:00"}}]}`)},
		{
			name:       "failed read",
			listing:    asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","title":"An unexpected error occurred."}]}`),
			wantStderr: "Warning: could not read the IOS versions to check that creating version \"1.2.3\" would not be refused; the plan to create it is unchecked: App Store Connect internal server error (status 500): An unexpected error occurred.\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/BUILD_123", "include=app,preReleaseVersion"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"apps","id":"APP_123"},{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"1.2.3","platform":"IOS"}}]}`))
			reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.3", "limit=10"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.2", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_122","attributes":{"platform":"IOS","versionString":"1.2.2","appVersionState":"READY_FOR_DISTRIBUTION"}}]}`))
			reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "limit=200"), test.listing)

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
				"release", "stage",
				"--app", "APP_123",
				"--version", "1.2.3",
				"--build-id", "BUILD_123",
				"--copy-metadata-from", "1.2.2",
				"--copy-fields", "description,keywords",
				"--exclude-fields", "keywords",
				"--dry-run",
			}...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}

			if stderr != test.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if !strings.Contains(stdout, `"status":"dry-run"`) {
				t.Fatalf("expected dry-run status, got %q", stdout)
			}
			if !strings.Contains(stdout, `"copyMetadataFrom":"1.2.2"`) {
				t.Fatalf("expected copy metadata source in output, got %q", stdout)
			}
			if !strings.Contains(stdout, `"message":"would create app store version"`) {
				t.Fatalf("expected ensure version dry-run message, got %q", stdout)
			}
			if !strings.Contains(stdout, `"message":"metadata copy plan deferred until version exists"`) {
				t.Fatalf("expected deferred metadata copy message, got %q", stdout)
			}
			if !strings.Contains(stdout, `"name":"validate_build","status":"dry-run"`) {
				t.Fatalf("expected the build precondition check in the plan, got %q", stdout)
			}
			if requestCount := len(reg.Requests()); requestCount != 4 {
				t.Fatalf("expected one build read, the version lookup, the metadata source, and the platform's versions, got %d requests", requestCount)
			}
		})
	}
}

// A --build-id that does not exist exits with the not-found code, as it does in
// builds info and publish testflight.
func TestReleaseStage_MissingBuildExitsNotFound(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/BUILD_404", "include=app,preReleaseVersion"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'BUILD_404'"}]}`))

	_, stderr, code := runWithDeps(t, stubClient(t, reg), "release", "stage", "--app", "APP_123", "--version", "1.2.3", "--build-id", "BUILD_404", "--copy-metadata-from", "1.2.2", "--dry-run")
	if code != cmd.ExitNotFound {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitNotFound, stderr)
	}
}

// A metadata source that cannot be applied is refused before the version is
// created, and by the dry run. Creating first leaves an empty version behind.
func TestReleaseStage_RefusesUnusableMetadataBeforeCreatingTheVersion(t *testing.T) {
	const build = `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"apps","id":"APP_123"},{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"1.2.3","platform":"IOS"}}]}`
	setupAuth(t)
	t.Chdir(t.TempDir())
	writeMetadataScopeFile(t, filepath.Join("invalid", "version", "1.2.3", "en-US.json"), `{"summaryText":"Typo"}`)
	stage := []string{"release", "stage", "--app", "APP_123", "--version", "1.2.3", "--build-id", "BUILD_123"}

	for _, mode := range []string{"--confirm", "--dry-run"} {
		t.Run("missing copy source "+mode, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/BUILD_123", "include=app,preReleaseVersion"), asctest.JSON(http.StatusOK, build))
			reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.3", "limit=10"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=9.9.9", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			_, stderr, code := runWithDeps(t, stubClient(t, reg), append(slices.Clone(stage), "--copy-metadata-from", "9.9.9", mode)...)
			if code != cmd.ExitNotFound || !strings.Contains(stderr, `source version "9.9.9" not found for platform IOS`) {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
		})
	}
	for dir, want := range map[string]string{"missing": "--metadata-dir does not exist: missing", "invalid": "summaryText"} {
		t.Run(dir+" metadata directory", func(t *testing.T) {
			_, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), append(slices.Clone(stage), "--metadata-dir", dir, "--confirm")...)
			if code != cmd.ExitUsage || !strings.Contains(stderr, want) {
				t.Fatalf("exit = %d, stderr = %q, want %q", code, stderr, want)
			}
		})
	}
}

// A rerun for the same build may name another metadata source: the default
// checkpoint of the earlier run must not refuse it.
func TestReleaseStage_ResumesWithAnotherMetadataSource(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())

	const build = `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"apps","id":"APP_123"},{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"1.2.3","platform":"IOS"}}]}`
	first := asctest.NewRegistry(t)
	first.Register(asctest.GET("/v1/builds/BUILD_123", "include=app,preReleaseVersion"), asctest.JSON(http.StatusOK, build))
	first.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.3", "limit=10"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	first.Register(asctest.POST("/v1/appStoreVersions"), asctest.JSON(http.StatusCreated, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"1.2.3","platform":"IOS"}}}`))
	for range 2 {
		first.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.1", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_121","attributes":{"platform":"IOS","versionString":"1.2.1","appVersionState":"READY_FOR_DISTRIBUTION"}}]}`))
	}
	first.Register(asctest.GET("/v1/appStoreVersions/VERSION_123/appStoreVersionLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	first.Register(asctest.GET("/v1/appStoreVersions/VERSION_121/appStoreVersionLocalizations", "limit=200"), asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"This request is forbidden for security reasons"}]}`))
	stage := []string{"--error-format", "json", "release", "stage", "--app", "APP_123", "--version", "1.2.3", "--build-id", "BUILD_123", "--confirm", "--copy-metadata-from"}
	if _, stderr, code := runWithDeps(t, stubClient(t, first), append(stage, "1.2.1")...); code == cmd.ExitSuccess {
		t.Fatalf("first run succeeded, want an unreadable metadata source\n%s", stderr)
	}

	second := asctest.NewRegistry(t)
	second.Register(asctest.GET("/v1/appStoreVersions/VERSION_123", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"1.2.3","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}}}}}`))
	second.Register(asctest.GET("/v1/builds/BUILD_123", "include=app,preReleaseVersion"), asctest.JSON(http.StatusOK, build))
	second.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.2", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	stdout, stderr, _ := runWithDeps(t, stubClient(t, second), append(stage, "1.2.2")...)
	if !strings.Contains(stdout, `"resumed":true`) || !strings.Contains(stdout, `"failedStep":"apply_metadata"`) {
		t.Fatalf("stdout = %q, want the run resumed up to reading version 1.2.2\nstderr=%s", stdout, stderr)
	}
	if !strings.Contains(stdout, "Pass an existing version to --copy-metadata-from") {
		t.Fatalf("stdout = %q, want advice about the source version, not about local files", stdout)
	}
}

// A build of another app or platform, and a checkpoint of another run, name
// their flag through the error type and hint.
func TestReleaseStage_RefusedInputsNameErrorTypeAndNextStep(t *testing.T) {
	const build = `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"%s"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"apps","id":"%s"},{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"1.2.3","platform":"%s"}}]}`
	tests := []struct {
		name       string
		build      string
		checkpoint string
		wantType   string
		wantHint   string
	}{
		{name: "build of another app", build: fmt.Sprintf(build, "APP_OTHER", "APP_OTHER", "IOS"), wantType: "invalid_input", wantHint: "asc builds list --app APP_ID"},
		{name: "build on another platform", build: fmt.Sprintf(build, "APP_123", "APP_123", "MAC_OS"), wantType: "invalid_input", wantHint: "Pass --platform"},
		{name: "checkpoint of another build", checkpoint: `{"appId":"APP_123","version":"1.2.3","buildId":"BUILD_122","platform":"IOS","mode":"stage"}`, wantType: "conflicting_input", wantHint: "or rerun with the app, version, build"},
		{name: "checkpoint without a mode", checkpoint: `{"appId":"APP_123","version":"1.2.3","buildId":"BUILD_123","platform":"IOS"}`, wantType: "conflicting_input", wantHint: `"hint":"Delete the checkpoint file, or pass a different --checkpoint-file, to start a new run."`},
		{name: "checkpoint with an unknown step", checkpoint: `{"appId":"APP_123","version":"1.2.3","buildId":"BUILD_123","platform":"IOS","mode":"stage","versionId":"VERSION_123","completed":{"submit":true}}`, wantType: "conflicting_input", wantHint: `"hint":"Delete the checkpoint file, or pass a different --checkpoint-file, to start a new run."`},
		{name: "unreadable checkpoint", checkpoint: `{`, wantType: "file_invalid_format", wantHint: "Delete the checkpoint file"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Chdir(t.TempDir())
			reg := asctest.NewRegistry(t)
			if test.build != "" {
				reg.Register(asctest.GET("/v1/builds/BUILD_123", "include=app,preReleaseVersion"), asctest.JSON(http.StatusOK, test.build))
			}
			if test.checkpoint != "" {
				if err := os.WriteFile("checkpoint.json", []byte(test.checkpoint), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			_, stderr, code := runWithDeps(t, stubClient(t, reg), "--error-format", "json", "release", "stage", "--app", "APP_123", "--version", "1.2.3", "--build-id", "BUILD_123", "--copy-metadata-from", "1.2.2", "--checkpoint-file", "checkpoint.json", "--dry-run")
			if code != cmd.ExitError || !strings.Contains(stderr, `"type":"`+test.wantType+`"`) || !strings.Contains(stderr, test.wantHint) {
				t.Fatalf("exit=%d stderr=%q, want exit 1, type %s and hint %q", code, stderr, test.wantType, test.wantHint)
			}
		})
	}
}

// TestReleaseStage_ResolvesTrimmedCheckpointFile pins the CLI surface for
// --checkpoint-file: like every other path flag it is trimmed, so the reported
// and used checkpoint path never carries the operator's surrounding whitespace.
func TestReleaseStage_ResolvesTrimmedCheckpointFile(t *testing.T) {
	setupAuth(t)

	workDir := t.TempDir()
	t.Chdir(workDir)

	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/builds/BUILD_123", "include=app,preReleaseVersion"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"apps","id":"APP_123"},{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"1.2.3","platform":"IOS"}}]}`))
	reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.3", "limit=10"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.2", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_122","attributes":{"platform":"IOS","versionString":"1.2.2","appVersionState":"READY_FOR_DISTRIBUTION"}}]}`))
	reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))

	stdout, _, err := runRootWithDeps(t, stubClient(t, reg), []string{
		"release", "stage",
		"--app", "APP_123",
		"--version", "1.2.3",
		"--build-id", "BUILD_123",
		"--copy-metadata-from", "1.2.2",
		"--checkpoint-file", "  stage-checkpoint.json  ",
		"--dry-run",
	}...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	var plan struct {
		CheckpointFile string `json:"checkpointFile"`
	}
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
		t.Fatalf("parse plan output %q: %v", stdout, err)
	}
	if !filepath.IsAbs(plan.CheckpointFile) {
		t.Fatalf("expected an absolute checkpoint path, got %q", plan.CheckpointFile)
	}
	if filepath.Base(plan.CheckpointFile) != "stage-checkpoint.json" {
		t.Fatalf("expected the checkpoint file name to be trimmed, got %q", plan.CheckpointFile)
	}
}

// TestReleaseStage_ExplainsRefusedVersionCreate: while another version of the
// platform is unreleased, App Store Connect refuses to create one with a 409
// that names neither. The stage names that version, as asc versions create
// does, in its error and in its JSON result. The dry run reads the same
// versions and refuses the same way, with the same exit code, instead of
// planning a create that would fail.
func TestReleaseStage_ExplainsRefusedVersionCreate(t *testing.T) {
	tests := []struct {
		name    string
		flag    string
		refusal string
	}{
		{name: "confirmed", flag: "--confirm", refusal: "You cannot create a new version of the App in the current state."},
		{name: "dry run", flag: "--dry-run", refusal: `would create version "1.2.4" on IOS, which App Store Connect usually refuses while another version is not live yet`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Chdir(t.TempDir())

			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/builds/BUILD_123", "include=app,preReleaseVersion"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"apps","id":"APP_123"},{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"1.2.4","platform":"IOS"}}]}`))
			reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.4", "limit=10"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "filter[versionString]=1.2.2", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_122","attributes":{"platform":"IOS","versionString":"1.2.2","appVersionState":"READY_FOR_DISTRIBUTION"}}]}`))
			if test.flag == "--confirm" {
				reg.Register(asctest.POST("/v1/appStoreVersions"), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","title":"The provided entity includes a relationship with an invalid value","detail":"You cannot create a new version of the App in the current state."}]}`))
			}
			reg.Register(asctest.GET("/v1/apps/APP_123/appStoreVersions", "filter[platform]=IOS", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"REJECTED","appStoreState":"REJECTED","createdDate":"2026-11-03T18:45:51-08:00"}}]}`))

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), []string{
				"release", "stage",
				"--app", "APP_123",
				"--version", "1.2.4",
				"--build-id", "BUILD_123",
				"--copy-metadata-from", "1.2.2",
				test.flag,
			}...)
			if !errors.Is(err, asc.ErrConflict) {
				t.Fatalf("error = %v, want App Store Connect's 409", err)
			}
			if strings.Contains(stderr, "asc review submit") {
				t.Fatalf("failed staging must not suggest submission: %q", stderr)
			}
			want := strings.Join([]string{
				"IOS versions that are not live yet (an unreleased version usually blocks creating another):",
				"  1.2.3  IOS  REJECTED  VERSION_123",
				`To ship "1.2.4" from editable version 1.2.3, rename it: asc versions update --version-id "VERSION_123" --version "1.2.4"`,
			}, "\n")
			if !strings.HasSuffix(err.Error(), test.refusal+"\n"+want) {
				t.Fatalf("error =\n%s\nwant the refusal followed by\n%s", err.Error(), want)
			}
			var result struct {
				Status     string `json:"status"`
				FailedStep string `json:"failedStep"`
				Error      string `json:"error"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("stdout is not the stage result: %v\n%s", err, stdout)
			}
			if result.Status != "error" || result.FailedStep != "ensure_version" || !strings.HasSuffix(result.Error, want) {
				t.Fatalf("stage result = %+v, want ensure_version failed with the explanation", result)
			}
		})
	}
}

func TestReleaseStage_NotesCopiedWhatsNew(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())
	version := func(id, versionString, state string) string {
		return `{"data":[{"type":"appStoreVersions","id":"` + id + `","attributes":{"platform":"IOS","versionString":"` + versionString + `","appVersionState":"` + state + `"}}]}`
	}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/builds/BUILD_123":
			return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"apps","id":"APP_123"},{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"1.2.3","platform":"IOS"}}]}`)
		case "GET /v1/apps/APP_123/appStoreVersions":
			if req.URL.Query().Get("filter[versionString]") == "1.2.2" {
				return jsonResponse(http.StatusOK, version("VERSION_122", "1.2.2", "READY_FOR_DISTRIBUTION"))
			}
			return jsonResponse(http.StatusOK, version("VERSION_123", "1.2.3", "PREPARE_FOR_SUBMISSION"))
		case "GET /v1/appStoreVersions/VERSION_122/appStoreVersionLocalizations":
			return jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"src-en","attributes":{"locale":"en-US","whatsNew":"Old news"}}]}`)
		case "GET /v1/appStoreVersions/VERSION_123/appStoreVersionLocalizations":
			return jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"dst-en","attributes":{"locale":"en-US"}}]}`)
		case "PATCH /v1/appStoreVersionLocalizations/dst-en":
			return jsonResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"dst-en","attributes":{"locale":"en-US","whatsNew":"Old news"}}}`)
		}
		return jsonResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`)
	})
	stage := []string{"release", "stage", "--app", "APP_123", "--version", "1.2.3", "--build-id", "BUILD_123", "--copy-metadata-from", "1.2.2"}
	const note = `Note: What's New was copied from 1.2.2 (en-US); to write the text for 1.2.3 once this stage has finished, because a rerun copies the old text again: asc localizations update --app "APP_123" --version "VERSION_123" --locale LOCALE --whats-new TEXT` + "\n"
	if stdout, stderr, _ := runWithDeps(t, stubClient(t, transport), append(slices.Clone(stage), "--dry-run")...); !strings.Contains(stdout, "computed metadata copy dry-run plan") || strings.Contains(stderr, "was copied") {
		t.Fatalf("dry run stdout = %q, stderr = %q, want the plan without the note", stdout, stderr)
	}
	if _, stderr, _ := runWithDeps(t, stubClient(t, transport), append(slices.Clone(stage), "--confirm")...); !strings.Contains(stderr, note) {
		t.Fatalf("stderr = %q, want %q", stderr, note)
	}
}
