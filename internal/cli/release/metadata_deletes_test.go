package release

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/metadata"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	validatecli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/validate"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// TestExecuteStagePropagatesMetadataDeleteFlags proves the operator's
// --allow-deletes and --confirm reach metadata.ExecutePushWith. Hardcoding them to
// false made a confirmed run abort on a delete plan the command could not
// authorize.
func TestExecuteStagePropagatesMetadataDeleteFlags(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	var pushOptions metadata.PushExecutionOptions
	metadataPushExecutor = func(_ context.Context, _ *shared.Deps, opts metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		pushOptions = opts
		return metadata.PushPlanResult{
			VersionID: "VERSION_123",
			Deletes:   []metadata.PlanItem{{Locale: "fr-FR", Field: "description"}},
		}, nil
	}
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		return validation.Report{Summary: validation.Summary{}}, nil
	}
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch {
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
		AllowDeletes:   true,
		CheckpointFile: filepath.Join(t.TempDir(), "release-checkpoint.json"),
	})
	if err != nil {
		t.Fatalf("executeStage error: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	if !pushOptions.AllowDeletes {
		t.Fatal("executeStage did not propagate --allow-deletes to metadata push")
	}
	if !pushOptions.Confirm {
		t.Fatal("executeStage did not propagate --confirm to metadata push")
	}
	if pushOptions.DirFlag != "--metadata-dir" {
		t.Fatalf("metadata push DirFlag = %q, want --metadata-dir so recovery hints name the flag this command accepts", pushOptions.DirFlag)
	}
}

// TestExecuteStageDryRunRejectsPlannedDeletesWithoutAllowDeletes proves the
// dry-run plan and the confirmed run agree: a plan containing deletes fails the
// preview with the same requirement the confirmed run enforces instead of
// reporting a green plan that then aborts under --confirm.
func TestExecuteStageDryRunRejectsPlannedDeletesWithoutAllowDeletes(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	metadataPushExecutor = func(_ context.Context, _ *shared.Deps, opts metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		return metadata.PushPlanResult{
			VersionID: "VERSION_123",
			DryRun:    opts.DryRun,
			Deletes: []metadata.PlanItem{
				{Locale: "fr-FR", Field: "description"},
				{Locale: "fr-FR", Field: "keywords"},
			},
		}, nil
	}
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		t.Fatal("readiness must not run after the metadata plan is rejected")
		return validation.Report{}, nil
	}
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions" {
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"}}]}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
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
		DryRun:         true,
		CheckpointFile: filepath.Join(t.TempDir(), "release-checkpoint.json"),
	})
	if err == nil {
		t.Fatal("expected the dry-run plan to fail on planned deletes without --allow-deletes")
	}
	if !strings.Contains(err.Error(), "--allow-deletes") {
		t.Fatalf("expected error naming --allow-deletes, got %v", err)
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("expected the planned-deletes refusal to be a validation outcome, got %T", err)
	}
	if errors.Is(err, flag.ErrHelp) {
		t.Fatalf("mid-pipeline plan failure was classified as invalid command usage: %v", err)
	}
	if result.Status != "error" || result.FailedStep != stepApplyMetadata {
		t.Fatalf("expected apply_metadata failure, got status %q step %q", result.Status, result.FailedStep)
	}
	if len(result.Steps) != 3 {
		t.Fatalf("expected three steps, got %#v", result.Steps)
	}
	metadataStep := result.Steps[2]
	if !strings.Contains(metadataStep.Remediation, "--allow-deletes --dry-run") {
		t.Fatalf("expected a remediation that previews the deletions first, got %q", metadataStep.Remediation)
	}
	details, ok := metadataStep.Details.(map[string]any)
	if !ok {
		t.Fatalf("expected map details, got %#v", metadataStep.Details)
	}
	if details["deletes"] != 2 {
		t.Fatalf("expected the planned delete count in details, got %#v", details)
	}
}

// TestExecuteStageDryRunPlansDeletesWithAllowDeletes proves an authorized
// delete plan still previews cleanly.
func TestExecuteStageDryRunPlansDeletesWithAllowDeletes(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	var pushOptions metadata.PushExecutionOptions
	metadataPushExecutor = func(_ context.Context, _ *shared.Deps, opts metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		pushOptions = opts
		return metadata.PushPlanResult{
			VersionID: "VERSION_123",
			DryRun:    opts.DryRun,
			Deletes:   []metadata.PlanItem{{Locale: "fr-FR", Field: "description"}},
		}, nil
	}
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		return validation.Report{Summary: validation.Summary{}}, nil
	}
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch {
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
		DryRun:         true,
		AllowDeletes:   true,
		CheckpointFile: filepath.Join(t.TempDir(), "release-checkpoint.json"),
	})
	if err != nil {
		t.Fatalf("executeStage error: %v", err)
	}
	if result.Status != "dry-run" {
		t.Fatalf("expected dry-run status, got %q", result.Status)
	}
	if !pushOptions.AllowDeletes || !pushOptions.DryRun {
		t.Fatalf("expected an authorized dry-run plan, got %#v", pushOptions)
	}
	if result.Steps[2].Name != stepApplyMetadata || result.Steps[2].Status != "dry-run" {
		t.Fatalf("expected metadata plan step, got %#v", result.Steps[2])
	}
}

// TestReleaseStageRejectsAllowDeletesWithoutMetadataDir proves the flag is
// never accepted and silently ignored: the copy pipeline has no delete
// operations to authorize.
func TestReleaseStageRejectsAllowDeletesWithoutMetadataDir(t *testing.T) {
	d := releaseTestDeps()
	clientCalled := false
	d.Client = func() (*asc.Client, error) {
		clientCalled = true
		return nil, errors.New("client must not be created")
	}

	cmd := newReleaseStageCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "APP_123",
		"--version", "2.4.0",
		"--build-id", "BUILD_123",
		"--copy-metadata-from", "2.3.2",
		"--allow-deletes",
		"--dry-run",
	}); err != nil {
		t.Fatalf("parse flags: %v", err)
	}

	var execErr error
	stderr := captureReleaseStderr(t, d, func() {
		execErr = cmd.Exec(context.Background(), nil)
	})
	if !errors.Is(execErr, flag.ErrHelp) {
		t.Fatalf("expected usage error, got %v", execErr)
	}
	if !strings.Contains(stderr, "--allow-deletes requires --metadata-dir") {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
	if clientCalled {
		t.Fatal("release pipeline started despite an unusable --allow-deletes")
	}
}

// A metadata step that fails after writing some locales must name them, the
// locale that failed, and the failure file, or the receipt reads as if nothing
// was applied.
func TestExecuteStageReportsPartiallyAppliedMetadata(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	t.Cleanup(func() { metadataPushExecutor = origMetadataExecutor })
	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		return metadata.PushPlanResult{
			VersionID: "VERSION_123",
			Actions: []metadata.ApplyAction{
				{Scope: "version", Locale: "en-US", Action: "update", Status: "succeeded", LocalizationID: "LOC_EN"},
				{Scope: "version", Locale: "fr-FR", Action: "update", Status: "failed", LocalizationID: "LOC_FR", Error: "description is too long"},
			},
			Total:               2,
			Succeeded:           1,
			Failed:              1,
			FailureArtifactPath: ".asc/reports/metadata-push/failures-1.json",
		}, errors.New("metadata push: update version localization fr-FR: description is too long")
	}
	asctest.SwapDefaultTransport(t, releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions" {
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"}}]}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	}))
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata",
		Platform:       "IOS",
		Timeout:        releaseRunTimeout,
		Confirm:        true,
		CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err == nil || result.FailedStep != stepApplyMetadata {
		t.Fatalf("error = %v, failed step = %q, want the metadata step to fail", err, result.FailedStep)
	}
	receipt, err := json.Marshal(result.Steps[len(result.Steps)-1])
	if err != nil {
		t.Fatalf("marshal step: %v", err)
	}
	var step struct {
		Details struct {
			Actions []struct {
				Locale string `json:"locale"`
				Status string `json:"status"`
			} `json:"actions"`
			Succeeded           int    `json:"succeeded"`
			Failed              int    `json:"failed"`
			FailureArtifactPath string `json:"failureArtifactPath"`
		} `json:"details"`
	}
	if err := json.Unmarshal(receipt, &step); err != nil {
		t.Fatalf("unmarshal step: %v", err)
	}
	details := step.Details
	if len(details.Actions) != 2 || details.Actions[0].Locale != "en-US" || details.Actions[0].Status != "succeeded" || details.Actions[1].Status != "failed" ||
		details.Succeeded != 1 || details.Failed != 1 || details.FailureArtifactPath != ".asc/reports/metadata-push/failures-1.json" {
		t.Fatalf("metadata step = %s, want both locales and the failure file", receipt)
	}
}

// A copy that fails after writing some locales must say which ones the version
// already has.
func TestExecuteStageReportsPartiallyCopiedMetadata(t *testing.T) {
	d := releaseTestDeps()
	asctest.SwapDefaultTransport(t, releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/apps/APP_123/appStoreVersions":
			if req.URL.Query().Get("filter[versionString]") == "2.3.2" {
				return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_OLD","attributes":{"versionString":"2.3.2","platform":"IOS"}}]}`)
			}
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"}}]}`)
		case "GET /v1/appStoreVersions/VERSION_OLD/appStoreVersionLocalizations":
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"OLD_EN","attributes":{"locale":"en-US","description":"English"}},{"type":"appStoreVersionLocalizations","id":"OLD_FR","attributes":{"locale":"fr-FR","description":"French"}}]}`)
		case "GET /v1/appStoreVersions/VERSION_123/appStoreVersionLocalizations":
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"LOC_EN","attributes":{"locale":"en-US"}},{"type":"appStoreVersionLocalizations","id":"LOC_FR","attributes":{"locale":"fr-FR"}}]}`)
		case "PATCH /v1/appStoreVersionLocalizations/LOC_EN":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersionLocalizations","id":"LOC_EN","attributes":{"locale":"en-US"}}}`)
		case "PATCH /v1/appStoreVersionLocalizations/LOC_FR":
			return releaseJSONResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"An attribute value is invalid.","detail":"description is invalid"}]}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	}))
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:              "APP_123",
		Version:            "2.4.0",
		BuildID:            "BUILD_123",
		CopyMetadataFrom:   "2.3.2",
		SelectedCopyFields: []string{"description"},
		Platform:           "IOS",
		Timeout:            releaseRunTimeout,
		Confirm:            true,
		CheckpointFile:     filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err == nil || result.FailedStep != stepApplyMetadata {
		t.Fatalf("error = %v, failed step = %q, want the metadata step to fail", err, result.FailedStep)
	}
	receipt, err := json.Marshal(result.Steps[len(result.Steps)-1])
	if err != nil {
		t.Fatalf("marshal step: %v", err)
	}
	var step struct {
		Details struct {
			Summary struct {
				CopiedLocales     int      `json:"copiedLocales"`
				CopiedLocaleNames []string `json:"copiedLocaleNames"`
				FailedLocales     []string `json:"failedLocales"`
			} `json:"summary"`
		} `json:"details"`
	}
	if err := json.Unmarshal(receipt, &step); err != nil {
		t.Fatalf("unmarshal step: %v", err)
	}
	summary := step.Details.Summary
	if summary.CopiedLocales != 1 || !slices.Equal(summary.CopiedLocaleNames, []string{"en-US"}) || !slices.Equal(summary.FailedLocales, []string{"fr-FR"}) {
		t.Fatalf("metadata step = %s, want en-US copied and fr-FR failed", receipt)
	}
}
