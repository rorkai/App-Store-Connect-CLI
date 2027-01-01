package cmd

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunNotFoundNamesFlagAndDiscoveryCommand(t *testing.T) {
	const buildIDHint = "Hint: --build-id takes the build's ID, not its build number. Find it with asc builds list --app APP_ID --paginate --output json and pass the matching build's data[].id, or select the build with --app APP_ID --build-number BUILD_NUMBER --platform PLATFORM.\n"
	tests := []struct {
		name          string
		args          []string
		path          string
		lookupPath    string
		missingType   string
		wantHint      string
		wantParameter string
	}{
		{
			name:          "performance diagnostics list",
			args:          []string{"performance", "diagnostics", "list", "--build-id", "build-1"},
			path:          "/v1/builds/build-1/diagnosticSignatures",
			lookupPath:    "/v1/builds/build-1/app",
			missingType:   "/v1/builds/{id}/diagnosticSignatures",
			wantHint:      "Hint: No build has ID \"build-1\". --build-id takes the build's ID, not its build number. Find it with asc builds list --app APP_ID --paginate --output json and pass the matching build's data[].id, or select the build with --app APP_ID --build-number BUILD_NUMBER --platform PLATFORM.\n",
			wantParameter: "--build-id",
		},
		{
			name:          "versions view",
			args:          []string{"versions", "view", "--version-id", "ver-1"},
			path:          "/v1/appStoreVersions/ver-1",
			missingType:   "appStoreVersions",
			wantHint:      "Hint: --version-id expects an App Store version ID, not an app ID (list them with: asc versions list --app \"APP_ID\")\n",
			wantParameter: "--version-id",
		},
		{
			name:          "review details for version",
			args:          []string{"review", "details-for-version", "--version-id", "ver-1"},
			path:          "/v1/appStoreVersions/ver-1/appStoreReviewDetail",
			lookupPath:    "/v1/appStoreVersions/ver-1",
			missingType:   "appStoreVersions",
			wantHint:      "Hint: --version-id expects an App Store version ID, not an app ID (list them with: asc versions list --app \"APP_ID\")\n",
			wantParameter: "--version-id",
		},
		{
			name:          "versions list",
			args:          []string{"versions", "list", "--app", "100000001"},
			path:          "/v1/apps/100000001/appStoreVersions",
			missingType:   "apps",
			wantHint:      "Hint: --app takes the app's numeric ID, bundle ID or exact name. List your apps with asc apps list --output json and use a data[].id.\n",
			wantParameter: "--app",
		},
		{
			name:          "manual prices",
			args:          []string{"pricing", "schedule", "manual-prices", "--schedule", "schedule-1"},
			path:          "/v1/appPriceSchedules/schedule-1/manualPrices",
			missingType:   "appPriceSchedules",
			wantHint:      "Hint: Check the price schedule with asc pricing schedule view --app APP_ID --output json and pass its data.id to --schedule.\n",
			wantParameter: "--schedule",
		},
		{
			name:          "automatic prices paginated",
			args:          []string{"pricing", "schedule", "automatic-prices", "--schedule", "schedule-1", "--paginate"},
			path:          "/v1/appPriceSchedules/schedule-1/automaticPrices",
			missingType:   "appPriceSchedules",
			wantHint:      "Hint: Check the price schedule with asc pricing schedule view --app APP_ID --output json and pass its data.id to --schedule.\n",
			wantParameter: "--schedule",
		},
		{
			name:          "manual prices resolved",
			args:          []string{"pricing", "schedule", "manual-prices", "--schedule", "schedule-1", "--resolved"},
			path:          "/v1/appPriceSchedules/schedule-1/manualPrices",
			missingType:   "appPriceSchedules",
			wantHint:      "Hint: Check the price schedule with asc pricing schedule view --app APP_ID --output json and pass its data.id to --schedule.\n",
			wantParameter: "--schedule",
		},
		{
			name:          "manual prices of a schedule that was never created",
			args:          []string{"pricing", "schedule", "manual-prices", "--schedule", "100000001"},
			path:          "/v1/appPriceSchedules/100000001/manualPrices",
			missingType:   "null",
			wantHint:      "Hint: This app has no price schedule yet. Create one with asc pricing schedule create --app APP_ID --base-territory USA and either --free or --price PRICE.\n",
			wantParameter: "--schedule",
		},
		{
			name:          "pre-orders of an app without availability",
			args:          []string{"pre-orders", "view", "--app", "100000001"},
			path:          "/v1/apps/100000001/appAvailabilityV2",
			missingType:   "appAvailabilities",
			wantHint:      "Hint: App 100000001 has no availability yet. Create it with asc pricing availability create --app 100000001 --territory TERRITORIES --available true --available-in-new-territories TRUE_OR_FALSE.\n",
			wantParameter: "--app",
		},
		{
			name:          "builds add-groups",
			args:          []string{"builds", "add-groups", "--build-id", "42", "--group", "group-1"},
			path:          "/v1/builds/42/app",
			missingType:   "builds",
			wantHint:      buildIDHint,
			wantParameter: "--build-id",
		},
		{
			name:          "builds info",
			args:          []string{"builds", "info", "--build-id", "42"},
			path:          "/v1/builds/42",
			missingType:   "builds",
			wantHint:      "Hint: This is a number, and --build-id takes the build's ID. If it is a build number, use asc builds info --app APP_ID --build-number 42 --platform PLATFORM.\n",
			wantParameter: "--build-id",
		},
		{
			name:          "review submissions get",
			args:          []string{"review", "submissions-get", "--id", "submission-1"},
			path:          "/v1/reviewSubmissions/submission-1",
			missingType:   "reviewSubmissions",
			wantHint:      "Hint: --id takes a review submission ID. Find it with asc review submissions list --app APP_ID --paginate --output json and use the matching data[].id.\n",
			wantParameter: "--id",
		},
		{
			name:          "testflight crashes log",
			args:          []string{"testflight", "crashes", "log", "--submission-id", "submission-1"},
			path:          "/v1/betaFeedbackCrashSubmissions/submission-1/crashLog",
			missingType:   "betaFeedbackCrashSubmissions",
			wantHint:      "Hint: Crash logs are fetched by crash submission ID: list them with `asc testflight crashes list --app APP_ID` and pass one to --submission-id.\n",
			wantParameter: "--submission-id",
		},
		{
			name:          "subscriptions pricing prices list --id",
			args:          []string{"subscriptions", "pricing", "prices", "list", "--id", "123456789"},
			path:          "/v1/subscriptions/123456789/prices",
			missingType:   "subscriptions",
			wantHint:      "Hint: --subscription-id (or --id) takes the subscription's ID, product ID or exact name. Find it with asc subscriptions list --app APP_ID --paginate --output json and use its data[].id. If the value is a price point ID, filter by it instead: asc subscriptions pricing prices list --subscription-id SUB_ID --price-point-id PRICE_POINT_ID.\n",
			wantParameter: "--subscription-id",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || (req.URL.Path != test.path && req.URL.Path != test.lookupPath) {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprintf(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type '%s' with id 'x'"}]}`, test.missingType)
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "7.9.0"); code != ExitNotFound {
					t.Errorf("Run() exit code = %d, want %d", code, ExitNotFound)
				}
			})

			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if !strings.HasSuffix(stderr, test.wantHint) || strings.Count(stderr, "Hint:") != 1 {
				t.Fatalf("stderr = %q, want one hint line %q", stderr, test.wantHint)
			}
			if gotExitCode != ExitNotFound ||
				gotContext.OutcomeKind != telemetry.OutcomeNotFound ||
				gotContext.HTTPStatus != http.StatusNotFound ||
				gotContext.DiagnosticCode != string(shared.DiagnosticResourceNotFound) ||
				gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
			}
		})
	}
}

func TestResolvedPriceFollowupNotFound(t *testing.T) {
	const manual = "/v1/appPriceSchedules/schedule-1/manualPrices"
	const automatic = "/v1/appPriceSchedules/schedule-1/automaticPrices"
	for _, test := range []struct {
		name, command, first, second, cursor string
	}{
		{"next page", "manual-prices", manual, manual, "second"},
		{"automatic after manual", "manual-prices", manual, automatic, ""},
		{"manual after automatic", "automatic-prices", automatic, manual, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if calls.Add(1) == 1 {
					if req.Method != http.MethodGet || req.URL.Path != test.first {
						t.Errorf("unexpected first request: %s %s", req.Method, req.URL)
					}
					if test.cursor != "" {
						fmt.Fprintf(w, `{"data":[],"links":{"next":"%s?cursor=%s"}}`, test.first, test.cursor)
					} else {
						fmt.Fprint(w, `{"data":[]}`)
					}
					return
				}
				if req.Method != http.MethodGet || req.URL.Path != test.second || req.URL.Query().Get("cursor") != test.cursor {
					t.Errorf("unexpected follow-up request: %s %s", req.Method, req.URL)
				}
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not Found"}]}`)
			}))
			defer server.Close()
			client := newHTTPStatusTestClient(t, server.URL)
			d := shared.DefaultDeps()
			d.Client = func() (*asc.Client, error) { return client, nil }
			args := []string{"pricing", "schedule", test.command, "--schedule", "schedule-1", "--resolved"}
			checkRunJSONRuntimeHint(t, d, args, ExitNotFound, "resource_not_found", http.StatusNotFound, nil, []string{"--schedule", "pricing schedule view"})
			if calls.Load() != 2 {
				t.Errorf("got %d requests, want 2", calls.Load())
			}
		})
	}
}

func writeCmdNotFoundTestPNG(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	img := image.NewRGBA(image.Rect(0, 0, 1242, 2688))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = 12
		img.Pix[i+1] = 34
		img.Pix[i+2] = 56
		img.Pix[i+3] = 255
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create png: %v", err)
	}
	if err := png.Encode(file, img); err != nil {
		_ = file.Close()
		t.Fatalf("encode png: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close png: %v", err)
	}
	return path
}

func TestRunScreenshotsUploadLocalizationNotFoundRecovery(t *testing.T) {
	pngPath := writeCmdNotFoundTestPNG(t, t.TempDir(), "01-home.png")

	tests := []struct {
		name         string
		extraArgs    []string
		expectedPath string
	}{
		{
			name:         "screenshot sets 404",
			extraArgs:    []string{"--dry-run"},
			expectedPath: "/v1/appStoreVersionLocalizations/loc-missing/appScreenshotSets",
		},
		{
			name:         "replace localization lookup 404",
			extraArgs:    []string{"--app", "100", "--replace", "--confirm"},
			expectedPath: "/v1/appStoreVersionLocalizations/loc-missing",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, jsonMode := range []bool{false, true} {
				modeName := "text"
				if jsonMode {
					modeName = "json"
				}
				t.Run(modeName, func(t *testing.T) {
					resetReportFlags(t)
					t.Setenv("ASC_APP_ID", "")

					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
						if req.Method != http.MethodGet || req.URL.Path != test.expectedPath {
							t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusNotFound)
						fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'appStoreVersionLocalizations' with id 'loc-missing'"}]}`)
					}))
					defer server.Close()

					client := newHTTPStatusTestClient(t, server.URL)
					t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

					originalEmitTelemetry := emitTelemetry
					t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
					var gotExitCode int
					var gotContext telemetry.EventContext
					emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
						gotExitCode = exitCode
						gotContext = eventContext
					}

					args := []string{}
					if jsonMode {
						args = append(args, "--error-format=json")
					}
					args = append(args, "screenshots", "upload", "--version-localization", "loc-missing", "--path", pngPath, "--device-type", "IPHONE_65")
					args = append(args, test.extraArgs...)

					stdout, stderr := captureCommandOutput(t, func() {
						if code := Run(args, "7.9.0"); code != ExitNotFound {
							t.Errorf("Run() exit code = %d, want %d", code, ExitNotFound)
						}
					})
					if stdout != "" {
						t.Fatalf("stdout = %q, want empty", stdout)
					}
					for _, want := range []string{
						"asc localizations list --app APP_ID --version VERSION --output json",
						"--app APP_ID --version VERSION --locale LOCALE",
					} {
						if !strings.Contains(stderr, want) {
							t.Fatalf("stderr = %q, missing %q", stderr, want)
						}
					}
					if jsonMode && !strings.Contains(stderr, `"type":"resource_not_found"`) {
						t.Fatalf("stderr = %q, want resource_not_found JSON envelope", stderr)
					}
					if !jsonMode && strings.Count(stderr, "Hint:") != 1 {
						t.Fatalf("stderr = %q, want one Hint line", stderr)
					}
					if gotExitCode != ExitNotFound ||
						gotContext.OutcomeKind != telemetry.OutcomeNotFound ||
						gotContext.HTTPStatus != http.StatusNotFound ||
						gotContext.DiagnosticCode != string(shared.DiagnosticResourceNotFound) ||
						gotContext.FailureParameter != "--version-localization" {
						t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
					}
				})
			}
		})
	}
}

func TestRunPerformanceDiagnosticsExistingBuildClearsBuildIDParameter(t *testing.T) {
	const existingBuildHint = "The build exists but has no diagnostic data. Apple reports diagnostics only for App Store builds after a few days of significant usage. Read the build's TestFlight crash reports with asc testflight crashes list --app APP_ID --build-id BUILD_ID, or the metrics of the app's App Store versions with asc performance metrics list --app APP_ID."
	for _, jsonMode := range []bool{false, true} {
		modeName := "text"
		if jsonMode {
			modeName = "json"
		}
		t.Run(modeName, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch req.URL.Path {
				case "/v1/builds/build-existing/diagnosticSignatures":
					w.WriteHeader(http.StatusNotFound)
					fmt.Fprint(w, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"No diagnostic signatures."}]}`)
				case "/v1/builds/build-existing/app":
					w.WriteHeader(http.StatusOK)
					fmt.Fprint(w, `{"data":{"type":"apps","id":"app-1","attributes":{"name":"App"}}}`)
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotExitCode int
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, exitCode int, eventContext telemetry.EventContext) {
				gotExitCode = exitCode
				gotContext = eventContext
			}

			args := []string{}
			if jsonMode {
				args = append(args, "--error-format=json")
			}
			args = append(args, "performance", "diagnostics", "list", "--build-id", "build-existing")

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(args, "7.9.0"); code != ExitNotFound {
					t.Errorf("Run() exit code = %d, want %d", code, ExitNotFound)
				}
			})
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if gotExitCode != ExitNotFound ||
				gotContext.OutcomeKind != telemetry.OutcomeNotFound ||
				gotContext.HTTPStatus != http.StatusNotFound ||
				gotContext.DiagnosticCode != string(shared.DiagnosticResourceNotFound) ||
				gotContext.FailureParameter != "" {
				t.Fatalf("unexpected telemetry: exit=%d context=%+v", gotExitCode, gotContext)
			}
			if !jsonMode {
				if !strings.Contains(stderr, `Build "build-existing" exists, but App Store Connect has no diagnostic data`) {
					t.Fatalf("stderr = %q, missing existing-build hint", stderr)
				}
				return
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("decode JSON stderr %q: %v", stderr, err)
			}
			if envelope.Error.Type != "resource_not_found" || envelope.Error.Hint != existingBuildHint || strings.Contains(stderr, "build-existing") {
				t.Fatalf("unexpected JSON error %+v stderr=%q", envelope.Error, stderr)
			}
		})
	}
}

func TestRunBuildsInfoSelectorNotFoundNamesSelector(t *testing.T) {
	tests := []struct {
		name          string
		args          []string
		wantParameter string
		wantHint      string
	}{
		{
			name:          "latest without builds",
			args:          []string{"--app", "123456789", "--latest"},
			wantParameter: "--app",
			wantHint:      "asc builds wait --app APP_ID --latest",
		},
		{
			name:          "latest with a version that has no train",
			args:          []string{"--app", "123456789", "--latest", "--version", "1.2.3", "--platform", "IOS"},
			wantParameter: "--version",
			wantHint:      "--version takes the marketing version",
		},
		{
			name:          "build number without a match",
			args:          []string{"--app", "123456789", "--build-number", "42", "--platform", "IOS"},
			wantParameter: "--build-number",
			wantHint:      "--build-number takes the build number (CFBundleVersion)",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Setenv("ASC_APP_ID", "")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || (req.URL.Path != "/v1/builds" && req.URL.Path != "/v1/preReleaseVersions") {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"data":[],"links":{}}`)
			}))
			defer server.Close()

			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}

			args := append([]string{"--error-format=json", "builds", "info"}, test.args...)
			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(args, "7.9.0"); code != ExitNotFound {
					t.Errorf("Run() exit code = %d, want %d", code, ExitNotFound)
				}
			})
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			var envelope struct {
				Error struct {
					Type string `json:"type"`
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
				t.Fatalf("stderr = %q: %v", stderr, err)
			}
			if envelope.Error.Type != "resource_not_found" ||
				!strings.Contains(envelope.Error.Hint, test.wantHint) ||
				!strings.Contains(envelope.Error.Hint, "asc builds list --app APP_ID") {
				t.Fatalf("error = %+v, want a hint naming %q and asc builds list", envelope.Error, test.wantHint)
			}
			if gotContext.OutcomeKind != telemetry.OutcomeNotFound ||
				gotContext.DiagnosticCode != string(shared.DiagnosticResourceNotFound) ||
				gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("telemetry context = %+v, want resource_not_found on %s", gotContext, test.wantParameter)
			}
		})
	}
}
