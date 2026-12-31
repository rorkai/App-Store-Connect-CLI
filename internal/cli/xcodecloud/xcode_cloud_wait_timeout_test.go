package xcodecloud

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestXcodeCloudWaitsKeepContextCause(t *testing.T) {
	waits := map[string]func(context.Context) error{
		"status": func(ctx context.Context) error {
			return waitForBuildCompletion(ctx, &shared.Deps{IO: &shared.IO{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}}}, nil, "run-1", time.Millisecond, "json", false)
		},
		"doctor": func(ctx context.Context) error {
			_, err := waitForBuildRunForDoctor(ctx, nil, "run-1", time.Millisecond, &bytes.Buffer{})
			return err
		},
	}
	for name, wait := range waits {
		t.Run(name+" deadline", func(t *testing.T) {
			ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			defer cancel()
			err := wait(ctx)
			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "--timeout") {
				t.Fatalf("error = %v, want wrapped deadline that names --timeout", err)
			}
		})
		t.Run(name+" canceled", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := wait(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v, want wrapped cancellation", err)
			}
		})
	}
}

func TestXcodeCloudWaitTimeoutOnUnfinishedRunIsNotReady(t *testing.T) {
	const running = `{"data":{"type":"ciBuildRuns","id":"run-1","attributes":{"executionProgress":"RUNNING"}}}`
	for _, tc := range []struct {
		name     string
		answer   func(*http.Request) (*http.Response, error)
		notReady bool
	}{
		{"run still running", asctest.JSON(http.StatusOK, running), true},
		{"no status read", func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "0")
			synctest.Test(t, func(t *testing.T) {
				reg := asctest.NewRegistry(t)
				for range 2 {
					reg.Register(asctest.GET("/v1/ciBuildRuns/run-1"), tc.answer)
				}
				client := newDoctorLogTestClient(t, reg)
				d := shared.DefaultDeps()
				d.IO.ErrOut = &bytes.Buffer{}
				d.Client = func() (*asc.Client, error) { return client, nil }
				err := newXcodeCloudStatusCommand(d).ParseAndRun(t.Context(), []string{"--run-id", "run-1", "--wait", "--poll-interval", "40s", "--timeout", "1m"})
				diagnostic, _ := shared.DiagnosticFromError(err)
				if got := diagnostic.Code == shared.DiagnosticStateNotReady; got != tc.notReady || !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("error = %v, diagnostic = %q, want state_not_ready %v", err, diagnostic.Code, tc.notReady)
				}
			})
		})
	}
}

func TestXcodeCloudStatusRecovery(t *testing.T) {
	expired, cancel := context.WithDeadline(t.Context(), time.Time{})
	defer cancel()
	canceled, stop := context.WithCancel(t.Context())
	stop()
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		cause error
		want  string
	}{
		{"wait deadline", expired, context.DeadlineExceeded, "--timeout"},
		{"request deadline", t.Context(), context.DeadlineExceeded, "ASC_TIMEOUT"},
		{"truncated response", t.Context(), io.ErrUnexpectedEOF, "HTTPS_PROXY"},
		{"canceled", canceled, context.Canceled, "canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_MAX_RETRIES", "0")
			reg := asctest.NewRegistry(t)
			for range asc.DefaultMaxConsecutivePollFailures + 1 {
				if tc.ctx.Err() != nil {
					break
				}
				reg.Register(asctest.GET("/v1/ciBuildRuns/run-1"), func(*http.Request) (*http.Response, error) {
					if errors.Is(tc.cause, io.ErrUnexpectedEOF) {
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(iotest.ErrReader(tc.cause))}, nil
					}
					return nil, tc.cause
				})
			}
			client := newDoctorLogTestClient(t, reg)
			d := shared.DefaultDeps()
			d.IO.ErrOut = &bytes.Buffer{}
			d.Client = func() (*asc.Client, error) { return client, nil }
			err := newXcodeCloudStatusCommand(d).ParseAndRun(tc.ctx, []string{"--run-id", "run-1", "--wait", "--poll-interval", "1ms"})
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if !errors.Is(err, tc.cause) || !ok || !strings.Contains(hinted.Hint, "asc xcode-cloud status --run-id run-1 --wait") {
				t.Fatalf("expected wrapped interruption and resumable status command, got %v", err)
			}
			hint := shared.JSONRecoveryHint(err)
			if !strings.Contains(hint, tc.want) || !strings.Contains(hint, "asc xcode-cloud status --run-id RUN_ID --wait") || strings.Contains(hint, "run-1") {
				t.Fatalf("JSON hint = %q, want %q and a redacted status command", hint, tc.want)
			}
		})
	}
}

func TestXcodeCloudStatusUnknownRunNamesRunID(t *testing.T) {
	for _, args := range [][]string{{"--run-id", "run-1"}, {"--run-id", "run-1", "--wait"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			reg := asctest.NewRegistry(t)
			reg.Register(asctest.GET("/v1/ciBuildRuns/run-1"), asctest.JSON(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'ciBuildRuns' with id 'run-1'"}]}`))
			client := newDoctorLogTestClient(t, reg)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			err := newXcodeCloudStatusCommand(d).ParseAndRun(t.Context(), args)
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !asc.IsNotFound(err) || !ok || diagnostic.Code != shared.DiagnosticResourceNotFound || diagnostic.Parameter != "--run-id" {
				t.Fatalf("error = %v, diagnostic = %+v, want not found classified on --run-id", err, diagnostic)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, "asc xcode-cloud build-runs list --workflow-id WORKFLOW_ID") {
				t.Fatalf("JSON hint = %q, want the command that lists build run IDs", hint)
			}
		})
	}
}
