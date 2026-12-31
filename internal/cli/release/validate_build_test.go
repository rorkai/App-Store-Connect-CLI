package release

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/metadata"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	validatecli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/validate"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// TestExecuteStageRejectsBuildOwnedByAnotherAppBeforeMutating proves --build is
// checked before the pipeline mutates anything. attach_build runs after the
// metadata and routing coverage steps, so an unusable build used to be
// discovered only once those mutations had already been applied.
func TestExecuteStageRejectsBuildOwnedByAnotherAppBeforeMutating(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		t.Fatal("metadata must not be applied for a build that belongs to another app")
		return metadata.PushPlanResult{}, nil
	}
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		t.Fatal("readiness must not run for a build that belongs to another app")
		return validation.Report{}, nil
	}

	var mutations []string
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			mutations = append(mutations, req.Method+" "+req.URL.Path)
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/BUILD_OTHER":
			return releaseJSONResponse(http.StatusOK, releaseBuildBody("BUILD_OTHER", "APP_OTHER", "IOS", "APP_STORE_ELIGIBLE"))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions":
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"}}]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_OTHER",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "IOS",
		Timeout:        releaseRunTimeout,
		Confirm:        true,
		CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err == nil {
		t.Fatal("executeStage() error = nil, want a rejected build")
	}
	if !strings.Contains(err.Error(), "BUILD_OTHER") || !strings.Contains(err.Error(), "APP_OTHER") {
		t.Fatalf("expected an error naming the build and its app, got %v", err)
	}
	if result.FailedStep != stepValidateBuild {
		t.Fatalf("expected the %s step to fail, got %q", stepValidateBuild, result.FailedStep)
	}
	if len(result.Steps) != 1 {
		t.Fatalf("expected the pipeline to stop at the build check, got %#v", result.Steps)
	}
	if len(mutations) != 0 {
		t.Fatalf("expected no mutating requests, got %v", mutations)
	}
}

// TestExecuteStageRejectsBuildPlatformMismatchBeforeMutating proves the build
// preflight checks the selected build's platform before the version, metadata,
// or attachment steps can mutate App Store Connect.
func TestExecuteStageRejectsBuildPlatformMismatchBeforeMutating(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	metadataCalled := false
	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		metadataCalled = true
		return metadata.PushPlanResult{VersionID: "VERSION_123"}, nil
	}
	readinessCalled := false
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		readinessCalled = true
		return validation.Report{Summary: validation.Summary{}}, nil
	}

	var requestOrder []string
	var mutations []string
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestOrder = append(requestOrder, req.Method+" "+req.URL.Path)
		if req.Method != http.MethodGet {
			mutations = append(mutations, req.Method+" "+req.URL.Path)
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/BUILD_123":
			return releaseJSONResponse(http.StatusOK, releaseBuildBody("BUILD_123", "APP_123", "IOS", "APP_STORE_ELIGIBLE"))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions":
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"MAC_OS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/VERSION_123/relationships/build":
			return releaseJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "MAC_OS",
		Timeout:        releaseRunTimeout,
		Confirm:        true,
		CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err == nil {
		t.Fatal("executeStage() error = nil, want a rejected platform mismatch")
	}
	if !strings.Contains(err.Error(), "BUILD_123") || !strings.Contains(err.Error(), "IOS") || !strings.Contains(err.Error(), "MAC_OS") {
		t.Fatalf("expected an error naming the build and both platforms, got %v", err)
	}
	if result.FailedStep != stepValidateBuild {
		t.Fatalf("expected the %s step to fail, got %q", stepValidateBuild, result.FailedStep)
	}
	if len(result.Steps) != 1 {
		t.Fatalf("expected the pipeline to stop at the build check, got %#v", result.Steps)
	}
	if metadataCalled {
		t.Fatal("metadata must not run for a build on another platform")
	}
	if readinessCalled {
		t.Fatal("readiness must not run for a build on another platform")
	}
	if len(mutations) != 0 {
		t.Fatalf("expected no mutating requests, got %v (requests: %v)", mutations, requestOrder)
	}
	if len(requestOrder) < 1 || requestOrder[0] != "GET /v1/builds/BUILD_123" {
		t.Fatalf("expected the build preflight first, got %v", requestOrder)
	}
}

// TestExecuteStageDryRunRejectsBuildPlatformMismatchBeforeMutating proves a
// dry-run uses the same platform preflight rather than presenting a plan for a
// build that cannot be attached to the requested platform.
func TestExecuteStageDryRunRejectsBuildPlatformMismatchBeforeMutating(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	metadataCalled := false
	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		metadataCalled = true
		return metadata.PushPlanResult{VersionID: "VERSION_123"}, nil
	}
	readinessCalled := false
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		readinessCalled = true
		return validation.Report{Summary: validation.Summary{}}, nil
	}

	var requestOrder []string
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestOrder = append(requestOrder, req.Method+" "+req.URL.Path)
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/BUILD_123":
			return releaseJSONResponse(http.StatusOK, releaseBuildBody("BUILD_123", "APP_123", "IOS", "APP_STORE_ELIGIBLE"))
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	checkpointPath := filepath.Join(t.TempDir(), "stage-checkpoint.json")
	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "MAC_OS",
		Timeout:        releaseRunTimeout,
		DryRun:         true,
		CheckpointFile: checkpointPath,
	})
	if err == nil {
		t.Fatal("executeStage() error = nil, want a rejected platform mismatch")
	}
	if !strings.Contains(err.Error(), "BUILD_123") || !strings.Contains(err.Error(), "IOS") || !strings.Contains(err.Error(), "MAC_OS") {
		t.Fatalf("expected an error naming the build and both platforms, got %v", err)
	}
	if result.Status != "error" || result.FailedStep != stepValidateBuild {
		t.Fatalf("expected the dry-run to fail at the build check, got status %q step %q", result.Status, result.FailedStep)
	}
	if len(result.Steps) != 1 {
		t.Fatalf("expected the dry-run to stop at the build check, got %#v", result.Steps)
	}
	if metadataCalled {
		t.Fatal("metadata must not be planned for a build on another platform")
	}
	if readinessCalled {
		t.Fatal("readiness must not run for a build on another platform")
	}
	if _, statErr := os.Stat(checkpointPath); !os.IsNotExist(statErr) {
		t.Fatalf("dry-run should not create a checkpoint, stat error = %v", statErr)
	}
	if len(requestOrder) != 1 || requestOrder[0] != "GET /v1/builds/BUILD_123" {
		t.Fatalf("expected only the build read, got %v", requestOrder)
	}
}

// TestExecuteStageRejectsBuildLookupErrorBeforeMutating proves an error while
// reading the build is reported by validate_build and cannot fall through to
// version or metadata mutations.
func TestExecuteStageRejectsBuildLookupErrorBeforeMutating(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	metadataCalled := false
	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		metadataCalled = true
		return metadata.PushPlanResult{VersionID: "VERSION_123"}, nil
	}
	readinessCalled := false
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		readinessCalled = true
		return validation.Report{Summary: validation.Summary{}}, nil
	}

	var requestOrder []string
	var mutations []string
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestOrder = append(requestOrder, req.Method+" "+req.URL.Path)
		if req.Method != http.MethodGet {
			mutations = append(mutations, req.Method+" "+req.URL.Path)
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/BUILD_123":
			return releaseJSONResponse(http.StatusBadRequest, `{"errors":[{"status":"400","code":"BAD_REQUEST","title":"Bad Request"}]}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "MAC_OS",
		Timeout:        releaseRunTimeout,
		Confirm:        true,
		CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err == nil {
		t.Fatal("executeStage() error = nil, want a build lookup error")
	}
	if !strings.Contains(err.Error(), "validate build") || !strings.Contains(err.Error(), "BUILD_123") {
		t.Fatalf("expected a validate-build lookup error, got %v", err)
	}
	if result.FailedStep != stepValidateBuild || len(result.Steps) != 1 {
		t.Fatalf("expected the pipeline to stop at the build check, got status %q step %q steps %#v", result.Status, result.FailedStep, result.Steps)
	}
	if metadataCalled {
		t.Fatal("metadata must not run when the build lookup fails")
	}
	if readinessCalled {
		t.Fatal("readiness must not run when the build lookup fails")
	}
	if len(mutations) != 0 {
		t.Fatalf("expected no mutating requests, got %v (requests: %v)", mutations, requestOrder)
	}
	if len(requestOrder) != 1 || requestOrder[0] != "GET /v1/builds/BUILD_123" {
		t.Fatalf("expected only the build read, got %v", requestOrder)
	}
}

// TestExecuteStageDryRunRejectsUnknownBuild proves the preview fails on a build
// that does not exist instead of reporting a clean plan for it.
func TestExecuteStageDryRunRejectsUnknownBuild(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		http.DefaultTransport = origTransport
	})

	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		t.Fatal("metadata must not be planned for an unknown build")
		return metadata.PushPlanResult{}, nil
	}

	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/builds/BUILD_TYPO" {
			return releaseJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	})
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_TYPO",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "IOS",
		Timeout:        releaseRunTimeout,
		DryRun:         true,
		CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err == nil {
		t.Fatal("executeStage() error = nil, want an unusable build")
	}
	if !strings.Contains(err.Error(), "BUILD_TYPO") {
		t.Fatalf("expected an error naming the build, got %v", err)
	}
	if result.Status != "error" || result.FailedStep != stepValidateBuild {
		t.Fatalf("expected the dry-run to fail at the build check, got status %q step %q", result.Status, result.FailedStep)
	}
}

// TestExecuteStageValidatesBuildOnceBeforeAttaching proves the precondition read
// resolves the build the operator asked for and does not replace the
// attachment check that follows it.
func TestExecuteStageValidatesBuildOnceBeforeAttaching(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	metadataApplied := false
	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		metadataApplied = true
		return metadata.PushPlanResult{VersionID: "VERSION_123"}, nil
	}
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		return validation.Report{Summary: validation.Summary{}}, nil
	}

	buildLookups := 0
	requestOrder := make([]string, 0, 4)
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestOrder = append(requestOrder, req.Method+" "+req.URL.Path)
		if strings.HasPrefix(req.URL.Path, "/v1/builds/") {
			buildLookups++
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/BUILD_123" && req.URL.Query().Get("include") == "app,preReleaseVersion":
			return releaseJSONResponse(http.StatusOK, releaseBuildBody("BUILD_123", "APP_123", "IOS", "APP_STORE_ELIGIBLE"))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions":
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42"}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "IOS",
		Timeout:        releaseRunTimeout,
		Confirm:        true,
		CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err != nil {
		t.Fatalf("executeStage error: %v", err)
	}
	if !metadataApplied {
		t.Fatal("expected the pipeline to continue past the build check")
	}
	if buildLookups != 1 {
		t.Fatalf("expected exactly one build precondition read, got %d (%v)", buildLookups, requestOrder)
	}
	if len(result.Steps) != 5 || result.Steps[0].Name != stepValidateBuild {
		t.Fatalf("expected the build check to be reported first, got %#v", result.Steps)
	}
	details, ok := result.Steps[0].Details.(map[string]any)
	if !ok || details["buildPlatform"] != "IOS" {
		t.Fatalf("expected build platform in validation details, got %#v", result.Steps[0].Details)
	}
	if requestOrder[0] != "GET /v1/builds/BUILD_123" {
		t.Fatalf("expected the build to be resolved before anything else, got %v", requestOrder)
	}
}

func TestExecuteStageRejectsInternalOnlyBuildBeforeMutating(t *testing.T) {
	d := releaseTestDeps()
	originalMetadataExecutor := metadataPushExecutor
	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = originalMetadataExecutor
		http.DefaultTransport = originalTransport
	})
	metadataApplied := false
	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		metadataApplied = true
		return metadata.PushPlanResult{}, nil
	}
	var mutations []string
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			mutations = append(mutations, req.Method+" "+req.URL.Path)
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/builds/BUILD_123":
			return releaseJSONResponse(http.StatusOK, releaseBuildBody("BUILD_123", "APP_123", "IOS", "INTERNAL_ONLY"))
		case "GET /v1/apps/APP_123/appStoreVersions":
			return releaseJSONResponse(http.StatusOK, `{"data":[]}`)
		case "POST /v1/appStoreVersions":
			return releaseJSONResponse(http.StatusCreated, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"}}}`)
		case "GET /v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		case "PATCH /v1/appStoreVersions/VERSION_123/relationships/build":
			return releaseJSONResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"Build is not eligible for App Store distribution"}]}`)
		}
		if response, ok := releaseBuildAppLinkageResponse(req); ok {
			return response, nil
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	})
	d.Client = func() (*asc.Client, error) { return newReleaseTestClient(t), nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "IOS",
		Timeout:        releaseRunTimeout,
		Confirm:        true,
		CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err == nil || !strings.Contains(err.Error(), "INTERNAL_ONLY") ||
		result.FailedStep != stepValidateBuild || metadataApplied || len(mutations) != 0 {
		t.Fatalf("internal-only build should fail preflight without writes: failedStep=%q metadata=%t mutations=%v err=%v",
			result.FailedStep, metadataApplied, mutations, err)
	}
}

func TestExecuteStageRejectsUnusableBuildBeforeMutating(t *testing.T) {
	for _, test := range []struct{ name, old, new, want, remediation string }{
		{"failed", `"version":"42"`, `"version":"42","processingState":"FAILED"`, "processingState FAILED", "asc builds list"},
		{"invalid", `"version":"42"`, `"version":"42","processingState":"INVALID"`, "processingState INVALID", "asc builds list"},
		{"processing", `"version":"42"`, `"version":"42","processingState":"PROCESSING"`, "still processing build BUILD_123", "asc builds wait --build-id"},
		{"other version", `"version":"2.4.0"`, `"version":"2.3.0"`, `build of version "2.3.0", not "2.4.0"`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			d := releaseTestDeps()
			client := newCheckpointBindingClient(t, func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && req.URL.Path == "/v1/builds/BUILD_123" {
					body := strings.Replace(releaseBuildBody("BUILD_123", "APP_123", "IOS", "APP_STORE_ELIGIBLE"), test.old, test.new, 1)
					return releaseJSONResponse(http.StatusOK, body)
				}
				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			})
			d.Client = func() (*asc.Client, error) { return client, nil }

			result, err := executeStage(context.Background(), d, runOptions{
				AppID: "APP_123", Version: "2.4.0", BuildID: "BUILD_123", CopyMetadataFrom: "2.3.0", Platform: "IOS",
				Timeout: releaseRunTimeout, Confirm: true, CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
			})
			if err == nil || !strings.Contains(err.Error(), test.want) || result.FailedStep != stepValidateBuild {
				t.Fatalf("failed step = %q, error = %v; want %q from %s", result.FailedStep, err, test.want, stepValidateBuild)
			}
			if got := result.Steps[len(result.Steps)-1].Remediation; !strings.Contains(got, test.remediation) {
				t.Fatalf("remediation = %q, want %q", got, test.remediation)
			}
		})
	}
}

func TestExecuteStageDryRunChecksReadinessWithThePlannedBuild(t *testing.T) {
	for _, attached := range []string{"", "BUILD_123"} {
		t.Run("attached "+attached, func(t *testing.T) {
			d := releaseTestDeps()
			origMetadataExecutor := metadataPushExecutor
			origReadinessBuilder := readinessReportBuilder
			t.Cleanup(func() {
				metadataPushExecutor = origMetadataExecutor
				readinessReportBuilder = origReadinessBuilder
			})
			metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
				return metadata.PushPlanResult{VersionID: "VERSION_123"}, nil
			}
			planned := ""
			readinessReportBuilder = func(_ context.Context, _ *shared.Deps, opts validatecli.ReadinessOptions) (validation.Report, error) {
				if opts.Build != nil {
					planned = opts.Build.ID + " " + opts.Build.Version
				}
				return validation.Report{Summary: validation.Summary{Blocking: 1}}, nil
			}
			client := newCheckpointBindingClient(t, func(req *http.Request) (*http.Response, error) {
				if resp, ok := releaseBuildAppLinkageResponse(req); ok {
					return resp, nil
				}
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/apps/APP_123/appStoreVersions":
					return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"}}]}`)
				case "GET /v1/appStoreVersions/VERSION_123/build":
					if attached != "" {
						return releaseJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"`+attached+`"}}`)
					}
					return releaseJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
				}
				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			})
			d.Client = func() (*asc.Client, error) { return client, nil }

			result, err := executeStage(context.Background(), d, runOptions{
				AppID: "APP_123", Version: "2.4.0", BuildID: "BUILD_123", MetadataDir: "./metadata/version/2.4.0", Platform: "IOS",
				Timeout: releaseRunTimeout, DryRun: true, CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
			})
			if err == nil || result.FailedStep != stepValidateReadiness {
				t.Fatalf("failed step = %q, error = %v; want the readiness blocker", result.FailedStep, err)
			}
			if got := result.Steps[len(result.Steps)-1].Remediation; (got == plannedBuildRemediation) != (attached == "") {
				t.Fatalf("remediation = %q with attached build %q", got, attached)
			}
			want := "BUILD_123 42"
			if attached != "" {
				want = ""
			}
			if planned != want {
				t.Fatalf("readiness build = %q, want %q", planned, want)
			}
		})
	}
}
