package cmdtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const addGroupsExternalQABody = `{"data":[{"type":"betaGroups","id":"group-external","attributes":{"name":"External QA","isInternalGroup":false,"publicLinkEnabled":true}}]}`

func registerAddGroupsExternalPreflight(reg *asctest.Registry, externalBuildState string) {
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false,"buildAudienceType":"APP_STORE_ELIGIBLE","usesNonExemptEncryption":false}}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"autoNotifyEnabled":false,"externalBuildState":"`+externalBuildState+`"}}}`))
}

// registerAddGroupsVersionReviewReads answers the reads for builds of build-1's
// version in beta app review: the build's app and version, then that version's
// unexpired builds whose submission is waiting for or in review.
func registerAddGroupsVersionReviewReads(reg *asctest.Registry, inReviewBody string) {
	reg.Register(asctest.GET("/v1/builds/build-1", "include=app,preReleaseVersion"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"version-1"}}}}}`))
	reg.Register(asctest.GET("/v1/builds", "filter[app]=app-1", "filter[preReleaseVersion]=version-1", "filter[betaAppReviewSubmission.betaReviewState]=WAITING_FOR_REVIEW,IN_REVIEW", "filter[expired]=false", "limit=2"),
		asctest.JSON(http.StatusOK, inReviewBody))
}

func registerAddGroupsPost(reg *asctest.Registry, groupID string) {
	reg.Register(asctest.POST("/v1/builds/build-1/relationships/betaGroups").JSONBody(`{"data":[{"type":"betaGroups","id":"`+groupID+`"}]}`),
		asctest.JSON(http.StatusNoContent, ""))
}

var addGroupsSubmitArgs = []string{
	"builds", "add-groups",
	"--build-id", "build-1",
	"--group", "group-external",
	"--submit",
	"--confirm",
}

func TestBuildsAddGroupsSubmitCreatesBetaReviewSubmissionForExternalGroups(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerAddGroupsLookups(reg, addGroupsExternalQABody)
	registerAddGroupsExternalPreflight(reg, "READY_FOR_BETA_SUBMISSION")
	registerAddGroupsVersionReviewReads(reg, `{"data":[],"links":{}}`)
	registerAddGroupsPost(reg, "group-external")
	reg.Register(asctest.GET("/v1/builds/build-1/betaAppReviewSubmission"),
		asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.POST("/v1/betaAppReviewSubmissions").JSONBody(`{"data":{"type":"betaAppReviewSubmissions","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"betaAppReviewSubmissions","id":"submission-1","attributes":{"betaReviewState":"WAITING_FOR_REVIEW"}}}`))

	stdout, stderr, err := runCommand(t, addGroupsSubmitArgs)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertBuildsRequestOrder(t, reg,
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/buildBetaDetail",
		"GET /v1/builds/build-1",
		"GET /v1/builds",
		"POST /v1/builds/build-1/relationships/betaGroups",
		"GET /v1/builds/build-1/betaAppReviewSubmission",
		"POST /v1/betaAppReviewSubmissions",
	)
	if !strings.Contains(stdout, `"groupIds":["group-external"]`) {
		t.Fatalf("expected external group in output, got %q", stdout)
	}
	if !strings.Contains(stderr, "Successfully added 1 group(s) to build build-1") {
		t.Fatalf("expected add-groups success message, got %q", stderr)
	}
	var receipt asc.BuildBetaGroupsUpdateResult
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.BetaReviewSubmitted == nil || !*receipt.BetaReviewSubmitted || receipt.BetaReviewSubmissionID != "submission-1" || receipt.BetaReviewState != "WAITING_FOR_REVIEW" || receipt.ExternalBuildState != "" {
		t.Fatalf("expected the review submission without an outdated external state in output, got %q", stdout)
	}
	if !strings.Contains(stderr, "Submitted build build-1 for beta app review (submission-1); betaReviewState is WAITING_FOR_REVIEW") {
		t.Fatalf("expected beta review submission message, got %q", stderr)
	}
}

func TestExternalGroupAssignmentNamesMissingBetaReview(t *testing.T) {
	const submit = `it has not been submitted for beta app review (externalBuildState READY_FOR_BETA_SUBMISSION). Submit it with: asc testflight review submit --build-id "build-1" --confirm`
	for _, command := range [][]string{
		{"builds", "add-groups", "--build-id", "build-1", "--group", "group-external"},
		{"publish", "testflight", "--app", "123", "--build-id", "build-1", "--group", "group-external"},
	} {
		for state, want := range map[string]string{
			"READY_FOR_BETA_SUBMISSION": submit,
			"IN_BETA_REVIEW":            "cannot install build build-1 until beta app review approves it (externalBuildState IN_BETA_REVIEW)",
			"BETA_APPROVED":             `auto-notify is off, so external testers may not be able to install it yet (externalBuildState BETA_APPROVED). Release it to them with: asc testflight notifications send --build-id "build-1"`,
			"IN_BETA_TESTING":           "",
		} {
			t.Run(command[0]+" "+state, func(t *testing.T) {
				reg := asctest.NewRegistry(t)
				appID := "app-1"
				if command[0] == "publish" {
					appID = "123"
				}
				reg.Register(asctest.GET("/v1/builds/build-1/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"`+appID+`"}}`))
				reg.Register(asctest.GET("/v1/apps/"+appID+"/betaGroups", "limit=200"), asctest.JSON(http.StatusOK, addGroupsExternalQABody))
				registerAddGroupsExternalPreflight(reg, state)
				registerAddGroupsPost(reg, "group-external")
				if command[0] == "publish" {
					reg.Register(asctest.GET("/v1/betaGroups/group-external/relationships/builds", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
					reg.Register(asctest.GET("/v1/builds/build-1/preReleaseVersion"), asctest.JSON(http.StatusOK, `{"data":{"type":"preReleaseVersions","id":"version-1","attributes":{"version":"1.0","platform":"IOS"}}}`))
				}

				stdout, stderr, err := runRootWithDeps(t, stubClient(t, reg), append(command, "--output", "json")...)
				if err != nil || !strings.Contains(stdout, `"externalBuildState":"`+state+`"`) {
					t.Fatalf("stdout = %q, stderr = %q, err = %v", stdout, stderr, err)
				}
				if !strings.Contains(stderr, want) || strings.Contains(stderr, "external testers") != (want != "") {
					t.Fatalf("stderr = %q, want %q", stderr, want)
				}
			})
		}
	}
}

func TestBuildsAddGroupsSubmitSkipsBetaReviewSubmissionForInternalGroups(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerAddGroupsLookups(reg, `{"data":[{"type":"betaGroups","id":"group-internal","attributes":{"name":"Friends & Family","isInternalGroup":true}}]}`)
	reg.Register(asctest.GET("/v1/builds/build-1"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"processingState":"VALID","expired":false,"usesNonExemptEncryption":false}}}`))
	registerGroupTester(reg, "group-internal")
	registerAddGroupsPost(reg, "group-internal")

	stdout, stderr, err := runCommand(t, []string{
		"builds", "add-groups",
		"--build-id", "build-1",
		"--group", "group-internal",
		"--submit",
		"--confirm",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertBuildsRequestOrder(t, reg,
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"POST /v1/builds/build-1/relationships/betaGroups",
		"GET /v1/betaGroups/group-internal/relationships/betaTesters",
	)
	if !strings.Contains(stdout, `"groupIds":["group-internal"]`) {
		t.Fatalf("expected internal group in output, got %q", stdout)
	}
	if !strings.Contains(stderr, "Successfully added 1 group(s) to build build-1") {
		t.Fatalf("expected add-groups success message, got %q", stderr)
	}
	if !strings.Contains(stderr, "Skipped beta app review submission for build build-1 because no external groups were added") {
		t.Fatalf("expected beta review skip message, got %q", stderr)
	}
}

func TestBuildsAddGroupsSubmitTreatsExistingSubmissionAsAlreadyDone(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerAddGroupsLookups(reg, addGroupsExternalQABody)
	registerAddGroupsExternalPreflight(reg, "READY_FOR_BETA_TESTING")
	registerAddGroupsPost(reg, "group-external")
	reg.Register(asctest.GET("/v1/builds/build-1/betaAppReviewSubmission"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"betaAppReviewSubmissions","id":"submission-existing"}}`))

	stdout, stderr, err := runCommand(t, addGroupsSubmitArgs)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	assertBuildsRequestOrder(t, reg,
		"GET /v1/builds/build-1/app",
		"GET /v1/apps/app-1/betaGroups",
		"GET /v1/builds/build-1",
		"GET /v1/builds/build-1/buildBetaDetail",
		"POST /v1/builds/build-1/relationships/betaGroups",
		"GET /v1/builds/build-1/betaAppReviewSubmission",
	)
	if !strings.Contains(stdout, `"groupIds":["group-external"]`) {
		t.Fatalf("expected external group in output, got %q", stdout)
	}
	if !strings.Contains(stderr, "Build build-1 already has beta app review submission submission-existing") {
		t.Fatalf("expected existing submission message, got %q", stderr)
	}
}

func TestBuildsAddGroupsSubmitPreservesPartialSuccessWhenSubmissionFails(t *testing.T) {
	for _, tc := range []struct {
		name, code, title, want string
		status                  int
		lookup                  bool
	}{
		{"submission unavailable", "SERVICE_UNAVAILABLE", "Service unavailable", `beta groups were added to build "build-1", but beta app review submission failed`, http.StatusServiceUnavailable, false},
		{"lookup unprocessable", "ENTITY_UNPROCESSABLE", "Lookup rejected", `beta groups are assigned to build "build-1", but the beta app review submission lookup failed`, http.StatusUnprocessableEntity, true},
		{"lookup forbidden", "FORBIDDEN", "Access denied", `beta groups are assigned to build "build-1", but the beta app review submission lookup failed`, http.StatusForbidden, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			reg.Install()
			registerAddGroupsLookups(reg, addGroupsExternalQABody)
			registerAddGroupsExternalPreflight(reg, "READY_FOR_BETA_TESTING")
			registerAddGroupsPost(reg, "group-external")
			failure := asctest.JSON(tc.status, fmt.Sprintf(`{"errors":[{"status":"%d","code":"%s","title":"%s","detail":"beta review temporarily unavailable"}]}`, tc.status, tc.code, tc.title))
			order := []string{
				"GET /v1/builds/build-1/app",
				"GET /v1/apps/app-1/betaGroups",
				"GET /v1/builds/build-1",
				"GET /v1/builds/build-1/buildBetaDetail",
				"POST /v1/builds/build-1/relationships/betaGroups",
				"GET /v1/builds/build-1/betaAppReviewSubmission",
			}
			if tc.lookup {
				reg.Register(asctest.GET("/v1/builds/build-1/betaAppReviewSubmission"), failure)
			} else {
				reg.Register(asctest.GET("/v1/builds/build-1/betaAppReviewSubmission"),
					asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
				reg.Register(asctest.POST("/v1/betaAppReviewSubmissions").JSONBody(`{"data":{"type":"betaAppReviewSubmissions","relationships":{"build":{"data":{"type":"builds","id":"build-1"}}}}}`), failure)
				order = append(order, "POST /v1/betaAppReviewSubmissions")
			}

			stdout, stderr, runErr := runCommand(t, addGroupsSubmitArgs)
			var apiErr *asc.APIError
			if !errors.As(runErr, &apiErr) || apiErr.StatusCode != tc.status || apiErr.Code != tc.code {
				t.Fatalf("expected original API status %d and code %s, got %v", tc.status, tc.code, runErr)
			}
			hint := shared.JSONRecoveryHint(runErr)
			if !strings.Contains(hint, "Beta groups were assigned") || !strings.Contains(hint, "asc testflight review submissions list --build-id BUILD_ID") || strings.Contains(hint, "build-1") || strings.Contains(hint, tc.title) {
				t.Errorf("unexpected partial success hint: %q", hint)
			}
			assertBuildsRequestOrder(t, reg, order...)
			if stdout != "" || stderr != "" {
				t.Fatalf("expected no success output, got stdout=%q stderr=%q", stdout, stderr)
			}
			if !strings.Contains(runErr.Error(), "builds add-groups: "+tc.want) ||
				!strings.Contains(runErr.Error(), tc.title+": beta review temporarily unavailable") ||
				strings.Contains(runErr.Error(), "failed to add groups") {
				t.Fatalf("expected assignment progress and underlying failure, got %v", runErr)
			}
		})
	}
}

// After the groups are added, Apple's 422 for the submission is followed by
// the TestFlight information external testing still needs.
func TestBuildsAddGroupsSubmitExplainsMissingExternalTestingInfo(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	registerAddGroupsLookups(reg, addGroupsExternalQABody)
	registerAddGroupsExternalPreflight(reg, "READY_FOR_BETA_SUBMISSION")
	registerAddGroupsVersionReviewReads(reg, `{"data":[],"links":{}}`)
	registerAddGroupsPost(reg, "group-external")
	reg.Register(asctest.GET("/v1/builds/build-1/betaAppReviewSubmission"),
		asctest.JSON(http.StatusOK, `{"data":null,"links":{}}`))
	reg.Register(asctest.POST("/v1/betaAppReviewSubmissions"), asctest.JSON(http.StatusUnprocessableEntity, betaReviewMissingDataBody))
	reg.Register(asctest.GET("/v1/builds/build-1/app"), asctest.JSON(http.StatusOK, `{"data":{"type":"apps","id":"app-1"}}`))
	reg.Register(asctest.GET("/v1/betaAppLocalizations", "filter[app]=app-1", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaAppLocalizations","id":"loc-1","attributes":{"description":"A beta","feedbackEmail":"beta@example.com","locale":"en-US"}}],"links":{}}`))
	reg.Register(asctest.GET("/v1/betaAppReviewDetails", "filter[app]=app-1"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"betaAppReviewDetails","id":"app-1","attributes":{"contactEmail":"dev@example.com","contactFirstName":"Ada","contactLastName":"Lovelace","contactPhone":null}}],"links":{}}`))
	reg.Register(asctest.GET("/v1/builds/build-1/buildBetaDetail"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"detail-1","attributes":{"externalBuildState":"READY_FOR_BETA_SUBMISSION"}}}`))

	_, _, runErr := runCommand(t, addGroupsSubmitArgs)
	want := `builds add-groups: beta groups were added to build "build-1", but beta app review submission failed: Missing required information to submit for external testing: Missing requied data.
App Store Connect needs this TestFlight information before external testing:
  - beta app review contact phone
Set it with:
  asc testflight review edit --id "app-1" --contact-phone "PHONE"
Then run again: asc testflight review submit --build-id "build-1" --confirm`
	if runErr == nil || runErr.Error() != want {
		t.Fatalf("error =\n%v\nwant\n%s", runErr, want)
	}
}

func TestBuildsAddGroupsConfirmWithoutSubmitSaysHowToGoOnInJSON(t *testing.T) {
	for flag, want := range map[string]string{"--dry-run=false": "or add --submit", "--dry-run": "a --dry-run needs none"} {
		_, stderr, code := runWithDeps(t, stubClient(t, asctest.NewRegistry(t)), "--error-format", "json",
			"builds", "add-groups", "--build-id", "build-1", "--group", "group-1", "--confirm", flag)
		if code != cmd.ExitUsage || !strings.Contains(stderr, `"hint":"Leave out --confirm`) || !strings.Contains(stderr, want) {
			t.Errorf("%s: exit=%d stderr=%s", flag, code, stderr)
		}
	}
}
