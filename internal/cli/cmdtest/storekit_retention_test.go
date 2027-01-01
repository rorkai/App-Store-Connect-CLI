package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

func TestStoreKitRetentionMessagingCommandTree(t *testing.T) {
	root := RootCommand("1.2.3")
	paths := [][]string{
		{"storekit", "auth", "login"},
		{"storekit", "auth", "status"},
		{"storekit", "auth", "switch"},
		{"storekit", "auth", "doctor"},
		{"storekit", "auth", "logout"},
		{"storekit", "retention-messaging", "images", "list"},
		{"storekit", "retention-messaging", "images", "upload"},
		{"storekit", "retention-messaging", "images", "delete"},
		{"storekit", "retention-messaging", "messages", "list"},
		{"storekit", "retention-messaging", "messages", "upload"},
		{"storekit", "retention-messaging", "messages", "delete"},
		{"storekit", "retention-messaging", "defaults", "view"},
		{"storekit", "retention-messaging", "defaults", "set"},
		{"storekit", "retention-messaging", "defaults", "delete"},
		{"storekit", "retention-messaging", "endpoint", "view"},
		{"storekit", "retention-messaging", "endpoint", "set"},
		{"storekit", "retention-messaging", "endpoint", "delete"},
		{"storekit", "retention-messaging", "performance", "start"},
		{"storekit", "retention-messaging", "performance", "view"},
		{"storekit", "retention-messaging", "performance", "wait"},
	}
	for _, path := range paths {
		if findSubcommand(root, path...) == nil {
			t.Errorf("missing command path %s", strings.Join(path, " "))
		}
	}
}

func TestStoreKitMessagesListSuccess(t *testing.T) {
	setupStoreKitAuth(t)
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Host != "api.storekit-sandbox.apple.com" || req.URL.Path != "/inApps/v1/messaging/message/list" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		if !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer ") {
			t.Fatalf("missing bearer token: %q", req.Header.Get("Authorization"))
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(
				`{"messageIdentifiers":[{"messageIdentifier":"33333333-3333-4333-8333-333333333333","messageState":"APPROVED"}]}`,
			)),
		}, nil
	})

	stdout, stderr, err := runRootWithHTTPTransport(t, unexpectedStoreKitASCClient(t), transport, "storekit", "retention-messaging", "messages", "list", "--environment", "sandbox", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q", stderr)
	}
	var response struct {
		Messages []struct {
			Identifier string `json:"messageIdentifier"`
			State      string `json:"messageState"`
		} `json:"messageIdentifiers"`
	}
	if err := json.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatalf("invalid JSON output %q: %v", stdout, err)
	}
	if len(response.Messages) != 1 || response.Messages[0].State != "APPROVED" {
		t.Fatalf("response = %#v", response)
	}
}

func TestStoreKitAuthLoginStoresDedicatedProfile(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	keyPath := filepath.Join(t.TempDir(), "SubscriptionKey.p8")
	writeECDSAPEM(t, keyPath)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")

	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)
	stdout, stderr := captureOutput(t, func() {
		if err := root.Parse([]string{
			"storekit", "auth", "login", "--name", " Retention ",
			"--key-id", " STOREKIT_KEY ", "--issuer-id", " STOREKIT_ISSUER ",
			"--private-key", " " + keyPath + " ", "--bundle-id", " com.example.app ",
			"--bypass-keychain",
		}); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		if err := root.Run(context.Background()); err != nil {
			t.Fatalf("run error: %v", err)
		}
	})
	if stderr != "" || !strings.Contains(stdout, "Successfully registered StoreKit API key") {
		t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
	}
	cfg, err := config.LoadAt(configPath)
	if err != nil {
		t.Fatalf("LoadAt() error = %v", err)
	}
	if cfg.StoreKit.DefaultKeyName != "Retention" || len(cfg.StoreKit.Keys) != 1 || cfg.StoreKit.Keys[0].BundleID != "com.example.app" {
		t.Fatalf("StoreKit config = %#v", cfg.StoreKit)
	}
	if len(cfg.Keys) != 0 {
		t.Fatalf("App Store Connect credentials changed: %#v", cfg.Keys)
	}
}

func TestStoreKitAuthStatusValidatesEnvironmentCredentials(t *testing.T) {
	setupStoreKitAuth(t)
	requests := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"messageIdentifiers":[]}`)),
		}, nil
	})

	stdout, stderr, err := runRootWithHTTPTransport(t, unexpectedStoreKitASCClient(t), transport, "storekit", "auth", "status", "--validate", "--environment", "sandbox", "--output", "json")
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" || requests != 1 {
		t.Fatalf("stderr=%q requests=%d", stderr, requests)
	}
	if !strings.Contains(stdout, `"name":"environment"`) || strings.Contains(stdout, "PRIVATE KEY") || strings.Contains(stdout, "SubscriptionKey.p8") {
		t.Fatalf("unsafe or incomplete status output: %q", stdout)
	}
}

func TestStoreKitMessagesUploadSuccess(t *testing.T) {
	setupStoreKitAuth(t)
	messagePath := filepath.Join(t.TempDir(), "message.json")
	messageJSON := `{"header":"Stay with Example","body":"Keep everything you have unlocked."}`
	if err := os.WriteFile(messagePath, []byte(messageJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPut || req.URL.Path != "/inApps/v1/messaging/message/33333333-3333-4333-8333-333333333333" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if payload["header"] != "Stay with Example" {
			t.Fatalf("payload = %#v", payload)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})

	stdout, stderr, err := runRootWithHTTPTransport(
		t, unexpectedStoreKitASCClient(t), transport,
		"storekit", "retention-messaging", "messages", "upload",
		"--message-id", "33333333-3333-4333-8333-333333333333",
		"--file", messagePath, "--environment", "sandbox", "--output", "json",
	)
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q", stderr)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid JSON output %q: %v", stdout, err)
	}
	if result["success"] != true || result["action"] != "uploaded" {
		t.Fatalf("result = %#v", result)
	}
}

func TestStoreKitPerformanceWaitReturnsErrorForFailedTest(t *testing.T) {
	setupStoreKitAuth(t)
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/inApps/v1/messaging/performanceTest/result/request-1" {
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"result":"FAIL","successRate":90,"numPending":0}`)),
		}, nil
	})

	stdout, stderr, runErr := runRootWithHTTPTransport(
		t, unexpectedStoreKitASCClient(t), transport,
		"storekit", "retention-messaging", "performance", "wait",
		"--request-id", "request-1", "--environment", "sandbox", "--output", "json",
	)
	if runErr == nil || !strings.Contains(runErr.Error(), `performance test "request-1" failed`) {
		t.Fatalf("run error = %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("stderr=%q", stderr)
	}
	assertJSONEqual(t, stdout, map[string]any{"numPending": float64(0), "requestId": "request-1", "result": "FAIL", "successRate": float64(90)})
}

// The test is already running at Apple once it was started, so a temporary
// error must not end the wait, and an ended wait must say how to continue it.
func TestStoreKitPerformanceStartWaitSurvivesTemporaryErrors(t *testing.T) {
	const pending = `{"result":"PENDING"}`
	response := func(status int, body string, header http.Header) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	tests := []struct {
		name    string
		check   func(number int) (*http.Response, error)
		wantErr string
	}{
		{name: "temporary errors", check: func(number int) (*http.Response, error) {
			switch number {
			case 1:
				return response(http.StatusTooManyRequests, `{"errorCode":4290000,"errorMessage":"Rate limit exceeded."}`, http.Header{"Retry-After": {strconv.FormatInt(time.Now().Add(2*time.Minute).UnixMilli(), 10)}})
			case 2:
				return response(http.StatusServiceUnavailable, ``, http.Header{})
			case 3:
				return nil, io.ErrUnexpectedEOF
			default:
				return response(http.StatusOK, `{"result":"PASS"}`, http.Header{})
			}
		}},
		{name: "refused", wantErr: "StoreKit API HTTP 401", check: func(int) (*http.Response, error) {
			return response(http.StatusUnauthorized, ``, http.Header{})
		}},
		{name: "timeout", wantErr: "timed out", check: func(int) (*http.Response, error) {
			return response(http.StatusOK, pending, http.Header{})
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setupStoreKitAuth(t)
			t.Setenv("ASC_MAX_RETRIES", "0")
			var checks []time.Time
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodPost {
					return response(http.StatusOK, `{"config":{"totalRequests":1},"requestId":"request-1"}`, http.Header{})
				}
				if req.URL.Path != "/inApps/v1/messaging/performanceTest/result/request-1" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				checks = append(checks, time.Now())
				return test.check(len(checks))
			})
			client := unexpectedStoreKitASCClient(t)
			var stdout string
			var err error
			synctest.Test(t, func(t *testing.T) {
				stdout, _, err = runRootWithHTTPTransport(t, client, transport,
					"storekit", "retention-messaging", "performance", "start",
					"--original-transaction-id", "2000000000000000", "--bundle-id", "com.example.other",
					"--environment", "sandbox", "--wait", "--output", "json",
				)
			})
			if test.wantErr == "" {
				if err != nil || !strings.Contains(stdout, `"result":"PASS"`) {
					t.Fatalf("stdout = %q, error = %v, want the finished test", stdout, err)
				}
				if waited := checks[1].Sub(checks[0]); waited < 119*time.Second {
					t.Fatalf("checked again %s after a rate limit of 2m", waited)
				}
				return
			}

			if err == nil || !strings.Contains(err.Error(), test.wantErr) || !strings.Contains(err.Error(), `"request-1"`) {
				t.Fatalf("error = %v, want %q for request-1", err, test.wantErr)
			}
			if !strings.Contains(stdout, `"requestId":"request-1"`) {
				t.Fatalf("stdout = %q, want the start receipt", stdout)
			}
			_, command, _ := strings.Cut(errorHint(err), "`asc ")
			command, _, ok := strings.Cut(command, "`")
			if !ok || !strings.Contains(command, "--bundle-id com.example.other") {
				t.Fatalf("hint = %q, want the command that continues the wait", errorHint(err))
			}
			finished := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Path != "/inApps/v1/messaging/performanceTest/result/request-1" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
				}
				return response(http.StatusOK, `{"result":"PASS"}`, http.Header{})
			})
			if _, _, err := runRootWithHTTPTransport(t, client, finished, strings.Fields(command)...); err != nil {
				t.Fatalf("printed command %q failed: %v", command, err)
			}
		})
	}
}

func TestStoreKitInvalidValuesAreUsageErrors(t *testing.T) {
	t.Setenv("ASC_STOREKIT_ENVIRONMENT", "")
	t.Setenv("ASC_STOREKIT_KEY_ID", "")
	t.Setenv("ASC_STOREKIT_ISSUER_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing environment",
			args:    []string{"storekit", "retention-messaging", "messages", "list"},
			wantErr: "--environment is required (or set ASC_STOREKIT_ENVIRONMENT)",
		},
		{
			name:    "delete without confirm",
			args:    []string{"storekit", "retention-messaging", "messages", "delete", "--message-id", "33333333-3333-4333-8333-333333333333", "--environment", "sandbox"},
			wantErr: "--confirm is required",
		},
		{
			name:    "environment",
			args:    []string{"storekit", "retention-messaging", "messages", "list", "--environment", "staging"},
			wantErr: "environment must be one of: production, sandbox",
		},
		{
			name:    "image size",
			args:    []string{"storekit", "retention-messaging", "images", "upload", "--image-id", "11111111-1111-4111-8111-111111111111", "--file", "unused.png", "--image-size", "small", "--environment", "sandbox"},
			wantErr: "--image-size must be one of: FULL_SIZE, UNIVERSAL_ASSET, BULLET_POINT",
		},
		{
			name:    "endpoint URL",
			args:    []string{"storekit", "retention-messaging", "endpoint", "set", "--url", "http://example.com", "--environment", "sandbox"},
			wantErr: "--url must be an absolute HTTPS URL",
		},
		{
			name:    "poll interval",
			args:    []string{"storekit", "retention-messaging", "performance", "wait", "--request-id", "request-1", "--interval", "1s", "--environment", "sandbox"},
			wantErr: "--interval must be at least 10s",
		},
		{
			name:    "performance production",
			args:    []string{"storekit", "retention-messaging", "performance", "view", "--request-id", "request-1", "--environment", "production"},
			wantErr: "performance tests require --environment sandbox",
		},
		{
			name:    "start interval without wait",
			args:    []string{"storekit", "retention-messaging", "performance", "start", "--original-transaction-id", "2000000000000000", "--interval", "20s", "--environment", "sandbox"},
			wantErr: "--interval and --timeout require --wait",
		},
		{
			name: "auth login environment without network",
			args: []string{
				"storekit", "auth", "login", "--name", "Retention", "--key-id", "KEY",
				"--issuer-id", "ISSUER", "--private-key", "unused.p8", "--bundle-id", "com.example.app",
				"--skip-validation", "--environment", "sandbox",
			},
			wantErr: "--environment requires --network",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertUsageExitWithDeps(t, unexpectedStoreKitASCClient(t), tt.args, tt.wantErr)
		})
	}
}

// unexpectedStoreKitASCClient fails the test when a storekit command asks for
// an App Store Connect client: StoreKit uses its own credentials.
func unexpectedStoreKitASCClient(t *testing.T) func() (*asc.Client, error) {
	return func() (*asc.Client, error) {
		t.Error("storekit asked for an App Store Connect client")
		return nil, errors.New("unexpected App Store Connect client")
	}
}

func setupStoreKitAuth(t *testing.T) {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "SubscriptionKey.p8")
	writeECDSAPEM(t, keyPath)
	t.Setenv("ASC_STOREKIT_KEY_ID", "STOREKIT_KEY")
	t.Setenv("ASC_STOREKIT_ISSUER_ID", "STOREKIT_ISSUER")
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY", "")
	t.Setenv("ASC_STOREKIT_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_STOREKIT_BUNDLE_ID", "com.example.app")
	t.Setenv("ASC_STOREKIT_PROFILE", "")
	t.Setenv("ASC_STOREKIT_STRICT_AUTH", "")
	t.Setenv("ASC_STOREKIT_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))
}
