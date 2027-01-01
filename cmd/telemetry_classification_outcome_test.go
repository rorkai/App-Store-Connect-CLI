package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/itunes"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func installWebOutcomeSession(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	resetReportFlags(t)
	tempDir := t.TempDir()
	t.Setenv("HOME", filepath.Join(tempDir, "home"))
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_WEB_MIN_REQUEST_INTERVAL", "0")
	t.Cleanup(webcmd.SetResolveWebSession(func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{
			ProviderID:       123,
			PublicProviderID: "provider-public",
			Client: &http.Client{
				Transport: metadataUsageRoundTripFunc(func(req *http.Request) (*http.Response, error) {
					rec := httptest.NewRecorder()
					handler.ServeHTTP(rec, req)
					return rec.Result(), nil
				}),
			},
		}, "cache", nil
	}))
}

func TestRunTelemetryClassificationNotFoundPaths(t *testing.T) {
	tests := []struct {
		name          string
		args          []string
		envAppID      string
		handler       http.HandlerFunc
		wantExit      int
		wantOutcome   telemetry.OutcomeKind
		wantParam     string
		wantStderrSub string
	}{
		{
			name: "builds test-notes update missing locale",
			args: []string{"builds", "test-notes", "update", "--build-id", "build-1", "--locale", "fr-FR", "--whats-new", "Updated"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.URL.Path {
				case "/v1/builds/build-1":
					fmt.Fprint(w, `{"data":{"type":"builds","id":"build-1","attributes":{"version":"42","processingState":"VALID"}}}`)
				case "/v1/betaBuildLocalizations":
					fmt.Fprint(w, `{"data":[],"links":{}}`)
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantParam:     "--locale",
			wantStderrSub: `asc builds test-notes create --build-id "build-1" --locale "fr-FR"`,
		},
		{
			name: "testflight testers add missing group",
			args: []string{"testflight", "testers", "add", "--app", "app-1", "--email", "tester@example.com", "--group", "Missing"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if req.URL.Path == "/v1/apps/app-1/betaGroups" {
					fmt.Fprint(w, `{"data":[{"type":"betaGroups","id":"group-1","attributes":{"name":"External"}}],"links":{}}`)
					return
				}
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantParam:     "--group",
			wantStderrSub: `group "Missing" not found`,
		},
		{
			// The missing name must be shown as it was typed.
			name: "testflight testers invite to a missing group named Budget Team",
			args: []string{"testflight", "testers", "invite", "--app", "app-1", "--email", "tester@example.com", "--group", "Budget Team"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/betaTesters"}}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantParam:     "--group",
			wantStderrSub: `testers invite: group "Budget Team" not found`,
		},
		{
			name: "testflight testers remove missing tester",
			args: []string{"testflight", "testers", "remove", "--app", "app-1", "--email", "absent@example.com", "--confirm"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/betaTesters"}}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeNotFound,
			wantParam:     "--email",
			wantStderrSub: `no tester found for "absent@example.com"`,
		},
		{
			name: "submit cancel submission 404",
			args: []string{"submit", "cancel", "--id", "missing-sub", "--confirm"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"missing reviewSubmissions"}]}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeNotFound,
			wantParam:     "--id",
			wantStderrSub: `no review submission found for ID "missing-sub"`,
		},
		{
			name: "submit status submission 404",
			args: []string{"submit", "status", "--id", "missing-sub"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"missing reviewSubmissions"}]}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeNotFound,
			wantParam:     "--id",
			wantStderrSub: `no review submission found for ID "missing-sub"`,
		},
		{
			name: "submit status version 404",
			args: []string{"submit", "status", "--version-id", "missing-ver"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found","detail":"missing appStoreVersions"}]}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeNotFound,
			wantParam:     "--version-id",
			wantStderrSub: `no version found for ID "missing-ver"`,
		},
		{
			name: "testflight groups list unknown app",
			args: []string{"testflight", "groups", "list", "--app", "999999999"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'apps' with id '999999999'"}]}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeNotFound,
			wantParam:     "--app",
			wantStderrSub: "Hint: No app with this ID is visible to this API key.",
		},
		{
			name:     "testflight groups list unknown app from ASC_APP_ID",
			args:     []string{"testflight", "groups", "list"},
			envAppID: "999999999",
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'apps' with id '999999999'"}]}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeNotFound,
			wantParam:     "",
			wantStderrSub: "Check --app, ASC_APP_ID, or app_id in your asc config",
		},
		{
			name: "apps update unknown app ID",
			args: []string{"apps", "update", "--id", "999999999", "--primary-locale", "en-US"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'apps' with id '999999999'"}]}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeNotFound,
			wantParam:     "",
			wantStderrSub: "Hint: No app with this ID is visible to this API key. Check the ID and that the key belongs to the app's team",
		},
		{
			name: "apps ci-product view without Xcode Cloud",
			args: []string{"apps", "ci-product", "view", "--id", "123456789"},
			handler: func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'apps' with id '123456789'"}]}`)
			},
			wantExit:      ExitNotFound,
			wantOutcome:   telemetry.OutcomeNotFound,
			wantParam:     "",
			wantStderrSub: "Hint: Either this app has no Xcode Cloud product yet",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", test.envAppID)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			server := httptest.NewServer(test.handler)
			defer server.Close()
			useOutcomeTestClient(t, server.URL)
			gotExit, gotContext := captureOutcomeTelemetry(t)

			var code int
			stdout, stderr := captureCommandOutput(t, func() {
				code = Run(test.args, "7.14.0")
			})
			if code != test.wantExit {
				t.Fatalf("exit code = %d, want %d; stderr=%q", code, test.wantExit, stderr)
			}
			if stdout != "" || !strings.Contains(stderr, test.wantStderrSub) {
				t.Fatalf("stdout=%q stderr=%q, want stderr containing %q", stdout, stderr, test.wantStderrSub)
			}
			assertOutcome(t, *gotExit, *gotContext, test.wantExit, test.wantOutcome, shared.DiagnosticResourceNotFound, test.wantParam)
		})
	}
}

func TestRunTelemetryClassificationScreenshotsInputs(t *testing.T) {
	resetReportFlags(t)
	tempDir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))

	missingPath := filepath.Join(tempDir, "does-not-exist")
	enRoot := filepath.Join(tempDir, "iphone")
	enDir := filepath.Join(enRoot, "en")
	if err := os.MkdirAll(enDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error: %v", err)
	}
	file := writeOutcomeReviewScreenshotPNG(t)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}
	if err := os.WriteFile(filepath.Join(enDir, "01-home.png"), data, 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	t.Run("screenshots validate missing path", func(t *testing.T) {
		resetReportFlags(t)
		gotExit, gotContext := captureOutcomeTelemetry(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"screenshots", "validate", "--path", missingPath, "--device-type", "IPHONE_67"}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, "screenshots validate:") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticFileNotFound, "--path")
	})

	t.Run("screenshots upload fanout invalid locale directory en", func(t *testing.T) {
		resetReportFlags(t)
		gotExit, gotContext := captureOutcomeTelemetry(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"screenshots", "upload", "--app", "123456789", "--version", "1.2.3", "--path", enRoot, "--device-type", "IPHONE_67"}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, `invalid locale directory "en"`) || !strings.Contains(stderr, "add --locale LOCALE") {
			t.Fatalf("stdout=%q stderr=%q, want --locale guidance for invalid locale directory en", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticInvalidInput, "--path")
	})
}

func TestRunSubscriptionImportMissingCSV(t *testing.T) {
	for _, command := range []string{"pricing prices", "offers introductory"} {
		t.Run(command, func(t *testing.T) {
			resetReportFlags(t)
			dir := t.TempDir()
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(dir, "config.json"))
			args := strings.Fields("--error-format=json subscriptions " + command + " import")
			exit, event := captureOutcomeTelemetry(t)
			stdout, stderr := captureCommandOutput(t, func() {
				Run(append(args, "--subscription-id", "123", "--input", filepath.Join(dir, "missing.csv"), "--dry-run"), "test")
			})
			var envelope struct{ Error jsonError }
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil || stdout != "" ||
				envelope.Error.Type != "file_not_found" || !strings.Contains(envelope.Error.Hint, "--input") || strings.Contains(stderr, "missing.csv") {
				t.Errorf("stdout=%q stderr=%q", stdout, stderr)
			}
			assertOutcome(t, *exit, *event, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticFileNotFound, "--input")
		})
	}
}

func TestRunAvailabilityEditAgreement(t *testing.T) {
	for _, verified := range []bool{false, true} {
		t.Run(fmt.Sprintf("verified=%t", verified), func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			const code = "FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED"
			var patches atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/apps/app-1/appAvailabilityV2":
					fmt.Fprint(w, `{"data":{"type":"appAvailabilities","id":"avail-1"}}`)
				case "GET /v2/appAvailabilities/avail-1/territoryAvailabilities":
					fmt.Fprintf(w, `{"data":[{"type":"territoryAvailabilities","id":"ta-1","attributes":{"available":%t},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{}}`, verified && patches.Load() > 0)
				case "PATCH /v1/territoryAvailabilities/ta-1":
					patches.Add(1)
					w.WriteHeader(http.StatusForbidden)
					fmt.Fprintf(w, `{"errors":[{"status":"403","code":%q,"title":"Forbidden","detail":"private-detail"}]}`, code)
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetAvailabilityClientFactory(func() (*asc.Client, error) { return client, nil }))
			exit, event := captureOutcomeTelemetry(t)
			stdout, stderr := captureCommandOutput(t, func() {
				Run([]string{"--error-format=json", "pricing", "availability", "edit", "--app", "app-1", "--available", "true", "--territory", "USA"}, "test")
			})
			if patches.Load() != 1 {
				t.Fatalf("PATCH count = %d", patches.Load())
			}
			if verified {
				if *exit != ExitSuccess || stdout == "" || stderr != "" {
					t.Fatalf("verified edit: exit=%d stdout=%q stderr=%q", *exit, stdout, stderr)
				}
				return
			}
			var envelope struct{ Error jsonError }
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("invalid JSON error: %v, stderr=%q", err, stderr)
			}
			if stdout != "" || envelope.Error.ExitCode != ExitError || envelope.Error.HTTPStatus != http.StatusForbidden ||
				!strings.Contains(envelope.Error.Hint, "Account Holder") || !strings.Contains(envelope.Error.Hint, "appstoreconnect.apple.com/agreements") || strings.Contains(stderr, "private-detail") {
				t.Errorf("stdout=%q stderr=%q", stdout, stderr)
			}
			if *exit != ExitError || event.OutcomeKind != telemetry.OutcomeAuthError || event.APIErrorCode != code || event.APIMethod != http.MethodPatch || event.APIPath != "/v1/territoryAvailabilities/ta-1" {
				t.Errorf("exit=%d event=%+v", *exit, *event)
			}
		})
	}
}

func TestRunAvailabilityEditPreflight(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code shared.DiagnosticCode
		flag string
		read string
	}{
		{"policy mismatch", []string{"--all-territories", "--available-in-new-territories", "false"}, shared.DiagnosticResourceConflict, "--available-in-new-territories", "asc pricing availability view"},
		{"missing territory", []string{"--territory", "USA"}, shared.DiagnosticResourceNotFound, "--territory", "asc pricing availability territory-availabilities"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.Method + " " + req.URL.Path {
				case "GET /v1/apps/app-1/appAvailabilityV2":
					fmt.Fprint(w, `{"data":{"type":"appAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":true}}}`)
				case "GET /v2/appAvailabilities/avail-1/territoryAvailabilities":
					fmt.Fprint(w, `{"data":[],"links":{}}`)
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetAvailabilityClientFactory(func() (*asc.Client, error) { return client, nil }))
			gotExit, gotContext := captureOutcomeTelemetry(t)
			args := []string{"--error-format=json", "pricing", "availability", "edit", "--app", "app-1", "--available", "true"}
			wantExit := ExitError
			if tc.code == shared.DiagnosticResourceNotFound {
				wantExit = ExitNotFound
			}
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(append(args, tc.args...), "7.14.0"); code != wantExit {
					t.Fatalf("exit code = %d, want %d", code, wantExit)
				}
			})
			var envelope struct{ Error jsonError }
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("invalid JSON error: %v, stderr=%q", err, stderr)
			}
			if stdout != "" || envelope.Error.Type != string(tc.code) || envelope.Error.ExitCode != wantExit ||
				!strings.Contains(envelope.Error.Hint, tc.read) || !strings.Contains(envelope.Error.Hint, tc.flag) {
				t.Errorf("stdout=%q stderr=%q", stdout, stderr)
			}
			assertOutcome(t, *gotExit, *gotContext, wantExit, telemetry.OutcomeExpectedNegative, tc.code, tc.flag)
		})
	}
}

func TestRunTelemetryClassificationStatePreflightErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		responses map[string]string
	}{
		{
			name: "iap pricing ppp without a price in the selected territory",
			args: []string{"iap", "pricing", "ppp", "--iap-id", "9000000001", "--base-price", "4.99", "--territory", "BRA", "--dry-run"},
			responses: map[string]string{
				"GET /v2/inAppPurchases/9000000001/iapPriceSchedule":          `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1"}}`,
				"GET /v1/inAppPurchasePriceSchedules/sched-1/baseTerritory":   `{"data":{"type":"territories","id":"USA"}}`,
				"GET /v1/inAppPurchasePriceSchedules/sched-1/automaticPrices": `{"data":[]}`,
				"GET /v1/inAppPurchasePriceSchedules/sched-1/manualPrices": `{"data":[{"type":"inAppPurchasePrices","id":"price","attributes":{"manual":true},
					"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},
						"inAppPurchasePricePoint":{"data":{"type":"inAppPurchasePricePoints","id":"point"}}}}],
					"included":[{"type":"inAppPurchasePricePoints","id":"point","attributes":{"customerPrice":"4.99"}}]}`,
			},
		},
		{
			name: "subscriptions pricing ppp without a price in the selected territory",
			args: []string{"subscriptions", "pricing", "ppp", "--subscription-id", "8000000001", "--base-price", "4.99", "--auto-start-date=false", "--territory", "BRA", "--dry-run"},
			responses: map[string]string{
				"GET /v1/subscriptions/8000000001/prices": `{"data":[{"type":"subscriptionPrices","id":"price","attributes":{"preserved":false,"planType":"UPFRONT"},
					"relationships":{"territory":{"data":{"type":"territories","id":"USA"}},
						"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"point"}}}}],
					"included":[{"type":"subscriptionPricePoints","id":"point","attributes":{"customerPrice":"4.99"}},
						{"type":"territories","id":"USA","attributes":{"currency":"USD"}}],"links":{}}`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body, ok := tc.responses[req.Method+" "+req.URL.Path]
				if !ok {
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			useOutcomeTestClient(t, server.URL)
			gotExit, gotContext := captureOutcomeTelemetry(t)

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(tc.args, "7.17.0"); code != ExitError {
					t.Fatalf("exit code = %d, want %d", code, ExitError)
				}
			})
			if stdout != "" || !strings.Contains(stderr, "requested territory BRA has no current price") {
				t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
			}
			assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticStateNotReady, "--territory")
		})
	}

	t.Run("iap pricing ppp without current prices", func(t *testing.T) {
		resetReportFlags(t)
		t.Setenv("ASC_APP_ID", "")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch req.URL.Path {
			case "/v2/inAppPurchases/9000000001/iapPriceSchedule":
				fmt.Fprint(w, `{"data":{"type":"inAppPurchasePriceSchedules","id":"sched-1"}}`)
			case "/v1/inAppPurchasePriceSchedules/sched-1/manualPrices", "/v1/inAppPurchasePriceSchedules/sched-1/automaticPrices":
				fmt.Fprint(w, `{"data":[],"links":{}}`)
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		useOutcomeTestClient(t, server.URL)
		gotExit, gotContext := captureOutcomeTelemetry(t)

		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"iap", "pricing", "ppp", "--iap-id", "9000000001", "--base-price", "4.99", "--dry-run"}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, "no current prices; set a price schedule first") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticStateNotReady, "")
	})

	t.Run("catalog plan deferred saved plan avoids group-id false parameter", func(t *testing.T) {
		resetReportFlags(t)
		tempDir := t.TempDir()
		t.Setenv("ASC_APP_ID", "")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
		manifestPath := filepath.Join(tempDir, "catalog.json")
		if err := os.WriteFile(manifestPath, []byte(`{"groups":[{"referenceName":"Pro","localizations":[{"locale":"en-US","name":"Pro"}]}]}`), 0o600); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch req.URL.Path {
			case "/v1/apps/123456789/subscriptionGroups", "/v1/apps/123456789/inAppPurchasesV2", "/v1/apps/123456789/appPriceSchedule":
				fmt.Fprint(w, `{"data":[],"links":{}}`)
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		useOutcomeTestClient(t, server.URL)
		gotExit, gotContext := captureOutcomeTelemetry(t)

		var code int
		stdout, stderr := captureCommandOutput(t, func() {
			code = Run([]string{"catalog", "plan", "--app", "123456789", "--file", manifestPath, "--out", filepath.Join(tempDir, "plan.json")}, "7.14.0")
		})
		if code != ExitUsage {
			t.Fatalf("exit code = %d, want %d; stderr=%q", code, ExitUsage, stderr)
		}
		if stdout != "" || !strings.Contains(stderr, "a saved plan needs the ID of everything it changes") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitUsage, telemetry.OutcomeUsageError, shared.DiagnosticStateNotReady, "")
	})

	t.Run("catalog plan preflight immutable type error is expected negative", func(t *testing.T) {
		resetReportFlags(t)
		tempDir := t.TempDir()
		t.Setenv("ASC_APP_ID", "")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
		manifestPath := filepath.Join(tempDir, "catalog.json")
		if err := os.WriteFile(manifestPath, []byte(`{"inAppPurchases":[{"productId":"com.example.pack","name":"Pack","type":"CONSUMABLE"}]}`), 0o600); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch req.URL.Path {
			case "/v1/apps/123456789/inAppPurchasesV2":
				fmt.Fprint(w, `{"data":[{"type":"inAppPurchases","id":"iap-1","attributes":{"productId":"com.example.pack","name":"Pack","inAppPurchaseType":"NON_CONSUMABLE"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/123456789/inAppPurchasesV2"}}`)
			case "/v1/apps/123456789/subscriptionGroups":
				fmt.Fprint(w, `{"data":[],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps/123456789/subscriptionGroups"}}`)
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		useOutcomeTestClient(t, server.URL)
		gotExit, gotContext := captureOutcomeTelemetry(t)

		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"catalog", "plan", "--app", "123456789", "--file", manifestPath}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, "immutable type") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticResourceConflict, "")
	})

	t.Run("metadata pull overwrite refusal clears false force parameter", func(t *testing.T) {
		resetReportFlags(t)
		tempDir := t.TempDir()
		t.Setenv("ASC_APP_ID", "")
		t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "config.json"))
		metaDir := filepath.Join(tempDir, "metadata")
		if err := os.MkdirAll(filepath.Join(metaDir, "app-info"), 0o755); err != nil {
			t.Fatalf("MkdirAll() error: %v", err)
		}
		if err := os.WriteFile(filepath.Join(metaDir, "app-info", "en-US.json"), []byte(`{"name":"Local edit"}`), 0o600); err != nil {
			t.Fatalf("WriteFile() error: %v", err)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch req.URL.Path {
			case "/v1/apps/123456789/appStoreVersions":
				fmt.Fprint(w, `{"data":[{"type":"appStoreVersions","id":"ver-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{}}`)
			case "/v1/apps/123456789/appInfos":
				fmt.Fprint(w, `{"data":[{"type":"appInfos","id":"ai-1","attributes":{"state":"PREPARE_FOR_SUBMISSION"}}]}`)
			case "/v1/appInfos/ai-1/appInfoLocalizations":
				fmt.Fprint(w, `{"data":[{"type":"appInfoLocalizations","id":"ail-1","attributes":{"locale":"en-US","name":"Remote Name"}}],"links":{}}`)
			case "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations":
				fmt.Fprint(w, `{"data":[{"type":"appStoreVersionLocalizations","id":"vl-1","attributes":{"locale":"en-US","description":"Desc"}}],"links":{}}`)
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer server.Close()
		useOutcomeTestClient(t, server.URL)
		gotExit, gotContext := captureOutcomeTelemetry(t)

		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", metaDir}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, "Error: refusing to overwrite") || !strings.Contains(stderr, "Hint: Compare first with `asc metadata push --dry-run --version 1.2.3") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticStateNotReady, "")

		resetReportFlags(t)
		jsonStdout, jsonStderr := captureCommandOutput(t, func() {
			if code := Run([]string{"--error-format", "json", "metadata", "pull", "--app", "123456789", "--version", "1.2.3", "--dir", metaDir}, "7.14.0"); code != ExitError {
				t.Fatalf("json exit code = %d, want %d", code, ExitError)
			}
		})
		if jsonStdout != "" {
			t.Fatalf("json stdout = %q, want empty", jsonStdout)
		}
		var envelope struct {
			Error struct {
				Type     string `json:"type"`
				ExitCode int    `json:"exit_code"`
				Message  string `json:"message"`
				Hint     string `json:"hint"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(jsonStderr), &envelope); err != nil {
			t.Fatalf("decode json stderr %q: %v", jsonStderr, err)
		}
		if envelope.Error.Type != string(shared.DiagnosticStateNotReady) || envelope.Error.ExitCode != ExitError {
			t.Fatalf("json envelope = %+v, want type=%q exit=%d", envelope.Error, shared.DiagnosticStateNotReady, ExitError)
		}
		if !strings.Contains(envelope.Error.Hint, "asc metadata push") || !strings.Contains(envelope.Error.Hint, "--force") {
			t.Fatalf("json hint = %q, want push and --force guidance", envelope.Error.Hint)
		}
		if strings.Contains(jsonStderr, metaDir) {
			t.Fatalf("json stderr leaked local path %q: %q", metaDir, jsonStderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticStateNotReady, "")
	})
}

func TestRunTelemetryClassificationWebFailures(t *testing.T) {
	t.Run("web apps availability create conflict", func(t *testing.T) {
		installWebOutcomeSession(t, func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch req.URL.Path {
			case "/iris/v1/apps/app-1/appAvailabilityV2":
				fmt.Fprint(w, `{"data":{"type":"appAvailabilities","id":"avail-1","attributes":{"availableInNewTerritories":false}}}`)
			case "/iris/v2/appAvailabilities/avail-1/territoryAvailabilities":
				fmt.Fprint(w, `{"data":[{"type":"territoryAvailabilities","id":"ta-1","attributes":{"available":true},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}],"links":{"self":"https://appstoreconnect.apple.com/iris/v2/appAvailabilities/avail-1/territoryAvailabilities"}}`)
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		gotExit, gotContext := captureOutcomeTelemetry(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"web", "apps", "availability", "create", "--app", "app-1", "--territory", "USA", "--available-in-new-territories", "false"}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, "app availability already exists") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticResourceConflict, "")
	})

	t.Run("web review drafts delete without draft", func(t *testing.T) {
		installWebOutcomeSession(t, func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch req.URL.Path {
			case "/iris/v1/apps/app-1/resolutionCenterThreads":
				fmt.Fprint(w, `{"data":[{"id":"thread-1","type":"resolutionCenterThreads","attributes":{"canDeveloperAddNote":false}}]}`)
			case "/iris/v1/resolutionCenterThreads/thread-1/resolutionCenterDraftMessage":
				fmt.Fprint(w, `{"data":null}`)
			default:
				t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
		})
		gotExit, gotContext := captureOutcomeTelemetry(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"web", "review", "drafts", "delete", "--app", "app-1", "--thread-id", "thread-1", "--confirm"}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, "has no unsent draft") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticStateNotReady, "")
	})

	t.Run("web business agreements accept missing legal entity", func(t *testing.T) {
		installWebOutcomeSession(t, func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":{"agreements":[{"contractId":"","contractDisplayName":"Paid Applications","configId":"config-old","configIsLatestVersion":false,"availableNewContractConfigId":"config-new","isInEffect":true,"applicableActions":{"view":["ITC.ATB.Agmnt.Action.view.AgreeToTerms"]}}]}}`)
		})
		gotExit, gotContext := captureOutcomeTelemetry(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"web", "business", "agreements", "accept", "--contract-config-id", "config-new", "--confirm"}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, "has no assigned legal entity") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticStateNotReady, "")
	})

	t.Run("web business agreements accept non-outstanding config id", func(t *testing.T) {
		installWebOutcomeSession(t, func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":{"agreements":[{"contractId":"contract-1","contractDisplayName":"Paid Applications","configId":"config-old","configIsLatestVersion":false,"availableNewContractConfigId":"other-config","isInEffect":true}]}}`)
		})
		gotExit, gotContext := captureOutcomeTelemetry(t)
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run([]string{"web", "business", "agreements", "accept", "--contract-config-id", "config-new", "--confirm"}, "7.14.0"); code != ExitError {
				t.Fatalf("exit code = %d, want %d", code, ExitError)
			}
		})
		if stdout != "" || !strings.Contains(stderr, "not an outstanding configuration") {
			t.Fatalf("stdout=%q stderr=%q", stdout, stderr)
		}
		assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticInvalidInput, "--contract-config-id")
	})
}

func TestEnrichRuntimeFailureContextPrecedence(t *testing.T) {
	base := telemetry.EventContext{OutcomeKind: telemetry.OutcomeInternalError}

	t.Run("joined retryable transport error beats secondary ENOTDIR", func(t *testing.T) {
		joined := errors.Join(
			&asc.RetryableError{Err: errors.New("unexpected EOF")},
			&os.PathError{Op: "mkdir", Path: "/tmp/file", Err: syscall.ENOTDIR},
		)
		got := enrichRuntimeFailureContext(base, joined)
		if got.OutcomeKind != telemetry.OutcomeTransportError || got.FailureStage != telemetry.FailureStageRequest {
			t.Fatalf("got = %+v, want transport_error/request", got)
		}
	})

	t.Run("malformed path EISDIR classifies as invalid_input", func(t *testing.T) {
		got := enrichRuntimeFailureContext(base, &os.PathError{Op: "read", Path: ".", Err: syscall.EISDIR})
		if got.OutcomeKind != telemetry.OutcomeExpectedNegative || got.DiagnosticCode != string(shared.DiagnosticInvalidInput) {
			t.Fatalf("got = %+v, want expected_negative/invalid_input", got)
		}
	})

	t.Run("storage EIO remains internal execution failure", func(t *testing.T) {
		got := enrichRuntimeFailureContext(base, &os.PathError{Op: "read", Path: "/tmp/img.png", Err: syscall.EIO})
		if got.OutcomeKind != telemetry.OutcomeInternalError {
			t.Fatalf("got = %+v, want internal_error preserved for EIO", got)
		}
	})

	t.Run("malformed iTunes response classifies as transport_error/request", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, "{bad")
		}))
		defer server.Close()
		client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
		_, err := client.SearchApps(context.Background(), "focus", "us", 10)
		got := enrichRuntimeFailureContext(base, err)
		if got.FailureStage != telemetry.FailureStageRequest ||
			got.OutcomeKind != telemetry.OutcomeTransportError ||
			got.DiagnosticCode != string(shared.DiagnosticRequestFailed) {
			t.Fatalf("got = %+v, want request/transport_error/request_failed", got)
		}
	})
	t.Run("iTunes JSON with mismatched types stays internal_error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"resultCount":"one","results":[]}`)
		}))
		defer server.Close()
		client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
		_, err := client.SearchApps(context.Background(), "focus", "us", 10)
		if got := enrichRuntimeFailureContext(base, err); err == nil || got.OutcomeKind != telemetry.OutcomeInternalError {
			t.Fatalf("err = %v, got = %+v, want internal_error", err, got)
		}
	})
	t.Run("iTunes body that cannot be decompressed is a transport error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			fmt.Fprint(w, "this body is not a gzip stream")
		}))
		defer server.Close()
		client := &itunes.Client{BaseURL: server.URL, HTTPClient: server.Client()}
		_, err := client.SearchApps(context.Background(), "focus", "us", 10)
		if got := enrichRuntimeFailureContext(base, err); err == nil || got.OutcomeKind != telemetry.OutcomeTransportError {
			t.Fatalf("err = %v, got = %+v, want transport_error", err, got)
		}
	})
}

func TestRunTelemetryReportsAConfigFileThatCannotBeUpdatedAsItsFormat(t *testing.T) {
	for name, contents := range map[string]string{
		"not JSON":         "{bad",
		"fails validation": `{"max_retries":"abc"}`,
	} {
		t.Run(name, func(t *testing.T) {
			resetReportFlags(t)
			dir := t.TempDir()
			t.Setenv("HOME", filepath.Join(dir, "home"))
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			configPath := filepath.Join(dir, "config.json")
			if err := os.WriteFile(configPath, []byte(contents), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			t.Setenv("ASC_CONFIG_PATH", configPath)
			keyPath := filepath.Join(dir, "AuthKey.p8")
			writeRunTestECDSAPEM(t, keyPath)

			gotExit, gotContext := captureOutcomeTelemetry(t)
			Run([]string{
				"auth", "login", "--bypass-keychain", "--skip-validation", "--name", "demo",
				"--key-id", "ABC123DEF4", "--issuer-id", "00000000-0000-0000-0000-000000000000", "--private-key", keyPath,
			}, "test")
			assertOutcome(t, *gotExit, *gotContext, ExitError, telemetry.OutcomeExpectedNegative, shared.DiagnosticFileInvalidFormat, "")
			if saved, err := os.ReadFile(configPath); err != nil || string(saved) != contents {
				t.Fatalf("config = %q, %v; want it left as %q", saved, err, contents)
			}
		})
	}
}
