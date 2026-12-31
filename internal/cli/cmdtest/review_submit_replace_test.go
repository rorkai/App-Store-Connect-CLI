package cmdtest

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

const reviewSubmitReplaceCancelBody = `{"data":{"type":"reviewSubmissions","id":"review-sub-1","attributes":{"canceled":true}}}`

func reviewSubmitReplaceState(state string) asctest.Responder {
	return asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-sub-1","attributes":{"platform":"IOS","state":"`+state+`"}}}`)
}

// registerReviewSubmitInReviewWithOtherBuild stubs a version already submitted
// (legacy-sub-1) with build-0 while the command asks for build-1.
func registerReviewSubmitInReviewWithOtherBuild(reg *asctest.Registry) {
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionSubmission"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersionSubmissions","id":"legacy-sub-1"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-0"}}`))
}

// registerReviewSubmitOpenSubmissions stubs the app's open review submissions:
// review-sub-1 holding the version in state, or none when state is empty.
func registerReviewSubmitOpenSubmissions(reg *asctest.Registry, state string) {
	data := ""
	if state != "" {
		data = `{"type":"reviewSubmissions","id":"review-sub-1","attributes":{"platform":"IOS","state":"` + state + `"},"relationships":{"appStoreVersionForReview":{"data":{"type":"appStoreVersions","id":"version-1"}}}}`
	}
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=UNRESOLVED_ISSUES,WAITING_FOR_REVIEW,IN_REVIEW", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+data+`],"links":{}}`))
	if state != "" {
		registerReviewSubmitHolderItems(reg)
	}
}

// registerReviewSubmitHolderItems stubs the items of review-sub-1: the version
// item plus items, each another item.
func registerReviewSubmitHolderItems(reg *asctest.Registry, items ...string) {
	data := `{"type":"reviewSubmissionItems","id":"item-0","attributes":{"state":"READY_FOR_REVIEW"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}`
	for _, item := range items {
		data += "," + item
	}
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1/items", "include=appStoreVersion", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+data+`],"links":{"self":"/v1/reviewSubmissions/review-sub-1/items"}}`))
}

// reviewSubmitReplacementBuild is the read of build-1, owned by appID.
func reviewSubmitReplacementBuild(appID string) asctest.Responder {
	return asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"46","processingState":"VALID","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"`+appID+`"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"train-1"}}}},"included":[{"type":"preReleaseVersions","id":"train-1","attributes":{"version":"1.2.3","platform":"IOS"}}]}`)
}

// registerReviewSubmitAttachedBuild stubs the read right before the submit,
// which still shows build-1 on the version.
func registerReviewSubmitAttachedBuild(reg *asctest.Registry) {
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1"}}`))
}

// registerReviewSubmitReplaceHolder stubs review-sub-1 holding the version
// while WAITING_FOR_REVIEW, with the version item plus items, each another item.
// Without other items, the build and the preflight are read before the cancel.
func registerReviewSubmitReplaceHolder(reg *asctest.Registry, items ...string) {
	registerReviewSubmitOpenSubmissions(reg, "WAITING_FOR_REVIEW")
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1"), reviewSubmitReplaceState("WAITING_FOR_REVIEW"))
	registerReviewSubmitHolderItems(reg, items...)
	if items == nil {
		reg.Register(asctest.GET("/v1/builds/build-1", "include=app,preReleaseVersion"), reviewSubmitReplacementBuild("app-1"))
		registerReviewSubmitMetadataChecks(reg)
	}
}

// registerReviewSubmitUnsubmittedVersion stubs a version not yet submitted on
// the legacy path that passes the submit preflight.
func registerReviewSubmitUnsubmittedVersion(reg *asctest.Registry) {
	registerReviewSubmitVersionInState(reg, "PREPARE_FOR_SUBMISSION")
}

func registerReviewSubmitVersionInState(reg *asctest.Registry, state string) {
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"`+state+`"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionSubmission"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/subscriptionGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	registerReviewSubmitMetadataChecks(reg)
}

// registerReviewSubmitMetadataChecks stubs the localization and age rating checks
// passing.
func registerReviewSubmitMetadataChecks(reg *asctest.Registry) {
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US","description":"Description","keywords":"keyword","supportUrl":"https://example.com/support"}}]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", "filter[appStoreState]=READY_FOR_SALE,DEVELOPER_REMOVED_FROM_SALE,REMOVED_FROM_SALE", "filter[platform]=IOS", "limit=1"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", "filter[appVersionState]=READY_FOR_DISTRIBUTION", "filter[platform]=IOS", "limit=1"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	registerSubmitPreflightAppInfos(reg, completeAgeRatingAttributes)
}

// registerReviewSubmitStillInProgress stubs a submit whose open review
// submissions show no holder, but whose add of the version is refused because
// review submission active-1, in state, still holds it.
func registerReviewSubmitStillInProgress(reg *asctest.Registry, state string) {
	registerReviewSubmitUnsubmittedVersion(reg)
	registerReviewSubmitOpenSubmissions(reg, "")
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=READY_FOR_REVIEW", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1"}}`))
	reg.Register(asctest.POST("/v1/reviewSubmissions").JSONBody(`{"data":{"type":"reviewSubmissions","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`), asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"}}}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2/items", "fields[reviewSubmissionItems]=state,appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"/v1/reviewSubmissions/review-sub-2/items"}}`))
	reg.Register(asctest.POST("/v1/reviewSubmissionItems"), asctest.JSON(http.StatusConflict, `{"errors":[{"status":"409","code":"ENTITY_ERROR","title":"The request entity is not valid.","detail":"An attribute value is not valid.","meta":{"associatedErrors":{"/v1/reviewSubmissionItems":[{"code":"ENTITY_ERROR","detail":"appStoreVersions with id version-1 is already in another reviewSubmission with id active-1 still in progress"}]}}}]}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/active-1"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"active-1","attributes":{"platform":"IOS","state":"`+state+`"}}}`))
}

// runReviewSubmitWithClock runs review submit with a clock that each wait
// moves forward by step, so the cancel wait never sleeps.
func runReviewSubmitWithClock(t *testing.T, reg *asctest.Registry, step time.Duration, args ...string) (string, string, error) {
	t.Helper()
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	d, stdout, stderr := newTestDeps(t, stubClient(t, reg))
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	d.Now = func() time.Time { return now }
	d.After = func(time.Duration) <-chan time.Time {
		now = now.Add(step)
		ch := make(chan time.Time, 1)
		ch <- now
		return ch
	}
	root := rootcmd.RootCommandWithDeps("1.2.3", d)
	if err := root.Parse(append([]string{"review", "submit"}, args...)); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	err := root.Run(context.Background())
	return stdout.String(), stderr.String(), err
}

func TestReviewSubmitInReviewWithOtherBuildNamesReplaceInReview(t *testing.T) {
	replace := `asc review submit --app "app-1" --version-id "version-1" --build-id "build-1" --replace-in-review --confirm`
	cancel := `asc submit cancel --version-id "version-1" --confirm`
	resubmit := `asc review submissions-submit --id "review-sub-1" --confirm`
	tests := []struct {
		name          string
		openState     string
		openFails     bool
		unresolved    string
		conflictState string
		extraArgs     []string
		holderItems   []string
		replaceArg    bool
		wantErr       string
		wantHint      string
	}{
		{name: "waiting for review", openState: "WAITING_FOR_REVIEW", wantHint: replace},
		{name: "waiting for review, with subscriptions", openState: "WAITING_FOR_REVIEW", extraArgs: []string{"--subscription-id", "sub-1"}, wantHint: "with the same subscriptions instead, run this command again with --replace-in-review --confirm"},
		{name: "waiting for review, dry run with subscriptions", openState: "WAITING_FOR_REVIEW", extraArgs: []string{"--subscription-id", "sub-1", "--dry-run"}, wantHint: "run this command again with --replace-in-review to preview the cancel, then without --dry-run, with --replace-in-review --confirm"},
		{name: "no submission waiting for or in review", openState: "", wantHint: cancel},
		{name: "no submission waiting for or in review, with subscriptions", openState: "", extraArgs: []string{"--subscription-id", "sub-1"}, wantHint: "--build-id \"build-1\" --confirm` and the same --subscription-id and --subscription-group-id flags."},
		{name: "review submissions unreadable", openFails: true, wantErr: "check whether --replace-in-review can replace it", wantHint: "then resume with `asc review submit --app \"app-1\" --version-id \"version-1\" --build-id \"build-1\" --confirm`. If that submission is WAITING_FOR_REVIEW or IN_REVIEW, run `" + replace + "`"},
		{name: "replace of unresolved issues says why not", openState: "UNRESOLVED_ISSUES", replaceArg: true, wantErr: "--replace-in-review was not applied: review submission review-sub-1 is UNRESOLVED_ISSUES, and only a submission WAITING_FOR_REVIEW or IN_REVIEW can be replaced", wantHint: cancel},
		{name: "version in a submission with unresolved issues", unresolved: "REJECTED", wantHint: resubmit},
		{name: "accepted version in a submission with unresolved issues", unresolved: "ACCEPTED", wantHint: resubmit},
		{name: "replace of a submission holding other items keeps it", holderItems: []string{`{"type":"reviewSubmissionItems","id":"item-iap","attributes":{"state":"READY_FOR_REVIEW"}}`, `{"type":"reviewSubmissionItems","id":"item-old","attributes":{"state":"REMOVED"}}`}, replaceArg: true, wantErr: "asc submit cancel --id review-sub-1 --confirm"},
		{name: "replace of a submission holding the requested subscription keeps it", holderItems: []string{`{"type":"reviewSubmissionItems","id":"item-sub","attributes":{"state":"READY_FOR_REVIEW"}}`}, extraArgs: []string{"--subscription-group-id", "group-1"}, replaceArg: true, wantErr: "asc submit cancel --id review-sub-1 --confirm"},
		{name: "replace of a canceling submission says to wait", conflictState: "CANCELING", replaceArg: true, wantErr: "--replace-in-review was not applied: review submission active-1 is still CANCELING; rerun this command once `asc submit status --id \"active-1\"` no longer shows CANCELING"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			refusal := `already submitted (submission legacy-sub-1) with build "build-0", not "build-1"`
			switch {
			case tt.conflictState != "":
				registerReviewSubmitStillInProgress(reg, tt.conflictState)
				refusal = "reviewSubmission with id active-1 still in progress"
			case tt.holderItems != nil:
				registerReviewSubmitInReviewWithOtherBuild(reg)
				registerReviewSubmitReplaceHolder(reg, tt.holderItems...)
				refusal = "review submission review-sub-1 also holds 1 other review item(s) that canceling it would withdraw from App Review, so nothing was canceled"
			case tt.unresolved != "":
				registerReviewSubmitVersionInState(reg, tt.unresolved)
				registerReviewSubmitOpenSubmissions(reg, "UNRESOLVED_ISSUES")
				refusal = "version version-1 is still in review submission review-sub-1, which App Review returned with unresolved issues"
			case tt.openFails:
				registerReviewSubmitInReviewWithOtherBuild(reg)
				reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=UNRESOLVED_ISSUES,WAITING_FOR_REVIEW,IN_REVIEW", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`))
			default:
				registerReviewSubmitInReviewWithOtherBuild(reg)
				registerReviewSubmitOpenSubmissions(reg, tt.openState)
			}
			args := append([]string{"--app", "app-1", "--version-id", "version-1", "--build-id", "build-1"}, tt.extraArgs...)
			if !slices.Contains(args, "--dry-run") {
				args = append(args, "--confirm")
			}
			if tt.replaceArg {
				args = append(args, "--replace-in-review")
			}

			_, _, err := runReviewSubmitWithClock(t, reg, 0, args...)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			for _, want := range []string{refusal, tt.wantErr} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err, want)
				}
			}
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d", got, rootcmd.ExitConflict)
			}
			hint := errorHint(err)
			if !strings.Contains(hint, tt.wantHint) {
				t.Fatalf("hint = %q, want it to contain %q", hint, tt.wantHint)
			}
			if strings.Contains(hint, "--replace-in-review") != strings.Contains(tt.wantHint, "--replace-in-review") {
				t.Fatalf("hint = %q, want --replace-in-review only as in %q", hint, tt.wantHint)
			}
			for _, request := range reviewSubmitRequests(reg) {
				if strings.HasPrefix(request, "PATCH ") {
					t.Fatalf("sent %s, want no mutation", request)
				}
			}
		})
	}
}

func TestReviewSubmitReplaceInReviewCancelsWaitsAndSubmits(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "0")
	reg := asctest.NewRegistry(t)
	registerReviewSubmitInReviewWithOtherBuild(reg)
	registerReviewSubmitReplaceHolder(reg)
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-sub-1").JSONBody(reviewSubmitReplaceCancelBody), reviewSubmitReplaceState("CANCELING"))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1"), reviewSubmitReplaceState("CANCELING"))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1"), asctest.JSON(http.StatusServiceUnavailable, `{"errors":[{"status":"503","code":"SERVICE_UNAVAILABLE"}]}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1"), reviewSubmitReplaceState("COMPLETE"))
	reg.Register(asctest.GET("/v1/apps/app-1/subscriptionGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=UNRESOLVED_ISSUES,WAITING_FOR_REVIEW,IN_REVIEW", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{}}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=READY_FOR_REVIEW", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`))
	reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-0"}}`))
	reg.Register(asctest.PATCH("/v1/appStoreVersions/version-1/relationships/build").JSONBody(`{"data":{"type":"builds","id":"build-1"}}`), asctest.JSON(http.StatusNoContent, ""))
	reg.Register(asctest.POST("/v1/reviewSubmissions").JSONBody(`{"data":{"type":"reviewSubmissions","attributes":{"platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`), asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"}}}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2/items", "fields[reviewSubmissionItems]=state,appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"/v1/reviewSubmissions/review-sub-2/items"}}`))
	reg.Register(asctest.POST("/v1/reviewSubmissionItems").JSONBody(`{"data":{"type":"reviewSubmissionItems","relationships":{"reviewSubmission":{"data":{"type":"reviewSubmissions","id":"review-sub-2"}},"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}}`), asctest.JSON(http.StatusCreated, `{"data":{"type":"reviewSubmissionItems","id":"item-1"}}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2/items", "fields[reviewSubmissionItems]=state,appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"item-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}],"links":{"self":"/v1/reviewSubmissions/review-sub-2/items"}}`))
	registerReviewSubmitAttachedBuild(reg)
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-sub-2").JSONBody(`{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"submitted":true}}}`), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"WAITING_FOR_REVIEW","submittedDate":"2026-12-01T00:00:00Z"}}}`))

	var stdout, stderr string
	var err error
	synctest.Test(t, func(*testing.T) {
		stdout, stderr, err = runReviewSubmitWithClock(t, reg, 10*time.Second, "--app", "app-1", "--version-id", "version-1", "--build-id", "build-1", "--replace-in-review", "--confirm", "--output", "json")
	})
	if err != nil {
		t.Fatalf("run error: %v (stderr=%q)", err, stderr)
	}

	type receipt struct {
		SubmissionID         string `json:"submissionId"`
		ReplacedSubmissionID string `json:"replacedSubmissionId"`
		BuildID              string `json:"buildId"`
	}
	var got receipt
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json.Unmarshal() error: %v\nstdout=%s", err, stdout)
	}
	if want := (receipt{SubmissionID: "review-sub-2", ReplacedSubmissionID: "review-sub-1", BuildID: "build-1"}); got != want {
		t.Fatalf("receipt = %+v, want %+v", got, want)
	}

	requests := reviewSubmitRequests(reg)
	wantPrefix := []string{
		"GET /v1/appStoreVersions/version-1",
		"GET /v1/appStoreVersions/version-1/appStoreVersionSubmission",
		"GET /v1/appStoreVersions/version-1/build",
		"GET /v1/apps/app-1/reviewSubmissions",
		"GET /v1/reviewSubmissions/review-sub-1/items",
		"GET /v1/reviewSubmissions/review-sub-1",
		"GET /v1/reviewSubmissions/review-sub-1/items",
		"GET /v1/builds/build-1",
		"GET /v1/appStoreVersions/version-1/appStoreVersionLocalizations",
	}
	if len(requests) < len(wantPrefix) || !reflect.DeepEqual(requests[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("requests = %v, want them to start with %v", requests, wantPrefix)
	}
	if slices.Index(requests, "PATCH /v1/reviewSubmissions/review-sub-1") < slices.Index(requests, "GET /v1/apps/app-1/appInfos") {
		t.Fatalf("requests = %v, want the age rating check before the cancel", requests)
	}
	if last := requests[len(requests)-1]; last != "PATCH /v1/reviewSubmissions/review-sub-2" {
		t.Fatalf("last request = %q, want the submit of the new submission", last)
	}
}

func TestReviewSubmitReplaceInReviewDryRunCancelsNothing(t *testing.T) {
	otherItem := `{"type":"reviewSubmissionItems","id":"item-iap","attributes":{"state":"READY_FOR_REVIEW"}}`
	for _, test := range []struct {
		name, state string
		items       []string
		draftsFail  bool
		wantErr     string
	}{
		{name: "waiting for review", state: "WAITING_FOR_REVIEW"},
		{name: "drafts unreadable", state: "WAITING_FOR_REVIEW", draftsFail: true, wantErr: "nothing was canceled: submit review: prepare review submission"},
		{name: "holds another item", state: "WAITING_FOR_REVIEW", items: []string{otherItem}, wantErr: "also holds 1 other review item(s)"},
		{name: "unresolved issues", state: "UNRESOLVED_ISSUES", wantErr: "review submission review-sub-1 is UNRESOLVED_ISSUES, and only a submission WAITING_FOR_REVIEW or IN_REVIEW can be replaced"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			registerReviewSubmitInReviewWithOtherBuild(reg)
			if test.state == "WAITING_FOR_REVIEW" {
				registerReviewSubmitReplaceHolder(reg, test.items...)
				if test.items == nil {
					reg.Register(asctest.GET("/v1/apps/app-1/subscriptionGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
					registerReviewSubmitOpenSubmissions(reg, test.state)
					drafts := asctest.JSON(http.StatusOK, `{"data":[],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`)
					if test.draftsFail {
						drafts = asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`)
					}
					reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=READY_FOR_REVIEW", "include=appStoreVersionForReview", "limit=200"), drafts)
					if !test.draftsFail {
						reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-0"}}`))
					}
				}
			} else {
				registerReviewSubmitOpenSubmissions(reg, test.state)
			}
			stdout, stderr, err := runReviewSubmitWithClock(t, reg, 0, "--app", "app-1", "--version-id", "version-1", "--build-id", "build-1", "--replace-in-review", "--dry-run", "--output", "json")
			for _, request := range reviewSubmitRequests(reg) {
				if !strings.HasPrefix(request, "GET ") {
					t.Fatalf("sent %s, want reads only", request)
				}
			}
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) || stdout != "" {
					t.Fatalf("err = %v, stdout = %q, want %q", err, stdout, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("run error: %v (stderr=%q)", err, stderr)
			}
			for _, want := range []string{`"dryRun":true`, `"wouldReplaceSubmissionId":"review-sub-1"`, `"wouldSubmit":true`, `"wouldAttach":true`, `"reviewItems":[`} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want %s", stdout, want)
				}
			}
			if !strings.Contains(stderr, "would cancel review submission review-sub-1 (WAITING_FOR_REVIEW)") {
				t.Fatalf("stderr = %q, want the submission and its state", stderr)
			}
		})
	}
}

func TestReviewSubmitReplaceInReviewStopsWhenCancelDoesNotFinish(t *testing.T) {
	reg := asctest.NewRegistry(t)
	registerReviewSubmitInReviewWithOtherBuild(reg)
	registerReviewSubmitReplaceHolder(reg)
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-sub-1").JSONBody(reviewSubmitReplaceCancelBody), reviewSubmitReplaceState("CANCELING"))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1"), reviewSubmitReplaceState("CANCELING"))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1"), reviewSubmitReplaceState("CANCELING"))

	stdout, _, err := runReviewSubmitWithClock(t, reg, 10*time.Minute, "--app", "app-1", "--version-id", "version-1", "--build-id", "build-1", "--replace-in-review", "--confirm")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	for _, want := range []string{
		"canceled review submission review-sub-1, but it is still CANCELING after 10m0s, so nothing was submitted",
		"asc submit status --id review-sub-1",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
	if stdout != "" {
		t.Fatalf("stdout = %q, want nothing", stdout)
	}
}

func TestReviewSubmitReplaceInReviewNamesCancelWhenResubmitFails(t *testing.T) {
	reg := asctest.NewRegistry(t)
	registerReviewSubmitInReviewWithOtherBuild(reg)
	registerReviewSubmitReplaceHolder(reg)
	reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-sub-1").JSONBody(reviewSubmitReplaceCancelBody), reviewSubmitReplaceState("CANCELING"))
	reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1"), reviewSubmitReplaceState("COMPLETE"))
	reg.Register(asctest.GET("/v1/apps/app-1/subscriptionGroups", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=UNRESOLVED_ISSUES,WAITING_FOR_REVIEW,IN_REVIEW", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`))

	_, _, err := runReviewSubmitWithClock(t, reg, 10*time.Second, "--app", "app-1", "--version-id", "version-1", "--build-id", "build-1", "--replace-in-review", "--confirm")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "review submit: canceled review submission review-sub-1, but the version was not submitted again") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A replacement that cannot be submitted must be refused while the submission
// in review is still there.
func TestReviewSubmitReplaceInReviewChecksReplacementBeforeCanceling(t *testing.T) {
	tests := []struct {
		name    string
		build   asctest.Responder
		args    []string
		wantErr string
		// localization is the version's only localization, when the check
		// reaches the submit preflight.
		localization string
	}{
		{name: "missing build", build: asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist"}]}`), wantErr: `nothing was canceled: failed to verify build "build-1"`},
		{name: "build of another app", build: reviewSubmitReplacementBuild("app-2"), wantErr: `nothing was canceled: build "build-1" belongs to app "app-2", not "app-1"`},
		{name: "localization without keywords", build: reviewSubmitReplacementBuild("app-1"), localization: `{"locale":"en-US","description":"Description","supportUrl":"https://example.com/support"}`, wantErr: "nothing was canceled: "},
		{name: "unknown subscription", build: reviewSubmitReplacementBuild("app-1"), args: []string{"--subscription-id", "com.example.yearly"}, wantErr: "com.example.yearly"},
		{name: "group without a subscription to submit", build: reviewSubmitReplacementBuild("app-1"), args: []string{"--subscription-group-id", "group-1"}, wantErr: `nothing was canceled: group "group-1" has no subscription that can be added to a review submission`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			registerReviewSubmitInReviewWithOtherBuild(reg)
			registerReviewSubmitOpenSubmissions(reg, "WAITING_FOR_REVIEW")
			reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-1"), reviewSubmitReplaceState("WAITING_FOR_REVIEW"))
			registerReviewSubmitHolderItems(reg)
			reg.Register(asctest.GET("/v1/builds/build-1", "include=app,preReleaseVersion"), test.build)
			if test.localization != "" {
				reg.Register(asctest.GET("/v1/appStoreVersions/version-1/appStoreVersionLocalizations", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":`+test.localization+`}]}`))
				reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", "filter[appStoreState]=READY_FOR_SALE,DEVELOPER_REMOVED_FROM_SALE,REMOVED_FROM_SALE", "filter[platform]=IOS", "limit=1"), asctest.JSON(http.StatusOK, `{"data":[]}`))
				reg.Register(asctest.GET("/v1/apps/app-1/appStoreVersions", "filter[appVersionState]=READY_FOR_DISTRIBUTION", "filter[platform]=IOS", "limit=1"), asctest.JSON(http.StatusOK, `{"data":[]}`))
			}
			if test.args != nil {
				registerDraftLookups(reg, "", "")
				registerSingleSubscriptionCatalog(reg, "sub-1", "com.example.monthly", "Monthly", "MISSING_METADATA", "APPROVED", "")
			}

			args := append([]string{"--app", "app-1", "--version-id", "version-1", "--build-id", "build-1", "--replace-in-review", "--confirm", "--output", "json"}, test.args...)
			_, stderr, err := runReviewSubmitWithClock(t, reg, 10*time.Second, args...)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("err = %v, want %q (stderr=%q)", err, test.wantErr, stderr)
			}
			for _, request := range reviewSubmitRequests(reg) {
				if strings.HasPrefix(request, "PATCH ") {
					t.Fatalf("requests = %v, want no PATCH: the in-review submission must not be canceled", reviewSubmitRequests(reg))
				}
			}
		})
	}
}

// App Store Connect can refuse the submit while the version it just added is
// still in its old state. The submit must wait for the version, and say what
// to do when it never moves.
func TestReviewSubmitWaitsForTheVersionToBecomeReady(t *testing.T) {
	version := func(state string) asctest.Responder {
		return asctest.JSON(http.StatusOK, `{"data":{"type":"appStoreVersions","id":"version-1","attributes":{"platform":"IOS","versionString":"1.2.3","appVersionState":"`+state+`"}}}`)
	}
	tests := []struct {
		name  string
		step  time.Duration
		moves bool
		// build is the build on the version after the wait.
		build string
		// beforeSubmit is what each read of the build shows right before the
		// first submit, build-1 when empty.
		beforeSubmit []string
		wantStderr   string
		wantErr      string
		wantHint     string
	}{
		{name: "another build attached before the submit", beforeSubmit: []string{"build-0", "build-0", "build-0"}, wantErr: `version version-1 carries build "build-0" now, not "build-1"; nothing was submitted`, wantHint: "run this command again"},
		{name: "no build on the version before the submit", beforeSubmit: []string{"", "", ""}, wantErr: `version version-1 carries no build now, not "build-1"; nothing was submitted`, wantHint: "run this command again"},
		{name: "ready after a wait", step: 10 * time.Second, moves: true, build: "build-1", beforeSubmit: []string{"build-0", "build-1", "build-1"}, wantStderr: "App Store Connect still reports version version-1 as PREPARE_FOR_SUBMISSION; waiting up to 3m0s until it is READY_FOR_REVIEW, then submitting again."},
		{name: "another build attached during the wait", step: 10 * time.Second, moves: true, build: "build-0", wantErr: `version version-1 carries build "build-0" now, not "build-1"; nothing was submitted`, wantHint: "run this command again"},
		{name: "never ready", step: 3 * time.Minute, wantErr: "appStoreVersions with id 'version-1' is not in valid state.", wantHint: "App Store Connect still reports version version-1 as PREPARE_FOR_SUBMISSION after it was added to review submission review-sub-2. Wait a few minutes, then run this command again."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			const items = `{"data":[%s],"links":{"self":"/v1/reviewSubmissions/review-sub-2/items"}}`
			const versionItem = `{"type":"reviewSubmissionItems","id":"item-1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-1"}}}}`
			reg := asctest.NewRegistry(t)
			registerReviewSubmitUnsubmittedVersion(reg)
			registerReviewSubmitOpenSubmissions(reg, "")
			reg.Register(asctest.GET("/v1/apps/app-1/reviewSubmissions", "filter[platform]=IOS", "filter[state]=READY_FOR_REVIEW", "include=appStoreVersionForReview", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"}}],"links":{"self":"/v1/apps/app-1/reviewSubmissions"}}`))
			reads := 1
			if test.moves {
				reads = 2
			}
			if test.name == "ready after a wait" {
				reads = 3 // the draft is checked again after the late build read
			}
			for range reads + 1 {
				reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2/items", "fields[reviewSubmissionItems]=state,appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "include=appStoreVersion,subscriptionGroupVersion,subscriptionVersion", "limit=200"), asctest.JSON(http.StatusOK, strings.Replace(items, "%s", versionItem, 1)))
			}
			reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"), asctest.JSON(http.StatusOK, `{"data":{"type":"builds","id":"build-1"}}`))
			attached := func(build string) {
				reg.Register(asctest.GET("/v1/appStoreVersions/version-1/build"), func(*http.Request) (*http.Response, error) {
					return versionBuildResponse(build)
				})
			}
			if test.beforeSubmit == nil {
				attached("build-1")
			}
			for _, build := range test.beforeSubmit {
				attached(build)
			}
			for range reads {
				reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2", "include=app"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}}`))
			}
			submits := test.beforeSubmit == nil || slices.Contains(test.beforeSubmit, "build-1")
			if submits {
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-sub-2"), asctest.JSON(http.StatusConflict, submitVersionStateConflictBody))
				reg.Register(asctest.GET("/v1/appStoreVersions/version-1"), version("PREPARE_FOR_SUBMISSION"))
			}
			if test.moves {
				reg.Register(asctest.GET("/v1/appStoreVersions/version-1"), version("READY_FOR_REVIEW"))
				attached(test.build)
				if test.build != "build-1" {
					attached(test.build)
					attached(test.build)
				}
			}
			if test.moves && test.wantErr == "" {
				reg.Register(asctest.PATCH("/v1/reviewSubmissions/review-sub-2").JSONBody(`{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"submitted":true}}}`), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"WAITING_FOR_REVIEW","submittedDate":"2026-12-01T00:00:00Z"}}}`))
			}
			if !test.moves && submits {
				reg.Register(asctest.GET("/v1/reviewSubmissions/review-sub-2"), asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissions","id":"review-sub-2","attributes":{"state":"READY_FOR_REVIEW","platform":"IOS"}}}`))
				reg.Register(asctest.GET("/v1/appStoreVersions/version-1"), version("PREPARE_FOR_SUBMISSION"))
			}

			stdout, stderr, err := runReviewSubmitWithClock(t, reg, test.step, "--app", "app-1", "--version-id", "version-1", "--build-id", "build-1", "--confirm", "--output", "json")
			if test.wantErr == "" {
				if err != nil || !strings.Contains(stdout, `"submissionId":"review-sub-2"`) || !strings.Contains(stderr, test.wantStderr) {
					t.Fatalf("err = %v, stdout = %q, stderr = %q", err, stdout, stderr)
				}
				return
			}
			if got := rootcmd.ExitCodeFromError(err); got != rootcmd.ExitConflict || !strings.Contains(err.Error(), test.wantErr) || !strings.Contains(errorHint(err), test.wantHint) {
				t.Fatalf("exit = %d, err = %v, hint = %q", got, err, errorHint(err))
			}
		})
	}
}
