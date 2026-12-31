package cmdtest

import (
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	addGroupsInternalGroupsBody = `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"QA","isInternalGroup":true}}]}`
	addGroupsExternalGroupsBody = `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"QA","isInternalGroup":false,"publicLinkEnabled":true}}]}`
	addGroupsReadyBuildBody     = `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false,"buildAudienceType":"APP_STORE_ELIGIBLE","usesNonExemptEncryption":false}}}`
	addGroupsReadyDetailBody    = `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"READY_FOR_BETA_TESTING"}}}`
)

type addGroupsDiagnosticsFixture struct {
	reg        *asctest.Registry
	groupInput string
}

func newAddGroupsDiagnosticsFixture(t *testing.T) *addGroupsDiagnosticsFixture {
	t.Helper()
	reg := asctest.NewRegistry(t)
	reg.Install()
	return &addGroupsDiagnosticsFixture{reg: reg}
}

func (f *addGroupsDiagnosticsFixture) groups(body string) *addGroupsDiagnosticsFixture {
	registerAddGroupsLookups(f.reg, body)
	return f
}

func (f *addGroupsDiagnosticsFixture) build(status int, body string) *addGroupsDiagnosticsFixture {
	f.reg.Register(asctest.GET("/v1/builds/build-1"), asctest.JSON(status, body))
	return f
}

func (f *addGroupsDiagnosticsFixture) detail(status int, body string) *addGroupsDiagnosticsFixture {
	f.reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"), asctest.JSON(status, body))
	return f
}

func (f *addGroupsDiagnosticsFixture) post(status int, body string) *addGroupsDiagnosticsFixture {
	f.reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"group-1"}]}`), asctest.JSON(status, body))
	return f
}

func (f *addGroupsDiagnosticsFixture) requests() []string {
	var requests []string
	for _, req := range f.reg.Requests() {
		requests = append(requests, req.Method+" "+req.URL.Path)
	}
	return requests
}

func (f *addGroupsDiagnosticsFixture) count(request string) int {
	n := 0
	for _, got := range f.requests() {
		if got == request {
			n++
		}
	}
	return n
}

func (f *addGroupsDiagnosticsFixture) postCount() int {
	return f.count("POST /v1/builds/build-1/relationships/betaGroups")
}

func (f *addGroupsDiagnosticsFixture) buildReads() int {
	return f.count("GET /v1/builds/build-1")
}

func (f *addGroupsDiagnosticsFixture) detailReads() int {
	return f.count("GET /v1/builds/build-1/buildBetaDetail")
}

func runAddGroupsDiagnostics(t *testing.T, fixture *addGroupsDiagnosticsFixture) (string, string, error) {
	return runAddGroupsDiagnosticsArgs(t, fixture)
}

func runAddGroupsDiagnosticsArgs(t *testing.T, fixture *addGroupsDiagnosticsFixture, extraArgs ...string) (string, string, error) {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	groupInput := fixture.groupInput
	if groupInput == "" {
		groupInput = "group-1"
	}
	args := []string{
		"builds", "add-groups",
		"--build-id", "build-1",
		"--group", groupInput,
	}
	args = append(args, "--output", "json")
	args = append(args, extraArgs...)
	return runCommand(t, args)
}

func TestBuildsAddGroupsExactIDDoesNotFetchUnneededGroupPage(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(`{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"QA","isInternalGroup":true}}],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps/app-1/betaGroups?cursor=UNNEEDED"}}`).
		build(http.StatusOK, addGroupsReadyBuildBody).
		post(http.StatusNoContent, "")
	registerGroupTester(fixture.reg, "group-1")
	stdout, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr != nil {
		t.Fatalf("exact group ID failed: %v (stderr=%q)", runErr, stderr)
	}
	wantRequests := []string{
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"POST /v1/builds/build-1/relationships/betaGroups",
		"GET /v1/betaGroups/group-1/relationships/betaTesters",
	}
	if !reflect.DeepEqual(fixture.requests(), wantRequests) || !strings.Contains(stdout, `"groupIds":["group-1"]`) {
		t.Fatalf("requests = %v, stdout = %q", fixture.requests(), stdout)
	}
}

func TestBuildsAddGroupsDryRunDoesNotPostAndReportsAdvisoryState(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsExternalGroupsBody).
		build(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"PROCESSING","expired":false}}}`).
		detail(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"MISSING_EXPORT_COMPLIANCE"}}}`)
	stdout, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, "--dry-run")
	if runErr != nil {
		t.Fatalf("unexpected error: %v (stderr=%q)", runErr, stderr)
	}
	wantRequests := []string{
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/buildBetaDetail",
	}
	if !reflect.DeepEqual(fixture.requests(), wantRequests) {
		t.Fatalf("requests = %v, want %v", fixture.requests(), wantRequests)
	}
	if fixture.postCount() != 0 {
		t.Fatalf("postCount = %d, want zero", fixture.postCount())
	}
	for _, want := range []string{`"groupIds":["group-1"]`, `"action":"would-add"`, `"dryRun":true`} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	}
	for _, want := range []string{
		"Dry run: no beta groups were added to build build-1",
		"Current build state: processingState=PROCESSING",
		"externalBuildState=MISSING_EXPORT_COMPLIANCE",
		"readiness is advisory",
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "Successfully added") {
		t.Fatalf("dry-run stderr claims mutation: %q", stderr)
	}
}

func TestBuildsAddGroupsDryRunRejectedBuildNeedsNewBuild(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsExternalGroupsBody).
		build(http.StatusOK, addGroupsReadyBuildBody).
		detail(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"BETA_REJECTED"}}}`)
	_, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, "--dry-run")
	if runErr != nil {
		t.Fatalf("unexpected error: %v (stderr=%q)", runErr, stderr)
	}
	if strings.Contains(stderr, `submit --build-id "build-1"`) || !strings.Contains(stderr, `submit --build-id "NEW_BUILD_ID" --confirm`) {
		t.Fatalf("stderr = %q, want guidance to submit a new build, not the rejected one", stderr)
	}
}

func TestBuildsAddGroupsDryRunSkipsInternalAndPlansExternal(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(`{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Internal","isInternalGroup":true}},{"type":"betaGroups","id":"group-external","attributes":{"name":"External","isInternalGroup":false,"publicLinkEnabled":true}}]}`).
		build(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false}}}`).
		detail(http.StatusOK, addGroupsReadyDetailBody)
	fixture.groupInput = "group-internal,group-external"
	stdout, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, "--skip-internal", "--dry-run")
	if runErr != nil {
		t.Fatalf("unexpected error: %v (stderr=%q)", runErr, stderr)
	}
	wantRequests := []string{
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/buildBetaDetail",
	}
	if !reflect.DeepEqual(fixture.requests(), wantRequests) {
		t.Fatalf("requests = %v, want %v", fixture.requests(), wantRequests)
	}
	for _, want := range []string{`"groupIds":["group-external"]`, `"action":"would-add"`, `"dryRun":true`} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	}
	if !strings.Contains(stderr, `Skipped internal group "Internal"`) || !strings.Contains(stderr, "Dry run: no beta groups were added") {
		t.Fatalf("stderr = %q, want skip and no-mutation messages", stderr)
	}
}

func TestBuildsAddGroupsDryRunAllInternalIsNoOp(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(`{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"Internal","isInternalGroup":true}}]}`)
	stdout, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, "--skip-internal", "--dry-run")
	if runErr != nil {
		t.Fatalf("unexpected error: %v (stderr=%q)", runErr, stderr)
	}
	wantRequests := []string{
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
	}
	if !reflect.DeepEqual(fixture.requests(), wantRequests) {
		t.Fatalf("requests = %v, want %v", fixture.requests(), wantRequests)
	}
	for _, want := range []string{`"groupIds":[]`, `"action":"no-op"`, `"dryRun":true`} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %q, want %q", stdout, want)
		}
	}
	if !strings.Contains(stderr, "No groups to add for build build-1 after applying filters") || strings.Contains(stderr, "GET /v1/builds/build-1") {
		t.Fatalf("stderr = %q, want no-op message", stderr)
	}
}

func TestBuildsAddGroupsSkippedInternalDiagnosticsSanitizeProviderID(t *testing.T) {
	const groupID = "group-control-\x1b[31mID\nNEXT"

	for _, testCase := range []struct {
		name   string
		dryRun bool
	}{
		{name: "normal", dryRun: false},
		{name: "dry-run", dryRun: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newAddGroupsDiagnosticsFixture(t).
				groups(`{"data":[{"type":"betaGroups","id":"group-control-\u001b[31mID\nNEXT","attributes":{"name":"QA-\u001b[31mNAME\nINJECT","isInternalGroup":true}}]}`)
			fixture.groupInput = groupID
			args := []string{"--skip-internal"}
			if testCase.dryRun {
				args = append(args, "--dry-run")
			}

			stdout, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, args...)
			if runErr != nil {
				t.Fatalf("unexpected error: %v (stdout=%q stderr=%q)", runErr, stdout, stderr)
			}

			wantSkippedLine := `Skipped internal group "QA-\x1b[31mNAME\nINJECT" (group-control-[31mID NEXT) because --skip-internal was set` + "\n"
			if !strings.Contains(stderr, wantSkippedLine) {
				t.Fatalf("stderr = %q, want sanitized skipped-group diagnostic %q", stderr, wantSkippedLine)
			}
			if strings.Contains(stderr, "\x1b") {
				t.Fatalf("stderr contains raw ESC: %q", stderr)
			}
			if strings.Contains(stderr, groupID) {
				t.Fatalf("stderr contains unsanitized provider ID: %q", stderr)
			}

			if testCase.dryRun {
				if fixture.postCount() != 0 {
					t.Fatalf("postCount = %d, want zero for dry-run", fixture.postCount())
				}
				if !strings.Contains(stdout, `"action":"no-op"`) || !strings.Contains(stdout, `"dryRun":true`) {
					t.Fatalf("stdout = %q, want dry-run no-op receipt", stdout)
				}
			}
		})
	}
}

func TestBuildsAddGroupsDryRunRejectsSubmitBeforeNetwork(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t)
	_, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, "--submit", "--confirm", "--dry-run")
	if runErr == nil {
		t.Fatal("expected --submit/--dry-run conflict")
	}
	if rootcmd.ExitCodeFromError(runErr) != 2 {
		t.Fatalf("exit code = %d, want usage exit 2", rootcmd.ExitCodeFromError(runErr))
	}
	if len(fixture.requests()) != 0 {
		t.Fatalf("requests = %v, want no network requests", fixture.requests())
	}
	if !strings.Contains(stderr, "--submit cannot be used with --dry-run") {
		t.Fatalf("stderr = %q, want conflict message", stderr)
	}
}

func TestBuildsAddGroupsDryRunKeepsPreviewSuccessfulWhenStateReadFails(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsInternalGroupsBody).
		build(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","detail":"Unavailable."}]}`)
	stdout, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, "--dry-run")
	if runErr != nil {
		t.Fatalf("unexpected error: %v (stderr=%q)", runErr, stderr)
	}
	if fixture.postCount() != 0 || fixture.buildReads() != 1 || fixture.detailReads() != 0 {
		t.Fatalf("requests = %v, want no POST and one best-effort build read", fixture.requests())
	}
	if !strings.Contains(stdout, `"dryRun":true`) || !strings.Contains(stderr, "readiness is unknown") {
		t.Fatalf("stdout=%q stderr=%q, want dry-run receipt and unknown readiness", stdout, stderr)
	}
}

func TestBuildsAddGroupsSuccessPreflightsStateBeforePost(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsExternalGroupsBody).
		build(http.StatusOK, addGroupsReadyBuildBody).
		detail(http.StatusOK, addGroupsReadyDetailBody).
		post(http.StatusNoContent, "")
	stdout, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr != nil {
		t.Fatalf("unexpected error: %v (stderr=%q)", runErr, stderr)
	}
	if fixture.postCount() != 1 || fixture.buildReads() != 1 || fixture.detailReads() != 1 {
		t.Fatalf("requests = %v, want one preflight build/detail read and one POST", fixture.requests())
	}
	if !strings.Contains(stdout, `"groupIds":["group-1"]`) {
		t.Fatalf("stdout = %q, want assignment receipt", stdout)
	}
}

func TestBuildsAddGroupsSubmitAddsGroupsDuringBetaReview(t *testing.T) {
	for _, state := range []string{"WAITING_FOR_BETA_REVIEW", "IN_BETA_REVIEW"} {
		t.Run(state, func(t *testing.T) {
			fixture := newAddGroupsDiagnosticsFixture(t).
				groups(addGroupsExternalGroupsBody).
				build(http.StatusOK, addGroupsReadyBuildBody).
				detail(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"`+state+`"}}}`).
				post(http.StatusNoContent, "")
			fixture.reg.Register(asctest.GET("/v1/builds/build-1/betaAppReviewSubmission"),
				asctest.JSON(http.StatusOK, `{"data":{"type":"betaAppReviewSubmissions","id":"submission-1","attributes":{"betaReviewState":"`+strings.Replace(state, "_BETA", "", 1)+`"}}}`))

			stdout, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, "--submit", "--confirm")
			if runErr != nil {
				t.Fatalf("unexpected error: %v (stderr=%q)", runErr, stderr)
			}
			wantRequests := []string{
				"GET /v1/builds/build-1/app",
				"GET /v1/apps/app-1/betaGroups",
				"GET /v1/builds/build-1",
				"GET /v1/builds/build-1/buildBetaDetail",
				"POST /v1/builds/build-1/relationships/betaGroups",
				"GET /v1/builds/build-1/betaAppReviewSubmission",
			}
			if !reflect.DeepEqual(fixture.requests(), wantRequests) {
				t.Fatalf("requests = %v, want %v", fixture.requests(), wantRequests)
			}
			if !strings.Contains(stdout, `"groupIds":["group-1"]`) || !strings.Contains(stderr, "already has beta app review submission submission-1") {
				t.Fatalf("stdout=%q stderr=%q, want assignment receipt and the existing submission", stdout, stderr)
			}
		})
	}
}

// App Store Connect refuses a beta app review submission while another build of
// the same version is in review ("Another build in the same train is already
// in beta review.", ENTITY_UNPROCESSABLE.ANOTHER_BUILD_IN_REVIEW). --submit
// stops before adding any group, and --dry-run reports it.
func TestBuildsAddGroupsReportsOtherBuildOfVersionInBetaReview(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		wantErr bool
		want    []string
	}{
		{
			name:    "submit",
			args:    []string{"--submit", "--confirm"},
			wantErr: true,
			want: []string{
				"Error: builds add-groups: build build-1 cannot be submitted for beta app review: build build-0 (build number 41) of the same version is already waiting for or in beta app review",
				`Check it with: asc testflight review submissions list --build-id "build-0"; or add the groups now with asc builds add-groups --build-id "build-1" --group "group-1", and submit once that review finishes: asc testflight review submit --build-id "build-1" --confirm`,
				`Only if nobody needs the other build any more, you can expire it: asc builds expire --build-id "build-0" --confirm. This is permanent, and testers of that build lose it. Apple does not document that this unblocks the submission.`,
			},
		},
		{
			name: "dry run",
			args: []string{"--dry-run"},
			want: []string{"A beta app review submission (--submit) would be refused: build build-0 (build number 41) of the same version", `asc builds expire --build-id "build-0" --confirm`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAddGroupsDiagnosticsFixture(t).
				groups(addGroupsExternalGroupsBody).
				build(http.StatusOK, addGroupsReadyBuildBody).
				detail(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"READY_FOR_BETA_SUBMISSION"}}}`)
			registerAddGroupsVersionReviewReads(fixture.reg, `{"data":[{"type":"builds","id":"build-0","attributes":{"version":"41"}}],"links":{}}`)

			_, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, tc.args...)
			if (runErr != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error %t (stderr=%q)", runErr, tc.wantErr, stderr)
			}
			for _, request := range fixture.requests() {
				if strings.HasPrefix(request, "POST ") {
					t.Fatalf("requests = %v, want no POST", fixture.requests())
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			}
		})
	}
}

func TestBuildsAddGroupsSubmitKeepsReviewRefusalHint(t *testing.T) {
	fixture := (&addGroupsDiagnosticsFixture{reg: asctest.NewRegistry(t)}).
		groups(addGroupsExternalGroupsBody).
		build(http.StatusOK, addGroupsReadyBuildBody).
		detail(http.StatusOK, addGroupsReadyDetailBody).
		post(http.StatusNoContent, "")
	fixture.reg.Register(asctest.GET("/v1/builds/build-1/betaAppReviewSubmission"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no such resource."}]}`))
	fixture.reg.Register(asctest.POST("/v1/betaAppReviewSubmissions"), asctest.JSON(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE.SUBMISSION_LIMIT_REACHED","title":"The request entity is not processable.","detail":"The beta submission limit is reached."}]}`))

	_, stderr, code := runWithDeps(t, stubClient(t, fixture.reg), "--error-format", "json",
		"builds", "add-groups", "--build-id", "build-1", "--group", "group-1", "--submit", "--confirm")
	checkStateRecoveryHint(t, stderr, code, http.StatusUnprocessableEntity,
		[]string{"Beta groups were assigned. Apple accepts at most six builds"}, []string{"build-1", "group-1"})
}

func TestBuildsAddGroupsDiagnoses422AfterAssignment(t *testing.T) {
	newFixture := func(t *testing.T) *addGroupsDiagnosticsFixture {
		t.Helper()
		return (&addGroupsDiagnosticsFixture{reg: asctest.NewRegistry(t)}).
			groups(addGroupsExternalGroupsBody).
			build(http.StatusOK, addGroupsReadyBuildBody).
			detail(http.StatusOK, addGroupsReadyDetailBody).
			post(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"STATE_ERROR.ENTITY_STATE_INVALID","detail":"The build is not ready.","meta":{"associatedErrors":{"betaGroups":[{"code":"BETA_GROUP_INVALID","detail":"The selected beta group is not eligible."}]}}}]}`).
			build(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"FAILED","expired":false}}}`).
			detail(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"MISSING_EXPORT_COMPLIANCE"}}}`)
	}
	fixture := newFixture(t)
	fixture.reg.Install()
	_, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr == nil {
		t.Fatal("expected HTTP 422 failure")
	}
	wantRequests := []string{
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/buildBetaDetail",
		"POST /v1/builds/build-1/relationships/betaGroups",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/buildBetaDetail",
	}
	if !reflect.DeepEqual(fixture.requests(), wantRequests) {
		t.Fatalf("requests = %v, want %v", fixture.requests(), wantRequests)
	}
	if rootcmd.ExitCodeFromError(runErr) != rootcmd.HTTPStatusToExitCode(http.StatusUnprocessableEntity) {
		t.Fatalf("exit code = %d, want HTTP 422 mapping", rootcmd.ExitCodeFromError(runErr))
	}
	var apiErr *asc.APIError
	if !errors.As(runErr, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("error chain lost original API error: %v", runErr)
	}
	for _, want := range []string{
		"The build is not ready.",
		"The selected beta group is not eligible.",
		"Current build state: processingState=FAILED",
		"externalBuildState=MISSING_EXPORT_COMPLIANCE",
		`--ipa "PATH_TO_IPA"`,
		`--pkg "PATH_TO_PKG"`,
		"If the app does not use non-exempt encryption",
		`--uses-non-exempt-encryption=false`,
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "--file") {
		t.Fatalf("stderr contains unsupported --file guidance: %q", stderr)
	}
	if codeAt, associatedAt := strings.Index(stderr, "(STATE_ERROR.ENTITY_STATE_INVALID)"), strings.Index(stderr, "Associated errors"); codeAt < 0 || associatedAt < 0 || codeAt > associatedAt {
		t.Fatalf("top-level code must precede associated errors: %q", stderr)
	}
	t.Run("json", func(t *testing.T) {
		fixture := newFixture(t)
		stdout, stderr, code := runWithDeps(t, stubClient(t, fixture.reg), "--error-format", "json",
			"builds", "add-groups", "--build-id", "build-1", "--group", "group-1", "--output", "json")
		if code != rootcmd.ExitHTTPUnprocessable || stdout != "" || !reflect.DeepEqual(fixture.requests(), wantRequests) {
			t.Fatalf("exit %d, stdout %q, stderr %q, requests %v", code, stdout, stderr, fixture.requests())
		}
		checkStateRecoveryHint(t, stderr, rootcmd.ExitHTTPUnprocessable, http.StatusUnprocessableEntity,
			[]string{"asc builds info --build-id BUILD_ID", "processing", "export compliance"},
			[]string{"build-1", "group-1", "The selected beta group is not eligible"})
	})
}

func TestBuildsAddGroupsMissingBetaAppDescriptionNamesLocalizationCommands(t *testing.T) {
	newFixture := func(t *testing.T) *addGroupsDiagnosticsFixture {
		t.Helper()
		return (&addGroupsDiagnosticsFixture{reg: asctest.NewRegistry(t)}).
			groups(addGroupsExternalGroupsBody).
			build(http.StatusOK, addGroupsReadyBuildBody).
			detail(http.StatusOK, addGroupsReadyDetailBody).
			post(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE.MISSING_BETA_APP_DESCRIPTION","title":"The request entity is not processable.","detail":"A beta app description is required."}]}`)
	}
	fixture := newFixture(t)
	_, stderr, code := runWithDeps(t, stubClient(t, fixture.reg),
		"builds", "add-groups", "--build-id", "build-1", "--group", "group-1", "--output", "json")
	if code != rootcmd.ExitHTTPUnprocessable {
		t.Fatalf("exit code = %d, want HTTP 422 mapping; stderr %q", code, stderr)
	}
	for _, want := range []string{
		`asc testflight app-localizations list --app "app-1"`,
		`asc testflight app-localizations update --id "LOCALIZATION_ID" --description "DESCRIPTION"`,
		`asc testflight app-localizations create --app "app-1" --locale "en-US" --description "DESCRIPTION"`,
	} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
	t.Run("json", func(t *testing.T) {
		fixture := newFixture(t)
		_, stderr, code := runWithDeps(t, stubClient(t, fixture.reg), "--error-format", "json",
			"builds", "add-groups", "--build-id", "build-1", "--group", "group-1", "--output", "json")
		checkStateRecoveryHint(t, stderr, code, http.StatusUnprocessableEntity,
			[]string{"beta app description", "asc testflight app-localizations update --id LOCALIZATION_ID --description DESCRIPTION"},
			[]string{"build-1", "app-1"})
		if code != rootcmd.ExitHTTPUnprocessable {
			t.Fatalf("exit %d, stderr %q", code, stderr)
		}
	})
}

func TestBuildsAddGroupsSendsAllBuildsInternalGroupSeparately(t *testing.T) {
	const (
		allBuildsGroupsBody = `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"QA","isInternalGroup":true,"hasAccessToAllBuilds":true}},{"type":"betaGroups","id":"group-2","attributes":{"name":"Beta","isInternalGroup":false,"publicLinkEnabled":true}}]}`
		// Apple's live response when the request includes an internal group that
		// has access to all builds.
		rejectedBody = `{"errors":[{"status":"422","code":"ENTITY_UNPROCESSABLE","title":"Builds cannot be assigned to this internal group.","detail":"Cannot add internal group to a build."}]}`
		stateBody    = `{"errors":[{"status":"422","code":"STATE_ERROR.ENTITY_STATE_INVALID","detail":"The build is not ready."}]}`
		externalPost = `{"data":[{"type":"betaGroups","id":"group-2"}]}`
		internalPost = `{"data":[{"type":"betaGroups","id":"group-1"}]}`
	)
	for _, testCase := range []struct {
		name         string
		groupInput   string
		internalResp asctest.Responder
		args         []string
		wantStdout   string
		wantText     string
		absentStderr string
		wantFailure  bool
	}{
		{
			name:         "rejected all-builds group alongside an external group",
			groupInput:   "group-1,group-2",
			internalResp: asctest.JSON(http.StatusUnprocessableEntity, rejectedBody),
			wantStdout:   `{"buildId":"build-1","groupIds":["group-2"],"action":"added","alreadyCoveredGroupIds":["group-1"],"externalBuildState":"READY_FOR_BETA_TESTING"}`,
			wantText:     `Internal group "QA" (group-1) has access to all builds, so App Store Connect adds builds to it automatically`,
		},
		{
			name:         "rejected all-builds group alone",
			groupInput:   "group-1",
			internalResp: asctest.JSON(http.StatusUnprocessableEntity, rejectedBody),
			args:         []string{"--output", "table"},
			wantStdout: "┌──────────┬───────────┬────────┬───────────────────────────┐\n" +
				"│ Build ID │ Group IDs │ Action │ Already Covered Group IDs │\n" +
				"├──────────┼───────────┼────────┼───────────────────────────┤\n" +
				"│ build-1  │           │ added  │ group-1                   │\n" +
				"└──────────┴───────────┴────────┴───────────────────────────┘",
			wantText: "No groups needed adding to build build-1",
		},
		{
			// Apple requires Xcode Cloud builds to be added to groups manually,
			// even groups with automatic distribution.
			name:         "accepted all-builds group",
			groupInput:   "group-1,group-2",
			internalResp: asctest.JSON(http.StatusNoContent, ""),
			wantStdout:   `{"buildId":"build-1","groupIds":["group-2","group-1"],"action":"added","externalBuildState":"READY_FOR_BETA_TESTING"}`,
			wantText:     "Successfully added 2 group(s) to build build-1",
		},
		{
			name:         "other 422 keeps Apple's reason without advising to drop the group",
			groupInput:   "group-1",
			internalResp: asctest.JSON(http.StatusUnprocessableEntity, stateBody),
			wantText:     "App Store Connect rejected adding beta groups to build build-1 (HTTP 422): The build is not ready.",
			absentStderr: "leave it out of --group",
			wantFailure:  true,
		},
		{
			name:         "other 422 after the external group was added",
			groupInput:   "group-1,group-2",
			internalResp: asctest.JSON(http.StatusUnprocessableEntity, stateBody),
			wantText:     "Beta groups group-2 were already added to build build-1. After resolving the error, rerun the same command",
			absentStderr: "leave it out of --group",
			wantFailure:  true,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := (&addGroupsDiagnosticsFixture{reg: asctest.NewRegistry(t), groupInput: testCase.groupInput}).
				groups(allBuildsGroupsBody).
				build(http.StatusOK, addGroupsReadyBuildBody)
			if strings.Contains(testCase.groupInput, "group-2") {
				fixture.detail(http.StatusOK, addGroupsReadyDetailBody)
				fixture.reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(externalPost), asctest.JSON(http.StatusNoContent, ""))
			}
			fixture.reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(internalPost), testCase.internalResp)
			if testCase.wantFailure {
				fixture.build(http.StatusOK, addGroupsReadyBuildBody)
			} else {
				registerGroupTester(fixture.reg, "group-1")
			}
			fixture.reg.Install()

			stdout, stderr, runErr := runAddGroupsDiagnosticsArgs(t, fixture, testCase.args...)
			if testCase.wantFailure {
				if rootcmd.ExitCodeFromError(runErr) != rootcmd.ExitHTTPUnprocessable {
					t.Fatalf("err = %v, want HTTP 422 exit", runErr)
				}
			} else if runErr != nil {
				t.Fatalf("unexpected error: %v; stderr %q", runErr, stderr)
			}
			if strings.TrimSpace(stdout) != testCase.wantStdout {
				t.Fatalf("stdout = %q, want %q", stdout, testCase.wantStdout)
			}
			if !strings.Contains(stderr, testCase.wantText) {
				t.Fatalf("stderr = %q, want %q", stderr, testCase.wantText)
			}
			if testCase.absentStderr != "" && strings.Contains(stderr, testCase.absentStderr) {
				t.Fatalf("stderr = %q, must not contain %q", stderr, testCase.absentStderr)
			}
		})
	}
}

func TestBuildsAddGroupsNon422DoesNotReadPostFailureDiagnostics(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsExternalGroupsBody).
		build(http.StatusOK, addGroupsReadyBuildBody).
		detail(http.StatusOK, addGroupsReadyDetailBody).
		post(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR.RELATIONSHIP.INVALID","detail":"Conflict."}]}`)
	_, _, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr == nil {
		t.Fatal("expected HTTP 409 failure")
	}
	if fixture.postCount() != 1 || fixture.buildReads() != 1 || fixture.detailReads() != 1 {
		t.Fatalf("requests = %v, want one preflight build/detail read and one POST", fixture.requests())
	}
	var apiErr *asc.APIError
	if !errors.As(runErr, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("error chain lost original API error: %v", runErr)
	}
}

func TestBuildsAddGroupsDiagnosticReadFailurePreserves422(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsInternalGroupsBody).
		build(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false,"usesNonExemptEncryption":false}}}`).
		post(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"STATE_ERROR.ENTITY_STATE_INVALID","detail":"The build is not ready."}]}`).
		build(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","detail":"Unavailable."}]}`).
		detail(http.StatusInternalServerError, `{"errors":[{"status":"500","code":"UNEXPECTED_ERROR","detail":"Unavailable."}]}`)
	_, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr == nil {
		t.Fatal("expected HTTP 422 failure")
	}
	if fixture.postCount() != 1 || fixture.buildReads() != 2 || fixture.detailReads() != 1 {
		t.Fatalf("requests = %v, want one preflight build read, one POST, and one diagnostic build and detail read", fixture.requests())
	}
	if rootcmd.ExitCodeFromError(runErr) != rootcmd.HTTPStatusToExitCode(http.StatusUnprocessableEntity) {
		t.Fatalf("exit code = %d, want original HTTP 422 mapping (stderr=%q)", rootcmd.ExitCodeFromError(runErr), stderr)
	}
	var apiErr *asc.APIError
	if !errors.As(runErr, &apiErr) || apiErr.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("error chain lost original API error: %v", runErr)
	}
}

func TestBuildsAddGroupsReportsMissingComplianceForInternalGroup(t *testing.T) {
	const fix = `asc builds update --build-id "build-1" --uses-non-exempt-encryption=false`
	for _, test := range []struct {
		name, state, wantStderr string
		args                    []string
		wantCode                int
	}{
		{name: "assignment", state: "MISSING_EXPORT_COMPLIANCE", wantStderr: "build build-1 is missing an export-compliance declaration (internalBuildState MISSING_EXPORT_COMPLIANCE)", wantCode: rootcmd.ExitError},
		{name: "dry run", state: "MISSING_EXPORT_COMPLIANCE", args: []string{"--dry-run"}, wantStderr: "Current internal beta state: internalBuildState=MISSING_EXPORT_COMPLIANCE"},
		{name: "another state is left to App Store Connect", state: "READY_FOR_BETA_TESTING", wantStderr: "Successfully added 1 group(s)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := (&addGroupsDiagnosticsFixture{reg: asctest.NewRegistry(t)}).
				groups(addGroupsInternalGroupsBody).
				build(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false}}}`).
				detail(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"internalBuildState":"`+test.state+`"}}}`)
			missing := test.state == "MISSING_EXPORT_COMPLIANCE"
			if !missing {
				fixture.post(http.StatusNoContent, "")
				registerGroupTester(fixture.reg, "group-1")
			}
			_, stderr, code := runWithDeps(t, stubClient(t, fixture.reg), append([]string{"builds", "add-groups", "--build-id", "build-1", "--group", "group-1", "--output", "json"}, test.args...)...)
			if code != test.wantCode || !strings.Contains(stderr, test.wantStderr) || strings.Contains(stderr, fix) != missing {
				t.Fatalf("exit %d, stderr %q, want exit %d and %q", code, stderr, test.wantCode, test.wantStderr)
			}
		})
	}
}

func TestBuildsAddGroupsPreflightBlocksProcessingBeforePost(t *testing.T) {
	const processingBuild = `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"PROCESSING","expired":false,"buildAudienceType":"APP_STORE_ELIGIBLE","usesNonExemptEncryption":false}}}`
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsExternalGroupsBody).
		build(http.StatusOK, processingBuild)
	_, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr == nil {
		t.Fatal("expected processing preflight failure")
	}
	if fixture.postCount() != 0 {
		t.Fatalf("postCount = %d, want zero", fixture.postCount())
	}
	if rootcmd.ExitCodeFromError(runErr) != rootcmd.ExitError {
		t.Fatalf("exit code = %d, want validation exit", rootcmd.ExitCodeFromError(runErr))
	}
	if !strings.Contains(stderr, "processingState PROCESSING") || !strings.Contains(stderr, "asc builds wait") {
		t.Fatalf("stderr = %q, want processing state and remediation", stderr)
	}

	fixture = (&addGroupsDiagnosticsFixture{reg: asctest.NewRegistry(t)}).
		groups(addGroupsExternalGroupsBody).
		build(http.StatusOK, processingBuild)
	_, stderr, code := runWithDeps(t, stubClient(t, fixture.reg), "--error-format", "json",
		"builds", "add-groups", "--build-id", "build-1", "--group", "group-1")
	checkStateRecoveryHint(t, stderr, code, 0, []string{"still processing", "asc builds wait --build-id BUILD_ID"}, []string{"build-1"})
}

func TestBuildsAddGroupsPreflightBlocksExpiredInternalBuildWithoutDetailRead(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsInternalGroupsBody).
		build(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":true}}}`)
	_, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr == nil {
		t.Fatal("expected expired preflight failure")
	}
	if fixture.postCount() != 0 || fixture.detailReads() != 0 {
		t.Fatalf("postCount=%d detailReads=%d, want zero post and detail reads", fixture.postCount(), fixture.detailReads())
	}
	if !strings.Contains(stderr, "has expired") {
		t.Fatalf("stderr = %q, want expiration diagnostic", stderr)
	}
}

func TestBuildsAddGroupsPreflightBlocksMissingEncryptionEvidence(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsExternalGroupsBody).
		build(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false,"buildAudienceType":"APP_STORE_ELIGIBLE"}}}`).
		detail(http.StatusOK, addGroupsReadyDetailBody)
	_, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr == nil {
		t.Fatal("expected missing encryption preflight failure")
	}
	if fixture.postCount() != 0 {
		t.Fatalf("postCount = %d, want zero", fixture.postCount())
	}
	if !strings.Contains(stderr, "usesNonExemptEncryption") || !strings.Contains(stderr, "asc builds update") {
		t.Fatalf("stderr = %q, want encryption evidence and remediation", stderr)
	}
}

func TestBuildsAddGroupsPreflightFailsClosedWhenBuildStateUnavailable(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(addGroupsInternalGroupsBody).
		build(http.StatusServiceUnavailable, `{"errors":[{"status":"503","code":"SERVICE_UNAVAILABLE","detail":"temporarily unavailable"}]}`)
	_, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
	if runErr == nil {
		t.Fatal("expected unavailable preflight failure")
	}
	if fixture.postCount() != 0 {
		t.Fatalf("postCount = %d, want zero", fixture.postCount())
	}
	if rootcmd.ExitCodeFromError(runErr) != rootcmd.HTTPStatusToExitCode(http.StatusServiceUnavailable) {
		t.Fatalf("exit code = %d, want provider HTTP 503 exit", rootcmd.ExitCodeFromError(runErr))
	}
	if !strings.Contains(stderr, "cannot verify build state for build build-1") {
		t.Fatalf("stderr = %q, want fail-closed diagnostic", stderr)
	}
	if diagnostic, ok := shared.DiagnosticFromError(runErr); !ok || diagnostic.Code != shared.DiagnosticRequestFailed {
		t.Fatalf("diagnostic = %+v (ok=%v), want request_failed", diagnostic, ok)
	}
}

func TestBuildsAddGroupsPreflightFailsClosedWhenExternalStateUnavailable(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		wantText string
		wantCode shared.DiagnosticCode
	}{
		{
			name:     "provider unavailable",
			status:   http.StatusServiceUnavailable,
			body:     `{"errors":[{"status":"503","code":"SERVICE_UNAVAILABLE","detail":"temporarily unavailable"}]}`,
			wantText: "cannot verify external beta state for build build-1",
			wantCode: shared.DiagnosticRequestFailed,
		},
		{
			name:     "build has no buildBetaDetail",
			status:   http.StatusNotFound,
			body:     `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'buildBetaDetails' with id 'build-1'"}]}`,
			wantText: "has no TestFlight record (buildBetaDetail)",
			wantCode: shared.DiagnosticStateNotReady,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAddGroupsDiagnosticsFixture(t).
				groups(addGroupsExternalGroupsBody).
				build(http.StatusOK, addGroupsReadyBuildBody).
				detail(tc.status, tc.body)
			_, stderr, runErr := runAddGroupsDiagnostics(t, fixture)
			if runErr == nil {
				t.Fatal("expected external-state preflight failure")
			}
			if fixture.postCount() != 0 {
				t.Fatalf("postCount = %d, want zero", fixture.postCount())
			}
			if !strings.Contains(stderr+shared.JSONRecoveryHint(runErr), tc.wantText) {
				t.Fatalf("stderr = %q, err = %v, want %q", stderr, runErr, tc.wantText)
			}
			if diagnostic, ok := shared.DiagnosticFromError(runErr); !ok || diagnostic.Code != tc.wantCode {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s", diagnostic, ok, tc.wantCode)
			}
		})
	}
}

func TestBuildsAddGroupsRejectsUnsafeSelectedProviderIDBeforeMutation(t *testing.T) {
	fixture := newAddGroupsDiagnosticsFixture(t).
		groups(`{"data":[{"type":"betaGroups","id":"../foreign","attributes":{"name":"QA","isInternalGroup":false,"publicLinkEnabled":true}}]}`).
		build(http.StatusOK, addGroupsReadyBuildBody).
		detail(http.StatusOK, addGroupsReadyDetailBody)
	fixture.groupInput = "QA"

	stdout, stderr, err := runAddGroupsDiagnostics(t, fixture)
	if err == nil || !strings.Contains(err.Error(), "invalid beta group ID for request") || fixture.postCount() != 0 {
		t.Fatalf("unsafe group ID reached mutation: stdout=%q stderr=%q err=%v requests=%v", stdout, stderr, err, fixture.requests())
	}
}

func TestBuildsAddGroups404ExplainsBuildVsGroupMissingWithoutExtraGets(t *testing.T) {
	tests := []struct {
		name          string
		body          string
		wantHint      string
		wantParameter string
	}{
		{
			name:     "build assignment 404",
			body:     `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`,
			wantHint: "--include buildBetaDetail,betaGroups",
		},
		{
			name:          "beta group 404",
			body:          `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'betaGroups' with id 'group-1'"}]}`,
			wantHint:      `asc testflight groups list --app "app-1"`,
			wantParameter: "--group",
		},
		{
			name:     "unclassified 404",
			body:     `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"The path provided does not match a defined resource type."}]}`,
			wantHint: `asc testflight groups list --app "app-1"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAddGroupsDiagnosticsFixture(t).
				groups(addGroupsExternalGroupsBody).
				build(http.StatusOK, addGroupsReadyBuildBody).
				detail(http.StatusOK, addGroupsReadyDetailBody).
				post(http.StatusNotFound, tc.body)

			_, _, runErr := runAddGroupsDiagnostics(t, fixture)
			if runErr == nil {
				t.Fatal("expected HTTP 404 failure")
			}
			if rootcmd.ExitCodeFromError(runErr) != rootcmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d", rootcmd.ExitCodeFromError(runErr), rootcmd.ExitNotFound)
			}
			var apiErr *asc.APIError
			if !errors.As(runErr, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
				t.Fatalf("expected HTTP 404 APIError, got %v", runErr)
			}
			if fixture.postCount() != 1 || fixture.buildReads() != 1 || fixture.detailReads() != 1 {
				t.Fatalf("requests = %v, want zero extra diagnostic GETs after 404", fixture.requests())
			}
			hinted, ok := errors.AsType[*shared.HintedError](runErr)
			if !ok || !strings.Contains(hinted.Hint, tc.wantHint) {
				t.Fatalf("hint = %+v (ok=%v), want %q", hinted, ok, tc.wantHint)
			}
			if got := shared.JSONRecoveryHint(runErr); got == "" {
				t.Fatal("expected JSON recovery hint on 404 failure")
			}
			if diagnostic, ok := shared.DiagnosticFromError(runErr); !ok || diagnostic.Code != shared.DiagnosticResourceNotFound || diagnostic.Parameter != tc.wantParameter {
				t.Fatalf("diagnostic = %+v (ok=%v), want resource_not_found on %q", diagnostic, ok, tc.wantParameter)
			}
		})
	}
}

func TestBuildsAddGroupsInternal404NamesMissingTestFlightRecord(t *testing.T) {
	tests := []struct {
		name         string
		detailStatus int
		detailBody   string
		wantHint     string
		rejectHint   string
		wantCode     shared.DiagnosticCode
	}{
		{
			name:         "build has no buildBetaDetail",
			detailStatus: http.StatusNotFound,
			detailBody:   `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'buildBetaDetails' with id 'build-1'"}]}`,
			wantHint:     "has no TestFlight record",
			rejectHint:   "still propagating",
			wantCode:     shared.DiagnosticStateNotReady,
		},
		{
			name:         "build has a buildBetaDetail",
			detailStatus: http.StatusOK,
			detailBody:   addGroupsReadyDetailBody,
			wantHint:     "--include buildBetaDetail,betaGroups",
			rejectHint:   "has no TestFlight record",
			wantCode:     shared.DiagnosticResourceNotFound,
		},
		{
			name:         "cannot read buildBetaDetail",
			detailStatus: http.StatusForbidden,
			detailBody:   `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","detail":"Access denied"}]}`,
			wantHint:     "--include buildBetaDetail,betaGroups",
			rejectHint:   "still propagating",
			wantCode:     shared.DiagnosticResourceNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fixture := newAddGroupsDiagnosticsFixture(t).
				groups(addGroupsInternalGroupsBody).
				build(http.StatusOK, addGroupsReadyBuildBody).
				detail(tc.detailStatus, tc.detailBody).
				post(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'builds' with id 'build-1'"}]}`)

			_, _, runErr := runAddGroupsDiagnostics(t, fixture)
			if rootcmd.ExitCodeFromError(runErr) != rootcmd.ExitNotFound {
				t.Fatalf("exit code = %d, want %d (err=%v)", rootcmd.ExitCodeFromError(runErr), rootcmd.ExitNotFound, runErr)
			}
			if fixture.postCount() != 1 || fixture.detailReads() != 1 {
				t.Fatalf("requests = %v, want one POST and one buildBetaDetail read", fixture.requests())
			}
			hinted, ok := errors.AsType[*shared.HintedError](runErr)
			if !ok || !strings.Contains(hinted.Hint, tc.wantHint) || strings.Contains(hinted.Hint, tc.rejectHint) {
				t.Fatalf("hint = %+v (ok=%v), want %q and not %q", hinted, ok, tc.wantHint, tc.rejectHint)
			}
			if got := shared.JSONRecoveryHint(runErr); !strings.Contains(got, tc.wantHint) || strings.Contains(got, tc.rejectHint) {
				t.Fatalf("JSON recovery hint = %q, want %q and not %q", got, tc.wantHint, tc.rejectHint)
			}
			if diagnostic, ok := shared.DiagnosticFromError(runErr); !ok || diagnostic.Code != tc.wantCode || diagnostic.Parameter != "" {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s without a parameter", diagnostic, ok, tc.wantCode)
			}
		})
	}
}
