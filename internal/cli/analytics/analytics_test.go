package analytics

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestAnalyticsViewProcessingDateFlagLifecycle(t *testing.T) {
	root := NewAnalyticsCommand(newAnalyticsTestDeps(&bytes.Buffer{}, &bytes.Buffer{}))
	viewIndex := -1
	for index, subcommand := range root.Subcommands {
		if subcommand.Name == "get" {
			t.Fatal("removed analytics get compatibility command is still registered")
		}
		if subcommand.Name == "view" {
			viewIndex = index
		}
	}
	if viewIndex == -1 {
		t.Fatal("canonical analytics view command is not registered")
	}
	cmd := root.Subcommands[viewIndex]
	if cmd.FlagSet.Lookup("processing-date") == nil {
		t.Fatal("canonical --processing-date flag is not registered")
	}
	if cmd.FlagSet.Lookup("date") != nil {
		t.Fatal("removed --date compatibility flag is still registered")
	}

	visible := make(map[string]bool)
	for _, item := range shared.VisibleHelpFlags(cmd.FlagSet) {
		visible[item.Name] = true
	}
	if !visible["processing-date"] {
		t.Fatal("canonical --processing-date flag is hidden from help")
	}

	usage := cmd.UsageFunc(cmd)
	for _, want := range []string{
		"The --processing-date and --granularity filters are sent to App Store Connect",
		`--processing-date "2024-01-20"`,
	} {
		if !strings.Contains(usage, want) {
			t.Fatalf("analytics view help does not contain %q:\n%s", want, usage)
		}
	}
	if strings.Contains(usage, "deprecated") || strings.Contains(usage, "--date compatibility") {
		t.Fatalf("analytics view help still describes removed compatibility behavior:\n%s", usage)
	}
}

func TestAnalyticsRequestsAccessTypeFlagLifecycle(t *testing.T) {
	cmd := newAnalyticsRequestsCommand(newAnalyticsTestDeps(&bytes.Buffer{}, &bytes.Buffer{}))
	if cmd.FlagSet.Lookup("access-type") == nil {
		t.Fatal("canonical --access-type flag is not registered")
	}
	visible := make(map[string]bool)
	for _, item := range shared.VisibleHelpFlags(cmd.FlagSet) {
		visible[item.Name] = true
	}
	if !visible["access-type"] {
		t.Fatal("canonical --access-type flag is hidden from help")
	}
	usage := cmd.UsageFunc(cmd)
	if !strings.Contains(usage, `--access-type ONGOING`) {
		t.Fatalf("analytics requests help does not teach --access-type:\n%s", usage)
	}
	if cmd.FlagSet.Lookup("state") != nil {
		t.Fatal("removed --state compatibility flag is still registered")
	}
}

func TestAnalyticsRequestsRejectsInvalidAccessType(t *testing.T) {
	stdout, stderr, err := runAnalyticsCommand(t, []string{
		"analytics", "requests",
		"--app", "app-1",
		"--access-type", "COMPLETED",
	})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected usage error, got %v", err)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--access-type must be ONGOING or ONE_TIME_SNAPSHOT") {
		t.Fatalf("expected access type validation error, got %q", stderr)
	}
}

func TestAnalyticsSalesRejectsUnsupportedContractBeforeAuth(t *testing.T) {
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name: "invalid tuple",
			args: []string{
				"analytics", "sales", "--vendor", "12345678",
				"--type", "WIN_BACK_ELIGIBILITY", "--subtype", "DETAILED", "--frequency", "WEEKLY", "--date", "2026-08-02",
			},
			wantErr: "unsupported sales report combination",
		},
		{
			name: "version outside tuple",
			args: []string{
				"analytics", "sales", "--vendor", "12345678",
				"--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--version", "1_5",
			},
			wantErr: "--version 1_5 is not supported",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, err := runAnalyticsCommand(t, test.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected usage error, got %v", err)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func parseAnalyticsArgs(args []string) []string {
	if len(args) > 0 && args[0] == "analytics" {
		return args[1:]
	}
	return args
}

func runAnalyticsCommand(t *testing.T, args []string) (string, string, error) {
	t.Helper()

	var stdout, stderr bytes.Buffer
	cmd := NewAnalyticsCommand(newAnalyticsTestDeps(&stdout, &stderr))
	if err := cmd.Parse(parseAnalyticsArgs(args)); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	runErr := cmd.Run(context.Background())

	return stdout.String(), stderr.String(), runErr
}

// newAnalyticsTestDeps returns deps whose streams are stdout and stderr. The
// tests using it fail before a client is built.
func newAnalyticsTestDeps(stdout, stderr *bytes.Buffer) *shared.Deps {
	return &shared.Deps{IO: &shared.IO{Out: stdout, ErrOut: stderr}, LookupEnv: os.LookupEnv, Now: time.Now}
}

func TestAnalyticsSalesDownloadsAfterSlowPreparation(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_KEY_ID", "KEY_ID")
	t.Setenv("ASC_ISSUER_ID", "ISSUER_ID")
	t.Setenv("ASC_PRIVATE_KEY", string(compareTestPrivateKeyPEM(t)))
	t.Setenv("ASC_TIMEOUT", "")
	t.Setenv("ASC_UPLOAD_TIMEOUT", "1m")

	report := compareGzipFixture(t, compareSalesReportTSV())
	asctest.SwapDefaultTransport(t, compareRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		select {
		case <-req.Context().Done():
			return nil, req.Context().Err()
		case <-time.After(31 * time.Second):
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(report))}, nil
		}
	}))

	path := filepath.Join(t.TempDir(), "sales.tsv.gz")
	d := shared.DefaultDeps()
	d.IO.Out = io.Discard
	cmd := newAnalyticsSalesCommand(d)
	if err := cmd.FlagSet.Parse([]string{"--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--date", "2026-01-01", "--output", path}); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		if err := cmd.Exec(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
	})
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, report) {
		t.Fatalf("downloaded %d bytes, want %d matching bytes, err %v", len(got), len(report), err)
	}
}

func TestAnalyticsSalesValidationErrors(t *testing.T) {
	t.Setenv("ASC_VENDOR_NUMBER", "")
	t.Setenv("ASC_ANALYTICS_VENDOR_NUMBER", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing vendor",
			args:    []string{"analytics", "sales", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "DAILY", "--date", "2024-01-20"},
			wantErr: "--vendor is required",
		},
		{
			name:    "missing type",
			args:    []string{"analytics", "sales", "--vendor", "12345678", "--subtype", "SUMMARY", "--frequency", "DAILY", "--date", "2024-01-20"},
			wantErr: "--type is required",
		},
		{
			name:    "missing subtype",
			args:    []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--frequency", "DAILY", "--date", "2024-01-20"},
			wantErr: "--subtype is required",
		},
		{
			name:    "missing frequency",
			args:    []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--date", "2024-01-20"},
			wantErr: "--frequency is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, err := runAnalyticsCommand(t, test.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", err)
			}

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected error %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestAnalyticsSalesRequiresDateForNonDailyFrequency(t *testing.T) {
	stdout, stderr, err := runAnalyticsCommand(t, []string{
		"analytics", "sales",
		"--vendor", "12345678",
		"--type", "SALES",
		"--subtype", "SUMMARY",
		"--frequency", "WEEKLY",
	})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected usage error, got %v", err)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--date is required for WEEKLY reports") {
		t.Fatalf("expected conditional date error, got %q", stderr)
	}
}

func TestAnalyticsRequestValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "missing app",
			args:    []string{"analytics", "request", "--access-type", "ONGOING"},
			wantErr: "--app is required",
		},
		{
			name:    "missing access type",
			args:    []string{"analytics", "request", "--app", "APP_ID"},
			wantErr: "--access-type is required",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, err := runAnalyticsCommand(t, test.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", err)
			}

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected error %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestAnalyticsRequestsValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")

	stdout, stderr, err := runAnalyticsCommand(t, []string{"analytics", "requests"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--app is required") {
		t.Fatalf("expected missing app error, got %q", stderr)
	}
}

func TestAnalyticsViewValidationErrors(t *testing.T) {
	stdout, stderr, err := runAnalyticsCommand(t, []string{"analytics", "view"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected ErrHelp, got %v", err)
	}

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "--request-id is required") {
		t.Fatalf("expected missing request-id error, got %q", stderr)
	}
}

func TestAnalyticsDownloadValidationErrors(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantErr   string
		wantParam string
	}{
		{
			name:    "missing request id",
			args:    []string{"analytics", "download"},
			wantErr: "--request-id is required",
		},
		{
			name:    "missing instance id",
			args:    []string{"analytics", "download", "--request-id", "11111111-1111-1111-1111-111111111111"},
			wantErr: "--instance-id is required",
		},
		{
			name:      "output with report lookup",
			args:      []string{"analytics", "download", "--report", "Example", "--output", "result.gz"},
			wantErr:   "--report cannot be combined with --output",
			wantParam: "--report",
		},
		{
			name:      "output with all segments",
			args:      []string{"analytics", "download", "--request-id", "11111111-1111-1111-1111-111111111111", "--instance-id", "instance-1", "--all-segments", "--output", "result.gz"},
			wantErr:   "--all-segments cannot be combined with --output",
			wantParam: "--output",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, err := runAnalyticsCommand(t, test.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", err)
			}

			if test.wantParam != "" {
				if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticConflictingInput || diagnostic.Parameter != test.wantParam {
					t.Fatalf("diagnostic = %+v, want conflict on %s", diagnostic, test.wantParam)
				}
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected error %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

func TestAnalyticsDownloadOutputDirDiagnosticsAndHints(t *testing.T) {
	existingDir := t.TempDir()
	instance := []string{"analytics", "download", "--request-id", "11111111-1111-1111-1111-111111111111", "--instance-id", "inst-1"}
	for _, tc := range []struct {
		name      string
		args      []string
		wantCode  shared.DiagnosticCode
		wantHints []string
		forbid    string
	}{
		{name: "existing output-dir", args: append(instance, "--all-segments", "--output-dir", existingDir), wantHints: []string{"--output-dir"}},
		{name: "existing output-dir in report mode", args: []string{"analytics", "download", "--app", "123456789", "--report", "App Sessions Standard", "--since", "2026-11-01", "--output-dir", existingDir}, wantHints: []string{"--output-dir"}, forbid: "--segment-id"},
		{name: "missing parent output-dir", args: append(instance, "--all-segments", "--output-dir", filepath.Join(t.TempDir(), "missing", "out")), wantHints: []string{"--output-dir"}},
		{name: "output-dir requires all-segments", args: append(instance, "--output-dir", filepath.Join(t.TempDir(), "out")), wantCode: shared.DiagnosticConflictingInput, wantHints: []string{"--all-segments", "--segment-id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runAnalyticsCommand(t, tc.args)
			if diag, ok := shared.DiagnosticFromError(err); tc.wantCode != "" && (!ok || diag.Code != tc.wantCode || diag.Parameter != "--output-dir") {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s on --output-dir", diag, ok, tc.wantCode)
			}
			hint := shared.JSONRecoveryHint(err)
			for _, want := range tc.wantHints {
				if !strings.Contains(hint, want) {
					t.Fatalf("JSONRecoveryHint = %q, want %s", hint, want)
				}
			}
			if tc.forbid != "" && strings.Contains(hint, tc.forbid) {
				t.Fatalf("JSONRecoveryHint = %q names %s, which this mode rejects", hint, tc.forbid)
			}
		})
	}
}

func TestAnalyticsSalesValidationDiagnostics(t *testing.T) {
	t.Setenv("ASC_VENDOR_NUMBER", "")
	t.Setenv("ASC_ANALYTICS_VENDOR_NUMBER", "")

	for _, tc := range []struct {
		name      string
		args      []string
		wantCode  shared.DiagnosticCode
		wantParam string
		wantHint  string
	}{
		{
			name:      "invalid type",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "BOGUS", "--subtype", "SUMMARY", "--frequency", "DAILY"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--type",
			wantHint:  "asc analytics sales --help",
		},
		{
			name:      "invalid subtype",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "BOGUS", "--frequency", "DAILY"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--subtype",
			wantHint:  "asc analytics sales --help",
		},
		{
			name:      "invalid frequency",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "HOURLY"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--frequency",
			wantHint:  "asc analytics sales --help",
		},
		{
			name:      "unsupported frequency for subtype",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "INSTALLS", "--subtype", "SUMMARY", "--frequency", "DAILY"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--frequency",
			wantHint:  "SUMMARY (MONTHLY)",
		},
		{
			name:      "unsupported subtype for type",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "WIN_BACK_ELIGIBILITY", "--subtype", "DETAILED", "--frequency", "DAILY"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--subtype",
			wantHint:  "--type WIN_BACK_ELIGIBILITY supports --subtype (--frequency): SUMMARY (DAILY).",
		},
		{
			name:      "missing weekly date",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "WEEKLY"},
			wantCode:  shared.DiagnosticRequiredInputMissing,
			wantParam: "--date",
			wantHint:  "--date",
		},
		{
			name:      "invalid weekly weekday",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "WEEKLY", "--date", "2026-12-10"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--date",
			wantHint:  "--date",
		},
		{
			name:      "invalid monthly date",
			args:      []string{"analytics", "sales", "--vendor", "12345678", "--type", "SALES", "--subtype", "SUMMARY", "--frequency", "MONTHLY", "--date", "2026"},
			wantCode:  shared.DiagnosticInvalidInput,
			wantParam: "--date",
			wantHint:  "--date",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runAnalyticsCommand(t, tc.args)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("error = %v, want flag.ErrHelp", err)
			}
			diag, ok := shared.DiagnosticFromError(err)
			if !ok || diag.Code != tc.wantCode || diag.Parameter != tc.wantParam {
				t.Fatalf("diagnostic = %+v (ok=%v), want %s on %q", diag, ok, tc.wantCode, tc.wantParam)
			}
			if hint := shared.JSONRecoveryHint(err); !strings.Contains(hint, tc.wantHint) {
				t.Fatalf("JSONRecoveryHint = %q, missing %q", hint, tc.wantHint)
			}
		})
	}
}
