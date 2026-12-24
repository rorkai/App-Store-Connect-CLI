package notarization

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

const testNotarizationSubmissionID = "550e8400-e29b-41d4-a716-446655440000"

func TestWaitForNotarizationRetriesTransientStatusFailures(t *testing.T) {
	var mu sync.Mutex
	attempts := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/notary/v2/submissions/"+testNotarizationSubmissionID {
			t.Errorf("status request path = %q, want /notary/v2/submissions/%s", req.URL.Path, testNotarizationSubmissionID)
		}

		mu.Lock()
		attempts++
		attempt := attempts
		mu.Unlock()

		switch attempt {
		case 1:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"errors":[{"code":"SERVICE_UNAVAILABLE","title":"Service Unavailable","detail":"try again"}]}`)
		case 2:
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "slow down")
		case 3:
			writeNotaryStatus(t, w, asc.NotaryStatusInProgress)
		default:
			writeNotaryStatus(t, w, asc.NotaryStatusAccepted)
		}
	}))
	t.Cleanup(server.Close)

	client := newNotarizationTestClient(t, server)

	var resp *asc.NotarySubmissionStatusResponse
	var waitErr error
	stderr := captureNotarizationStderr(t, func(d *shared.Deps) {
		resp, waitErr = waitForNotarization(context.Background(), d, client, testNotarizationSubmissionID, 5*time.Millisecond)
	})

	if waitErr != nil {
		t.Fatalf("waitForNotarization() error = %v, want transient failures to be retried", waitErr)
	}
	if resp == nil || resp.Data.Attributes.Status != asc.NotaryStatusAccepted {
		t.Fatalf("waitForNotarization() response = %+v, want Accepted status", resp)
	}

	mu.Lock()
	got := attempts
	mu.Unlock()
	if got != 4 {
		t.Fatalf("status requests = %d, want 4", got)
	}
	if !strings.Contains(stderr, "notarization status check failed") {
		t.Fatalf("stderr = %q, want a transient poll failure warning", stderr)
	}
}

func TestWaitForNotarizationFailsFastOnTerminalStatusError(t *testing.T) {
	var mu sync.Mutex
	attempts := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		attempts++
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"errors":[{"code":"UNAUTHORIZED","title":"Unauthorized","detail":"invalid credentials"}]}`)
	}))
	t.Cleanup(server.Close)

	client := newNotarizationTestClient(t, server)

	var waitErr error
	captureNotarizationStderr(t, func(d *shared.Deps) {
		_, waitErr = waitForNotarization(context.Background(), d, client, testNotarizationSubmissionID, 5*time.Millisecond)
	})

	if waitErr == nil {
		t.Fatal("waitForNotarization() error = nil, want terminal authentication failure")
	}
	if !strings.Contains(waitErr.Error(), "failed to check status") {
		t.Fatalf("waitForNotarization() error = %v, want failed-to-check-status wrapping", waitErr)
	}

	mu.Lock()
	got := attempts
	mu.Unlock()
	if got != 1 {
		t.Fatalf("status requests = %d, want 1 (terminal errors must not be retried)", got)
	}
}

func TestWaitForNotarizationReportsWaitDeadlineDuringInFlightStatusRequest(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
		writeNotaryStatus(t, w, asc.NotaryStatusAccepted)
	}))
	t.Cleanup(func() {
		close(release)
		server.Close()
	})

	client := newNotarizationTestClient(t, server)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	var waitErr error
	captureNotarizationStderr(t, func(d *shared.Deps) {
		_, waitErr = waitForNotarization(ctx, d, client, testNotarizationSubmissionID, 5*time.Millisecond)
	})

	if waitErr == nil {
		t.Fatal("waitForNotarization() error = nil, want wait deadline failure")
	}
	if !strings.Contains(waitErr.Error(), "timed out waiting for notarization") {
		t.Fatalf("waitForNotarization() error = %v, want timed-out-waiting message", waitErr)
	}
	if strings.Contains(waitErr.Error(), "failed to check status") {
		t.Fatalf("waitForNotarization() error = %v, must not report the wait deadline as a status-check failure", waitErr)
	}
	if !strings.Contains(waitErr.Error(), "--timeout") {
		t.Fatalf("waitForNotarization() error = %v, want the --timeout flag named", waitErr)
	}
	if hint := errfmt.Classify(waitErr).Hint; hint != "" {
		t.Fatalf("hint = %q, want none: the --timeout wait deadline is not the request timeout", hint)
	}
}

func TestWaitForNotarizationReportsLastTransientFailureAtDeadline(t *testing.T) {
	waitCtx, expire := context.WithCancel(context.Background())
	defer expire()
	ctx := expiringContext{Context: waitCtx}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if requests.Add(1) > 1 {
			// The first failure has been recorded; expire the wait while this
			// poll is in flight instead of racing a wall-clock deadline.
			expire()
			<-req.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"errors":[{"code":"BAD_GATEWAY","title":"Bad Gateway","detail":"notary is unavailable"}]}`)
	}))
	t.Cleanup(server.Close)

	client := newNotarizationTestClient(t, server)

	var waitErr error
	captureNotarizationStderr(t, func(d *shared.Deps) {
		_, waitErr = waitForNotarization(ctx, d, client, testNotarizationSubmissionID, 5*time.Millisecond)
	})

	if waitErr == nil {
		t.Fatal("waitForNotarization() error = nil, want wait deadline failure")
	}
	if !strings.Contains(waitErr.Error(), "timed out waiting for notarization") {
		t.Fatalf("waitForNotarization() error = %v, want timed-out-waiting message", waitErr)
	}
	if !strings.Contains(waitErr.Error(), "notary is unavailable") {
		t.Fatalf("waitForNotarization() error = %v, want the last transient failure preserved", waitErr)
	}
}

func TestWaitForNotarizationReportsCancellationSeparatelyFromTimeout(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeNotaryStatus(t, w, asc.NotaryStatusInProgress)
	})
	client := newNotarizationTestClientWithHTTPClient(t, &http.Client{Transport: notaryRoundTripper(func(req *http.Request) (*http.Response, error) {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response.Result(), nil
	})}, asc.NotaryBaseURL)

	var waitErr error
	captureNotarizationStderr(t, func(d *shared.Deps) {
		synctest.Test(t, func(*testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				time.Sleep(20 * time.Millisecond)
				cancel()
			}()
			defer cancel()

			_, waitErr = waitForNotarization(ctx, d, client, testNotarizationSubmissionID, 5*time.Millisecond)
		})
	})

	if waitErr == nil {
		t.Fatal("waitForNotarization() error = nil, want cancellation failure")
	}
	if !strings.Contains(waitErr.Error(), "canceled while waiting for notarization") {
		t.Fatalf("waitForNotarization() error = %v, want cancellation message", waitErr)
	}
	if strings.Contains(waitErr.Error(), "timed out") {
		t.Fatalf("waitForNotarization() error = %v, cancellation must not be reported as a timeout", waitErr)
	}
}

func TestWaitForNotarizationHonorsRetryAfterBeyondRequestTimeout(t *testing.T) {
	t.Setenv("ASC_MAX_RETRIES", "3")
	t.Setenv("ASC_TIMEOUT", "30s")

	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var requestTimes []time.Duration
		client := newNotarizationTestClientWithHTTPClient(t, &http.Client{Transport: notaryRoundTripper(func(req *http.Request) (*http.Response, error) {
			requestTimes = append(requestTimes, time.Since(start))
			response := httptest.NewRecorder()
			if len(requestTimes) == 1 {
				response.Header().Set("Retry-After", "120")
				response.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(response, "slow down")
			} else {
				writeNotaryStatus(t, response, asc.NotaryStatusAccepted)
			}
			return response.Result(), nil
		})}, asc.NotaryBaseURL)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		var waitErr error
		captureNotarizationStderr(t, func(d *shared.Deps) {
			_, waitErr = waitForNotarization(ctx, d, client, testNotarizationSubmissionID, 15*time.Second)
		})
		if waitErr != nil {
			t.Fatalf("waitForNotarization() error = %v", waitErr)
		}
		if len(requestTimes) != 2 || requestTimes[1] < 120*time.Second {
			t.Fatalf("status requests at %v, want exactly one more after the 120s Retry-After", requestTimes)
		}
	})
}

// newSubmitWaitCommand returns a submit command whose upload succeeds and
// whose status checks are answered by status.
func newSubmitWaitCommand(t *testing.T, status http.HandlerFunc) *ffcli.Command {
	t.Helper()
	previousProfile := shared.SelectedProfile()
	shared.SetSelectedProfile("OtherTeam")
	t.Cleanup(func() { shared.SetSelectedProfile(previousProfile) })
	archivePath := filepath.Join(t.TempDir(), "Demo.zip")
	if err := os.WriteFile(archivePath, []byte("archive"), 0o600); err != nil {
		t.Fatalf("write archive: %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(asc.NotarySubmissionResponse{
				Data: asc.NotarySubmissionResponseData{
					Type: "newSubmissions",
					ID:   testNotarizationSubmissionID,
					Attributes: asc.NotarySubmissionResponseAttributes{
						AwsAccessKeyID:     "access-key",
						AwsSecretAccessKey: "secret-key",
						AwsSessionToken:    "session-token",
						Bucket:             "notary-bucket",
						Object:             "notary-object",
					},
				},
			})
			return
		}
		status(w, req)
	}))
	t.Cleanup(server.Close)
	client := newNotarizationTestClient(t, server)

	originalTransport := http.DefaultClient.Transport
	http.DefaultClient.Transport = notaryRoundTripper(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody, Request: req}, nil
	})
	t.Cleanup(func() { http.DefaultClient.Transport = originalTransport })

	cmd := submitCommand(newNotarizationTestDeps(func() (*asc.Client, error) { return client, nil }))
	if err := cmd.FlagSet.Parse([]string{"--file", archivePath, "--wait", "--timeout", "1h"}); err != nil {
		t.Fatalf("parse command: %v", err)
	}
	return cmd
}

func TestNotarizationSubmitWaitTimeoutNamesTheSubmission(t *testing.T) {
	cmd := newSubmitWaitCommand(t, func(w http.ResponseWriter, _ *http.Request) {
		// A Retry-After past --timeout ends the wait without a real delay.
		w.Header().Set("Retry-After", "7200")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	err := cmd.Exec(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for notarization") {
		t.Fatalf("submit error = %v, want a wait timeout", err)
	}
	if want := "asc --profile OtherTeam notarization status --id " + testNotarizationSubmissionID; !strings.Contains(err.Error(), want) {
		t.Fatalf("submit error = %v, want it to name %q", err, want)
	}
	if strings.Contains(err.Error(), "rerun") {
		t.Fatalf("submit error = %v, must not suggest submitting the file again", err)
	}
}

func TestNotarizationSubmitWaitRejectionNamesTheLog(t *testing.T) {
	cmd := newSubmitWaitCommand(t, func(w http.ResponseWriter, _ *http.Request) {
		writeNotaryStatus(t, w, asc.NotaryStatusInvalid)
	})
	err := cmd.Exec(context.Background(), nil)
	if diagnostic, _ := shared.DiagnosticFromError(err); diagnostic.Code != shared.DiagnosticStateNotReady {
		t.Fatalf("submit error = %v, diagnostic = %+v; want %s", err, diagnostic, shared.DiagnosticStateNotReady)
	}
	hinted, ok := errors.AsType[*shared.HintedError](err)
	if want := "asc --profile OtherTeam notarization log --id " + testNotarizationSubmissionID + " --fetch"; !ok || !strings.Contains(hinted.Hint, want) {
		t.Fatalf("submit error = %v, want a hint with %q", err, want)
	}
	if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "asc notarization log --id SUBMISSION_ID --fetch") {
		t.Fatalf("JSON hint = %q, want the log command", hint)
	}
}

// expiringContext reports an expired deadline once its parent is canceled, so
// a test decides exactly when the wait deadline passes.
type expiringContext struct {
	context.Context
}

func (c expiringContext) Err() error {
	if c.Context.Err() != nil {
		return context.DeadlineExceeded
	}
	return nil
}

func writeNotaryStatus(t *testing.T, w http.ResponseWriter, status asc.NotarySubmissionStatus) {
	t.Helper()

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(asc.NotarySubmissionStatusResponse{
		Data: asc.NotarySubmissionStatusData{
			ID:   testNotarizationSubmissionID,
			Type: "submissions",
			Attributes: asc.NotarySubmissionStatusAttributes{
				Status: status,
				Name:   "Demo.zip",
			},
		},
	}); err != nil {
		t.Errorf("encode notary status response: %v", err)
	}
}

func captureNotarizationStderr(t *testing.T, fn func(d *shared.Deps)) string {
	t.Helper()

	d := newNotarizationTestDeps(nil)
	fn(d)
	return d.IO.ErrOut.(*bytes.Buffer).String()
}
