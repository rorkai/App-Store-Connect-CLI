package subscriptions

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type subscriptionsRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn subscriptionsRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func newSubscriptionsReviewScreenshotTestDeps(t *testing.T, transport http.RoundTripper) (*shared.Deps, *bytes.Buffer) {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	if err := os.WriteFile(keyPath, []byte(introImportTestPrivateKeyPEM(t)), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	var stdout, stderr bytes.Buffer
	d := &shared.Deps{
		Client: func() (*asc.Client, error) {
			return asc.NewClientWithHTTPClient("KEY123", "issuer", keyPath, &http.Client{Transport: transport})
		},
		IO:        &shared.IO{Out: &stdout, ErrOut: &stderr},
		Timeout:   shared.ContextWithTimeout,
		LookupEnv: os.LookupEnv,
	}
	return d, &stdout
}

func TestSubscriptionsReviewScreenshotsViewBySubscriptionID(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	var gotPath string
	transport := subscriptionsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/appStoreReviewScreenshot" {
			gotPath = req.URL.Path
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-42","attributes":{"fileName":"shot.png"}}}`)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
	})

	d, stdout := newSubscriptionsReviewScreenshotTestDeps(t, transport)
	cmd := newSubscriptionsReviewScreenshotsGetCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	err := cmd.ParseAndRun(context.Background(), []string{"--subscription-id", "8000000001", "--output", "json"})
	if err != nil {
		t.Fatalf("ParseAndRun() error = %v", err)
	}
	if gotPath != "/v1/subscriptions/8000000001/appStoreReviewScreenshot" {
		t.Fatalf("GET path = %q, want /v1/subscriptions/8000000001/appStoreReviewScreenshot", gotPath)
	}
	if !strings.Contains(stdout.String(), `"id":"shot-42"`) {
		t.Fatalf("stdout = %q, want shot-42", stdout.String())
	}
}

func TestSubscriptionsReviewScreenshotsViewByProductIDWithApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	var gotScreenshotPath string
	transport := subscriptionsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/subscriptionGroups":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"subscriptionGroups","id":"grp-1","attributes":{"referenceName":"Pro"}}]}`)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionGroups/grp-1/subscriptions":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"subscriptions","id":"8000000001","attributes":{"name":"Pro Monthly","productId":"com.example.pro.monthly"}}]}`)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptions/8000000001/appStoreReviewScreenshot":
			gotScreenshotPath = req.URL.Path
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"data":{"type":"subscriptionAppStoreReviewScreenshots","id":"shot-99","attributes":{"fileName":"pro.png"}}}`)),
				Header:     http.Header{"Content-Type": []string{"application/json"}},
			}, nil
		default:
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}
	})

	d, stdout := newSubscriptionsReviewScreenshotTestDeps(t, transport)
	cmd := newSubscriptionsReviewScreenshotsGetCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	err := cmd.ParseAndRun(context.Background(), []string{"--app", "123456789", "--subscription-id", "com.example.pro.monthly", "--output", "json"})
	if err != nil {
		t.Fatalf("ParseAndRun() error = %v", err)
	}
	if gotScreenshotPath != "/v1/subscriptions/8000000001/appStoreReviewScreenshot" {
		t.Fatalf("GET path = %q, want /v1/subscriptions/8000000001/appStoreReviewScreenshot", gotScreenshotPath)
	}
	if !strings.Contains(stdout.String(), `"id":"shot-99"`) {
		t.Fatalf("stdout = %q, want shot-99", stdout.String())
	}
}

func TestSubscriptionsReviewScreenshotsViewConflictingSelectors(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantParam string
		wantErr   string
	}{
		{
			name:      "screenshot-id and subscription-id",
			args:      []string{"--screenshot-id", "SHOT_1", "--subscription-id", "8000000001"},
			wantParam: "--subscription-id",
			wantErr:   "--screenshot-id and --subscription-id are mutually exclusive",
		},
		{
			name:      "screenshot-id and app",
			args:      []string{"--screenshot-id", "SHOT_1", "--app", "123456789"},
			wantParam: "--app",
			wantErr:   "--app scopes --subscription-id; pass --app with --subscription-id, not with --screenshot-id",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, stderr := newSubscriptionsTestDeps()
			cmd := newSubscriptionsReviewScreenshotsGetCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)

			err := cmd.ParseAndRun(context.Background(), tc.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want flag.ErrHelp", err)
			}
			diagnostic, ok := shared.DiagnosticFromError(err)
			if !ok {
				t.Fatal("expected structured diagnostic")
			}
			if diagnostic.Code != shared.DiagnosticConflictingInput || diagnostic.Parameter != tc.wantParam {
				t.Fatalf("diagnostic = %+v, want code %q param %q", diagnostic, shared.DiagnosticConflictingInput, tc.wantParam)
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.wantErr)
			}
		})
	}
}
