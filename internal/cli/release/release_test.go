package release

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/metadata"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	validatecli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/validate"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

type releaseRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn releaseRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func releaseJSONResponse(status int, body string) (*http.Response, error) {
	return &http.Response{
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func captureReleaseStderr(t *testing.T, d *shared.Deps, fn func()) string {
	t.Helper()

	stderr := d.IO.ErrOut.(*bytes.Buffer)
	start := stderr.Len()
	fn()
	return stderr.String()[start:]
}

func releaseTestDeps() *shared.Deps {
	return &shared.Deps{
		IO:             &shared.IO{In: strings.NewReader(""), Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
		Now:            time.Now,
		Timeout:        shared.ContextWithTimeout,
		UploadTimeout:  shared.ContextWithUploadTimeout,
		ResolveTimeout: shared.ResolveTimeoutSetting,
		After:          time.After,
		LookupEnv:      os.LookupEnv,
		Getwd:          os.Getwd,
	}
}

func newReleaseTestClient(t *testing.T) *asc.Client {
	t.Helper()
	pemBytes := newReleaseTestPrivateKeyPEM(t)

	client, err := asc.NewClientFromPEM("KEY_ID", "ISSUER_ID", string(pemBytes))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client
}

func newReleaseTestServerClient(t *testing.T, handler http.Handler) (*asc.Client, string) {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	serverTransport := server.Client().Transport
	httpClient := &http.Client{Transport: releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		cloned := req.Clone(req.Context())
		cloned.URL.Scheme = target.Scheme
		cloned.URL.Host = target.Host
		cloned.Host = target.Host
		return serverTransport.RoundTrip(cloned)
	})}

	pemBytes := newReleaseTestPrivateKeyPEM(t)
	keyPath := filepath.Join(t.TempDir(), "AuthKey_TEST.p8")
	if err := os.WriteFile(keyPath, pemBytes, 0o600); err != nil {
		t.Fatalf("write private key: %v", err)
	}
	client, err := asc.NewClientWithHTTPClient("KEY_ID", "ISSUER_ID", keyPath, httpClient)
	if err != nil {
		t.Fatalf("new client with test server: %v", err)
	}
	return client, server.URL
}

// releaseBuildBody is GET /v1/builds/{id}?include=app,preReleaseVersion for a
// build owned by appID whose pre-release version 2.4.0 is on platform.
func releaseBuildBody(buildID, appID, platform, audience string) string {
	return fmt.Sprintf(`{"data":{"type":"builds","id":%q,"attributes":{"version":"42","buildAudienceType":%q},"relationships":{"app":{"data":{"type":"apps","id":%q}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"apps","id":%q},{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"2.4.0","platform":%q}}]}`, buildID, audience, appID, appID, platform)
}

// releaseBuildAppLinkageResponse answers the build ownership and platform
// preconditions the pipeline performs before any mutation, for the
// BUILD_123/APP_123 fixture pair the pipeline tests share.
func releaseBuildAppLinkageResponse(req *http.Request) (*http.Response, bool) {
	if req.Method != http.MethodGet || req.URL.Path != "/v1/builds/BUILD_123" {
		return nil, false
	}
	resp, err := releaseJSONResponse(http.StatusOK, releaseBuildBody("BUILD_123", "APP_123", "IOS", "APP_STORE_ELIGIBLE"))
	if err != nil {
		return nil, false
	}
	return resp, true
}

func writeReleaseTestJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func newReleaseTestPrivateKeyPEM(t *testing.T) []byte {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if pemBytes == nil {
		t.Fatal("encode pem: nil")
	}
	return pemBytes
}

func TestReleaseStageCommand_MissingRequiredFlags(t *testing.T) {
	d := releaseTestDeps()
	cmd := newReleaseStageCommand(d)
	if err := cmd.FlagSet.Parse([]string{"--dry-run"}); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	err := cmd.Exec(context.Background(), nil)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}
}

func TestReleaseStageCommandValidatesRoutingCoverageBeforePipeline(t *testing.T) {
	d := releaseTestDeps()
	clientCalled := false
	d.Client = func() (*asc.Client, error) {
		clientCalled = true
		return nil, errors.New("client must not be created")
	}

	coveragePath := filepath.Join(t.TempDir(), "coverage.geojson")
	if err := os.WriteFile(coveragePath, []byte(`{"type":"MultiPolygon","coordinates":`), 0o600); err != nil {
		t.Fatalf("write routing coverage fixture: %v", err)
	}
	t.Chdir(filepath.Dir(coveragePath))

	cmd := newReleaseStageCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "APP_123",
		"--version", "2.4.0",
		"--build-id", "BUILD_123",
		"--copy-metadata-from", "2.3.2",
		"--routing-coverage-file", coveragePath,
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
	if !strings.Contains(stderr, "--routing-coverage-file is not usable") || !strings.Contains(stderr, "invalid JSON") {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
	if !strings.Contains(stderr, "Warning: Apple deprecated geographic coverage files") {
		t.Fatalf("stderr = %q, want the deprecation warning", stderr)
	}
	if clientCalled {
		t.Fatal("release pipeline started before routing coverage validation")
	}
}

func TestDefaultStageCheckpointPathSanitizesValues(t *testing.T) {
	path := defaultStageCheckpointPath("app/123", "1.2.3-beta", "build#12", "IOS")
	want := filepath.Join(".asc", "release", "checkpoints", "stage_app_123_1.2.3-beta_build_12_IOS.json")
	if path != want {
		t.Fatalf("unexpected checkpoint path: got %q want %q", path, want)
	}
}

func TestCheckpointModeMatches(t *testing.T) {
	tests := []struct {
		name        string
		existing    string
		desired     string
		wantMatched bool
	}{
		{name: "legacy mode-less run checkpoint", existing: "", desired: releaseModeStage, wantMatched: false},
		{name: "trimmed stage mode", existing: "\tstage\n", desired: releaseModeStage, wantMatched: true},
		{name: "removed run mode", existing: "run", desired: releaseModeStage, wantMatched: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkpointModeMatches(tt.existing, tt.desired)
			if got != tt.wantMatched {
				t.Fatalf("checkpointModeMatches(%q, %q) = %v, want %v", tt.existing, tt.desired, got, tt.wantMatched)
			}
		})
	}
}

func TestExecuteStageExplainsLegacyReleaseRunCheckpoint(t *testing.T) {
	d := releaseTestDeps()

	for _, test := range []struct {
		name string
		mode string
	}{
		{name: "mode-less checkpoint"},
		{name: "explicit run mode", mode: "run"},
	} {
		t.Run(test.name, func(t *testing.T) {
			clientCalled := false
			d.Client = func() (*asc.Client, error) {
				clientCalled = true
				return nil, errors.New("client must not be created")
			}

			checkpointPath := filepath.Join(t.TempDir(), "legacy-run-checkpoint.json")
			if err := saveCheckpoint(d, checkpointPath, runCheckpoint{
				AppID:            "APP_123",
				Version:          "2.4.0",
				BuildID:          "BUILD_123",
				CopyMetadataFrom: "2.3.2",
				Platform:         "IOS",
				Mode:             test.mode,
				Completed:        map[string]bool{},
			}); err != nil {
				t.Fatalf("save checkpoint: %v", err)
			}

			_, err := executeStage(context.Background(), d, runOptions{
				AppID:            "APP_123",
				Version:          "2.4.0",
				BuildID:          "BUILD_123",
				CopyMetadataFrom: "2.3.2",
				Platform:         "IOS",
				Timeout:          releaseRunTimeout,
				DryRun:           true,
				CheckpointFile:   checkpointPath,
			})
			if err == nil {
				t.Fatal("executeStage() error = nil, want legacy checkpoint mismatch")
			}
			for _, want := range []string{"asc release run", "removed in 1.0", "asc release stage", checkpointPath} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("executeStage() error = %q, want migration guidance containing %q", err, want)
				}
			}
			if clientCalled {
				t.Fatal("executeStage() created a client before rejecting the legacy checkpoint")
			}
		})
	}
}

func TestExecuteStageResumesPartialCheckpointAfterRemovingRoutingCoverage(t *testing.T) {
	d := releaseTestDeps()
	originalCopyExecutor := metadataCopyExecutor
	originalReadinessBuilder := readinessReportBuilder
	t.Cleanup(func() {
		metadataCopyExecutor = originalCopyExecutor
		readinessReportBuilder = originalReadinessBuilder
	})

	client := newCheckpointBindingClient(t, func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"processingState":"VALID"}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	d.Client = func() (*asc.Client, error) { return client, nil }
	metadataRuns := 0
	metadataCopyExecutor = func(context.Context, *asc.Client, metadataCopyOptions) (*asc.AppStoreVersionMetadataCopySummary, error) {
		metadataRuns++
		return &asc.AppStoreVersionMetadataCopySummary{CopiedLocales: 1}, nil
	}
	readinessRuns := 0
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		readinessRuns++
		return validation.Report{Summary: validation.Summary{}}, nil
	}

	checkpointPath := filepath.Join(t.TempDir(), "stage-checkpoint.json")
	if err := saveCheckpoint(d, checkpointPath, runCheckpoint{
		AppID:               "APP_123",
		Version:             "2.4.0",
		BuildID:             "BUILD_123",
		CopyMetadataFrom:    "2.3.2",
		RoutingCoverageFile: filepath.Join(t.TempDir(), "invalid-coverage.geojson"),
		Platform:            "IOS",
		VersionID:           "VERSION_123",
		Mode:                releaseModeStage,
		Completed: map[string]bool{
			stepEnsureVersion: true,
			stepApplyMetadata: true,
		},
	}); err != nil {
		t.Fatalf("save checkpoint: %v", err)
	}

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:            "APP_123",
		Version:          "2.4.0",
		BuildID:          "BUILD_123",
		CopyMetadataFrom: "2.3.2",
		Platform:         "IOS",
		Timeout:          releaseRunTimeout,
		Confirm:          true,
		CheckpointFile:   checkpointPath,
	})
	if err != nil {
		t.Fatalf("executeStage() error: %v", err)
	}
	if !result.Resumed {
		t.Fatal("executeStage() resumed = false, want true")
	}
	if len(result.Steps) != 5 {
		t.Fatalf("executeStage() steps = %#v, want five steps without routing coverage", result.Steps)
	}
	for _, step := range result.Steps {
		if step.Name == stepApplyRoutingCoverage {
			t.Fatalf("executeStage() retained removed routing coverage step: %#v", result.Steps)
		}
	}
	if metadataRuns != 1 || readinessRuns != 1 {
		t.Fatalf("executeStage() reruns metadata=%d readiness=%d, want 1 each", metadataRuns, readinessRuns)
	}
	saved, err := loadCheckpoint(releaseTestDeps(), checkpointPath)
	if err != nil {
		t.Fatalf("load checkpoint: %v", err)
	}
	if saved == nil {
		t.Fatal("load checkpoint = nil")
	}
	if saved.RoutingCoverageFile != "" {
		t.Fatalf("saved routingCoverageFile = %q, want empty", saved.RoutingCoverageFile)
	}
	if saved.Completed[stepApplyRoutingCoverage] {
		t.Fatalf("saved checkpoint claims removed routing coverage complete: %#v", saved.Completed)
	}
}

func TestExecuteStageRejectsRemovingRoutingCoverageAfterCompletedOrUnknownStep(t *testing.T) {
	d := releaseTestDeps()

	for _, completedStep := range []string{
		stepApplyRoutingCoverage,
		stepAttachBuild,
		stepValidateReadiness,
		"submit_review",
		"unrecognized_step",
	} {
		t.Run(completedStep, func(t *testing.T) {
			clientCalled := false
			d.Client = func() (*asc.Client, error) {
				clientCalled = true
				return nil, errors.New("client must not be created")
			}
			checkpointPath := filepath.Join(t.TempDir(), "stage-checkpoint.json")
			if err := saveCheckpoint(d, checkpointPath, runCheckpoint{
				AppID:               "APP_123",
				Version:             "2.4.0",
				BuildID:             "BUILD_123",
				CopyMetadataFrom:    "2.3.2",
				RoutingCoverageFile: filepath.Join(t.TempDir(), "coverage.geojson"),
				Platform:            "IOS",
				VersionID:           "VERSION_123",
				Mode:                releaseModeStage,
				Completed: map[string]bool{
					stepEnsureVersion: true,
					completedStep:     true,
				},
			}); err != nil {
				t.Fatalf("save checkpoint: %v", err)
			}

			_, err := executeStage(context.Background(), d, runOptions{
				AppID:            "APP_123",
				Version:          "2.4.0",
				BuildID:          "BUILD_123",
				CopyMetadataFrom: "2.3.2",
				Platform:         "IOS",
				Timeout:          releaseRunTimeout,
				Confirm:          true,
				CheckpointFile:   checkpointPath,
			})
			if err == nil || !strings.Contains(err.Error(), "checkpoint does not match current run arguments") {
				t.Fatalf("executeStage() error = %v, want checkpoint mismatch", err)
			}
			if clientCalled {
				t.Fatal("executeStage() created a client before rejecting unsafe checkpoint transition")
			}
		})
	}
}

func TestExecuteStageResumesCheckpointAfterAddingRoutingCoverage(t *testing.T) {
	d := releaseTestDeps()
	originalCopyExecutor := metadataCopyExecutor
	originalReadinessBuilder := readinessReportBuilder
	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataCopyExecutor = originalCopyExecutor
		readinessReportBuilder = originalReadinessBuilder
		http.DefaultTransport = originalTransport
	})

	coveragePath := filepath.Join(t.TempDir(), "coverage.geojson")
	if err := os.WriteFile(coveragePath, []byte(validReleaseRoutingCoverageGeoJSON), 0o600); err != nil {
		t.Fatalf("write routing coverage fixture: %v", err)
	}
	checkpointPath := filepath.Join(t.TempDir(), "stage-checkpoint.json")
	if err := saveCheckpoint(d, checkpointPath, runCheckpoint{
		AppID:            "APP_123",
		Version:          "2.4.0",
		BuildID:          "BUILD_123",
		CopyMetadataFrom: "2.3.2",
		Platform:         "IOS",
		VersionID:        "VERSION_123",
		Mode:             releaseModeStage,
		Completed: map[string]bool{
			stepEnsureVersion:     true,
			stepApplyMetadata:     true,
			stepAttachBuild:       true,
			stepValidateReadiness: true,
		},
	}); err != nil {
		t.Fatalf("save checkpoint: %v", err)
	}

	metadataRuns := 0
	metadataCopyExecutor = func(context.Context, *asc.Client, metadataCopyOptions) (*asc.AppStoreVersionMetadataCopySummary, error) {
		metadataRuns++
		return &asc.AppStoreVersionMetadataCopySummary{CopiedLocales: 1}, nil
	}
	coverageCommitted := false
	readinessRuns := 0
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		readinessRuns++
		if !coverageCommitted {
			t.Fatal("readiness ran before newly added routing coverage completed")
		}
		return validation.Report{Summary: validation.Summary{}}, nil
	}

	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"processingState":"VALID"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/routingAppCoverage":
			return releaseJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404"}]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/routingAppCoverages":
			return releaseJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"routingAppCoverages","id":"COVERAGE_123","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/coverage","length":%d,"offset":0}]}}}`, len(validReleaseRoutingCoverageGeoJSON)))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return releaseJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/routingAppCoverages/COVERAGE_123":
			coverageCommitted = true
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"routingAppCoverages","id":"COVERAGE_123","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/routingAppCoverages/COVERAGE_123":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"routingAppCoverages","id":"COVERAGE_123","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})
	d.Client = func() (*asc.Client, error) { return newReleaseTestClient(t), nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:               "APP_123",
		Version:             "2.4.0",
		BuildID:             "BUILD_123",
		CopyMetadataFrom:    "2.3.2",
		RoutingCoverageFile: coveragePath,
		Platform:            "IOS",
		Timeout:             releaseRunTimeout,
		Confirm:             true,
		CheckpointFile:      checkpointPath,
	})
	if err != nil {
		t.Fatalf("executeStage() error: %v", err)
	}
	if !result.Resumed {
		t.Fatal("executeStage() resumed = false, want true")
	}
	if metadataRuns != 1 || readinessRuns != 1 || !coverageCommitted {
		t.Fatalf("executeStage() metadata=%d readiness=%d coverageCommitted=%t, want 1, 1, true", metadataRuns, readinessRuns, coverageCommitted)
	}
	if len(result.Steps) != 6 {
		t.Fatalf("executeStage() steps = %#v, want six steps", result.Steps)
	}
	if result.Steps[1].Status != "skipped" || result.Steps[4].Status != "skipped" {
		t.Fatalf("executeStage() did not preserve verified ensure/build completions: %#v", result.Steps)
	}
	if result.Steps[3].Name != stepApplyRoutingCoverage || result.Steps[3].Status != "ok" {
		t.Fatalf("executeStage() routing step = %#v, want newly applied coverage", result.Steps[3])
	}

	saved, err := loadCheckpoint(releaseTestDeps(), checkpointPath)
	if err != nil {
		t.Fatalf("load checkpoint: %v", err)
	}
	if saved == nil || saved.RoutingCoverageFile != coveragePath {
		t.Fatalf("saved checkpoint = %#v, want routing file %q", saved, coveragePath)
	}
	for _, step := range []string{stepEnsureVersion, stepApplyMetadata, stepApplyRoutingCoverage, stepAttachBuild, stepValidateReadiness} {
		if !saved.Completed[step] {
			t.Fatalf("saved checkpoint missing completed step %q: %#v", step, saved.Completed)
		}
	}
}

func TestCheckpointRejectsAddingRoutingCoverageAfterUnsafeCompletion(t *testing.T) {
	for _, completedStep := range []string{stepApplyRoutingCoverage, "submit_review", "unrecognized_step"} {
		t.Run(completedStep, func(t *testing.T) {
			existing := &runCheckpoint{
				AppID:            "APP_123",
				Version:          "2.4.0",
				BuildID:          "BUILD_123",
				CopyMetadataFrom: "2.3.2",
				Platform:         "IOS",
				Mode:             releaseModeStage,
				Completed:        map[string]bool{completedStep: true},
			}
			opts := runOptions{
				AppID:               "APP_123",
				Version:             "2.4.0",
				BuildID:             "BUILD_123",
				CopyMetadataFrom:    "2.3.2",
				RoutingCoverageFile: "/tmp/coverage.geojson",
				Platform:            "IOS",
				Mode:                releaseModeStage,
			}
			if checkpointMatchesRunArguments(existing, opts) {
				t.Fatalf("checkpointMatchesRunArguments() = true with unsafe completed step %q", completedStep)
			}
		})
	}
}

func TestExecuteStage_ResumesCompletedCheckpoint(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
	})

	client := newCheckpointBindingClient(t, func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"APP_123"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42"}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	d.Client = func() (*asc.Client, error) { return client, nil }
	metadataRuns := 0
	readinessRuns := 0
	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		metadataRuns++
		return metadata.PushPlanResult{VersionID: "VERSION_123"}, nil
	}
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		readinessRuns++
		return validation.Report{Summary: validation.Summary{}}, nil
	}

	dir := t.TempDir()
	checkpointPath := filepath.Join(dir, "release-checkpoint.json")
	checkpoint := runCheckpoint{
		AppID:       "APP_123",
		Version:     "2.4.0",
		BuildID:     "BUILD_123",
		MetadataDir: "./metadata/version/2.4.0",
		Platform:    "IOS",
		Mode:        releaseModeStage,
		VersionID:   "VERSION_123",
		Completed: map[string]bool{
			stepEnsureVersion:     true,
			stepApplyMetadata:     true,
			stepAttachBuild:       true,
			stepValidateReadiness: true,
		},
	}
	if err := saveCheckpoint(d, checkpointPath, checkpoint); err != nil {
		t.Fatalf("save checkpoint: %v", err)
	}

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "IOS",
		Timeout:        releaseRunTimeout,
		DryRun:         false,
		Confirm:        true,
		StrictValidate: false,
		CheckpointFile: checkpointPath,
	})
	if err != nil {
		t.Fatalf("executeStage error: %v", err)
	}
	if !result.Resumed {
		t.Fatal("expected resumed result")
	}
	if result.VersionID != "VERSION_123" {
		t.Fatalf("expected versionID from checkpoint, got %q", result.VersionID)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	if len(result.Steps) != 5 {
		t.Fatalf("expected 5 steps, got %d", len(result.Steps))
	}
	if metadataRuns != 1 || readinessRuns != 1 {
		t.Fatalf("expected unprovable local steps to rerun once, got metadata=%d readiness=%d", metadataRuns, readinessRuns)
	}
	for _, index := range []int{1, 3} {
		if result.Steps[index].Status != "skipped" {
			t.Fatalf("expected remotely verified step %d skipped, got %q", index, result.Steps[index].Status)
		}
	}
	for _, index := range []int{2, 4} {
		if result.Steps[index].Status == "skipped" {
			t.Fatalf("expected unprovable local step %d to rerun", index)
		}
	}
}

func TestReleaseStageCommandSuccessHandoff(t *testing.T) {
	const versionID = "VERSION_123;echo"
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
	metadataPushExecutor = func(_ context.Context, _ *shared.Deps, opts metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		metadataCalled = true
		return metadata.PushPlanResult{
			AppID:     opts.AppID,
			Version:   opts.Version,
			VersionID: versionID,
			Dir:       opts.Dir,
			DryRun:    opts.DryRun,
			Includes:  []string{"localizations"},
		}, nil
	}
	readinessCalled := false
	readinessReportBuilder = func(_ context.Context, _ *shared.Deps, _ validatecli.ReadinessOptions) (validation.Report, error) {
		readinessCalled = true
		return validation.Report{
			AppID:     "APP_123",
			VersionID: versionID,
			Summary:   validation.Summary{Errors: 0, Warnings: 0, Infos: 1, Blocking: 0},
			Checks: []validation.CheckResult{{
				ID:           "privacy.publish_state.unverified",
				Severity:     validation.SeverityInfo,
				ResourceType: "appPrivacy",
				ResourceID:   "APP_123",
				Message:      "App Privacy publish state is not verifiable via the public App Store Connect API and may still block submission",
				Remediation:  "Confirm App Privacy is published in App Store Connect before submitting: https://appstoreconnect.apple.com/apps/APP_123/appPrivacy",
			}},
		}, nil
	}

	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/builds/BUILD_123" {
			return releaseJSONResponse(http.StatusOK, releaseBuildBody("BUILD_123", "APP_123", "MAC_OS", "APP_STORE_ELIGIBLE"))
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions":
			return releaseJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":[{"type":"appStoreVersions","id":%q,"attributes":{"versionString":"2.4.0","platform":"MAC_OS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`, versionID))
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/"+versionID+"/build":
			return releaseJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/"+versionID+"/relationships/build":
			return releaseJSONResponse(http.StatusNoContent, "")
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})
	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	rootFlags := flag.NewFlagSet("asc", flag.ContinueOnError)
	shared.BindRootFlags(rootFlags)
	t.Cleanup(func() { shared.BindRootFlags(flag.NewFlagSet("asc", flag.ContinueOnError)) })
	if err := rootFlags.Parse([]string{
		"--profile", "release key", "--strict-auth", "--report", "junit",
		"--report-file", filepath.Join(t.TempDir(), "stage.xml"),
	}); err != nil {
		t.Fatal(err)
	}

	metadataDir := t.TempDir()
	versionDir := filepath.Join(metadataDir, "version", "2.4.0")
	if err := os.MkdirAll(versionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(versionDir, "en-US.json"), []byte(`{"description":"Local description"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := newReleaseStageCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "APP_123", "--version", "2.4.0", "--build-id", "BUILD_123", "--platform", "MAC_OS",
		"--metadata-dir", metadataDir, "--confirm", "--output", "json",
		"--checkpoint-file", filepath.Join(t.TempDir(), "release-checkpoint.json"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Exec(context.Background(), nil); err != nil {
		t.Fatalf("stage command error: %v", err)
	}
	var result runResult
	if err := json.Unmarshal(d.IO.Out.(*bytes.Buffer).Bytes(), &result); err != nil {
		t.Fatalf("stage stdout is not a JSON receipt: %v", err)
	}
	quotedVersionID, _ := shared.ShellQuote(versionID)
	quotedProfile, _ := shared.ShellQuote("release key")
	wantCommand := "asc --profile " + quotedProfile + " --strict-auth review submit --app APP_123 --version-id " + quotedVersionID + " --build-id BUILD_123 --platform MAC_OS --confirm"
	if stderr := d.IO.ErrOut.(*bytes.Buffer).String(); !strings.Contains(stderr, wantCommand) || strings.Contains(stderr, "--report") {
		t.Fatalf("stage did not hand off its exact version and build: %q", stderr)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	if result.VersionID != versionID {
		t.Fatalf("expected versionID %q, got %q", versionID, result.VersionID)
	}
	if len(result.Steps) != 5 {
		t.Fatalf("expected 5 steps, got %d", len(result.Steps))
	}
	if !metadataCalled {
		t.Fatal("expected metadata step to be executed")
	}
	if !readinessCalled {
		t.Fatal("expected readiness checks to be executed")
	}
	if result.Steps[4].Message != "readiness checks passed with 1 advisory; App Privacy may still block submission" {
		t.Fatalf("expected readiness advisory message, got %q", result.Steps[4].Message)
	}
}

func TestExecuteStageRejectsIncompleteVersionBeforeMetadata(t *testing.T) {
	d := releaseTestDeps()
	originalMetadataExecutor := metadataPushExecutor
	originalReadinessBuilder := readinessReportBuilder
	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = originalMetadataExecutor
		readinessReportBuilder = originalReadinessBuilder
		http.DefaultTransport = originalTransport
	})

	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		t.Fatal("metadata must not run after an incomplete version lookup")
		return metadata.PushPlanResult{}, nil
	}
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		t.Fatal("readiness must not run after an incomplete version lookup")
		return validation.Report{}, nil
	}
	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions" {
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS"}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps/APP_123/appStoreVersions?cursor=next"}}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	})
	d.Client = func() (*asc.Client, error) { return newReleaseTestClient(t), nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		Platform:       "IOS",
		Timeout:        releaseRunTimeout,
		Confirm:        true,
		CheckpointFile: filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err == nil || !strings.Contains(err.Error(), "sample matches") {
		t.Fatalf("expected incomplete-version ambiguity, got result=%+v err=%v", result, err)
	}
}

func TestExecuteStage_CopyMetadataSuccessPath(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origMetadataCopyExecutor := metadataCopyExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		metadataCopyExecutor = origMetadataCopyExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	copyCalled := false
	metadataPushExecutor = func(context.Context, *shared.Deps, metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		t.Fatal("metadata dir executor should not be called for copy-metadata stage flow")
		return metadata.PushPlanResult{}, nil
	}
	metadataCopyExecutor = func(_ context.Context, _ *asc.Client, opts metadataCopyOptions) (*asc.AppStoreVersionMetadataCopySummary, error) {
		copyCalled = true
		if opts.AppID != "APP_123" {
			t.Fatalf("expected app id APP_123, got %q", opts.AppID)
		}
		if opts.Platform != "IOS" {
			t.Fatalf("expected platform IOS, got %q", opts.Platform)
		}
		if opts.SourceVersion != "2.3.2" {
			t.Fatalf("expected source version 2.3.2, got %q", opts.SourceVersion)
		}
		if opts.DestinationVersionID != "VERSION_123" {
			t.Fatalf("expected destination version VERSION_123, got %q", opts.DestinationVersionID)
		}
		if opts.DryRun {
			t.Fatal("expected live copy metadata execution")
		}
		if got, want := strings.Join(opts.SelectedFields, ","), "description,keywords"; got != want {
			t.Fatalf("expected selected fields %q, got %q", want, got)
		}
		return &asc.AppStoreVersionMetadataCopySummary{
			SourceVersion:      "2.3.2",
			SourceVersionID:    "SOURCE_VERSION_123",
			SelectedFields:     []string{"description", "keywords"},
			CopiedLocales:      2,
			CopiedFieldUpdates: 4,
		}, nil
	}

	readinessCalled := false
	readinessReportBuilder = func(_ context.Context, _ *shared.Deps, opts validatecli.ReadinessOptions) (validation.Report, error) {
		readinessCalled = true
		if opts.VersionID != "VERSION_123" {
			t.Fatalf("expected readiness version VERSION_123, got %q", opts.VersionID)
		}
		return validation.Report{
			AppID:     "APP_123",
			VersionID: "VERSION_123",
			Summary:   validation.Summary{Errors: 0, Warnings: 0, Infos: 1, Blocking: 0},
			Checks: []validation.CheckResult{{
				ID:           "privacy.publish_state.unverified",
				Severity:     validation.SeverityInfo,
				ResourceType: "appPrivacy",
				ResourceID:   "APP_123",
				Message:      "App Privacy publish state is not verifiable via the public App Store Connect API and may still block submission",
				Remediation:  "Confirm App Privacy is published in App Store Connect before submitting: https://appstoreconnect.apple.com/apps/APP_123/appPrivacy",
			}},
		}, nil
	}

	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions":
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/VERSION_123/relationships/build":
			return releaseJSONResponse(http.StatusNoContent, "")
		case strings.HasPrefix(req.URL.Path, "/v1/reviewSubmissions"), strings.HasPrefix(req.URL.Path, "/v1/reviewSubmissionItems"):
			t.Fatalf("did not expect submission request for stage flow: %s %s", req.Method, req.URL.Path)
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
	})

	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:              "APP_123",
		Version:            "2.4.0",
		BuildID:            "BUILD_123",
		CopyMetadataFrom:   "2.3.2",
		SelectedCopyFields: []string{"description", "keywords"},
		Platform:           "IOS",
		Timeout:            releaseRunTimeout,
		DryRun:             false,
		Confirm:            true,
		StrictValidate:     false,
		CheckpointFile:     filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err != nil {
		t.Fatalf("executeStage error: %v", err)
	}
	if result.Status != "ok" {
		t.Fatalf("expected status ok, got %q", result.Status)
	}
	if result.VersionID != "VERSION_123" {
		t.Fatalf("expected versionID VERSION_123, got %q", result.VersionID)
	}
	if len(result.Steps) != 5 {
		t.Fatalf("expected 5 steps, got %d", len(result.Steps))
	}
	if result.Steps[0].Name != stepValidateBuild {
		t.Fatalf("expected first step %q, got %q", stepValidateBuild, result.Steps[0].Name)
	}
	if result.Steps[1].Name != stepEnsureVersion {
		t.Fatalf("expected second step %q, got %q", stepEnsureVersion, result.Steps[1].Name)
	}
	if result.Steps[2].Name != stepApplyMetadata {
		t.Fatalf("expected third step %q, got %q", stepApplyMetadata, result.Steps[2].Name)
	}
	if result.Steps[3].Name != stepAttachBuild {
		t.Fatalf("expected fourth step %q, got %q", stepAttachBuild, result.Steps[3].Name)
	}
	if result.Steps[4].Name != stepValidateReadiness {
		t.Fatalf("expected fifth step %q, got %q", stepValidateReadiness, result.Steps[4].Name)
	}
	if !copyCalled {
		t.Fatal("expected metadata copy executor to be called")
	}
	if !readinessCalled {
		t.Fatal("expected readiness checks to be called")
	}
	if result.Steps[4].Message != "readiness checks passed with 1 advisory; App Privacy may still block submission" {
		t.Fatalf("expected readiness advisory message, got %q", result.Steps[4].Message)
	}
}

func TestExecuteStageAppliesRoutingCoverageBeforeReadiness(t *testing.T) {
	d := releaseTestDeps()
	origMetadataCopyExecutor := metadataCopyExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataCopyExecutor = origMetadataCopyExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	coveragePath := filepath.Join(t.TempDir(), "coverage.geojson")
	if err := os.WriteFile(coveragePath, []byte(validReleaseRoutingCoverageGeoJSON), 0o600); err != nil {
		t.Fatalf("write routing coverage fixture: %v", err)
	}
	t.Chdir(filepath.Dir(coveragePath))

	metadataCopyExecutor = func(context.Context, *asc.Client, metadataCopyOptions) (*asc.AppStoreVersionMetadataCopySummary, error) {
		return &asc.AppStoreVersionMetadataCopySummary{CopiedLocales: 1}, nil
	}
	coverageCommitted := false
	oldCoverageDeleted := false
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		if !coverageCommitted {
			t.Fatal("readiness ran before routing coverage completed")
		}
		return validation.Report{Summary: validation.Summary{}}, nil
	}

	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions":
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/routingAppCoverage":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"routingAppCoverages","id":"COVERAGE_OLD","attributes":{"sourceFileChecksum":"old-checksum","assetDeliveryState":{"state":"COMPLETE"}}}}`)
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/routingAppCoverages/COVERAGE_OLD":
			oldCoverageDeleted = true
			return releaseJSONResponse(http.StatusNoContent, "")
		case req.Method == http.MethodPost && req.URL.Path == "/v1/routingAppCoverages":
			if !oldCoverageDeleted {
				t.Fatal("new routing coverage was created before the old asset was deleted")
			}
			return releaseJSONResponse(http.StatusCreated, fmt.Sprintf(`{"data":{"type":"routingAppCoverages","id":"COVERAGE_123","attributes":{"uploadOperations":[{"method":"PUT","url":"https://upload.example/coverage","length":%d,"offset":0}]}}}`, len(validReleaseRoutingCoverageGeoJSON)))
		case req.Method == http.MethodPut && req.URL.Host == "upload.example":
			return releaseJSONResponse(http.StatusOK, `{}`)
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/routingAppCoverages/COVERAGE_123":
			coverageCommitted = true
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"routingAppCoverages","id":"COVERAGE_123","attributes":{"assetDeliveryState":{"state":"UPLOAD_COMPLETE"}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/routingAppCoverages/COVERAGE_123":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"routingAppCoverages","id":"COVERAGE_123","attributes":{"assetDeliveryState":{"state":"COMPLETE"}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"processingState":"VALID"}}}`)
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})

	d.Client = func() (*asc.Client, error) { return newReleaseTestClient(t), nil }
	result, err := executeStage(context.Background(), d, runOptions{
		AppID:               "APP_123",
		Version:             "2.4.0",
		BuildID:             "BUILD_123",
		CopyMetadataFrom:    "2.3.2",
		Platform:            "IOS",
		RoutingCoverageFile: coveragePath,
		Timeout:             releaseRunTimeout,
		Confirm:             true,
		CheckpointFile:      filepath.Join(t.TempDir(), "stage-checkpoint.json"),
	})
	if err != nil {
		t.Fatalf("executeStage() error: %v", err)
	}
	if len(result.Steps) != 6 {
		t.Fatalf("expected six stage steps, got %#v", result.Steps)
	}
	wantSteps := []string{stepValidateBuild, stepEnsureVersion, stepApplyMetadata, stepApplyRoutingCoverage, stepAttachBuild, stepValidateReadiness}
	for i, want := range wantSteps {
		if result.Steps[i].Name != want {
			t.Fatalf("step %d = %q, want %q", i, result.Steps[i].Name, want)
		}
	}
	if result.RoutingCoverageFile != coveragePath {
		t.Fatalf("routingCoverageFile = %q, want %q", result.RoutingCoverageFile, coveragePath)
	}
}

func TestExecuteStage_DryRunReadinessStepMarkedDryRun(t *testing.T) {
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
			AppID:     opts.AppID,
			Version:   opts.Version,
			VersionID: "VERSION_123",
			Dir:       opts.Dir,
			DryRun:    opts.DryRun,
			Includes:  []string{"localizations"},
		}, nil
	}
	readinessReportBuilder = func(_ context.Context, _ *shared.Deps, _ validatecli.ReadinessOptions) (validation.Report, error) {
		return validation.Report{
			AppID:     "APP_123",
			VersionID: "VERSION_123",
			Summary:   validation.Summary{Errors: 0, Warnings: 0, Infos: 0, Blocking: 0},
		}, nil
	}

	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions":
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/VERSION_123/build":
			return releaseJSONResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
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
		Confirm:        false,
		StrictValidate: false,
		CheckpointFile: filepath.Join(t.TempDir(), "release-checkpoint.json"),
	})
	if err != nil {
		t.Fatalf("executeStage error: %v", err)
	}
	if len(result.Steps) != 5 {
		t.Fatalf("expected 5 steps, got %d", len(result.Steps))
	}
	if result.Steps[4].Name != stepValidateReadiness {
		t.Fatalf("expected step 5 to be %q, got %q", stepValidateReadiness, result.Steps[4].Name)
	}
	if result.Steps[4].Status != "dry-run" {
		t.Fatalf("expected readiness step dry-run status, got %q", result.Steps[4].Status)
	}
}

func TestExecuteStage_DryRunDefersAttachWhenVersionWouldBeCreated(t *testing.T) {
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
		t.Fatal("metadata executor should not run when dry-run defers version creation")
		return metadata.PushPlanResult{}, nil
	}
	readinessReportBuilder = func(context.Context, *shared.Deps, validatecli.ReadinessOptions) (validation.Report, error) {
		t.Fatal("readiness builder should not run when dry-run defers version creation")
		return validation.Report{}, nil
	}

	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions" {
			return releaseJSONResponse(http.StatusOK, `{"data":[]}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	})

	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	result, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "9.9.9",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata/version/9.9.9",
		Platform:       "IOS",
		Timeout:        releaseRunTimeout,
		DryRun:         true,
		Confirm:        false,
		StrictValidate: false,
		CheckpointFile: filepath.Join(t.TempDir(), "release-checkpoint.json"),
	})
	if err != nil {
		t.Fatalf("executeStage error: %v", err)
	}
	if result.Status != "dry-run" {
		t.Fatalf("expected status dry-run, got %q", result.Status)
	}
	if len(result.Steps) != 5 {
		t.Fatalf("expected 5 steps, got %d", len(result.Steps))
	}
	if result.Steps[3].Name != stepAttachBuild || result.Steps[3].Message != "build attach deferred until version exists" {
		t.Fatalf("expected attach step deferred, got %+v", result.Steps[3])
	}
	if result.Steps[4].Name != stepValidateReadiness || result.Steps[4].Message != "readiness checks deferred until version exists" {
		t.Fatalf("expected readiness step deferred, got %+v", result.Steps[4])
	}
}

func TestExecuteStage_TimeoutCancelsPipeline(t *testing.T) {
	d := releaseTestDeps()
	origMetadataExecutor := metadataPushExecutor
	origReadinessBuilder := readinessReportBuilder
	origTransport := http.DefaultTransport
	t.Cleanup(func() {
		metadataPushExecutor = origMetadataExecutor
		readinessReportBuilder = origReadinessBuilder
		http.DefaultTransport = origTransport
	})

	metadataPushExecutor = func(ctx context.Context, _ *shared.Deps, _ metadata.PushExecutionOptions) (metadata.PushPlanResult, error) {
		<-ctx.Done()
		return metadata.PushPlanResult{}, ctx.Err()
	}
	readinessReportBuilder = func(_ context.Context, _ *shared.Deps, _ validatecli.ReadinessOptions) (validation.Report, error) {
		t.Fatal("readiness should not run when metadata step times out")
		return validation.Report{}, nil
	}

	http.DefaultTransport = releaseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if resp, ok := releaseBuildAppLinkageResponse(req); ok {
			return resp, nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/v1/apps/APP_123/appStoreVersions" {
			return releaseJSONResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"VERSION_123","attributes":{"versionString":"2.4.0","platform":"IOS","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`)
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
	})

	testClient := newReleaseTestClient(t)
	d.Client = func() (*asc.Client, error) { return testClient, nil }

	_, err := executeStage(context.Background(), d, runOptions{
		AppID:          "APP_123",
		Version:        "2.4.0",
		BuildID:        "BUILD_123",
		MetadataDir:    "./metadata/version/2.4.0",
		Platform:       "IOS",
		Timeout:        20 * time.Millisecond,
		DryRun:         false,
		Confirm:        true,
		StrictValidate: false,
		CheckpointFile: filepath.Join(t.TempDir(), "release-checkpoint.json"),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}
