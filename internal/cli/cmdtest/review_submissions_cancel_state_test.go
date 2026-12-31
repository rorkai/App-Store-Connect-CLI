package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// Recorded App Store Connect response for a PATCH that asks to cancel a
// review submission in a state that does not allow it.
const reviewSubmissionNotCancellableBody = `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in cancellable state"}]}`

func reviewSubmissionStateBody(state string) string {
	return `{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{"platform":"IOS","state":"` + state + `"}},"links":{"self":"https://api.appstoreconnect.apple.com/v1/reviewSubmissions/sub-1"}}`
}

type reviewCancelStateRun struct {
	requests []string
	stdout   string
	stderr   string
	err      error
}

// runReviewCancelStateCommand runs args against a client whose PATCH returns
// patchStatus/patchBody and whose submission GET returns getStatus/getBody.
func runReviewCancelStateCommand(t *testing.T, args []string, patchStatus int, patchBody string, getStatus int, getBody string) reviewCancelStateRun {
	t.Helper()

	var run reviewCancelStateRun
	client := newAppEventsTestClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		run.requests = append(run.requests, req.Method+" "+req.URL.Path)
		switch {
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/reviewSubmissions/sub-1":
			return jsonResponse(patchStatus, patchBody)
		case req.Method == http.MethodGet && req.URL.Path == "/v1/reviewSubmissions/sub-1":
			if getStatus == 0 {
				return nil, errors.New("simulated network failure")
			}
			return jsonResponse(getStatus, getBody)
		}
		t.Fatalf("unexpected request: %s %s", req.Method, req.URL.RequestURI())
		return nil, nil
	}))
	run.stdout, run.stderr, run.err = runRootWithDeps(t, func() (*asc.Client, error) {
		return client, nil
	}, args...)
	return run
}

func TestReviewSubmissionsCancelExplainsNonCancellableState(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		state string
		want  []string
	}{
		{
			name:  "cancel draft",
			args:  []string{"review", "submissions-cancel", "--id", "sub-1", "--confirm"},
			state: "READY_FOR_REVIEW",
			want: []string{
				"review submissions-cancel: review submission sub-1 cannot be canceled in state READY_FOR_REVIEW",
				"unsubmitted draft",
				"asc review items-remove --id ITEM_ID --confirm",
				"asc review submissions-submit --id sub-1 --confirm",
			},
		},
		{
			name:  "cancel unresolved issues",
			args:  []string{"review", "submissions-cancel", "--id", "sub-1", "--confirm"},
			state: "UNRESOLVED_ISSUES",
			want: []string{
				"cannot be canceled in state UNRESOLVED_ISSUES",
				"Resolution Center",
				"asc review items-update --id ITEM_ID --resolved true",
			},
		},
		{
			name:  "cancel complete",
			args:  []string{"review", "submissions-cancel", "--id", "sub-1", "--confirm"},
			state: "COMPLETE",
			want:  []string{"cannot be canceled in state COMPLETE", "nothing left to cancel"},
		},
		{
			name:  "update canceled draft",
			args:  []string{"review", "submissions-update", "--id", "sub-1", "--canceled=true", "--confirm"},
			state: "READY_FOR_REVIEW",
			want: []string{
				"review submissions-update: review submission sub-1 cannot be canceled in state READY_FOR_REVIEW",
				"unsubmitted draft",
			},
		},
		{
			name:  "update canceled in review",
			args:  []string{"review", "submissions-update", "--id", "sub-1", "--canceled=true", "--confirm"},
			state: "IN_REVIEW",
			want:  []string{"cannot be canceled in state IN_REVIEW", "asc review submissions-get --id sub-1"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			run := runReviewCancelStateCommand(t, test.args, http.StatusConflict, reviewSubmissionNotCancellableBody, http.StatusOK, reviewSubmissionStateBody(test.state))

			if run.err == nil {
				t.Fatal("expected error, got nil")
			}
			message := run.err.Error()
			for _, want := range append(test.want, "Resource is not in cancellable state") {
				if !strings.Contains(message, want) {
					t.Fatalf("error %q does not contain %q", message, want)
				}
			}
			if !errors.Is(run.err, asc.ErrConflict) {
				t.Fatalf("error %v no longer wraps the App Store Connect conflict", run.err)
			}
			wantRequests := []string{"PATCH /v1/reviewSubmissions/sub-1", "GET /v1/reviewSubmissions/sub-1"}
			if !reflect.DeepEqual(run.requests, wantRequests) {
				t.Fatalf("requests = %v, want %v", run.requests, wantRequests)
			}
			if run.stdout != "" || run.stderr != "" {
				t.Fatalf("stdout = %q, stderr = %q, want no command output", run.stdout, run.stderr)
			}
		})
	}
}

func TestReviewSubmissionsCancelTreatsCancelingStateAsSuccess(t *testing.T) {
	run := runReviewCancelStateCommand(t, []string{"review", "submissions-cancel", "--id", "sub-1", "--confirm"}, http.StatusConflict, reviewSubmissionNotCancellableBody, http.StatusOK, reviewSubmissionStateBody("CANCELING"))

	if run.err != nil {
		t.Fatalf("run error: %v", run.err)
	}
	var printed asc.ReviewSubmissionResponse
	if err := json.Unmarshal([]byte(run.stdout), &printed); err != nil {
		t.Fatalf("stdout %q is not a review submission: %v", run.stdout, err)
	}
	if printed.Data.ID != "sub-1" || printed.Data.Attributes.SubmissionState != asc.ReviewSubmissionStateCanceling {
		t.Fatalf("stdout = %q, want the submission read back", run.stdout)
	}
	if !strings.Contains(run.stderr, "review submission sub-1 is already CANCELING") {
		t.Fatalf("stderr = %q, want a note that the cancel is in progress", run.stderr)
	}
	wantRequests := []string{"PATCH /v1/reviewSubmissions/sub-1", "GET /v1/reviewSubmissions/sub-1"}
	if !reflect.DeepEqual(run.requests, wantRequests) {
		t.Fatalf("requests = %v, want %v", run.requests, wantRequests)
	}
}

func TestReviewSubmissionsCancelWaitsForTheFinalState(t *testing.T) {
	for _, tc := range []struct {
		name, timeout string
		reads         []string
		wantError     string
	}{
		{"complete", "10m", []string{"WAITING_FOR_REVIEW", "CANCELING", "COMPLETING", "COMPLETE"}, ""},
		{"timeout", "15s", []string{"CANCELING", "CANCELING", "CANCELING"}, "App Store Connect accepted the cancel, but review submission sub-1 is still CANCELING after 15s; check it with `asc review submissions-get --id sub-1`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.PATCH("/v1/reviewSubmissions/sub-1"), asctest.JSON(http.StatusOK, reviewSubmissionStateBody("WAITING_FOR_REVIEW")))
			for _, state := range tc.reads {
				reg.Register(asctest.GET("/v1/reviewSubmissions/sub-1"), asctest.JSON(http.StatusOK, reviewSubmissionStateBody(state)))
			}
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			d, stdout, _ := newTestDeps(t, stubClient(t, reg))
			d.Now = func() time.Time { return now }
			d.After = func(wait time.Duration) <-chan time.Time {
				now = now.Add(wait)
				ready := make(chan time.Time, 1)
				ready <- now
				return ready
			}
			args := []string{"review", "submissions-cancel", "--id", "sub-1", "--confirm", "--wait", "--timeout", tc.timeout, "--output", "json"}
			root := rootcmd.RootCommandForArgs("1.2.3", d, args)
			if err := root.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := root.Run(context.Background())
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || stdout.String() != "" {
					t.Fatalf("err=%v stdout=%s", err, stdout)
				}
				return
			}
			if err != nil || !strings.Contains(stdout.String(), `"state":"COMPLETE"`) {
				t.Fatalf("err=%v stdout=%s", err, stdout)
			}
		})
	}
}

func TestReviewSubmissionsCancelKeepsOriginalErrorWhenStateReadFails(t *testing.T) {
	tests := []struct {
		name      string
		getStatus int
		getBody   string
	}{
		{name: "network failure", getStatus: 0},
		{name: "forbidden", getStatus: http.StatusForbidden, getBody: `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden","detail":"Not allowed"}]}`},
		{name: "missing state", getStatus: http.StatusOK, getBody: `{"data":{"type":"reviewSubmissions","id":"sub-1","attributes":{}}}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			run := runReviewCancelStateCommand(t, []string{"review", "submissions-cancel", "--id", "sub-1", "--confirm"}, http.StatusConflict, reviewSubmissionNotCancellableBody, test.getStatus, test.getBody)

			want := "review submissions-cancel: Resource state is invalid.: Resource is not in cancellable state"
			if run.err == nil || run.err.Error() != want {
				t.Fatalf("error = %v, want %q", run.err, want)
			}
			if !errors.Is(run.err, asc.ErrConflict) {
				t.Fatalf("error %v no longer wraps the App Store Connect conflict", run.err)
			}
		})
	}
}

func TestReviewSubmissionsCancelSkipsStateReadForOtherErrors(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		patchStatus int
		patchBody   string
	}{
		{
			name:        "cancel not found",
			args:        []string{"review", "submissions-cancel", "--id", "sub-1", "--confirm"},
			patchStatus: http.StatusNotFound,
			patchBody:   `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found","detail":"No resource"}]}`,
		},
		{
			name:        "cancel with a different state conflict",
			args:        []string{"review", "submissions-cancel", "--id", "sub-1", "--confirm"},
			patchStatus: http.StatusConflict,
			patchBody:   `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is locked"}]}`,
		},
		{
			name:        "update submitted with state conflict",
			args:        []string{"review", "submissions-update", "--id", "sub-1", "--submitted=true", "--confirm"},
			patchStatus: http.StatusConflict,
			patchBody:   `{"errors":[{"status":"409","code":"CONFLICT","title":"Resource state is invalid.","detail":"Resource is not in submittable state"}]}`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			run := runReviewCancelStateCommand(t, test.args, test.patchStatus, test.patchBody, http.StatusOK, reviewSubmissionStateBody("READY_FOR_REVIEW"))

			if run.err == nil {
				t.Fatal("expected error, got nil")
			}
			if strings.Contains(run.err.Error(), "cannot be canceled") {
				t.Fatalf("error %q explained a cancel the command did not attempt", run.err)
			}
			wantRequests := []string{"PATCH /v1/reviewSubmissions/sub-1"}
			if !reflect.DeepEqual(run.requests, wantRequests) {
				t.Fatalf("requests = %v, want %v", run.requests, wantRequests)
			}
		})
	}
}
