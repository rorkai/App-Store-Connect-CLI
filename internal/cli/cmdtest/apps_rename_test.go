package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

func TestAppsRenameValidatesRequiredFlagsBeforeClient(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "missing app", args: []string{"--locale", "en-US", "--name", "New Name"}, wantStderr: "Error: --app is required (or set ASC_APP_ID)\n"},
		{name: "blank app", args: []string{"--app", "   ", "--locale", "en-US", "--name", "New Name"}, wantStderr: "Error: --app must not be empty\n"},
		{name: "missing locale", args: []string{"--app", "100000001", "--name", "New Name"}, wantStderr: "Error: --locale is required\n"},
		{name: "missing name", args: []string{"--app", "100000001", "--locale", "en-US"}, wantStderr: "Error: --name is required\n"},
		{name: "invalid locale", args: []string{"--app", "100000001", "--locale", "not_a_locale", "--name", "New Name"}, wantStderr: "Error: invalid locale \"not_a_locale\": must match pattern like en or en-US\n"},
		{name: "name too long", args: []string{"--app", "100000001", "--locale", "en-US", "--name", strings.Repeat("x", validation.LimitName+1)}, wantStderr: fmt.Sprintf("Error: --name is %d characters; App Store Connect allows at most %d. Remove at least 1 character.\n", validation.LimitName+1, validation.LimitName)},
		{name: "Unicode name too long", args: []string{"--app", "100000001", "--locale", "ja", "--name", strings.Repeat("名", validation.LimitName+1)}, wantStderr: fmt.Sprintf("Error: --name is %d characters; App Store Connect allows at most %d. Remove at least 1 character.\n", validation.LimitName+1, validation.LimitName)},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clientFactoryCalls := 0
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) {
				clientFactoryCalls++
				return nil, errors.New("client should not be created")
			}))

			stdout, stderr, runErr := runAppsRename(t, test.args...)
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("run error = %v, want usage error", runErr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.HasPrefix(stderr, test.wantStderr) {
				t.Fatalf("stderr = %q, want prefix %q", stderr, test.wantStderr)
			}
			if strings.Count(stderr, strings.TrimSpace(test.wantStderr)) != 1 {
				t.Fatalf("stderr contains duplicate diagnostic: %q", stderr)
			}
			if clientFactoryCalls != 0 {
				t.Fatalf("client factory calls = %d, want 0", clientFactoryCalls)
			}
		})
	}
}

func TestAppsRenameWritesLocalizationAndRendersResult(t *testing.T) {
	updateSteps := func(locale string) []appsRenameHTTPStep {
		return []appsRenameHTTPStep{
			appInfoOwnershipStep(),
			{
				method:       http.MethodGet,
				uri:          "/v1/appInfos/info-1/appInfoLocalizations?filter%5Blocale%5D=" + locale + "&limit=200",
				responseBody: `{"data":[{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US","name":"Old Name"}}]}`,
			},
			{
				method:       http.MethodPatch,
				uri:          "/v1/appInfoLocalizations/loc-1",
				requestBody:  `{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"name":"New Name"}}}`,
				responseBody: `{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US","name":"New Name"}}}`,
			},
		}
	}

	tests := []struct {
		name  string
		steps []appsRenameHTTPStep
		args  []string
		check func(t *testing.T, stdout string)
	}{
		{
			name:  "updates existing localization as json",
			steps: updateSteps("en-US"),
			args:  []string{"--name", "New Name", "--app-info", "info-1", "--locale", "en-US", "--app", "100000001", "--output", "json"},
			check: func(t *testing.T, stdout string) {
				var got asc.AppRenameResult
				if err := json.Unmarshal([]byte(stdout), &got); err != nil {
					t.Fatalf("decode output %q: %v", stdout, err)
				}
				if got.AppID != "100000001" || got.AppInfoID != "info-1" || got.Locale != "en-US" || got.Name != "New Name" || got.Action != "update" || got.LocalizationID != "loc-1" {
					t.Fatalf("unexpected result: %+v", got)
				}
			},
		},
		{
			name: "creates missing localization as table",
			steps: []appsRenameHTTPStep{
				appInfoOwnershipStep(),
				{
					method:       http.MethodGet,
					uri:          "/v1/appInfos/info-1/appInfoLocalizations?filter%5Blocale%5D=fr-FR&limit=200",
					responseBody: `{"data":[]}`,
				},
				{
					method:       http.MethodPost,
					uri:          "/v1/appInfoLocalizations",
					status:       http.StatusCreated,
					requestBody:  `{"data":{"type":"appInfoLocalizations","attributes":{"locale":"fr-FR","name":"Nouveau nom"},"relationships":{"appInfo":{"data":{"type":"appInfos","id":"info-1"}}}}}`,
					responseBody: `{"data":{"type":"appInfoLocalizations","id":"loc-created","attributes":{"locale":"fr-FR","name":"Nouveau nom"}}}`,
				},
			},
			args: []string{"--app", "100000001", "--locale", "fr-FR", "--name", "Nouveau nom", "--app-info", "info-1", "--output", "table"},
			check: func(t *testing.T, stdout string) {
				for _, value := range []string{"App ID", "App Info ID", "Locale", "Name", "Action", "Localization ID", "100000001", "info-1", "fr-FR", "Nouveau nom", "create", "loc-created"} {
					if !strings.Contains(stdout, value) {
						t.Fatalf("table output missing %q: %s", value, stdout)
					}
				}
			},
		},
		{
			name:  "renders markdown",
			steps: updateSteps("en-US"),
			args:  []string{"--app", "100000001", "--app-info", "info-1", "--locale", "en-US", "--name", "New Name", "--output", "markdown"},
			check: func(t *testing.T, stdout string) {
				for _, value := range []string{"| App ID", "| 100000001", "New Name", "update", "loc-1"} {
					if !strings.Contains(stdout, value) {
						t.Fatalf("markdown output missing %q: %s", value, stdout)
					}
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, runErr := runAppsRenameWithServer(t, test.steps, test.args...)
			if runErr != nil {
				t.Fatalf("run error: %v (stderr=%q)", runErr, stderr)
			}
			if stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			test.check(t, stdout)
		})
	}
}

func TestAppsRenameFailsBeforeMutation(t *testing.T) {
	localizationLookup := func(status int, body string) []appsRenameHTTPStep {
		return []appsRenameHTTPStep{
			appInfoOwnershipStep(),
			{
				method:       http.MethodGet,
				uri:          "/v1/appInfos/info-1/appInfoLocalizations?filter%5Blocale%5D=en-US&limit=200",
				status:       status,
				responseBody: body,
			},
		}
	}

	tests := []struct {
		name      string
		appInfoID string
		steps     []appsRenameHTTPStep
		wantError []string
	}{
		{
			name:      "API error",
			appInfoID: "info-1",
			steps:     localizationLookup(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","code":"ENTITY_ERROR.ATTRIBUTE.INVALID","title":"Invalid Attribute","detail":"The app info cannot be edited."}]}`),
			wantError: []string{"apps rename", "The app info cannot be edited"},
		},
		{
			name:      "app info owned by another app",
			appInfoID: "info-foreign",
			steps: []appsRenameHTTPStep{{
				method:       http.MethodGet,
				uri:          "/v1/appInfos/info-foreign?include=app",
				responseBody: `{"data":{"type":"appInfos","id":"info-foreign","relationships":{"app":{"data":{"type":"apps","id":"100000002"}}}},"included":[{"type":"apps","id":"100000002"}]}`,
			}},
			wantError: []string{`app info "info-foreign" belongs to app "100000002", not "100000001"`},
		},
		{
			name:      "multiple localizations",
			appInfoID: "info-1",
			steps: localizationLookup(0, `{"data":[
				{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US"}},
				{"type":"appInfoLocalizations","id":"loc-2","attributes":{"locale":"en-US"}}
			]}`),
			wantError: []string{`2 app info localizations match locale "en-US":`},
		},
		{
			name:      "empty localization id",
			appInfoID: "info-1",
			steps:     localizationLookup(0, `{"data":[{"type":"appInfoLocalizations","id":"","attributes":{"locale":"en-US"}}]}`),
			wantError: []string{"localization id is empty"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, _, runErr := runAppsRenameWithServer(
				t, test.steps,
				"--app", "100000001", "--app-info", test.appInfoID, "--locale", "en-US", "--name", "New Name",
			)
			if runErr == nil {
				t.Fatalf("run error = nil, want %q", test.wantError)
			}
			for _, want := range test.wantError {
				if !strings.Contains(runErr.Error(), want) {
					t.Fatalf("run error = %v, want %q", runErr, want)
				}
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
		})
	}
}

type appsRenameHTTPStep struct {
	method       string
	uri          string
	requestBody  string
	responseBody string
	status       int
}

func appInfoOwnershipStep() appsRenameHTTPStep {
	const (
		appID     = "100000001"
		appInfoID = "info-1"
	)
	return appsRenameHTTPStep{
		method:       http.MethodGet,
		uri:          "/v1/appInfos/" + appInfoID + "?include=app",
		responseBody: fmt.Sprintf(`{"data":{"type":"appInfos","id":%q,"relationships":{"app":{"data":{"type":"apps","id":%q}}}},"included":[{"type":"apps","id":%q}]}`, appInfoID, appID, appID),
	}
}

func runAppsRenameWithServer(t *testing.T, steps []appsRenameHTTPStep, args ...string) (string, string, error) {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if requestCount >= len(steps) {
			t.Errorf("unexpected request %d: %s %s", requestCount+1, req.Method, req.URL.RequestURI())
			http.Error(w, "unexpected request", http.StatusInternalServerError)
			return
		}
		step := steps[requestCount]
		requestCount++
		if req.Method != step.method || req.URL.RequestURI() != step.uri {
			t.Errorf("request %d = %s %s, want %s %s", requestCount, req.Method, req.URL.RequestURI(), step.method, step.uri)
		}
		if !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer ") {
			t.Errorf("request %d is missing bearer authorization", requestCount)
		}
		if step.requestBody != "" {
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Errorf("read request body: %v", err)
			} else if strings.TrimSpace(string(body)) != step.requestBody {
				t.Errorf("request body = %s, want %s", body, step.requestBody)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		status := step.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, step.responseBody)
	}))
	t.Cleanup(server.Close)

	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse test server URL: %v", err)
	}
	transport := server.Client().Transport
	client, err := asc.NewClientWithHTTPClient(
		os.Getenv("ASC_KEY_ID"),
		os.Getenv("ASC_ISSUER_ID"),
		os.Getenv("ASC_PRIVATE_KEY_PATH"),
		&http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = serverURL.Scheme
			cloned.URL.Host = serverURL.Host
			return transport.RoundTrip(cloned)
		})},
	)
	if err != nil {
		t.Fatalf("create test client: %v", err)
	}
	t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

	stdout, stderr, runErr := runAppsRename(t, args...)
	if requestCount != len(steps) {
		t.Errorf("request count = %d, want %d", requestCount, len(steps))
	}
	return stdout, stderr, runErr
}

func runAppsRename(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := RootCommand("1.2.3")
	root.FlagSet.SetOutput(io.Discard)

	var runErr error
	stdout, stderr := captureOutput(t, func() {
		parseArgs := append([]string{"apps", "rename"}, args...)
		if err := root.Parse(parseArgs); err != nil {
			t.Fatalf("parse error: %v", err)
		}
		runErr = root.Run(context.Background())
	})
	return stdout, stderr, runErr
}
