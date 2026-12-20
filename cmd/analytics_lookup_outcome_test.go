package cmd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunAnalyticsLookupFailureOutcome(t *testing.T) {
	const requestID = "11111111-2222-3333-4444-555555555555"
	const segmentURL = "https://example.com/segment.csv.gz"
	const segmentIntegrityHint = "The segment download was incomplete or corrupted, so nothing was saved. Rerun the command to download it again."
	const untrustedHostHint = "asc only downloads analytics reports from Apple's hosts, and App Store Connect returned a link on another host. Update asc; if this persists, report the host at https://github.com/rorkai/App-Store-Connect-CLI/issues."

	tests := []struct {
		name           string
		args           []string
		instances      string
		segments       string
		segmentBody    string
		segmentStatus  int
		readOnlyDir    string
		noInstance     bool
		wantExit       int
		wantStderr     string
		wantOutcome    telemetry.OutcomeKind
		wantDiagnosis  shared.DiagnosticCode
		wantParameter  string
		nextReportPage bool
		wantJSONHint   []string
		avoidJSONHint  []string
	}{
		{
			name:          "download instance not found",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1"},
			noInstance:    true,
			wantExit:      ExitNotFound,
			wantStderr:    fmt.Sprintf("Error: analytics download: instance %q not found", "inst-1"),
			wantOutcome:   telemetry.OutcomeNotFound,
			wantDiagnosis: shared.DiagnosticResourceNotFound,
			wantParameter: "--instance-id",
		},
		{
			name:          "download no segments yet",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1"},
			segments:      `[]`,
			wantExit:      ExitError,
			wantStderr:    fmt.Sprintf("Error: analytics download: no segments available for instance %q", "inst-1"),
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantDiagnosis: shared.DiagnosticStateNotReady,
		},
		{
			name:          "download segment not found",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1", "--segment-id", "seg-missing"},
			segments:      fmt.Sprintf(`[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":%q}}]`, segmentURL),
			wantExit:      ExitNotFound,
			wantStderr:    fmt.Sprintf("Error: analytics download: segment %q not found for instance %q", "seg-missing", "inst-1"),
			wantOutcome:   telemetry.OutcomeNotFound,
			wantDiagnosis: shared.DiagnosticResourceNotFound,
			wantParameter: "--segment-id",
		},
		{
			name:          "download segment URL not ready",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1"},
			segments:      `[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":""}}]`,
			wantExit:      ExitError,
			wantStderr:    "Error: analytics download: segment download URL is empty",
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantDiagnosis: shared.DiagnosticStateNotReady,
		},
		{
			name:          "download all segments with a segment that is not gzip",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1", "--all-segments", "--output-dir", "report", "--decompress"},
			segments:      `[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://mzstatic.com/segment.gz"}}]`,
			segmentBody:   "Date\tCount\n",
			wantExit:      ExitError,
			wantStderr:    "Error: analytics download: segment \"seg-1\": decompress file: gzip: invalid header\nHint: The downloaded segment is not complete gzip data, so nothing was saved. Rerun without --decompress to keep the .gz files as downloaded.",
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantDiagnosis: shared.DiagnosticFileInvalidFormat,
			wantParameter: "--decompress",
		},
		{
			name:          "download all segments with a segment whose gzip blocks are corrupt",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1", "--all-segments", "--output-dir", "report", "--decompress"},
			segments:      `[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://mzstatic.com/segment.gz"}}]`,
			segmentBody:   "\x1f\x8b\x08\x00\x00\x00\x00\x00\x00\xff\x07",
			wantExit:      ExitError,
			wantStderr:    "Error: analytics download: segment \"seg-1\": decompress file: flate: corrupt input before offset 1\nHint: The downloaded segment is not complete gzip data, so nothing was saved. Rerun without --decompress to keep the .gz files as downloaded.",
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantDiagnosis: shared.DiagnosticFileInvalidFormat,
			wantParameter: "--decompress",
		},
		{
			name:          "download all segments with a truncated segment",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1", "--all-segments", "--output-dir", "report"},
			segments:      `[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://mzstatic.com/segment.gz","sizeInBytes":64}}]`,
			segmentBody:   "partial",
			wantExit:      ExitError,
			wantStderr:    "Error: analytics download: segment \"seg-1\": size mismatch: downloaded 7 bytes, expected 64\nHint: " + segmentIntegrityHint,
			wantOutcome:   telemetry.OutcomeTransportError,
			wantDiagnosis: shared.DiagnosticRequestFailed,
		},
		{
			name:          "download all segments with a corrupted segment",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1", "--all-segments", "--output-dir", "report"},
			segments:      `[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://mzstatic.com/segment.gz","sizeInBytes":7,"checksum":"00000000000000000000000000000000"}}]`,
			segmentBody:   "corrupt",
			wantExit:      ExitError,
			wantStderr:    "Error: analytics download: segment \"seg-1\": MD5 checksum mismatch\nHint: " + segmentIntegrityHint,
			wantOutcome:   telemetry.OutcomeTransportError,
			wantDiagnosis: shared.DiagnosticRequestFailed,
		},
		{
			name:          "download all segments from an untrusted host",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1", "--all-segments", "--output-dir", "report"},
			segments:      `[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://reports.example.com/segment.gz?token=private-signature"}}]`,
			wantExit:      ExitError,
			wantStderr:    "Error: analytics download: segment \"seg-1\": failed to download report: analytics download: rejected analytics download URL from untrusted host \"reports.example.com\"\nHint: " + untrustedHostHint,
			wantOutcome:   telemetry.OutcomeTransportError,
			wantDiagnosis: shared.DiagnosticRequestFailed,
		},
		{
			name:          "download all segments with a refused segment link",
			args:          []string{"analytics", "download", "--request-id", requestID, "--instance-id", "inst-1", "--all-segments", "--output-dir", "report"},
			segments:      `[{"type":"analyticsReportSegments","id":"seg-1","attributes":{"url":"https://mzstatic.com/segment.gz?token=private-signature"}}]`,
			segmentStatus: http.StatusForbidden,
			wantExit:      ExitError,
			wantStderr:    "Error: analytics download: segment \"seg-1\": failed to download report: download request failed with status 403\nHint: App Store Connect's report storage refused the segment download link, which can happen when the signed link expired during a long download; rerun the command to get fresh links.",
			wantOutcome:   telemetry.OutcomeAPIClientError,
		},
		{
			name:          "download since into an unwritable output directory parent",
			args:          []string{"analytics", "download", "--app", "123456789", "--report", "App Downloads", "--since", "2026-01-01", "--output-dir", "locked/report"},
			instances:     `[{"type":"analyticsReportInstances","id":"inst-1","attributes":{"granularity":"DAILY","processingDate":"2026-01-15"}}]`,
			readOnlyDir:   "locked",
			wantExit:      ExitError,
			wantStderr:    "Error: analytics download: create output directory: mkdirat report: permission denied",
			wantOutcome:   telemetry.OutcomeExpectedNegative,
			wantDiagnosis: shared.DiagnosticFilePermissionDenied,
			wantParameter: "--output-dir",
		},
		{
			name:          "view instance not found",
			args:          []string{"analytics", "view", "--request-id", requestID, "--instance-id", "inst-1"},
			instances:     `[{"type":"analyticsReportInstances","id":"inst-other"}]`,
			wantExit:      ExitNotFound,
			wantStderr:    fmt.Sprintf("Error: analytics view: instance %q not found for request %q\nHint: List available instances and their processing dates with asc analytics view --request-id REQUEST_ID --paginate --output json.", "inst-1", requestID),
			wantOutcome:   telemetry.OutcomeNotFound,
			wantDiagnosis: shared.DiagnosticResourceNotFound,
			wantParameter: "--instance-id",
			wantJSONHint:  []string{"List available instances", "asc analytics view --request-id REQUEST_ID --paginate --output json"},
			avoidJSONHint: []string{"Add --paginate"},
		},
		{
			name:          "view processing date has no instances",
			args:          []string{"analytics", "view", "--request-id", requestID, "--processing-date", "2026-01-15", "--paginate"},
			instances:     `[]`,
			wantExit:      ExitNotFound,
			wantStderr:    fmt.Sprintf("Error: analytics view: no instances found for processing date %q\nHint: List available instances and their processing dates with asc analytics view --request-id REQUEST_ID --paginate --output json.", "2026-01-15"),
			wantOutcome:   telemetry.OutcomeNotFound,
			wantDiagnosis: shared.DiagnosticResourceNotFound,
			wantParameter: "--processing-date",
			wantJSONHint:  []string{"List available instances", "asc analytics view --request-id REQUEST_ID --paginate --output json"},
			avoidJSONHint: []string{"Add --paginate"},
		},
		{
			name:           "view processing date has more report pages",
			args:           []string{"analytics", "view", "--request-id", requestID, "--processing-date", "2026-01-15"},
			instances:      `[]`,
			wantExit:       ExitNotFound,
			wantStderr:     fmt.Sprintf("Error: analytics view: no instances found for processing date %q in the first page of reports (use --paginate or --next)\nHint: Add --paginate to the same command to search the remaining report pages.", "2026-01-15"),
			wantOutcome:    telemetry.OutcomeNotFound,
			wantDiagnosis:  shared.DiagnosticResourceNotFound,
			wantParameter:  "--processing-date",
			nextReportPage: true,
			wantJSONHint:   []string{"Add --paginate", "remaining report pages"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resetReportFlags(t)
			t.Chdir(t.TempDir())
			if test.readOnlyDir != "" {
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					t.Skip("directory permission bits do not deny writes here")
				}
				if err := os.Mkdir(test.readOnlyDir, 0o500); err != nil {
					t.Fatal(err)
				}
			}

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/analyticsReportRequests":
					fmt.Fprintf(w, `{"data":[{"type":"analyticsReportRequests","id":%q,"attributes":{"accessType":"ONGOING","stoppedDueToInactivity":false}}],"links":{}}`, requestID)
				case req.Method == http.MethodGet && req.URL.Path == "/segment.gz" && test.segmentStatus != 0:
					w.WriteHeader(test.segmentStatus)
				case req.Method == http.MethodGet && req.URL.Path == "/segment.gz" && test.segmentBody != "":
					fmt.Fprint(w, test.segmentBody)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/analyticsReportRequests/"+requestID+"/reports":
					links := "{}"
					if test.nextReportPage {
						links = fmt.Sprintf(`{"next":%q}`, "https://api.appstoreconnect.apple.com/v1/analyticsReportRequests/"+requestID+"/reports?cursor=private-fixture-cursor")
					}
					fmt.Fprintf(w, `{"data":[{"type":"analyticsReports","id":"report-1","attributes":{"name":"App Downloads"}}],"links":%s}`, links)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/analyticsReports/report-1/instances":
					fmt.Fprintf(w, `{"data":%s,"links":{}}`, test.instances)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/analyticsReportInstances/inst-1/segments" && test.noInstance:
					w.WriteHeader(http.StatusNotFound)
					// Apple's live response for an unknown instance (GET
					// /v1/analyticsReportInstances/{id}/segments, 2026-11-22).
					fmt.Fprint(w, `{"errors":[{"id":"c9f59569-a500-44b6-beeb-89596c027400","status":"404","code":"NOT_FOUND","title":"The specified resource does not exist","detail":"There is no resource of type 'analyticsReportInstances' with id 'inst-1'"}]}`)
				case req.Method == http.MethodGet && req.URL.Path == "/v1/analyticsReportInstances/inst-1/segments" && test.segments != "":
					fmt.Fprintf(w, `{"data":%s,"links":{}}`, test.segments)
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
					w.WriteHeader(http.StatusInternalServerError)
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

			stdout, stderr := captureCommandOutput(t, func() {
				if code := Run(test.args, "5.15.0"); code != test.wantExit {
					t.Errorf("Run() exit code = %d, want %d", code, test.wantExit)
				}
			})

			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
			if strings.TrimSpace(stderr) != test.wantStderr {
				t.Errorf("stderr = %q, want %q", stderr, test.wantStderr)
			}
			if gotExitCode != test.wantExit ||
				gotContext.OutcomeKind != test.wantOutcome ||
				gotContext.DiagnosticCode != string(test.wantDiagnosis) ||
				gotContext.FailureParameter != test.wantParameter {
				t.Fatalf("telemetry exit=%d outcome=%q diagnostic=%q parameter=%q, want exit=%d outcome=%q diagnostic=%q parameter=%q",
					gotExitCode, gotContext.OutcomeKind, gotContext.DiagnosticCode, gotContext.FailureParameter,
					test.wantExit, test.wantOutcome, test.wantDiagnosis, test.wantParameter)
			}
			if len(test.wantJSONHint) != 0 {
				stdout, stderr := captureCommandOutput(t, func() {
					args := append([]string{"--error-format", "json"}, test.args...)
					if code := Run(args, "5.15.0"); code != test.wantExit {
						t.Fatalf("JSON exit %d, want %d", code, test.wantExit)
					}
				})
				private := append([]string{requestID, "2026-01-15", "private-fixture-cursor", "inst-1"}, test.avoidJSONHint...)
				checkCatalogRunnerHint(t, stdout, stderr, test.wantExit, 0, "resource_not_found", test.wantJSONHint, private)
			}
		})
	}
}

func TestRunAnalyticsInstanceLookupHint(t *testing.T) {
	tests := []struct {
		status  int
		code    string
		detail  string
		exit    int
		outcome telemetry.OutcomeKind
		hint    string
	}{
		{
			status:  http.StatusNotFound,
			code:    "NOT_FOUND",
			detail:  "There is no resource of type 'analyticsReportInstances' with id 'report-1'",
			exit:    ExitNotFound,
			outcome: telemetry.OutcomeNotFound,
			hint:    "Find current instance IDs with `asc analytics reports links --report-id REPORT_ID --paginate --output json` (use `data[].id`) or `asc analytics view --request-id REQUEST_ID --paginate --output json` (use `data[].instances[].id`).",
		},
		{
			status:  http.StatusForbidden,
			code:    "FORBIDDEN",
			detail:  "The API key does not have access to this resource",
			exit:    ExitAuth,
			outcome: telemetry.OutcomeAuthError,
			hint:    "The API key likely lacks access to analytics reports, which needs a Team API key with the Admin, Finance, or Sales and Reports role. Run asc auth status to inspect your active profile.",
		},
	}
	for _, test := range tests {
		t.Run(test.code, func(t *testing.T) {
			resetReportFlags(t)
			t.Chdir(t.TempDir())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || req.URL.RequestURI() != "/v1/analyticsReportInstances/report-1" {
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
					http.NotFound(w, req)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.status)
				fmt.Fprintf(w, `{"errors":[{"status":"%d","code":%q,"detail":%q}]}`, test.status, test.code, test.detail)
			}))
			t.Cleanup(server.Close)
			client := newHTTPStatusTestClient(t, server.URL)
			t.Cleanup(shared.SetASCClientFactoryForTesting(func() (*asc.Client, error) { return client, nil }))

			originalEmitTelemetry := emitTelemetry
			t.Cleanup(func() { emitTelemetry = originalEmitTelemetry })
			var gotContext telemetry.EventContext
			emitTelemetry = func(_ string, _ string, _ time.Duration, _ int, eventContext telemetry.EventContext) {
				gotContext = eventContext
			}
			stdout, stderr := captureCommandOutput(t, func() {
				args := []string{"analytics", "instances", "view", "--instance-id", "report-1", "--output", "json"}
				if code := Run(args, "7.3.1"); code != test.exit {
					t.Errorf("Run() exit code = %d, want %d", code, test.exit)
				}
			})
			if stdout != "" || !strings.Contains(stderr, test.detail) || !strings.HasSuffix(stderr, "\nHint: "+test.hint+"\n") {
				t.Errorf("stdout = %q, stderr = %q, want empty stdout, Apple detail %q and hint %q", stdout, stderr, test.detail, test.hint)
			}
			if gotContext.HTTPStatus != test.status || gotContext.OutcomeKind != test.outcome || gotContext.FailureStage != telemetry.FailureStageRequest {
				t.Errorf("telemetry = %+v, want HTTP %d and outcome %q at request stage", gotContext, test.status, test.outcome)
			}
			if test.exit == ExitNotFound {
				stdout, stderr := captureCommandOutput(t, func() {
					if code := Run([]string{"--error-format", "json", "analytics", "instances", "view", "--instance-id", "report-1", "--output", "json"}, "7.3.1"); code != test.exit {
						t.Fatalf("JSON exit %d, want %d", code, test.exit)
					}
				})
				checkCatalogRunnerHint(t, stdout, stderr, test.exit, test.status, "resource_not_found",
					[]string{"asc analytics reports links --report-id REPORT_ID", "asc analytics view --request-id REQUEST_ID"},
					[]string{"report-1", "There is no resource"})
			}
		})
	}
}
