package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestBuildsUploadWaitFailsFastWhenBuildUploadFails(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	restoreDiagnostics := shared.SetBuildUploadFailureDiagnosticsForTesting(func(context.Context, *asc.Client, string, *asc.BuildUploadResponse) (string, error) {
		return `Invalid Siri Support. App Intent description "Searches Apple Music" cannot contain "apple"`, nil
	})
	t.Cleanup(restoreDiagnostics)

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	buildUploadChecks := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0,"requestHeaders":[{"name":"Content-Type","value":"application/octet-stream"}]}]}}}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/preReleaseVersions":
			query := req.URL.Query()
			if query.Get("filter[version]") != "1.0.0" {
				t.Fatalf("expected filter[version]=1.0.0, got %q", query.Get("filter[version]"))
			}
			if query.Get("filter[platform]") != "IOS" {
				t.Fatalf("expected filter[platform]=IOS, got %q", query.Get("filter[platform]"))
			}
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-1":
			buildUploadChecks++
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS","state":{"state":"FAILED","errors":[{"code":"90062"},{"code":"90186"}]}}}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "upload",
			"--app", "123456789",
			"--ipa", ipaPath,
			"--version", "1.0.0",
			"--build-number", "42",
			"--wait",
			"--poll-interval", "1ms",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected builds upload to fail, got nil")
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on failure, got %q", stdout)
	}
	if !strings.Contains(stderr, "Waiting for build 42 (1.0.0) to appear in App Store Connect...") {
		t.Fatalf("expected wait progress output, got %q", stderr)
	}
	if !strings.Contains(runErr.Error(), `build upload "upload-1" failed with state FAILED`) {
		t.Fatalf("expected upload failure in error, got %v", runErr)
	}
	if !strings.Contains(runErr.Error(), "90062") || !strings.Contains(runErr.Error(), "90186") {
		t.Fatalf("expected Apple error codes in error, got %v", runErr)
	}
	if !strings.Contains(runErr.Error(), `Invalid Siri Support. App Intent description "Searches Apple Music" cannot contain "apple"`) {
		t.Fatalf("expected enriched processing detail in error, got %v", runErr)
	}
	if buildUploadChecks == 0 {
		t.Fatal("expected build upload status to be checked")
	}
}

func TestBuildsUploadFailsFastWhenPostCommitVerificationSeesFailure(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	restoreDiagnostics := shared.SetBuildUploadFailureDiagnosticsForTesting(func(context.Context, *asc.Client, string, *asc.BuildUploadResponse) (string, error) {
		return `Invalid Siri Support. App Intent description "Searches Apple Music" cannot contain "apple"`, nil
	})
	t.Cleanup(restoreDiagnostics)

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	buildUploadChecks := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0,"requestHeaders":[{"name":"Content-Type","value":"application/octet-stream"}]}]}}}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-1":
			buildUploadChecks++
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS","state":{"state":"FAILED","errors":[{"code":"90062"},{"code":"90186"}]}}}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "upload",
			"--app", "123456789",
			"--ipa", ipaPath,
			"--version", "1.0.0",
			"--build-number", "42",
			"--poll-interval", "1ms",
			"--verify-timeout", "5ms",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected builds upload to fail, got nil")
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on failure, got %q", stdout)
	}
	if !strings.Contains(stderr, "Verifying initial App Store Connect processing for up to 5ms...") {
		t.Fatalf("expected verification progress output, got %q", stderr)
	}
	if !strings.Contains(runErr.Error(), `build upload "upload-1" failed with state FAILED`) {
		t.Fatalf("expected upload failure in error, got %v", runErr)
	}
	if !strings.Contains(runErr.Error(), "90062") || !strings.Contains(runErr.Error(), "90186") {
		t.Fatalf("expected Apple error codes in error, got %v", runErr)
	}
	if !strings.Contains(runErr.Error(), `Invalid Siri Support. App Intent description "Searches Apple Music" cannot contain "apple"`) {
		t.Fatalf("expected enriched processing detail in error, got %v", runErr)
	}
	if buildUploadChecks == 0 {
		t.Fatal("expected build upload status to be checked")
	}
}

func TestBuildsUploadWithoutWaitSkipsPostCommitVerificationByDefault(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0,"requestHeaders":[{"name":"Content-Type","value":"application/octet-stream"}]}]}}}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "upload",
			"--app", "123456789",
			"--ipa", ipaPath,
			"--version", "1.0.0",
			"--build-number", "42",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr != nil {
		t.Fatalf("expected builds upload to succeed, got %v", runErr)
	}
	if strings.Contains(stderr, "Verifying initial App Store Connect processing") {
		t.Fatalf("expected no post-commit verification progress output by default, got %q", stderr)
	}
	if !strings.Contains(stdout, `"uploadId":"upload-1"`) {
		t.Fatalf("expected JSON output with upload ID, got %q", stdout)
	}
}

func TestBuildsUploadTestNotesWritesBeforeProcessingCompletes(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	buildReads := 0
	localizationCreated := false
	appLocalizationCreated := false
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0,"requestHeaders":[{"name":"Content-Type","value":"application/octet-stream"}]}]}}}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1":
			buildReads++
			if buildReads > 1 {
				return nil, http.ErrUseLastResponse
			}
			return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"PROCESSING"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/betaAppLocalizations":
			if got := req.URL.Query().Get("filter[app]"); got != "123456789" {
				t.Fatalf("expected filter[app]=123456789, got %q", got)
			}
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/betaAppLocalizations":
			appLocalizationCreated = true
			return jsonResponse(http.StatusCreated, `{"data":{"type":"betaAppLocalizations","id":"bal-1","attributes":{"locale":"en-US"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/betaBuildLocalizations":
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/betaBuildLocalizations":
			localizationCreated = true
			return jsonResponse(http.StatusCreated, `{"data":{"type":"betaBuildLocalizations","id":"loc-1","attributes":{"locale":"en-US","whatsNew":"Test the new flow"}}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "upload",
			"--app", "123456789",
			"--ipa", ipaPath,
			"--version", "1.0.0",
			"--build-number", "42",
			"--test-notes", "Test the new flow",
			"--locale", "en-US",
			"--poll-interval", "1ms",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr != nil {
		t.Fatalf("expected test notes to be written after discovery, got %v", runErr)
	}
	if buildReads != 1 {
		t.Fatalf("expected one build read for discovery, got %d", buildReads)
	}
	if !appLocalizationCreated {
		t.Fatal("expected the missing TestFlight app localization to be created")
	}
	if !localizationCreated {
		t.Fatal("expected beta build localization to be created")
	}
	if !strings.Contains(stderr, "Build build-1 discovered; setting What to Test notes...") {
		t.Fatalf("expected note progress on stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"uploadId":"upload-1"`) {
		t.Fatalf("expected JSON output with upload ID, got %q", stdout)
	}
}

func TestBuildsUploadTestNotesFailurePreservesDiscoveredBuildRecoveryContext(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	testNotes := "Line one\nLine two\x1b[31m"

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	var uploads, uploadedParts, notesWrites int
	var acceptNotes bool
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
			uploads++
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0,"requestHeaders":[{"name":"Content-Type","value":"application/octet-stream"}]}]}}}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			uploadedParts++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/app":
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"PROCESSING"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/betaAppLocalizations":
			return jsonResponse(http.StatusOK, `{"data":[{"type":"betaAppLocalizations","id":"bal-1","attributes":{"locale":"en-US"}}]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/betaBuildLocalizations":
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/betaBuildLocalizations":
			notesWrites++
			if acceptNotes {
				return jsonResponse(http.StatusCreated, `{"data":{"type":"betaBuildLocalizations","id":"notes-1","attributes":{"locale":"en-US","whatsNew":"Replacement notes"}}}`)
			}
			return jsonResponse(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"The provided entity has an invalid attribute","detail":"What to Test was rejected by the server"}]}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "upload",
			"--app", "123456789",
			"--ipa", ipaPath,
			"--version", "1.0.0",
			"--build-number", "42",
			"--test-notes", testNotes,
			"--locale", "en-US",
			"--poll-interval", "1ms",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected test notes rejection after upload")
	}
	if stdout != "" {
		t.Fatalf("expected no new structured output contract on failure, got %q", stdout)
	}
	wantParts := []string{
		`build "build-1" is available`,
		`locale "en-US"`,
		"The provided entity has an invalid attribute: What to Test was rejected by the server",
		"retry without uploading the build again",
		"reuse the original notes",
		"asc builds test-notes create --build-id BUILD_ID --locale LOCALE --whats-new NOTES",
	}
	for _, want := range wantParts {
		if !strings.Contains(runErr.Error(), want) {
			t.Fatalf("expected recovery error to contain %q, got %v", want, runErr)
		}
	}
	if asc.HasInterpretedTerminalSequence(runErr.Error()) || strings.Contains(runErr.Error(), "Line one") {
		t.Fatalf("expected sanitized human recovery without embedded notes, got %q", runErr)
	}

	uploads, uploadedParts, notesWrites = 0, 0, 0
	rt := http.DefaultTransport
	client := stubClient(t, rt)
	stdout, stderr, code := runWithHTTPTransport(t, client, rt,
		"--error-format", "json", "builds", "upload", "--app", "123456789", "--ipa", ipaPath,
		"--version", "1.0.0", "--build-number", "42", "--test-notes", testNotes, "--locale", "en-US", "--poll-interval", "1ms",
	)
	if code == 0 || stdout != "" || uploads != 1 || uploadedParts != 1 || notesWrites != 1 {
		t.Fatalf("expected one upload and one failed notes write, exit %d, stdout %q, stderr %q, requests (%d, %d, %d)", code, stdout, stderr, uploads, uploadedParts, notesWrites)
	}
	var diagnostic struct {
		Error struct {
			Type       string `json:"type"`
			HTTPStatus int    `json:"http_status"`
			ExitCode   int    `json:"exit_code"`
			Hint       string `json:"hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stderr), &diagnostic); err != nil {
		t.Fatalf("decode JSON stderr: %v, got %q", err, stderr)
	}
	if diagnostic.Error.Type != "request_failed" || diagnostic.Error.HTTPStatus != http.StatusUnprocessableEntity || diagnostic.Error.ExitCode != code {
		t.Fatalf("unexpected diagnostic: %+v", diagnostic)
	}
	for _, private := range []string{"Line one", "rejected by the server", "build-1", ipaPath} {
		if strings.Contains(stderr, private) {
			t.Fatalf("JSON error leaked unpublished input or response text: %q", stderr)
		}
	}

	acceptNotes = true
	stdout, stderr, code = runWithHTTPTransport(t, client, rt, "--error-format", "json",
		"builds", "test-notes", "create", "--build-id", "build-1", "--locale", "en-US", "--whats-new", "Replacement notes", "--output", "json",
	)
	if code != 0 || stderr != "" || uploads != 1 || uploadedParts != 1 || notesWrites != 2 || !strings.Contains(stdout, "notes-1") {
		t.Fatalf("expected notes-only retry, exit %d, stdout %q, stderr %q, requests (%d, %d, %d)", code, stdout, stderr, uploads, uploadedParts, notesWrites)
	}
	for _, want := range []string{"upload succeeded", "asc builds list --app APP_ID", "asc builds test-notes create --build-id BUILD_ID --locale LOCALE --whats-new NOTES"} {
		if !strings.Contains(diagnostic.Error.Hint, want) {
			t.Errorf("hint %q missing %q", diagnostic.Error.Hint, want)
		}
	}
}

func TestBuildsUploadPostCommitVerificationUsesFreshTimeoutWindow(t *testing.T) {
	testBuildsUploadFreshTimeoutWindow(t, []string{"--verify-timeout", "250ms"}, "Verifying initial App Store Connect processing for up to 250ms...", false)
}

func TestBuildsUploadWaitUsesFreshTimeoutWindow(t *testing.T) {
	testBuildsUploadFreshTimeoutWindow(t, []string{"--wait"}, "Waiting for build 42 (1.0.0) to appear in App Store Connect...", true)
}

func testBuildsUploadFreshTimeoutWindow(t *testing.T, flags []string, wantProgress string, wait bool) {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_TIMEOUT", "250ms")

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	buildUploadChecks := 0
	initialRequestDeadline := make(chan time.Time, 1)
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
			deadline, ok := req.Context().Deadline()
			if !ok {
				t.Error("expected initial request context deadline")
				return nil, errors.New("test transport assertion failed")
			}
			initialRequestDeadline <- deadline
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0,"requestHeaders":[{"name":"Content-Type","value":"application/octet-stream"}]}]}}}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			if delay := time.Until((<-initialRequestDeadline).Add(50 * time.Millisecond)); delay > 0 {
				time.Sleep(delay)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
		case wait && req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-1":
			buildUploadChecks++
			return jsonResponse(http.StatusOK, `{
				"data": {
					"type": "buildUploads",
					"id": "upload-1",
					"attributes": {
						"cfBundleShortVersionString": "1.0.0",
						"cfBundleVersion": "42",
						"platform": "IOS",
						"state": {"state": "UPLOADED"}
					},
					"relationships": {
						"build": {
							"data": {"type": "builds", "id": "build-1"}
						}
					}
				}
			}`)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, errors.New("unexpected test transport request")
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse(append([]string{
			"builds", "upload",
			"--app", "123456789",
			"--ipa", ipaPath,
			"--version", "1.0.0",
			"--build-number", "42",
			"--poll-interval", "1ms",
		}, flags...)); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
	})

	if runErr != nil {
		t.Fatalf("expected builds upload to succeed, got %v", runErr)
	}
	if !strings.Contains(stderr, wantProgress) {
		t.Fatalf("expected %q in progress output, got %q", wantProgress, stderr)
	}
	if !strings.Contains(stdout, `"uploadId":"upload-1"`) || !strings.Contains(stdout, `"buildId":"build-1"`) {
		t.Fatalf("expected JSON output with upload and build IDs, got %q", stdout)
	}
	if buildUploadChecks == 0 {
		t.Fatal("expected build upload verification check")
	}
}

func TestBuildsUploadWaitProcessingFailureIncludesProcessingDetails(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_MAX_RETRIES", "0")
	var diagnosedUploads []string
	restoreDiagnostics := shared.SetBuildUploadFailureDiagnosticsForTesting(func(_ context.Context, _ *asc.Client, appID string, upload *asc.BuildUploadResponse) (string, error) {
		diagnosedUploads = append(diagnosedUploads, appID+"/"+upload.Data.ID)
		return "ITMS-90000: processing details", nil
	})
	t.Cleanup(restoreDiagnostics)

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})

	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0,"requestHeaders":[{"name":"Content-Type","value":"application/octet-stream"}]}]}}}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     http.Header{},
			}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/preReleaseVersions":
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS","state":{"state":"COMPLETE"}},"relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"FAILED"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1/preReleaseVersion":
			return jsonResponse(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"pre-1","attributes":{"version":"1.0.0","platform":"IOS"}}}`)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/builds":
			return jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-1","attributes":{"version":"42"},"relationships":{"buildUpload":{"data":{"type":"buildUploads","id":"upload-1"}}}}],"links":{}}`)
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "upload",
			"--app", "123456789",
			"--ipa", ipaPath,
			"--version", "1.0.0",
			"--build-number", "42",
			"--wait",
			"--poll-interval", "1ms",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})

	if runErr == nil {
		t.Fatal("expected builds upload to fail, got nil")
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout on failure, got %q", stdout)
	}
	if want := "builds upload: build processing failed: FAILED; App Store Connect processing details: ITMS-90000: processing details"; runErr.Error() != want {
		t.Fatalf("error = %q, want %q", runErr.Error(), want)
	}
	if len(diagnosedUploads) != 1 || diagnosedUploads[0] != "123456789/upload-1" {
		t.Fatalf("diagnosed uploads = %v, want [123456789/upload-1]", diagnosedUploads)
	}
}

func TestBuildsUploadWaitOutlastsShortRequestTimeoutAndNamesResumeCommand(t *testing.T) {
	tests := []struct {
		name          string
		args          []string
		uploadLookup  func() (*http.Response, error)
		wantContains  string
		wantNotReady  bool
		wantNoStatus  bool
		minimumWaited time.Duration
	}{
		{
			name: "processing outlasts the wait",
			uploadLookup: func() (*http.Response, error) {
				return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS","state":{"state":"PROCESSING"}}}}`)
			},
			wantContains:  `upload upload-1 is committed, but build 42 (1.0.0) was not ready within 30m0s; keep waiting with: asc --strict-auth builds wait --app 123456789 --version 1.0.0 --build-number 42 --platform IOS --since 2026-12-16T10:00:00Z --fail-on-invalid --timeout 30m`,
			wantNotReady:  true,
			minimumWaited: 30 * time.Minute,
		},
		{
			name: "processing outlasts --timeout",
			args: []string{"--timeout", "45m"},
			uploadLookup: func() (*http.Response, error) {
				return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS","state":{"state":"PROCESSING"}}}}`)
			},
			wantContains:  `was not ready within 45m0s; keep waiting with: `,
			wantNotReady:  true,
			minimumWaited: 45 * time.Minute,
		},
		{
			name:         "no status is read before --timeout",
			args:         []string{"--timeout", "5s"},
			uploadLookup: func() (*http.Response, error) { return nil, context.DeadlineExceeded },
			wantContains: `was not ready within 5s; keep waiting with: `,
			wantNoStatus: true,
			wantNotReady: true,
		},
		{
			name: "setting the notes outlasts --timeout",
			args: []string{"--timeout", "5s", "--test-notes", "Try sync", "--locale", "en-US"},
			uploadLookup: func() (*http.Response, error) {
				return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`)
			},
			wantContains: `build "build-1" is available, but setting What to Test notes for locale "en-US" failed`,
		},
		{
			name: "every status request times out before the wait does",
			uploadLookup: func() (*http.Response, error) {
				return nil, context.DeadlineExceeded
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			t.Setenv("ASC_TIMEOUT", "90s")

			ipaPath := writeBuildUploadIPA(t, "com.example.demo")

			originalTransport := http.DefaultTransport
			t.Cleanup(func() {
				http.DefaultTransport = originalTransport
			})
			http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
					return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
					return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS","createdDate":"2026-12-16T10:00:00.123Z"}}}`)
				case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
					return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":4,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0}]}}}`)
				case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
				case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
					return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-1":
					return tt.uploadLookup()
				case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-1":
					return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"PROCESSING"}}}`)
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "Localizations"):
					<-req.Context().Done()
					return nil, req.Context().Err()
				case req.Method == http.MethodGet && req.URL.Path == "/v1/preReleaseVersions":
					return jsonResponse(http.StatusOK, `{"data":[]}`)
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					return nil, errors.New("unexpected test transport request")
				}
			})

			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			var runErr error
			var waited time.Duration
			captureOutput(t, func() {
				if err := root.Parse(append([]string{
					"--strict-auth",
					"builds", "upload",
					"--app", "123456789",
					"--ipa", ipaPath,
					"--version", "1.0.0",
					"--build-number", "42",
					"--wait",
				}, tt.args...)); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				synctest.Test(t, func(*testing.T) {
					started := time.Now()
					runErr = root.Run(context.Background())
					waited = time.Since(started)
				})
			})

			if waited < tt.minimumWaited {
				t.Fatalf("expected the build wait to last %s despite ASC_TIMEOUT=90s, gave up after %s", tt.minimumWaited, waited)
			}
			if !errors.Is(runErr, context.DeadlineExceeded) {
				t.Fatalf("expected deadline error, got %v", runErr)
			}
			if tt.wantContains != "" && !strings.Contains(runErr.Error(), tt.wantContains) {
				t.Fatalf("expected error to contain %q, got %q", tt.wantContains, runErr.Error())
			}
			if notReady := strings.Contains(runErr.Error(), "was not ready within"); notReady != tt.wantNotReady {
				t.Fatalf("not-ready diagnosis = %v, want %v: %q", notReady, tt.wantNotReady, runErr.Error())
			}
			// The hint for this error must name --timeout, not ASC_TIMEOUT.
			if byFlag := errors.Is(runErr, shared.ErrTimeoutFlagDeadline); byFlag != (len(tt.args) > 0) {
				t.Fatalf("deadline set by --timeout = %v, want %v: %v", byFlag, len(tt.args) > 0, runErr)
			}
			diagnostic, _ := shared.DiagnosticFromError(runErr)
			if notReady := diagnostic.Code == shared.DiagnosticStateNotReady; notReady != (tt.wantNotReady && !tt.wantNoStatus) {
				t.Fatalf("diagnostic = %q, want state_not_ready %v", diagnostic.Code, tt.wantNotReady && !tt.wantNoStatus)
			}
		})
	}
}

func TestBuildsUploadTransferOutlastsFiveMinutesWhilePartsProgress(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	ipaPath := writeBuildUploadIPA(t, "com.example.demo")

	originalTransport := http.DefaultTransport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
	})
	partsSent := 0
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789":
			return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"123456789","attributes":{"name":"Demo","bundleId":"com.example.demo"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.0.0","cfBundleVersion":"42","platform":"IOS"}}}`)
		case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"fileName":"app.ipa","fileSize":8,"uti":"com.apple.itunes.ipa","assetType":"ASSET","uploadOperations":[{"method":"PUT","url":"https://upload.example.com/part-1","length":4,"offset":0},{"method":"PUT","url":"https://upload.example.com/part-2","length":4,"offset":4}]}}}`)
		case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
			select {
			case <-time.After(3 * time.Minute):
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			partsSent++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, errors.New("unexpected test transport request")
		}
	})

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, _ := captureOutput(t, func() {
		if err := root.Parse([]string{
			"builds", "upload",
			"--app", "123456789",
			"--ipa", ipaPath,
			"--version", "1.0.0",
			"--build-number", "42",
			"--concurrency", "1",
			"--output", "json",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		synctest.Test(t, func(*testing.T) { runErr = root.Run(context.Background()) })
	})

	if runErr != nil {
		t.Fatalf("expected a 6m transfer of two 3m parts to succeed without ASC_UPLOAD_TIMEOUT, got %v", runErr)
	}
	if partsSent != 2 {
		t.Fatalf("expected both parts sent once, got %d", partsSent)
	}
	if !strings.Contains(stdout, `"uploadId":"upload-1"`) {
		t.Fatalf("expected upload receipt, got %q", stdout)
	}
}
