package cmdtest

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Apple's 409 on PATCH /v1/reviewSubmissions/{id} with submitted=true for an
// app that has no approved version and a submission without one, captured
// live on 2026-11-22 (app ID replaced).
const reviewSubmissionNeedsVersionBody = `{"errors":[{"id":"55fd262d-edd0-42fe-8986-c7e82a3b1818","status":"409","code":"ENTITY_ERROR.RELATIONSHIP.REQUIRED","title":"Relationship is required","detail":"App app-1 must have an approved appStoreVersions for at least one of platforms [IOS], or an appStoreVersions must be included in this review submission.","source":{"pointer":"/data/relationships/appStoreVersionForReview"}}]}`

const submitVersionStateConflictBody = `{"errors":[{"status":"409","code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"The request cannot be fulfilled because of the state of another resource.","detail":"appStoreVersions with id 'version-1' is not in valid state."}]}`

func TestReviewSubmissionsSubmitNeedsVersionHintNamesTheVersionToAdd(t *testing.T) {
	tests := []struct {
		name     string
		versions string
		wantHint string
		wantJSON string
	}{
		{
			name:     "editable version exists",
			wantJSON: "asc versions list --app APP_ID --platform PLATFORM",
			versions: `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.0","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`,
			wantHint: "Hint: App app-1 has no approved IOS version yet, so App Store Connect reviews this submission only together with an App Store version. Add version 1.0 (PREPARE_FOR_SUBMISSION) with `asc review items add --submission sub-1 --item-type appStoreVersions --item-id version-1`, then submit again.\n",
		},
		{
			// Some versions report only the deprecated appStoreState.
			name:     "editable version with appStoreState only",
			wantJSON: "asc review items add --submission SUBMISSION_ID --item-type appStoreVersions --item-id VERSION_ID",
			versions: `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.0","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`,
			wantHint: "Hint: App app-1 has no approved IOS version yet, so App Store Connect reviews this submission only together with an App Store version. Add version 1.0 (PREPARE_FOR_SUBMISSION) with `asc review items add --submission sub-1 --item-type appStoreVersions --item-id version-1`, then submit again.\n",
		},
		{
			name:     "no editable version",
			wantJSON: "asc versions create --app APP_ID --version VERSION --platform PLATFORM",
			versions: `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.0","appVersionState":"WAITING_FOR_REVIEW"}}]}`,
			wantHint: "Hint: App app-1 has no approved IOS version yet, so App Store Connect reviews this submission only together with an App Store version. Create one with `asc versions create --app app-1 --version VERSION --platform IOS`, add it with `asc review items add --submission sub-1 --item-type appStoreVersions --item-id VERSION_ID`, then submit again.\n",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			for range 2 {
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/sub-1"), asctest.JSON(http.StatusConflict, reviewSubmissionNeedsVersionBody))
				reg.Register(asctest.GET("/v1/reviewSubmissions/sub-1", "include=app"),
					asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
				reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", "filter[platform]=IOS", "limit=200"), asctest.JSON(http.StatusOK, test.versions))
			}

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "review", "submissions-submit", "--id", "sub-1", "--confirm")

			if code != cmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitConflict, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.Contains(stderr, "must have an approved appStoreVersions") {
				t.Fatalf("stderr %q dropped Apple's detail", stderr)
			}
			if !strings.HasSuffix(stderr, test.wantHint) || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("stderr = %q, want it to end with the one hint %q", stderr, test.wantHint)
			}
			out, machineErr, machineCode := runWithDeps(t, stubClient(t, reg), "--error-format", "json", "review", "submissions-submit", "--id", "sub-1", "--confirm")
			assertReviewRequestJSONHint(t, out, machineErr, machineCode, test.wantJSON)
		})
	}
}

// A rerun of submissions-submit after the first submit took effect gets a
// 409. When the read-back shows the submission already went to App Review the
// command reports it and exits 0; any other state keeps failing.
func TestReviewSubmissionsSubmitRerunReportsAlreadySubmitted(t *testing.T) {
	const conflictBody = `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource.","detail":"Apple conflict detail."}]}`
	const submission = `{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{"platform":"IOS","state":"%s"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`

	tests := []struct {
		state    string
		wantCode int
	}{
		{state: "WAITING_FOR_REVIEW", wantCode: cmd.ExitSuccess},
		{state: "IN_REVIEW", wantCode: cmd.ExitSuccess},
		{state: "UNRESOLVED_ISSUES", wantCode: cmd.ExitConflict},
	}
	for _, test := range tests {
		t.Run(test.state, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.PATCH("/v1/reviewSubmissions/sub-1").JSONBody(`{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{"submitted":true}}}`),
				asctest.JSON(http.StatusConflict, conflictBody))
			reg.Register(asctest.GET("/v1/reviewSubmissions/sub-1", "include=app"),
				asctest.JSON(http.StatusOK, fmt.Sprintf(submission, test.state)))

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), "review", "submissions-submit", "--id", "sub-1", "--confirm", "--output", "json")

			if code != test.wantCode {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, test.wantCode, stderr)
			}
			if test.wantCode != cmd.ExitSuccess {
				if stdout != "" || !strings.Contains(stderr, "Apple conflict detail.") {
					t.Fatalf("stdout = %q, stderr = %q, want the conflict on stderr only", stdout, stderr)
				}
				return
			}
			if want := "review submissions-submit: submission sub-1 is already " + test.state + "; nothing to submit\n"; stderr != want {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
			if !strings.Contains(stdout, `"id":"sub-1"`) || !strings.Contains(stdout, `"state":"`+test.state+`"`) {
				t.Fatalf("stdout = %q, want the submission read back", stdout)
			}
		})
	}
}

// Right after a version is added to a submission, App Store Connect can still
// report it in its old state and refuse the submit. Without the hint the
// refusal reads like a metadata problem.
func TestReviewSubmissionsSubmitSaysToWaitForTheVersion(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	const draft = `{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{"platform":"IOS","state":"READY_FOR_REVIEW"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}},"included":[{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"PREPARE_FOR_SUBMISSION"}}]}`
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/sub-1"), asctest.JSON(http.StatusConflict, submitVersionStateConflictBody))
	reg.Register(asctest.GET("/v1/reviewSubmissions/sub-1", "include=app"), asctest.JSON(http.StatusOK, draft))
	reg.Register(asctest.GET("/v1/reviewSubmissions/sub-1", "include=appStoreVersionForReview"), asctest.JSON(http.StatusOK, draft))

	_, stderr, code := runWithDeps(t, stubClient(t, reg), "review", "submissions-submit", "--id", "sub-1", "--confirm")
	if code != cmd.ExitConflict || !strings.Contains(stderr, "Hint: Version 1.2.3 (version-1) is on submission sub-1, but App Store Connect still reports it as PREPARE_FOR_SUBMISSION.") {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
}
