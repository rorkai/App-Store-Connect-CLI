package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/publish"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const publishJournalRelPath = ".asc/publish/journals/appstore_app-1_1.2.3_IOS.json"

type publishJournalReceipt struct {
	Uploaded  bool   `json:"uploaded"`
	Attached  bool   `json:"attached"`
	Submitted bool   `json:"submitted"`
	Journal   string `json:"journal"`
	Next      string `json:"next"`
	Steps     []struct {
		Step   string `json:"step"`
		Status string `json:"status"`
		Reason string `json:"reason"`
		Fix    string `json:"fix"`
	} `json:"steps"`
}

func (r publishJournalReceipt) statuses() string {
	parts := make([]string, 0, len(r.Steps))
	for _, step := range r.Steps {
		parts = append(parts, step.Step+"="+step.Status)
	}
	return strings.Join(parts, ",")
}

func parsePublishJournalReceipt(t *testing.T, stdout string) publishJournalReceipt {
	t.Helper()
	var receipt publishJournalReceipt
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
	}
	return receipt
}

// publishJournalServer serves one app, version-1 (1.2.3, IOS), and build-42.
// versionBuild is the build version-1 carries ("" for none); a failing build
// or upload read returns 403. legacySubmission, when set, is the version's legacy
// submission.
type publishJournalServer struct {
	t                *testing.T
	uploads          int
	versionBuild     string
	buildReadFails   bool
	uploadFails      bool
	uploadReadFails  bool
	uploadRejected   bool
	falseAppNotFound bool
	legacySubmission string
	appBundleID      string
	// rejectedState, when set, is the processing state of build-42; an upload
	// then creates build-43.
	rejectedState string
	// journaled, when set, answers reads of a journaled resource by path until
	// a new upload is created.
	journaled map[string]string
}

func (s *publishJournalServer) RoundTrip(req *http.Request) (*http.Response, error) {
	t := s.t
	if s.appBundleID != "" && req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1" {
		return jsonResponse(http.StatusOK, `{"data":{"type":"apps","id":"app-1","attributes":{"bundleId":"`+s.appBundleID+`","name":"Demo"}}}`)
	}
	if resp, err, ok := respondToPublishAppLookup(t, req); ok {
		return resp, err
	}
	if body := s.journaled[req.URL.Path]; body != "" && req.Method == http.MethodGet && s.uploads == 0 {
		if strings.HasPrefix(req.URL.Path, "/v1/builds/") && req.URL.Query().Get("include") != "app,preReleaseVersion" {
			// App Store Connect names the app and version only when asked.
			return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"`+filepath.Base(req.URL.Path)+`","attributes":{"version":"42","processingState":"VALID"}}}`)
		}
		return jsonResponse(http.StatusOK, body)
	}
	switch {
	case s.falseAppNotFound && req.Method == http.MethodGet && (req.URL.Path == "/v1/buildUploads/upload-1" || req.URL.Path == "/v1/builds/build-42"):
		return jsonResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'apps' with id 'app-1'"}]}`)
	case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploads":
		s.uploads++
		if s.uploadFails {
			return jsonResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`)
		}
		return jsonResponse(http.StatusCreated, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS"}}}`)
	case req.Method == http.MethodPost && req.URL.Path == "/v1/buildUploadFiles":
		return publishBuildUploadFileResponse(publishJournalIPASize)
	case req.Method == http.MethodPut && req.URL.Host == "upload.example.com":
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
	case req.Method == http.MethodPatch && req.URL.Path == "/v1/buildUploadFiles/file-1":
		return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploadFiles","id":"file-1","attributes":{"uploaded":true}}}`)
	case req.Method == http.MethodGet && req.URL.Path == "/v1/buildUploads/upload-1":
		if s.uploadReadFails {
			return jsonResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`)
		}
		if s.uploadRejected {
			return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS","state":{"state":"FAILED","errors":[{"code":"90189"}]}}}}`)
		}
		uploadedBuild := "build-42"
		if s.rejectedState != "" {
			uploadedBuild = "build-43"
		}
		return jsonResponse(http.StatusOK, `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS"},"relationships":{"build":{"data":{"type":"builds","id":"`+uploadedBuild+`"}}}}}`)
	case req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-42":
		state := "VALID"
		if s.rejectedState != "" {
			state = s.rejectedState
		}
		return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"`+state+`"}}}`)
	case s.rejectedState != "" && req.Method == http.MethodGet && req.URL.Path == "/v1/builds/build-43":
		return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-43","attributes":{"version":"42","processingState":"VALID"}}}`)
	case req.Method == http.MethodGet && req.URL.Path == "/v1/preReleaseVersions":
		return jsonResponse(http.StatusOK, `{"data":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.2.3","platform":"IOS"}}]}`)
	case req.Method == http.MethodGet && req.URL.Path == "/v1/builds":
		return jsonResponse(http.StatusOK, `{"data":[{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"VALID"}}],"links":{"next":""}}`)
	case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appStoreVersions":
		if isReleasedVersionStateQuery(req.URL.Query()) {
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		}
		return jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}]}`)
	case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionSubmission":
		if s.legacySubmission == "" {
			return jsonResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		}
		return jsonResponse(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"`+s.legacySubmission+`"}}`)
	case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/build":
		if s.buildReadFails {
			return jsonResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`)
		}
		if s.versionBuild == "" {
			return jsonResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
		}
		return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"`+s.versionBuild+`"}}`)
	case req.Method == http.MethodPatch && req.URL.Path == "/v1/appStoreVersions/version-1/relationships/build":
		var body struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Fatalf("decode build attachment: %v", err)
		}
		s.versionBuild = body.Data.ID
		return jsonResponse(http.StatusNoContent, "")
	case req.Method == http.MethodGet && req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations":
		return jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-en","attributes":{"locale":"en-US","description":"Description","keywords":"keyword","supportUrl":"https://example.com/support","whatsNew":"Bug fixes"}}]}`)
	case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/app-1/appInfos":
		return jsonResponse(http.StatusOK, submitPreflightAppInfosJSON("app-1", completeAgeRatingAttributes))
	case req.Method == http.MethodGet && (req.URL.Path == "/v1/apps/app-1/subscriptionGroups" || req.URL.Path == "/v1/apps/app-1/reviewSubmissions"):
		return jsonResponse(http.StatusOK, `{"data":[],"links":{"self":"`+req.URL.Path+`"}}`)
	case req.Method == http.MethodPost && req.URL.Path == "/v1/reviewSubmissions":
		return jsonResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`)
	default:
		t.Fatalf("unexpected request: %s %s?%s", req.Method, req.URL.Path, req.URL.RawQuery)
		return nil, nil
	}
}

var publishJournalIPASize int64

func setupPublishJournalTest(t *testing.T, server *publishJournalServer) (string, []string) {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	journalRoot := t.TempDir()
	t.Cleanup(publish.SetJournalRootForTest(journalRoot))

	ipaPath := filepath.Join(t.TempDir(), "app.ipa")
	publishJournalIPASize = writeBuildUploadReconciliationIPA(t, ipaPath)
	server.t = t
	installDefaultTransport(t, server)
	return filepath.Join(journalRoot, publishJournalRelPath), []string{
		"publish", "appstore",
		"--app", "app-1",
		"--ipa", ipaPath,
		"--version", "1.2.3",
		"--build-number", "42",
		"--output", "json",
		"--poll-interval", "1ms",
	}
}

func TestPublishAppStoreAutoResumesFromJournalAfterFailure(t *testing.T) {
	server := &publishJournalServer{buildReadFails: true}
	_, args := setupPublishJournalTest(t, server)
	args = append(append([]string{"--profile", "release"}, args...), "--timeout", "90m")
	ipaPath := filepath.Join(t.TempDir(), "Builds $USER", "app.ipa")
	if err := os.MkdirAll(filepath.Dir(ipaPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(args[7], ipaPath); err != nil {
		t.Fatal(err)
	}
	args[7] = ipaPath

	stdout, _, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err == nil {
		t.Fatal("expected the first run to fail at attach_build")
	}
	failed := parsePublishJournalReceipt(t, stdout)
	if got := failed.statuses(); got != "upload_build=done,ensure_version=done,attach_build=failed" {
		t.Fatalf("failure receipt steps = %s", got)
	}
	if !failed.Uploaded || failed.Attached {
		t.Fatalf("failure receipt uploaded=%t attached=%t, want the finished upload and no attached build", failed.Uploaded, failed.Attached)
	}
	wantFix := "asc --profile release publish appstore --app app-1 --ipa '" + ipaPath + "' --version 1.2.3 --build-number 42 --platform IOS --timeout 1h30m0s --poll-interval 1ms"
	if fix := failed.Steps[2].Fix; fix != wantFix {
		t.Fatalf("resume command = %q, want %q", fix, wantFix)
	}

	server.buildReadFails = false
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err != nil {
		t.Fatalf("resume run error: %v", err)
	}
	if server.uploads != 1 {
		t.Fatalf("expected the resumed run not to upload again, got %d uploads", server.uploads)
	}
	if !strings.Contains(stderr, "Resuming after step ensure_version, journal "+publishJournalRelPath) {
		t.Fatalf("expected a resume notice on stderr, got %q", stderr)
	}
	resumed := parsePublishJournalReceipt(t, stdout)
	if got := resumed.statuses(); got != "upload_build=skipped-verified,ensure_version=skipped-verified,attach_build=done" {
		t.Fatalf("resume receipt steps = %s", got)
	}
	if resumed.Uploaded || !resumed.Attached {
		t.Fatalf("expected the resumed run to attach the journaled build without uploading, got %s", stdout)
	}
}

func TestPublishAppStoreResumeCommandRepeatsTypedArtifactPath(t *testing.T) {
	server := &publishJournalServer{buildReadFails: true}
	_, args := setupPublishJournalTest(t, server)
	t.Setenv("ASC_TEST_IPA", args[5])
	args[5] = "@env:ASC_TEST_IPA"
	quoted, ok := shared.ShellQuote(args[5])
	if !ok {
		t.Fatalf("cannot quote %q", args[5])
	}

	stdout, stderr, _ := runWithDeps(t, stubClient(t, server), args...)
	steps := parsePublishJournalReceipt(t, stdout).Steps
	if len(steps) == 0 || !strings.Contains(steps[len(steps)-1].Fix, "--ipa "+quoted+" ") {
		t.Fatalf("receipt steps = %+v, want a resume command with --ipa %s (stderr %q)", steps, quoted, stderr)
	}
}

func TestPublishAppStoreResumesCommittedUploadWithoutUploadingAgain(t *testing.T) {
	server := &publishJournalServer{uploadReadFails: true}
	_, args := setupPublishJournalTest(t, server)

	stdout, _, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err == nil {
		t.Fatal("expected the first run to fail while waiting for the committed upload")
	}
	failed := parsePublishJournalReceipt(t, stdout)

	server.uploadReadFails = false
	stdout, _, err = runRootWithDeps(t, stubClient(t, server), args...)
	if err != nil {
		t.Fatalf("resume run error: %v", err)
	}
	if server.uploads != 1 {
		t.Fatalf("expected the resumed run to wait for the committed upload, got %d uploads", server.uploads)
	}
	if got := parsePublishJournalReceipt(t, stdout).statuses(); got != "upload_build=skipped-verified,ensure_version=done,attach_build=done" {
		t.Fatalf("resume receipt steps = %s", got)
	}
	if got := failed.statuses(); got != "upload_build=failed" || failed.Journal != publishJournalRelPath || !failed.Uploaded {
		t.Fatalf("expected the failed run to name its journal and the committed upload, got steps %s, journal %q, uploaded %t", got, failed.Journal, failed.Uploaded)
	}
}

// App Store Connect sometimes answers a build upload read with a 404 about the
// app, which does not mean that the journaled upload or build is gone.
func TestPublishAppStoreResumeDoesNotUploadAgainAfterUnrelatedNotFound(t *testing.T) {
	for name, journaled := range map[string]string{
		"committed upload": `"buildUploadId":"upload-1","completed":[]`,
		"finished upload":  `"buildId":"build-42","completed":["upload_build"]`,
	} {
		t.Run(name, func(t *testing.T) {
			server := &publishJournalServer{falseAppNotFound: true}
			journalPath, args := setupPublishJournalTest(t, server)
			t.Setenv("ASC_MAX_RETRIES", "0")
			if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
				t.Fatal(err)
			}
			journal := `{"schemaVersion":1,"appId":"app-1","version":"1.2.3","platform":"IOS","buildNumber":"42",` + journaled + `}`
			if err := os.WriteFile(journalPath, []byte(journal), 0o600); err != nil {
				t.Fatal(err)
			}

			_, _, err := runRootWithDeps(t, stubClient(t, server), args...)
			if server.uploads != 0 {
				t.Fatalf("the resumed run uploaded the build again: %v", err)
			}
			if err == nil || !strings.Contains(err.Error(), "could not verify") || !strings.Contains(err.Error(), "run the same command again") {
				t.Fatalf("error = %v, want it to say the read failed and to run the command again", err)
			}

			_, stderr, code := runWithDeps(t, stubClient(t, server), append([]string{"--error-format", "json"}, args...)...)
			var envelope struct {
				Error struct {
					Type       string `json:"type"`
					Message    string `json:"message"`
					HTTPStatus int    `json:"http_status"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode %q: %v", stderr, err)
			}
			if got := envelope.Error; code != rootcmd.ExitNotFound || got.HTTPStatus != http.StatusNotFound || got.Type != "request_failed" || !strings.Contains(got.Message, "check failed") {
				t.Fatalf("exit code = %d, error = %+v, want a failed check with exit code %d and HTTP 404", code, got, rootcmd.ExitNotFound)
			}

			server.falseAppNotFound = false
			if _, _, err := runRootWithDeps(t, stubClient(t, server), args...); err != nil || server.uploads != 0 {
				t.Fatalf("next run: err=%v, uploads=%d; want it to resume from the kept journal", err, server.uploads)
			}
		})
	}
}

func TestPublishAppStoreFirstStepFailureNamesNoUnwrittenJournal(t *testing.T) {
	server := &publishJournalServer{uploadFails: true}
	journalPath, args := setupPublishJournalTest(t, server)

	stdout, _, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err == nil {
		t.Fatal("expected the run to fail at upload_build")
	}
	receipt := parsePublishJournalReceipt(t, stdout)
	if got := receipt.statuses(); got != "upload_build=failed" {
		t.Fatalf("failure receipt steps = %s", got)
	}
	if _, statErr := os.Stat(journalPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected no journal file after a first-step failure, stat err = %v", statErr)
	}
	if receipt.Journal != "" {
		t.Fatalf("expected no journal in the receipt when none was written, got %q", receipt.Journal)
	}
}

func TestPublishAppStoreRejectedUploadIsNotReportedAsUploaded(t *testing.T) {
	server := &publishJournalServer{uploadRejected: true}
	_, args := setupPublishJournalTest(t, server)
	t.Cleanup(shared.SetBuildUploadFailureDiagnosticsForTesting(func(context.Context, *asc.Client, string, *asc.BuildUploadResponse) (string, error) {
		return "", nil
	}))

	stdout, _, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err == nil || !strings.Contains(err.Error(), "90189") {
		t.Fatalf("expected App Store Connect to reject the upload, got %v", err)
	}
	if receipt := parsePublishJournalReceipt(t, stdout); receipt.statuses() != "upload_build=failed" || receipt.Uploaded {
		t.Fatalf("expected a failed upload that is not reported as uploaded, got %s", stdout)
	}
}

func TestPublishAppStoreResumeRedoesStepThatNoLongerHolds(t *testing.T) {
	server := &publishJournalServer{}
	journalPath, args := setupPublishJournalTest(t, server)
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
		t.Fatal(err)
	}
	journal := `{"schemaVersion":1,"appId":"app-1","version":"1.2.3","platform":"IOS","buildNumber":"42","buildId":"build-42","versionId":"version-1","completed":["upload_build","ensure_version","attach_build"]}`
	if err := os.WriteFile(journalPath, []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, _, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	receipt := parsePublishJournalReceipt(t, stdout)
	if got := receipt.statuses(); got != "upload_build=skipped-verified,ensure_version=skipped-verified,attach_build=redone" {
		t.Fatalf("receipt steps = %s", got)
	}
	if reason := receipt.Steps[2].Reason; reason != "version version-1 no longer carried build build-42" {
		t.Fatalf("expected the redone step to say why, got %q", reason)
	}
	if server.uploads != 0 || server.versionBuild != "build-42" {
		t.Fatalf("expected the build to be attached again without uploading, uploads=%d versionBuild=%q", server.uploads, server.versionBuild)
	}
}

func TestPublishAppStoreSubmitStopsAfterSubmitAndNamesNextCommand(t *testing.T) {
	server := &publishJournalServer{versionBuild: "build-42", legacySubmission: "legacy-sub-1"}
	_, args := setupPublishJournalTest(t, server)

	args = append([]string{"--strict-auth"}, args...)
	stdout, stderr, err := runRootWithDeps(t, stubClient(t, server), append(args, "--submit", "--confirm")...)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	receipt := parsePublishJournalReceipt(t, stdout)
	want := `asc --strict-auth status --app "app-1" --platform IOS --until review-done`
	if receipt.Next != want || !strings.Contains(stderr, want) {
		t.Fatalf("expected next command %q in receipt and stderr, got next=%q stderr=%q", want, receipt.Next, stderr)
	}
	if !receipt.Submitted || !strings.HasSuffix(receipt.statuses(), "submit_review=skipped-verified") {
		t.Fatalf("expected a verified submission receipt, got %s", stdout)
	}
}

func TestPublishAppStoreResumeUploadsAgainWhenAppleRejectedTheBuild(t *testing.T) {
	for _, state := range []string{"FAILED", "INVALID"} {
		t.Run(state, func(t *testing.T) {
			server := &publishJournalServer{rejectedState: state}
			journalPath, args := setupPublishJournalTest(t, server)
			if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
				t.Fatal(err)
			}
			journal := `{"schemaVersion":1,"appId":"app-1","version":"1.2.3","platform":"IOS","buildNumber":"42","buildId":"build-42","completed":["upload_build"]}`
			if err := os.WriteFile(journalPath, []byte(journal), 0o600); err != nil {
				t.Fatal(err)
			}

			stdout, _, err := runRootWithDeps(t, stubClient(t, server), append(args, "--wait")...)
			if err != nil || server.uploads != 1 || server.versionBuild != "build-43" {
				t.Fatalf("err=%v, uploads=%d, version build=%q; want the replacement uploaded and attached", err, server.uploads, server.versionBuild)
			}
			step := parsePublishJournalReceipt(t, stdout).Steps[0]
			if step.Status != "redone" || step.Reason != "App Store Connect could not process journaled build build-42 (processingState "+state+")" {
				t.Fatalf("upload step = %+v, want it redone with the build's state", step)
			}
		})
	}
}

func TestPublishAppStoreResumeUsesRejectionSeenWhenCheckingTheBuild(t *testing.T) {
	server := &publishJournalServer{rejectedState: "FAILED", journaled: map[string]string{
		"/v1/buildUploads/upload-1": `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS"},"relationships":{"build":{"data":{"type":"builds","id":"build-42"}}}}}`,
		"/v1/builds/build-42":       `{"data":{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"FAILED"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"prv-1"}}}},"included":[{"type":"preReleaseVersions","id":"prv-1","attributes":{"version":"1.2.3","platform":"IOS"}}]}`,
	}}
	journalPath, args := setupPublishJournalTest(t, server)
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
		t.Fatal(err)
	}
	journal := `{"schemaVersion":1,"appId":"app-1","version":"1.2.3","platform":"IOS","buildNumber":"42","buildUploadId":"upload-1","completed":[]}`
	if err := os.WriteFile(journalPath, []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err != nil || server.uploads != 1 || server.versionBuild != "build-43" {
		t.Fatalf("err=%v, uploads=%d, version build=%q; want the rejected build replaced", err, server.uploads, server.versionBuild)
	}
}

func TestPublishAppStoreFailedSubmitReceiptKeepsAttachedBuild(t *testing.T) {
	server := &publishJournalServer{}
	_, args := setupPublishJournalTest(t, server)

	stdout, _, err := runRootWithDeps(t, stubClient(t, server), append(args, "--submit", "--confirm")...)
	if err == nil || !strings.Contains(err.Error(), "create review submission") {
		t.Fatalf("expected the review submission to fail, got %v", err)
	}
	receipt := parsePublishJournalReceipt(t, stdout)
	if got := receipt.statuses(); got != "upload_build=done,ensure_version=done,attach_build=done,submit_review=failed" {
		t.Fatalf("failure receipt steps = %s", got)
	}
	if !receipt.Uploaded || !receipt.Attached || receipt.Submitted {
		t.Fatalf("expected an uploaded and attached build that was not submitted, got %s", stdout)
	}
}

func TestPublishAppStoreResumeRejectsIPAOfAnotherApp(t *testing.T) {
	for name, journaled := range map[string]string{
		"committed upload": `"buildUploadId":"upload-1","completed":[]`,
		"finished upload":  `"buildId":"build-42","completed":["upload_build"]`,
	} {
		t.Run(name, func(t *testing.T) {
			server := &publishJournalServer{appBundleID: "com.example.other"}
			journalPath, args := setupPublishJournalTest(t, server)
			if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
				t.Fatal(err)
			}
			journal := `{"schemaVersion":1,"appId":"app-1","version":"1.2.3","platform":"IOS","buildNumber":"42",` + journaled + `}`
			if err := os.WriteFile(journalPath, []byte(journal), 0o600); err != nil {
				t.Fatal(err)
			}

			_, _, err := runRootWithDeps(t, stubClient(t, server), args...)
			if err == nil || !strings.Contains(err.Error(), `IPA bundle ID "com.example.demo" does not match selected app "Demo" bundle ID "com.example.other"`) {
				t.Fatalf("expected the IPA of another app to be refused, got %v", err)
			}
			if server.versionBuild != "" {
				t.Fatalf("the earlier build %s was attached for the IPA of another app", server.versionBuild)
			}
		})
	}
}

func TestPublishAppStoreUnusableJournalWarnsAndSucceeds(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(t *testing.T, journalRoot string)
		readWarning string
	}{
		{
			name: "read-only root",
			setup: func(t *testing.T, journalRoot string) {
				if os.Geteuid() == 0 {
					t.Skip("root ignores directory permissions")
				}
				if err := os.Chmod(journalRoot, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(journalRoot, 0o700) })
			},
		},
		{
			name: "symlinked .asc",
			setup: func(t *testing.T, journalRoot string) {
				if err := os.Symlink(t.TempDir(), filepath.Join(journalRoot, ".asc")); err != nil {
					t.Fatal(err)
				}
			},
			readWarning: "Warning: read journal " + publishJournalRelPath + ": ",
		},
		{
			name: ".asc is a file",
			setup: func(t *testing.T, journalRoot string) {
				if err := os.WriteFile(filepath.Join(journalRoot, ".asc"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
			readWarning: "Warning: read journal " + publishJournalRelPath + ": ",
		},
		{
			name: "unreadable journal directory",
			setup: func(t *testing.T, journalRoot string) {
				if os.Geteuid() == 0 {
					t.Skip("root ignores directory permissions")
				}
				dir := filepath.Join(journalRoot, filepath.Dir(publishJournalRelPath))
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			},
			readWarning: "Warning: read journal " + publishJournalRelPath + ": ",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := &publishJournalServer{}
			journalPath, args := setupPublishJournalTest(t, server)
			test.setup(t, strings.TrimSuffix(journalPath, publishJournalRelPath))

			stdout, stderr, err := runRootWithDeps(t, stubClient(t, server), args...)
			if err != nil {
				t.Fatalf("expected the publish to succeed without a journal, got %v", err)
			}
			receipt := parsePublishJournalReceipt(t, stdout)
			if got := receipt.statuses(); got != "upload_build=done,ensure_version=done,attach_build=done" {
				t.Fatalf("receipt steps = %s", got)
			}
			if receipt.Journal != "" {
				t.Fatalf("expected no journal in the receipt when none was written, got %q", receipt.Journal)
			}
			warning := "this run cannot be resumed from a journal"
			if strings.Count(stderr, warning) != 1 || !strings.Contains(stderr, publishJournalRelPath) {
				t.Fatalf("expected one warning naming %s, got %q", publishJournalRelPath, stderr)
			}
			if hasReadWarning := strings.Contains(stderr, "Warning: read journal "); hasReadWarning != (test.readWarning != "") || !strings.Contains(stderr, test.readWarning) {
				t.Fatalf("expected read warning %q on stderr, got %q", test.readWarning, stderr)
			}
		})
	}
}

func TestPublishAppStoreUnreadableJournalStopsBeforeUpload(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	server := &publishJournalServer{}
	journalPath, args := setupPublishJournalTest(t, server)
	if err := os.MkdirAll(filepath.Dir(journalPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath, []byte("{}"), 0o000); err != nil {
		t.Fatal(err)
	}

	_, _, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err == nil || !strings.Contains(err.Error(), "fix its permissions, or rerun with --restart") {
		t.Fatalf("expected an unreadable journal to stop the run with a --restart hint, got %v", err)
	}
	if server.uploads != 0 {
		t.Fatalf("uploads = %d, want 0 when an existing journal cannot be read", server.uploads)
	}
}

type failingWriter struct{ writes int }

func (w *failingWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, errors.New("broken pipe")
}

func TestPublishAppStoreOutputFailureAfterLastStepPrintsNoFailureReceipt(t *testing.T) {
	server := &publishJournalServer{}
	_, args := setupPublishJournalTest(t, server)
	d, _, _ := newTestDeps(t, stubClient(t, server))
	out := &failingWriter{}
	d.IO.Out = out
	root := rootcmd.RootCommandWithDeps("1.2.3", d)
	if err := root.Parse(args); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	if err := root.Run(context.Background()); err == nil {
		t.Fatal("expected the output write error")
	}
	if out.writes != 1 {
		t.Fatalf("expected only the success receipt to be written, got %d writes", out.writes)
	}
}

func TestPublishAppStoreDryRunMarksJournaledStepsWithoutSideEffects(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_APP_ID", "")
	ipaPath := filepath.Join(t.TempDir(), "app.ipa")
	writeBuildUploadReconciliationIPA(t, ipaPath)

	const journal = `{"schemaVersion":1,"appId":"123456789","version":"1.2.3","platform":"IOS","buildNumber":"42","buildId":"build-42","completed":["upload_build","wait_for_build_processing"]}`
	tests := []struct {
		name  string
		extra []string
		want  string
	}{
		{name: "resume", want: "upload_build=verify,wait_for_build_processing=verify,ensure_version=planned,attach_build=planned,submit_review=planned"},
		{name: "restart", extra: []string{"--restart"}, want: "upload_build=planned,wait_for_build_processing=planned,ensure_version=planned,attach_build=planned,submit_review=planned"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			journalRoot := t.TempDir()
			t.Cleanup(publish.SetJournalRootForTest(journalRoot))
			journalPath := filepath.Join(journalRoot, ".asc/publish/journals/appstore_123456789_1.2.3_IOS.json")
			if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(journalPath, []byte(journal), 0o600); err != nil {
				t.Fatal(err)
			}
			reg := asctest.NewRegistry(t)
			reg.Install()

			stdout, _, err := runRootWithDeps(t, stubClient(t, reg), append([]string{
				"publish", "appstore",
				"--app", "123456789",
				"--ipa", ipaPath,
				"--version", "1.2.3",
				"--build-number", "42",
				"--wait",
				"--submit",
				"--dry-run",
				"--output", "json",
			}, test.extra...)...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if data, readErr := os.ReadFile(journalPath); readErr != nil || string(data) != journal {
				t.Fatalf("dry-run must not rewrite the journal, got %q (%v)", data, readErr)
			}
			var payload struct {
				Plan []struct {
					Name   string `json:"name"`
					Status string `json:"status"`
				} `json:"plan"`
			}
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
			}
			steps := make([]string, 0, len(payload.Plan))
			for _, step := range payload.Plan {
				steps = append(steps, step.Name+"="+step.Status)
			}
			if got := strings.Join(steps, ","); got != test.want {
				t.Fatalf("plan = %s, want %s", got, test.want)
			}
		})
	}
}

func TestPublishAppStoreResumeNeverAttachesAnotherBuild(t *testing.T) {
	const scoped = `{"data":{"type":"builds","id":"build-42","attributes":{"version":"42","processingState":"VALID"},"relationships":{"app":{"data":{"type":"apps","id":"%APP%"}}}},"included":[{"type":"preReleaseVersions","id":"prv-0","attributes":{"version":"%VERSION%","platform":"%PLATFORM%"}}]}`
	build := func(app, version, platform string) map[string]string {
		return map[string]string{"/v1/builds/build-42": strings.NewReplacer("%APP%", app, "%VERSION%", version, "%PLATFORM%", platform).Replace(scoped)}
	}
	for _, test := range []struct {
		name, journal string
		journaled     map[string]string
		wantUploads   int
	}{
		{name: "committed upload of another build number", journal: `"buildUploadId":"upload-1","completed":[]`, journaled: map[string]string{
			"/v1/buildUploads/upload-1": `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"41","platform":"IOS"},"relationships":{"build":{"data":{"type":"builds","id":"build-41"}}}}}`,
			"/v1/builds/build-41":       `{"data":{"type":"builds","id":"build-41","attributes":{"version":"41","processingState":"VALID"}}}`,
		}, wantUploads: 1},
		{name: "committed upload of another app", journal: `"buildUploadId":"upload-1","completed":[]`, journaled: func() map[string]string {
			journaled := build("app-2", "1.2.3", "IOS")
			journaled["/v1/buildUploads/upload-1"] = `{"data":{"type":"buildUploads","id":"upload-1","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS"},"relationships":{"build":{"data":{"type":"builds","id":"build-42"}}}}}`
			return journaled
		}(), wantUploads: 1},
		{name: "finished build of another version", journal: `"buildId":"build-42","completed":["upload_build"]`, journaled: build("app-1", "1.0", "IOS"), wantUploads: 1},
		{name: "finished build of another platform", journal: `"buildId":"build-42","completed":["upload_build"]`, journaled: build("app-1", "1.2.3", "TV_OS"), wantUploads: 1},
		{name: "finished build of another app", journal: `"buildId":"build-42","completed":["upload_build"]`, journaled: build("app-2", "1.2.3", "IOS"), wantUploads: 1},
		{name: "finished build that still fits", journal: `"buildId":"build-42","completed":["upload_build"]`, journaled: build("app-1", "1.2.3", "IOS")},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := &publishJournalServer{journaled: test.journaled}
			journalPath, args := setupPublishJournalTest(t, server)
			if err := os.MkdirAll(filepath.Dir(journalPath), 0o755); err != nil {
				t.Fatal(err)
			}
			journal := `{"schemaVersion":1,"appId":"app-1","version":"1.2.3","platform":"IOS","buildNumber":"42",` + test.journal + `}`
			if err := os.WriteFile(journalPath, []byte(journal), 0o600); err != nil {
				t.Fatal(err)
			}

			stdout, _, err := runRootWithDeps(t, stubClient(t, server), args...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if server.uploads != test.wantUploads || server.versionBuild != "build-42" {
				t.Fatalf("uploads=%d, attached %q; want %d uploads and build-42 attached: %s", server.uploads, server.versionBuild, test.wantUploads, stdout)
			}
		})
	}
}
