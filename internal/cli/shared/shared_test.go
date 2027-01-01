package shared

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func captureOutput(t *testing.T, fn func()) (string, string) {
	t.Helper()

	oldStdout := os.Stdout
	oldStderr := os.Stderr

	rOut, wOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create stdout pipe: %v", err)
	}
	rErr, wErr, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create stderr pipe: %v", err)
	}

	os.Stdout = wOut
	os.Stderr = wErr

	outC := make(chan string)
	errC := make(chan string)

	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, rOut)
		_ = rOut.Close()
		outC <- buf.String()
	}()

	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, rErr)
		_ = rErr.Close()
		errC <- buf.String()
	}()

	defer func() {
		os.Stdout = oldStdout
		os.Stderr = oldStderr
		_ = wOut.Close()
		_ = wErr.Close()
	}()

	fn()

	_ = wOut.Close()
	_ = wErr.Close()

	stdout := <-outC
	stderr := <-errC

	os.Stdout = oldStdout
	os.Stderr = oldStderr

	return stdout, stderr
}

func resetDefaultOutput(t *testing.T) {
	t.Helper()
	ResetDefaultOutputFormat()
	t.Cleanup(func() {
		ResetDefaultOutputFormat()
	})
}

func setTerminalDetection(t *testing.T, detector func(fd int) bool) {
	t.Helper()
	previous := isTerminal
	isTerminal = detector
	t.Cleanup(func() {
		isTerminal = previous
	})
}

func clearCIEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"CI",
		"GITHUB_ACTIONS",
		"GITLAB_CI",
		"CIRCLECI",
		"BUILDKITE",
		"BITRISE_IO",
		"TF_BUILD",
		"TRAVIS",
		"APPVEYOR",
		"TEAMCITY_VERSION",
		"JENKINS_URL",
	} {
		t.Setenv(key, "")
	}
}

func TestDefaultOutputFormat_UnsetReturnsJSON(t *testing.T) {
	resetDefaultOutput(t)
	setTerminalDetection(t, func(int) bool { return false })
	t.Setenv("ASC_DEFAULT_OUTPUT", "")
	os.Unsetenv("ASC_DEFAULT_OUTPUT")
	if got := DefaultDeps().DefaultOutputFormat(); got != "json" {
		t.Fatalf("expected json, got %q", got)
	}
}

func TestDefaultOutputFormat_UnsetReturnsTableWhenStdoutTTY(t *testing.T) {
	resetDefaultOutput(t)
	setTerminalDetection(t, func(int) bool { return true })
	clearCIEnvironment(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "")
	os.Unsetenv("ASC_DEFAULT_OUTPUT")

	if got := DefaultDeps().DefaultOutputFormat(); got != "table" {
		t.Fatalf("expected table, got %q", got)
	}
}

func TestDefaultOutputFormat_UnsetReturnsJSONWhenStdoutTTYInCI(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		value string
	}{
		{name: "generic", key: "CI", value: "true"},
		{name: "GitHub Actions", key: "GITHUB_ACTIONS", value: "1"},
		{name: "GitLab", key: "GITLAB_CI", value: "yes"},
		{name: "CircleCI", key: "CIRCLECI", value: "on"},
		{name: "Buildkite", key: "BUILDKITE", value: "y"},
		{name: "Bitrise", key: "BITRISE_IO", value: "true"},
		{name: "Azure Pipelines", key: "TF_BUILD", value: "true"},
		{name: "Travis", key: "TRAVIS", value: "true"},
		{name: "AppVeyor", key: "APPVEYOR", value: "true"},
		{name: "TeamCity", key: "TEAMCITY_VERSION", value: "2026.1"},
		{name: "Jenkins", key: "JENKINS_URL", value: "https://ci.example.test"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetDefaultOutput(t)
			setTerminalDetection(t, func(int) bool { return true })
			clearCIEnvironment(t)
			t.Setenv("ASC_DEFAULT_OUTPUT", "")
			os.Unsetenv("ASC_DEFAULT_OUTPUT")
			t.Setenv(tt.key, tt.value)

			if got := DefaultDeps().DefaultOutputFormat(); got != "json" {
				t.Fatalf("DefaultOutputFormat() = %q, want json", got)
			}
		})
	}
}

func TestDefaultOutputFormat_FalseCIMarkersKeepTTYTableDefault(t *testing.T) {
	resetDefaultOutput(t)
	setTerminalDetection(t, func(int) bool { return true })
	clearCIEnvironment(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "")
	os.Unsetenv("ASC_DEFAULT_OUTPUT")
	t.Setenv("CI", "false")
	t.Setenv("GITHUB_ACTIONS", "0")

	if got := DefaultDeps().DefaultOutputFormat(); got != "table" {
		t.Fatalf("DefaultOutputFormat() = %q, want table", got)
	}
}

func TestDefaultOutputFormat_ExplicitEnvOverridesCI(t *testing.T) {
	resetDefaultOutput(t)
	setTerminalDetection(t, func(int) bool { return true })
	clearCIEnvironment(t)
	t.Setenv("CI", "true")
	t.Setenv("ASC_DEFAULT_OUTPUT", "table")

	if got := DefaultDeps().DefaultOutputFormat(); got != "table" {
		t.Fatalf("DefaultOutputFormat() = %q, want explicit table", got)
	}
}

func TestNormalizeASCTerritoryCSVSupportsCommaContainingNames(t *testing.T) {
	got, err := NormalizeASCTerritoryCSV("Moldova, Republic of,Bolivia, Plurinational State of")
	if err != nil {
		t.Fatalf("unexpected normalize error: %v", err)
	}
	want := []string{"MDA", "BOL"}
	if len(got) != len(want) {
		t.Fatalf("expected %d territories, got %d (%v)", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected %v, got %v", want, got)
		}
	}
}

func TestNormalizeASCTerritoryCSVSupportsMixedCommaAndSimpleNames(t *testing.T) {
	got, err := NormalizeASCTerritoryCSV("Moldova, Republic of,US,France")
	if err != nil {
		t.Fatalf("unexpected normalize error: %v", err)
	}
	want := []string{"MDA", "USA", "FRA"}
	if len(got) != len(want) {
		t.Fatalf("expected %d territories, got %d (%v)", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected %v, got %v", want, got)
		}
	}
}

func TestNormalizeASCTerritoryCSVReturnsAmbiguousTerritoryError(t *testing.T) {
	_, err := NormalizeASCTerritoryCSV("Congo,US")
	if err == nil {
		t.Fatal("expected ambiguous territory error, got nil")
	}
	if !strings.Contains(err.Error(), "is ambiguous") {
		t.Fatalf("expected ambiguous error, got %v", err)
	}
}

func TestParseASCTerritoryValueCSVSupportsCommaContainingNames(t *testing.T) {
	got, err := ParseASCTerritoryValueCSV("Moldova, Republic of:P1,US:P2")
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	want := []ASCTerritoryValuePair{
		{TerritoryID: "MDA", Value: "P1"},
		{TerritoryID: "USA", Value: "P2"},
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d entries, got %d (%v)", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected %v, got %v", want, got)
		}
	}
}

func TestParseASCTerritoryValueCSVRejectsMissingValue(t *testing.T) {
	_, err := ParseASCTerritoryValueCSV("US:")
	if err == nil {
		t.Fatal("expected missing value error, got nil")
	}
	if !strings.Contains(err.Error(), "--prices must use TERRITORY:PRICE_POINT_ID entries") {
		t.Fatalf("expected usage error, got %v", err)
	}
}

func TestParseASCTerritoryValueCSVRejectsMissingSeparator(t *testing.T) {
	_, err := ParseASCTerritoryValueCSV("US")
	if err == nil {
		t.Fatal("expected missing separator error, got nil")
	}
	if !strings.Contains(err.Error(), "--prices must use TERRITORY:PRICE_POINT_ID entries") {
		t.Fatalf("expected usage error, got %v", err)
	}
}

func TestParseASCTerritoryValueCSVPropagatesTerritoryNormalizationErrors(t *testing.T) {
	_, err := ParseASCTerritoryValueCSV("Unknownland:P1")
	if err == nil {
		t.Fatal("expected territory normalization error, got nil")
	}
	if !strings.Contains(err.Error(), "could not be mapped") {
		t.Fatalf("expected normalization error, got %v", err)
	}
}

func TestDefaultOutputFormat_MD(t *testing.T) {
	resetDefaultOutput(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "md")
	if got := DefaultDeps().DefaultOutputFormat(); got != "md" {
		t.Fatalf("expected md, got %q", got)
	}
}

func TestDefaultOutputFormat_JSON(t *testing.T) {
	resetDefaultOutput(t)
	setTerminalDetection(t, func(int) bool { return true })
	t.Setenv("ASC_DEFAULT_OUTPUT", "json")
	if got := DefaultDeps().DefaultOutputFormat(); got != "json" {
		t.Fatalf("expected json, got %q", got)
	}
}

func TestDefaultOutputFormat_CaseInsensitive(t *testing.T) {
	for _, value := range []string{"TABLE", "Table", "tAbLe", "MARKDOWN", "JSON"} {
		t.Run(value, func(t *testing.T) {
			resetDefaultOutput(t)
			t.Setenv("ASC_DEFAULT_OUTPUT", value)
			got := DefaultDeps().DefaultOutputFormat()
			expected := strings.ToLower(value)
			if got != expected {
				t.Fatalf("expected %q, got %q", expected, got)
			}
		})
	}
}

func TestDefaultOutputFormat_WhitespaceHandled(t *testing.T) {
	resetDefaultOutput(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "  table  ")
	if got := DefaultDeps().DefaultOutputFormat(); got != "table" {
		t.Fatalf("expected table, got %q", got)
	}
}

func TestDefaultOutputFormat_InvalidFallsBackToJSON(t *testing.T) {
	resetDefaultOutput(t)
	setTerminalDetection(t, func(int) bool { return true })
	t.Setenv("ASC_DEFAULT_OUTPUT", "xml")
	stdout, stderr := captureOutput(t, func() {
		got := DefaultDeps().DefaultOutputFormat()
		if got != "json" {
			t.Fatalf("expected json fallback, got %q", got)
		}
	})
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "invalid ASC_DEFAULT_OUTPUT value") {
		t.Fatalf("expected warning on stderr, got %q", stderr)
	}
}

func TestBindOutputFlagsUsesDefaultOutputFormat(t *testing.T) {
	resetDefaultOutput(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "table")

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	output := DefaultDeps().BindOutputFlags(fs)
	if output.Output == nil || output.Pretty == nil {
		t.Fatal("expected output flag pointers to be set")
	}
	if *output.Output != "table" {
		t.Fatalf("expected output default table, got %q", *output.Output)
	}
	if *output.Pretty {
		t.Fatal("expected pretty default false")
	}
}

func TestBindOutputFlagsUsesTTYAwareDefaultWhenEnvUnset(t *testing.T) {
	resetDefaultOutput(t)
	setTerminalDetection(t, func(int) bool { return true })
	clearCIEnvironment(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "")
	os.Unsetenv("ASC_DEFAULT_OUTPUT")

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	output := DefaultDeps().BindOutputFlags(fs)
	if output.Output == nil {
		t.Fatal("expected output flag pointer to be set")
	}
	if *output.Output != "table" {
		t.Fatalf("expected output default table on TTY, got %q", *output.Output)
	}
}

func TestBindOutputFlagsParsesValues(t *testing.T) {
	resetDefaultOutput(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "json")

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	output := DefaultDeps().BindOutputFlags(fs)
	if err := fs.Parse([]string{"--output", "markdown", "--pretty"}); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if *output.Output != "markdown" {
		t.Fatalf("expected output markdown, got %q", *output.Output)
	}
	if !*output.Pretty {
		t.Fatal("expected pretty true after parse")
	}
}

func TestBindOutputFlagsWithParsesCustomFlagName(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	output := BindOutputFlagsWith(fs, "format", "json", "Output format: json (default), table, markdown")
	if err := fs.Parse([]string{"--format", "markdown", "--pretty"}); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if *output.Output != "markdown" {
		t.Fatalf("expected format markdown, got %q", *output.Output)
	}
	if !*output.Pretty {
		t.Fatal("expected pretty true after parse")
	}
}

func TestBindOutputFlagsWithDefaultsFlagNameToOutput(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	output := BindOutputFlagsWith(fs, "", "json", "Output format: json (default), table, markdown")
	if err := fs.Parse([]string{"--output", "table"}); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if *output.Output != "table" {
		t.Fatalf("expected output table, got %q", *output.Output)
	}
}

func TestBindPrettyJSONFlagDefaultsFalseAndParses(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	pretty := BindPrettyJSONFlag(fs)
	if pretty == nil {
		t.Fatal("expected pretty flag pointer to be set")
		return
	}
	if *pretty {
		t.Fatal("expected pretty default false")
	}

	if err := fs.Parse([]string{"--pretty"}); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !*pretty {
		t.Fatal("expected pretty true after parse")
	}
}

func TestNormalizeOutputFormat(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		output string
	}{
		{name: "json unchanged", input: "json", output: "json"},
		{name: "uppercase lowered", input: "TABLE", output: "table"},
		{name: "md alias canonicalized", input: "md", output: "markdown"},
		{name: "md alias canonicalized uppercase", input: "MD", output: "markdown"},
		{name: "trimmed and lowered", input: "  TABLE  ", output: "table"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeOutputFormat(tc.input); got != tc.output {
				t.Fatalf("NormalizeOutputFormat(%q) = %q, want %q", tc.input, got, tc.output)
			}
		})
	}
}

func TestValidateOutputFormat(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		pretty     bool
		wantFormat string
		wantErr    string
	}{
		{name: "empty defaults json", input: "", pretty: false, wantFormat: "json"},
		{name: "json allows pretty", input: "json", pretty: true, wantFormat: "json"},
		{name: "md alias", input: "md", pretty: false, wantFormat: "markdown"},
		{name: "table pretty rejected", input: "table", pretty: true, wantErr: "--pretty is only valid with JSON output"},
		{name: "unsupported rejected", input: "yaml", pretty: false, wantErr: `(got "yaml")`},
		{name: "unsupported preserves whitespace", input: " yaml ", pretty: false, wantErr: `(got " yaml ")`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateOutputFormat(tc.input, tc.pretty)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.wantFormat {
				t.Fatalf("expected format %q, got %q", tc.wantFormat, got)
			}
		})
	}
}

func TestValidateOutputFormatAllowed(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		pretty     bool
		allowed    []string
		wantFormat string
		wantErr    string
	}{
		{name: "text allowed", input: "text", pretty: false, allowed: []string{"text", "json"}, wantFormat: "text"},
		{name: "json default allowed", input: "", pretty: false, allowed: []string{"text", "json"}, wantFormat: "json"},
		{name: "md unsupported when not allowed", input: "md", pretty: false, allowed: []string{"text", "json"}, wantErr: `--output must be one of: text, json (got "md")`},
		{name: "alias allowed when markdown allowed", input: "md", pretty: false, allowed: []string{"markdown", "json"}, wantFormat: "markdown"},
		{name: "pretty rejected for text", input: "text", pretty: true, allowed: []string{"text", "json"}, wantErr: "--pretty is only valid with JSON output"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateOutputFormatAllowed(tc.input, tc.pretty, tc.allowed...)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.wantFormat {
				t.Fatalf("expected format %q, got %q", tc.wantFormat, got)
			}
		})
	}
}

func TestValidateOutputFormatAllowed_EmptyAllowedFallsBackToDefaultSet(t *testing.T) {
	got, err := ValidateOutputFormatAllowed("table", false)
	if err != nil {
		t.Fatalf("unexpected error for default allowed set: %v", err)
	}
	if got != "table" {
		t.Fatalf("expected table, got %q", got)
	}

	_, err = ValidateOutputFormatAllowed("yaml", false)
	if err == nil || !strings.Contains(err.Error(), `(got "yaml")`) {
		t.Fatalf("expected unsupported format error, got %v", err)
	}
}

func TestPrintOutputWithRenderers_JSONPath(t *testing.T) {
	stdout, _ := captureOutput(t, func() {
		if err := DefaultDeps().PrintOutputWithRenderers(
			map[string]string{"status": "ok"},
			"json",
			false,
			func() error { t.Fatal("table renderer should not run"); return nil },
			func() error { t.Fatal("markdown renderer should not run"); return nil },
		); err != nil {
			t.Fatalf("PrintOutputWithRenderers() error = %v", err)
		}
	})
	if !strings.Contains(stdout, `"status":"ok"`) {
		t.Fatalf("expected JSON output, got %q", stdout)
	}
}

func TestPrintOutputWithRenderers_JSONPrettyPath(t *testing.T) {
	stdout, _ := captureOutput(t, func() {
		if err := DefaultDeps().PrintOutputWithRenderers(
			map[string]string{"status": "ok"},
			"json",
			true,
			func() error { t.Fatal("table renderer should not run"); return nil },
			func() error { t.Fatal("markdown renderer should not run"); return nil },
		); err != nil {
			t.Fatalf("PrintOutputWithRenderers() error = %v", err)
		}
	})
	if !strings.Contains(stdout, `"status": "ok"`) {
		t.Fatalf("expected pretty JSON output, got %q", stdout)
	}
}

func TestPrintOutputWithRenderers_EmptyFormatDefaultsJSON(t *testing.T) {
	stdout, _ := captureOutput(t, func() {
		if err := DefaultDeps().PrintOutputWithRenderers(
			map[string]string{"status": "ok"},
			"",
			false,
			func() error { t.Fatal("table renderer should not run"); return nil },
			func() error { t.Fatal("markdown renderer should not run"); return nil },
		); err != nil {
			t.Fatalf("PrintOutputWithRenderers() error = %v", err)
		}
	})
	if !strings.Contains(stdout, `"status":"ok"`) {
		t.Fatalf("expected JSON output for empty format, got %q", stdout)
	}
}

func TestPrintOutputWithRenderers_TableAndMarkdownPaths(t *testing.T) {
	tableCalls := 0
	markdownCalls := 0

	if err := DefaultDeps().PrintOutputWithRenderers(
		struct{}{},
		"table",
		false,
		func() error { tableCalls++; return nil },
		func() error { markdownCalls++; return nil },
	); err != nil {
		t.Fatalf("table output error = %v", err)
	}
	if tableCalls != 1 || markdownCalls != 0 {
		t.Fatalf("expected table=1 markdown=0, got table=%d markdown=%d", tableCalls, markdownCalls)
	}

	if err := DefaultDeps().PrintOutputWithRenderers(
		struct{}{},
		"md",
		false,
		func() error { tableCalls++; return nil },
		func() error { markdownCalls++; return nil },
	); err != nil {
		t.Fatalf("markdown output error = %v", err)
	}
	if tableCalls != 1 || markdownCalls != 1 {
		t.Fatalf("expected table=1 markdown=1, got table=%d markdown=%d", tableCalls, markdownCalls)
	}
}

func TestPrintOutputWithRenderers_RejectsPrettyForNonJSON(t *testing.T) {
	err := DefaultDeps().PrintOutputWithRenderers(struct{}{}, "table", true, func() error { return nil }, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "--pretty is only valid with JSON output") {
		t.Fatalf("expected pretty validation error, got %v", err)
	}
}

func TestPrintOutputWithRenderers_RequiresTableRenderer(t *testing.T) {
	err := DefaultDeps().PrintOutputWithRenderers(struct{}{}, "table", false, nil, func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "table renderer is required") {
		t.Fatalf("expected table renderer required error, got %v", err)
	}
}

func TestPrintOutputWithRenderers_RequiresMarkdownRenderer(t *testing.T) {
	err := DefaultDeps().PrintOutputWithRenderers(struct{}{}, "markdown", false, func() error { return nil }, nil)
	if err == nil || !strings.Contains(err.Error(), "markdown renderer is required") {
		t.Fatalf("expected markdown renderer required error, got %v", err)
	}
}

type testPageAttributes struct {
	Name string `json:"name"`
}

func makeTruncatedTestPage(items int, next string, meta string) *asc.Response[testPageAttributes] {
	data := make([]asc.Resource[testPageAttributes], 0, items)
	for i := range items {
		data = append(data, asc.Resource[testPageAttributes]{
			Type:       asc.ResourceTypeApps,
			ID:         fmt.Sprintf("item-%d", i),
			Attributes: testPageAttributes{Name: fmt.Sprintf("Item %d", i)},
		})
	}
	page := &asc.Response[testPageAttributes]{
		Data:  data,
		Links: asc.Links{Next: next},
	}
	if meta != "" {
		page.Meta = json.RawMessage(meta)
	}
	return page
}

// rawOnlyPage implements asc.PaginatedResponse without a countable item slice
// to exercise the generic truncation notice.
type rawOnlyPage struct {
	links asc.Links
	data  json.RawMessage
}

func (r *rawOnlyPage) GetLinks() *asc.Links { return &r.links }
func (r *rawOnlyPage) GetData() any         { return r.data }

func TestPrintOutputTruncationWarning(t *testing.T) {
	const nextURL = "https://api.appstoreconnect.apple.com/v1/apps?cursor=abc"
	for _, tt := range []struct {
		name       string
		args       []string
		data       any
		wantStderr string
		wantStdout []string
	}{
		{
			name:       "total available",
			data:       makeTruncatedTestPage(2, nextURL, `{"paging":{"total":7,"limit":2}}`),
			wantStderr: "Warning: showing 2 of 7 results; more pages exist (use --paginate or --next where supported)\n",
			wantStdout: []string{`"item-0"`, `"item-1"`},
		},
		{
			name:       "count without total",
			data:       makeTruncatedTestPage(3, nextURL, ""),
			wantStderr: "Warning: showing 3 results; more pages exist (use --paginate or --next where supported)\n",
		},
		{
			name:       "count unavailable",
			data:       &rawOnlyPage{links: asc.Links{Next: nextURL}, data: json.RawMessage(`[{"id":"a"}]`)},
			wantStderr: "Warning: more pages exist (use --paginate or --next where supported)\n",
		},
		{
			name: "typed limit reached",
			args: []string{"--limit", "2"},
			data: makeTruncatedTestPage(2, nextURL, `{"paging":{"total":7,"limit":2}}`),
		},
		{
			name:       "fewer rows than the typed limit",
			args:       []string{"--limit", "5"},
			data:       makeTruncatedTestPage(2, nextURL, `{"paging":{"total":7,"limit":5}}`),
			wantStderr: "Warning: showing 2 of 7 results; more pages exist (use --paginate or --next where supported)\n",
		},
		{
			name:       "empty filtered page without a limit",
			data:       makeTruncatedTestPage(0, nextURL, ""),
			wantStderr: "Warning: showing 0 results; more pages exist (use --paginate or --next where supported)\n",
		},
		{
			name:       "typed maximum",
			args:       []string{"--limit", "200"},
			data:       makeTruncatedTestPage(200, nextURL, `{"paging":{"total":201,"limit":200}}`),
			wantStderr: "Warning: showing 200 of 201 results; more pages exist (use --paginate or --next where supported)\n",
		},
		// PaginateAll erases links.next on aggregated results, so this models a
		// fully paginated response.
		{name: "no next link", data: makeTruncatedTestPage(4, "", `{"paging":{"total":4,"limit":200}}`)},
		{name: "non-paginated data", data: map[string]string{"status": "ok"}},
		{name: "typed nil page", data: (*asc.Response[testPageAttributes])(nil), wantStdout: []string{"null"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr := captureOutput(t, func() {
				d := DefaultDeps()
				fs := flag.NewFlagSet("list", flag.ContinueOnError)
				fs.Int("limit", 0, "")
				command := &ffcli.Command{Name: "list", FlagSet: fs, Exec: func(context.Context, []string) error {
					return d.PrintOutput(tt.data, "json", false)
				}}
				WrapCommandOutputValidation(command, d)
				if err := command.ParseAndRun(context.Background(), tt.args); err != nil {
					t.Errorf("list error = %v", err)
				}
			})

			if stderr != tt.wantStderr {
				t.Fatalf("stderr = %q, want %q", stderr, tt.wantStderr)
			}
			if !json.Valid([]byte(stdout)) {
				t.Fatalf("stdout is not valid JSON: %q", stdout)
			}
			for _, want := range tt.wantStdout {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want it to contain %s", stdout, want)
				}
			}
		})
	}
}

func TestPrintOutputWithRenderers_WarnsAfterTableRender(t *testing.T) {
	page := makeTruncatedTestPage(1, "https://api.appstoreconnect.apple.com/v1/apps?cursor=abc", `{"paging":{"total":9,"limit":1}}`)

	_, stderr := captureOutput(t, func() {
		if err := DefaultDeps().PrintOutputWithRenderers(
			page,
			"table",
			false,
			func() error { return nil },
			func() error { t.Error("markdown renderer should not run"); return nil },
		); err != nil {
			t.Errorf("PrintOutputWithRenderers() error = %v", err)
		}
	})

	want := "Warning: showing 1 of 9 results; more pages exist (use --paginate or --next where supported)\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
}

func TestPrintOutputWithRenderers_NoWarningWhenRendererFails(t *testing.T) {
	page := makeTruncatedTestPage(1, "https://api.appstoreconnect.apple.com/v1/apps?cursor=abc", "")

	_, stderr := captureOutput(t, func() {
		err := DefaultDeps().PrintOutputWithRenderers(
			page,
			"table",
			false,
			func() error { return errors.New("render failed") },
			func() error { return nil },
		)
		if err == nil || !strings.Contains(err.Error(), "render failed") {
			t.Errorf("expected renderer error, got %v", err)
		}
	})

	if stderr != "" {
		t.Fatalf("expected no warning after failed render, got %q", stderr)
	}
}

func TestBindMetadataOutputFlagsUsesJSONDefault(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	output := BindMetadataOutputFlags(fs)
	if output.OutputFormat == nil || output.Pretty == nil {
		t.Fatal("expected metadata output flag pointers to be set")
	}
	if *output.OutputFormat != "json" {
		t.Fatalf("expected output-format default json, got %q", *output.OutputFormat)
	}
	if *output.Pretty {
		t.Fatal("expected pretty default false")
	}
}

func TestBindMetadataOutputFlagsParsesValues(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	output := BindMetadataOutputFlags(fs)
	if err := fs.Parse([]string{"--output-format", "markdown", "--pretty"}); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	if *output.OutputFormat != "markdown" {
		t.Fatalf("expected output-format markdown, got %q", *output.OutputFormat)
	}
	if !*output.Pretty {
		t.Fatal("expected pretty true after parse")
	}
}

func TestValidateNextURL_ValidAppStoreConnectURL(t *testing.T) {
	for _, next := range []string{
		"https://api.appstoreconnect.apple.com/v1/apps?cursor=abc",
		"https://api.enterprise.developer.apple.com/v1/certificates?cursor=abc",
	} {
		if err := validateNextURL(next); err != nil {
			t.Fatalf("validateNextURL(%q) error = %v", next, err)
		}
	}
}

func TestValidateNextURL_RejectsMalformedHost(t *testing.T) {
	tests := []string{
		"http://localhost:80:80/v1/apps?cursor=abc",
		"http://::1/v1/apps?cursor=abc",
	}

	for _, next := range tests {
		t.Run(next, func(t *testing.T) {
			err := validateNextURL(next)
			if err == nil {
				t.Fatalf("expected error for malformed URL %q", next)
			}
			if !strings.Contains(err.Error(), "--next must be a valid URL") {
				t.Fatalf("expected parse validation error, got %v", err)
			}
		})
	}
}

func TestProgressEnabled_RespectsNoProgressFlag(t *testing.T) {
	prevNoProgress := noProgress
	prevIsTerminal := isTerminal
	t.Cleanup(func() {
		SetNoProgress(prevNoProgress)
		isTerminal = prevIsTerminal
	})

	isTerminal = func(int) bool { return true }
	SetNoProgress(true)

	if DefaultDeps().ProgressEnabled() {
		t.Fatal("expected progress to be disabled when --no-progress is set")
	}
}

func TestProgressEnabled_DisabledWhenStderrNotTTY(t *testing.T) {
	prevNoProgress := noProgress
	prevIsTerminal := isTerminal
	t.Cleanup(func() {
		SetNoProgress(prevNoProgress)
		isTerminal = prevIsTerminal
	})

	isTerminal = func(int) bool { return false }
	SetNoProgress(false)

	if DefaultDeps().ProgressEnabled() {
		t.Fatal("expected progress to be disabled when stderr is not a TTY")
	}
}

func TestProgressEnabled_EnabledWhenTTYAndNotDisabled(t *testing.T) {
	prevNoProgress := noProgress
	prevIsTerminal := isTerminal
	t.Cleanup(func() {
		SetNoProgress(prevNoProgress)
		isTerminal = prevIsTerminal
	})

	isTerminal = func(int) bool { return true }
	SetNoProgress(false)

	if !DefaultDeps().ProgressEnabled() {
		t.Fatal("expected progress to be enabled when stderr is a TTY and --no-progress is not set")
	}
}

func TestResolveEnvKeyMaterial(t *testing.T) {
	for _, tc := range []struct {
		name, path, raw, encoded, wantPath, wantPEM, wantErr string
	}{
		{name: "path takes precedence", path: "/tmp/AuthKey.p8", raw: "ignored", encoded: "invalid", wantPath: "/tmp/AuthKey.p8"},
		{name: "base64 takes precedence", raw: "ignored", encoded: base64.StdEncoding.EncodeToString([]byte("key-data")), wantPEM: "key-data"},
		{name: "inline newlines are expanded", raw: "line1\nline2\\nline3", wantPEM: "line1\nline2\nline3"},
		{name: "invalid base64 does not fall back", raw: "ignored", encoded: "not-base64", wantErr: "ASC_PRIVATE_KEY_B64:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ASC_PRIVATE_KEY_PATH", tc.path)
			t.Setenv("ASC_PRIVATE_KEY", tc.raw)
			t.Setenv("ASC_PRIVATE_KEY_B64", tc.encoded)
			path, keyPEM, err := resolveEnvKeyMaterial()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected %q error, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil || path != tc.wantPath || keyPEM != tc.wantPEM {
				t.Fatalf("unexpected path or key material: path=%q err=%v", path, err)
			}
		})
	}
}

func TestCleanupTempPrivateKeysRemovesFile(t *testing.T) {
	resetPrivateKeyTemp(t)
	path, err := AltoolPrivateKeyPath(ResolvedAuthCredentials{KeyPEM: "key-data"})
	if err != nil {
		t.Fatalf("AltoolPrivateKeyPath() error: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected temp key file to exist, got %v", err)
	}
	if info.Mode().Perm()&0o077 != 0 && runtime.GOOS != "windows" {
		t.Fatalf("expected 0600 permissions, got %v", info.Mode().Perm())
	}

	CleanupTempPrivateKeys()

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected temp key file to be removed, got %v", err)
	}
	if privateKeyTempPath != "" {
		t.Fatalf("expected temp key path to be cleared, got %q", privateKeyTempPath)
	}
}

func TestFinalizeTempPrivateKeyRemovesFileOnChmodFailure(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "asc-key-*.p8")
	if err != nil {
		t.Fatalf("CreateTemp() error: %v", err)
	}
	// Close the handle up front so Chmod fails, exercising the error path.
	if err := file.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	if err := finalizeTempPrivateKey(file, []byte("key-data")); err == nil {
		t.Fatal("expected finalizeTempPrivateKey to fail on a closed file")
	}
	if _, err := os.Stat(file.Name()); err == nil || !os.IsNotExist(err) {
		t.Fatalf("expected temp key file to be removed after failure, got %v", err)
	}
}

func TestFinalizeTempPrivateKeyRemovesFileOnWriteFailure(t *testing.T) {
	temp, err := os.CreateTemp(t.TempDir(), "asc-key-*.p8")
	if err != nil {
		t.Fatalf("CreateTemp() error: %v", err)
	}
	if err := temp.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}

	// Reopen read-only so Chmod succeeds but Write fails.
	readOnly, err := os.Open(temp.Name())
	if err != nil {
		t.Fatalf("Open() error: %v", err)
	}

	if err := finalizeTempPrivateKey(readOnly, []byte("key-data")); err == nil {
		t.Fatal("expected finalizeTempPrivateKey to fail writing to a read-only handle")
	}
	if _, err := os.Stat(temp.Name()); err == nil || !os.IsNotExist(err) {
		t.Fatalf("expected temp key file to be removed after failure, got %v", err)
	}
}

func TestCheckMixedCredentialSourcesWarns(t *testing.T) {
	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() {
		strictAuth = previousStrict
	})
	t.Setenv(strictAuthEnvVar, "")

	stdout, stderr := captureOutput(t, func() {
		if err := checkMixedCredentialSourcesForKeyType(credentialSource{
			keyID:       "keychain",
			issuerID:    "env",
			keyMaterial: "env",
		}, config.CredentialKeyTypeTeam); err != nil {
			t.Fatalf("expected warning only, got %v", err)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if !strings.Contains(stderr, "Warning: credentials loaded from multiple sources") {
		t.Fatalf("expected mixed-source warning, got %q", stderr)
	}
}

func TestCheckMixedCredentialSourcesStrictErrors(t *testing.T) {
	previousStrict := strictAuth
	strictAuth = true
	t.Cleanup(func() {
		strictAuth = previousStrict
	})
	t.Setenv(strictAuthEnvVar, "")

	stdout, stderr := captureOutput(t, func() {
		if err := checkMixedCredentialSourcesForKeyType(credentialSource{
			keyID:       "keychain",
			issuerID:    "env",
			keyMaterial: "env",
		}, config.CredentialKeyTypeTeam); err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestCheckMixedCredentialSourcesStrictAuthEnvErrors(t *testing.T) {
	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() {
		strictAuth = previousStrict
	})
	t.Setenv(strictAuthEnvVar, "yes")

	stdout, stderr := captureOutput(t, func() {
		err := checkMixedCredentialSourcesForKeyType(credentialSource{
			keyID:       "keychain",
			issuerID:    "env",
			keyMaterial: "env",
		}, config.CredentialKeyTypeTeam)
		if diagnostic, _ := DiagnosticFromError(err); !errors.Is(err, ErrMissingAuth) || diagnostic.Code != DiagnosticConflictingInput {
			t.Fatalf("expected a conflicting-input authentication error, got %v", err)
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestCheckMixedCredentialSourcesIndividualStrictErrors(t *testing.T) {
	previousStrict := strictAuth
	strictAuth = true
	t.Cleanup(func() {
		strictAuth = previousStrict
	})
	t.Setenv(strictAuthEnvVar, "")

	stdout, stderr := captureOutput(t, func() {
		if err := checkMixedCredentialSourcesForKeyType(credentialSource{
			keyID:       "config",
			keyMaterial: "env",
		}, config.CredentialKeyTypeIndividual); err == nil {
			t.Fatal("expected error, got nil")
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
}

func TestStrictAuthEnabled_EnvTruthyValues(t *testing.T) {
	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() {
		strictAuth = previousStrict
	})

	values := []string{"1", "true", "TRUE", "yes", "y", "on", "On"}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			t.Setenv(strictAuthEnvVar, value)
			stdout, stderr := captureOutput(t, func() {
				if !strictAuthEnabled() {
					t.Fatalf("expected strict auth enabled for %q", value)
				}
			})
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
		})
	}
}

func TestStrictAuthEnabled_EnvFalseyValues(t *testing.T) {
	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() {
		strictAuth = previousStrict
	})

	values := []string{"0", "false", "FALSE", "no", "n", "off", "Off"}
	for _, value := range values {
		t.Run(value, func(t *testing.T) {
			t.Setenv(strictAuthEnvVar, value)
			stdout, stderr := captureOutput(t, func() {
				if strictAuthEnabled() {
					t.Fatalf("expected strict auth disabled for %q", value)
				}
			})
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr, got %q", stderr)
			}
		})
	}
}

func TestStrictAuthEnabled_InvalidValueWarnsAndDisables(t *testing.T) {
	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() {
		strictAuth = previousStrict
	})
	t.Setenv(strictAuthEnvVar, "maybe")
	resetInvalidStrictAuthWarnings()
	t.Cleanup(resetInvalidStrictAuthWarnings)

	stdout, stderr := captureOutput(t, func() {
		if strictAuthEnabled() {
			t.Fatal("expected strict auth to remain disabled for invalid value")
		}
		if strictAuthEnabled() {
			t.Fatal("expected strict auth to remain disabled for repeated invalid value checks")
		}
	})

	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
	if count := strings.Count(stderr, `invalid ASC_STRICT_AUTH value "maybe"`); count != 1 {
		t.Fatalf("expected one invalid value warning, got %d in %q", count, stderr)
	}
	if !strings.Contains(stderr, "strict auth disabled") {
		t.Fatalf("expected warning to explain conservative behavior, got %q", stderr)
	}
}

func TestGetASCClient_ProfileMissingSkipsEnvFallback(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeECDSAPEM(t, keyPath)

	cfg := &config.Config{
		DefaultKeyName: "personal",
		Keys: []config.Credential{
			{
				Name:           "personal",
				KeyID:          "KEY123",
				IssuerID:       "ISS456",
				PrivateKeyPath: keyPath,
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "missing")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() {
		selectedProfile = previousProfile
	})

	_, err := getASCClient()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestResolveCredentials_BypassKeychainPrefersConfigOverEnv(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	configKeyPath := filepath.Join(tempDir, "AuthKey-Config.p8")
	envKeyPath := filepath.Join(tempDir, "AuthKey-Env.p8")
	writeECDSAPEM(t, configKeyPath)
	writeECDSAPEM(t, envKeyPath)

	cfg := &config.Config{
		DefaultKeyName: "config",
		Keys: []config.Credential{
			{
				Name:           "config",
				KeyID:          "CFGKEY",
				IssuerID:       "CFGISS",
				PrivateKeyPath: configKeyPath,
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", envKeyPath)

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() {
		selectedProfile = previousProfile
	})

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if creds.keyID != "CFGKEY" || creds.issuerID != "CFGISS" || creds.keyPath != configKeyPath {
		t.Fatalf("expected config credentials to win, got %+v", creds)
	}
}

func TestResolveCredentials_BypassKeychainFallsBackToEnvWhenConfigMissing(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	envKeyPath := filepath.Join(tempDir, "AuthKey-Env.p8")
	writeECDSAPEM(t, envKeyPath)

	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", envKeyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() {
		selectedProfile = previousProfile
	})

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if creds.keyID != "ENVKEY" || creds.issuerID != "ENVISS" || creds.keyPath != envKeyPath {
		t.Fatalf("expected env fallback, got %+v", creds)
	}
}

// Regression: with ASC_BYPASS_KEYCHAIN=1, a container without HOME failed on the
// missing home directory although its environment held a complete key.
func TestResolveCredentials_BypassKeychainWithoutHomeUsesOnlyCompleteEnv(t *testing.T) {
	resetPrivateKeyTemp(t)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Chdir(t.TempDir())
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "/tmp/AuthKey.p8")

	resolved, err := resolveCredentials()
	if err != nil || resolved.keyID != "ENVKEY" || resolved.issuerID != "ENVISS" {
		t.Fatalf("resolveCredentials() = %+v, %v; want the environment key", resolved, err)
	}
	if _, err := resolveCredentialsForProfile("client"); !errors.Is(err, config.ErrNoHomeDirectory) {
		t.Fatalf("selected profile error = %v, want missing home directory", err)
	}
	t.Setenv("ASC_ISSUER_ID", "")
	if _, err := resolveCredentials(); !errors.Is(err, config.ErrNoHomeDirectory) {
		t.Fatalf("incomplete environment error = %v, want missing home directory", err)
	}
}

func TestResolveCredentials_IndividualEnvIgnoresIssuerID(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	envKeyPath := filepath.Join(tempDir, "AuthKey-Env.p8")
	writeECDSAPEM(t, envKeyPath)

	t.Setenv("ASC_CONFIG_PATH", filepath.Join(tempDir, "missing.json"))
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "STRAYISS")
	t.Setenv("ASC_KEY_TYPE", config.CredentialKeyTypeIndividual)
	t.Setenv("ASC_PRIVATE_KEY_PATH", envKeyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() {
		selectedProfile = previousProfile
	})

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if creds.keyID != "ENVKEY" || creds.keyType != config.CredentialKeyTypeIndividual || creds.keyPath != envKeyPath {
		t.Fatalf("expected individual env credentials, got %+v", creds)
	}
	if creds.issuerID != "" {
		t.Fatalf("expected individual credentials to ignore issuer ID, got %q", creds.issuerID)
	}
}

func TestResolveCredentials_IndividualStoredCredentialIgnoresIssuerID(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.json")
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeECDSAPEM(t, keyPath)

	cfg := &config.Config{
		DefaultKeyName: "individual",
		Keys: []config.Credential{
			{
				Name:           "individual",
				KeyID:          "CFGKEY",
				IssuerID:       "STRAYISS",
				PrivateKeyPath: keyPath,
				KeyType:        config.CredentialKeyTypeIndividual,
			},
		},
	}
	if err := config.SaveAt(configPath, cfg); err != nil {
		t.Fatalf("SaveAt() error: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() {
		selectedProfile = previousProfile
	})

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if creds.keyID != "CFGKEY" || creds.keyType != config.CredentialKeyTypeIndividual || creds.keyPath != keyPath {
		t.Fatalf("expected individual stored credentials, got %+v", creds)
	}
	if creds.issuerID != "" {
		t.Fatalf("expected individual credentials to ignore issuer ID, got %q", creds.issuerID)
	}
}

func TestResolveCredentials_DefaultSelectionErrorFallsBackToEnv(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	envKeyPath := filepath.Join(tempDir, "AuthKey-Env.p8")
	writeECDSAPEM(t, envKeyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", envKeyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		return nil, "", auth.ErrDefaultCredentialsNotFound
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if creds.keyID != "ENVKEY" || creds.issuerID != "ENVISS" || creds.keyPath != envKeyPath {
		t.Fatalf("expected env fallback after default-selection error, got %+v", creds)
	}
}

func TestResolveCredentials_KeychainNeedingApprovalIsADependencyFailure(t *testing.T) {
	for _, name := range []string{"ASC_BYPASS_KEYCHAIN", "ASC_PROFILE", "ASC_KEY_ID", "ASC_ISSUER_ID", "ASC_KEY_TYPE", "ASC_PRIVATE_KEY_PATH", "ASC_PRIVATE_KEY_B64", "ASC_PRIVATE_KEY"} {
		t.Setenv(name, "")
	}
	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previous := getCredentialsWithSourceFn
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	for _, tc := range []struct {
		name   string
		stored error
		want   error
	}{
		{name: "needs approval", stored: fmt.Errorf("%w; run `asc auth status --validate` once in Terminal", auth.ErrKeychainInteractionNotAllowed), want: auth.ErrKeychainInteractionNotAllowed},
		// The config file was already tried, so the keychain bypass cannot help.
		{name: "unreachable with no config copy", stored: unreachableKeychainError{}, want: auth.ErrKeychainUnreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getCredentialsWithSourceFn = func(string) (*config.Config, string, error) { return nil, "", tc.stored }

			_, err := resolveCredentials()
			if !errors.Is(err, ErrMissingAuth) || !errors.Is(err, tc.want) || strings.Contains(err.Error(), "ASC_BYPASS_KEYCHAIN") {
				t.Fatalf("resolveCredentials() error = %v, want missing auth wrapping %v without the keychain bypass", err, tc.want)
			}
			if diagnostic, ok := DiagnosticFromError(err); !ok || diagnostic.Code != DiagnosticDependencyFailed {
				t.Fatalf("diagnostic = %+v (found %t), want %q", diagnostic, ok, DiagnosticDependencyFailed)
			}
		})
	}
}

// unreachableKeychainError is a keychain read that failed because this
// process cannot reach the keychain, as credential resolution reports it.
type unreachableKeychainError struct{}

func (unreachableKeychainError) Error() string {
	return "Failed to query keychain: One or more parameters passed to the function were not valid. (-50)"
}

func (unreachableKeychainError) Is(target error) bool {
	return target == auth.ErrKeychainUnreachable || target == auth.ErrKeychainReadFailed
}

func TestResolveCredentials_PartialEnvIDsDifferingFromStoredWarn(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv(strictAuthEnvVar, "")

	previousProfile := selectedProfile
	selectedProfile = ""
	previousStrict := strictAuth
	t.Cleanup(func() {
		selectedProfile = previousProfile
		strictAuth = previousStrict
	})

	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		return &config.Config{KeyID: "STOREDKEY", IssuerID: "STOREDISS", PrivateKeyPath: "/tmp/stored.p8", DefaultKeyName: "a"}, "keychain", nil
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	const warning = "Warning: ASC_KEY_ID ignored because the environment credentials are incomplete; using keychain credentials\n"
	tests := []struct {
		envKeyID   string
		envKeyPath string
		envKeyB64  string
		strict     bool
		stepKeyID  string
		wantStderr string
		wantErr    string
	}{
		{envKeyID: "STOREDKEY"},
		{envKeyID: "ENVKEY", wantStderr: warning},
		{envKeyID: "ENVKEY", envKeyPath: "/tmp/env.p8", wantStderr: warning},
		{envKeyID: "ENVKEY", strict: true, wantErr: "mixed authentication sources detected"},
		{envKeyID: "ENVKEY", envKeyB64: "!", wantStderr: "Warning: ASC_KEY_ID and ASC_ISSUER_ID ignored because the environment credentials are invalid (ASC_PRIVATE_KEY_B64: illegal base64 data at input byte 0); using keychain credentials\n"},
		{envKeyID: "ENVKEY", envKeyB64: "!", strict: true, wantErr: "mixed authentication sources detected"},
		{envKeyID: "ENVKEY", envKeyB64: "!", stepKeyID: "ENVKEY", wantErr: "workflow step cannot be used: ASC_PRIVATE_KEY_B64:"},
	}
	for _, tt := range tests {
		t.Setenv("ASC_KEY_ID", tt.envKeyID)
		t.Setenv("ASC_PRIVATE_KEY_PATH", tt.envKeyPath)
		t.Setenv("ASC_PRIVATE_KEY_B64", tt.envKeyB64)
		t.Setenv(auth.WorkflowKeyIDEnv, tt.stepKeyID)
		t.Setenv("ASC_ISSUER_ID", "")
		if tt.envKeyB64 != "" {
			t.Setenv("ASC_ISSUER_ID", "ENVISS")
		}
		strictAuth = tt.strict
		_, stderr := captureOutput(t, func() {
			creds, err := resolveCredentials()
			if tt.stepKeyID != "" {
				if metadata, err := ResolveAuthCredentialsMetadata(""); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("metadata = %+v, %v; want the unreadable step key refused", metadata, err)
				}
			}
			if tt.wantErr != "" {
				if !errors.Is(err, ErrMissingAuth) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("resolveCredentials() = %+v, %v; want error %q", creds, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveCredentials() error: %v", err)
			}
			if creds.keyID != "STOREDKEY" {
				t.Fatalf("expected stored credentials, got %+v", creds)
			}
		})
		if stderr != tt.wantStderr {
			t.Fatalf("ASC_KEY_ID=%s strict=%v: expected stderr %q, got %q", tt.envKeyID, tt.strict, tt.wantStderr, stderr)
		}
	}
}

func TestResolveCredentials_CompleteEnvSkipsStoredLookup(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	envKeyPath := filepath.Join(tempDir, "AuthKey-Env.p8")
	writeECDSAPEM(t, envKeyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", envKeyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	storedLookups := 0
	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		storedLookups++
		return nil, "", errors.New("keychain must not be consulted when env credentials are complete")
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if storedLookups != 0 {
		t.Fatalf("expected zero stored-credential lookups, got %d", storedLookups)
	}
	if creds.keyID != "ENVKEY" || creds.issuerID != "ENVISS" || creds.keyPath != envKeyPath {
		t.Fatalf("expected env credentials, got %+v", creds)
	}
	if creds.profile != "" {
		t.Fatalf("expected empty profile for env credentials, got %q", creds.profile)
	}
}

func TestResolveCredentials_CompleteEnvIndividualSkipsStoredLookupAndIgnoresIssuerID(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	envKeyPath := filepath.Join(tempDir, "AuthKey-Env.p8")
	writeECDSAPEM(t, envKeyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "STRAYISS")
	t.Setenv("ASC_KEY_TYPE", config.CredentialKeyTypeIndividual)
	t.Setenv("ASC_PRIVATE_KEY_PATH", envKeyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	storedLookups := 0
	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		storedLookups++
		return nil, "", errors.New("keychain must not be consulted when env credentials are complete")
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if storedLookups != 0 {
		t.Fatalf("expected zero stored-credential lookups, got %d", storedLookups)
	}
	if creds.keyID != "ENVKEY" || creds.keyType != config.CredentialKeyTypeIndividual || creds.keyPath != envKeyPath {
		t.Fatalf("expected individual env credentials, got %+v", creds)
	}
	if creds.issuerID != "" {
		t.Fatalf("expected individual credentials to ignore issuer ID, got %q", creds.issuerID)
	}
}

func TestResolveCredentials_PartialInlineEnvDoesNotMaterializeBeforeStoredLookup(t *testing.T) {
	resetPrivateKeyTemp(t)
	storedKeyPath := filepath.Join(t.TempDir(), "AuthKey-Stored.p8")
	writeECDSAPEM(t, storedKeyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", base64.StdEncoding.EncodeToString([]byte("unused-env-key")))
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		return &config.Config{
			KeyID:          "STOREDKEY",
			IssuerID:       "STOREDISSUER",
			PrivateKeyPath: storedKeyPath,
		}, "keychain", nil
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if creds.keyID != "STOREDKEY" || creds.issuerID != "STOREDISSUER" || creds.keyPath != storedKeyPath {
		t.Fatalf("expected stored credentials, got %+v", creds)
	}
	if privateKeyTempPath != "" || len(privateKeyTempPaths) != 0 {
		t.Fatalf("partial inline env materialized private key files: %q %#v", privateKeyTempPath, privateKeyTempPaths)
	}
}

func TestResolveCredentials_PartialEnvStillMergesStoredKeyMaterial(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	storedKeyPath := filepath.Join(tempDir, "AuthKey-Stored.p8")
	writeECDSAPEM(t, storedKeyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() { strictAuth = previousStrict })
	t.Setenv(strictAuthEnvVar, "")

	storedLookups := 0
	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		storedLookups++
		return &config.Config{PrivateKeyPath: storedKeyPath}, "keychain", nil
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if storedLookups != 1 {
		t.Fatalf("expected one stored-credential lookup, got %d", storedLookups)
	}
	if creds.keyID != "ENVKEY" || creds.issuerID != "ENVISS" || creds.keyPath != storedKeyPath {
		t.Fatalf("expected env credentials merged with stored key material, got %+v", creds)
	}
}

func TestResolveCredentials_PartialStoredCredentialIgnoresUnusedMalformedEnvPrivateKey(t *testing.T) {
	resetPrivateKeyTemp(t)
	storedKeyPath := filepath.Join(t.TempDir(), "AuthKey-Stored.p8")
	writeECDSAPEM(t, storedKeyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "not-base64")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() { strictAuth = previousStrict })
	t.Setenv(strictAuthEnvVar, "")

	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		return &config.Config{
			KeyID:          "STOREDKEY",
			PrivateKeyPath: storedKeyPath,
		}, "keychain", nil
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if creds.keyID != "STOREDKEY" || creds.issuerID != "ENVISS" || creds.keyPath != storedKeyPath {
		t.Fatalf("expected stored credentials completed by environment issuer, got %+v", creds)
	}
	if privateKeyTempPath != "" || len(privateKeyTempPaths) != 0 {
		t.Fatalf("unused malformed environment key materialized private key files: %q %#v", privateKeyTempPath, privateKeyTempPaths)
	}
}

func TestResolveCredentials_ProfileFlagStillPrefersStoredOverCompleteEnv(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	storedKeyPath := filepath.Join(tempDir, "AuthKey-Stored.p8")
	envKeyPath := filepath.Join(tempDir, "AuthKey-Env.p8")
	writeECDSAPEM(t, storedKeyPath)
	writeECDSAPEM(t, envKeyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", envKeyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = "work"
	t.Cleanup(func() { selectedProfile = previousProfile })

	requestedProfiles := []string{}
	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(profile string) (*config.Config, string, error) {
		requestedProfiles = append(requestedProfiles, profile)
		return &config.Config{
			KeyID:          "STOREDKEY",
			IssuerID:       "STOREDISS",
			PrivateKeyPath: storedKeyPath,
			DefaultKeyName: "work",
		}, "keychain", nil
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if len(requestedProfiles) != 1 || requestedProfiles[0] != "work" {
		t.Fatalf("expected one stored lookup for profile %q, got %v", "work", requestedProfiles)
	}
	if creds.keyID != "STOREDKEY" || creds.issuerID != "STOREDISS" || creds.keyPath != storedKeyPath {
		t.Fatalf("expected stored profile credentials to win, got %+v", creds)
	}
	if creds.profile != "work" {
		t.Fatalf("expected profile %q, got %q", "work", creds.profile)
	}
}

func TestResolveCredentials_ProfileEnvVarStillPrefersStoredOverCompleteEnv(t *testing.T) {
	resetPrivateKeyTemp(t)

	tempDir := t.TempDir()
	storedKeyPath := filepath.Join(tempDir, "AuthKey-Stored.p8")
	envKeyPath := filepath.Join(tempDir, "AuthKey-Env.p8")
	writeECDSAPEM(t, storedKeyPath)
	writeECDSAPEM(t, envKeyPath)

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "work")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", envKeyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	requestedProfiles := []string{}
	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(profile string) (*config.Config, string, error) {
		requestedProfiles = append(requestedProfiles, profile)
		return &config.Config{
			KeyID:          "STOREDKEY",
			IssuerID:       "STOREDISS",
			PrivateKeyPath: storedKeyPath,
			DefaultKeyName: "work",
		}, "keychain", nil
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if len(requestedProfiles) != 1 || requestedProfiles[0] != "work" {
		t.Fatalf("expected one stored lookup for profile %q, got %v", "work", requestedProfiles)
	}
	if creds.keyID != "STOREDKEY" || creds.issuerID != "STOREDISS" || creds.keyPath != storedKeyPath {
		t.Fatalf("expected stored profile credentials to win, got %+v", creds)
	}
}

func TestResolveCredentials_AllowsStoredPEMWithoutPath(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeECDSAPEM(t, keyPath)
	keyData, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		return &config.Config{
			KeyID:         "KEY123",
			IssuerID:      "ISS456",
			PrivateKeyPEM: string(keyData),
		}, "keychain", nil
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	creds, err := resolveCredentials()
	if err != nil {
		t.Fatalf("resolveCredentials() error: %v", err)
	}
	if creds.keyID != "KEY123" || creds.issuerID != "ISS456" {
		t.Fatalf("unexpected resolved credentials: %+v", creds)
	}
	if strings.TrimSpace(creds.keyPEM) == "" {
		t.Fatal("expected private key PEM to be resolved")
	}
	if creds.keyPath != "" {
		t.Fatalf("expected empty keyPath for PEM-backed credentials, got %q", creds.keyPath)
	}
}

func TestGetASCClient_UsesStoredPEMWhenPathMissing(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeECDSAPEM(t, keyPath)
	keyData, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatalf("ReadFile() error: %v", err)
	}

	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		return &config.Config{
			KeyID:          "KEY123",
			IssuerID:       "ISS456",
			PrivateKeyPath: filepath.Join(tempDir, "missing.p8"),
			PrivateKeyPEM:  string(keyData),
		}, "keychain", nil
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	if _, err := getASCClient(); err != nil {
		t.Fatalf("getASCClient() error: %v", err)
	}
}

func TestResolveCredentials_KeychainFailureStopsFallback(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeECDSAPEM(t, keyPath)

	// Partial env credentials (no issuer ID) force the stored-credential
	// lookup; complete env credentials skip the keychain entirely.
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() { strictAuth = previousStrict })
	t.Setenv(strictAuthEnvVar, "")

	storedCopy := &config.Config{DefaultKeyName: "saved", Keys: []config.Credential{
		{Name: "saved", KeyID: "KEY", IssuerID: "ISSUER", PrivateKeyPath: keyPath},
	}}
	tests := []struct {
		cause      error
		config     *config.Config
		wantBypass bool
	}{
		{cause: auth.ErrKeychainAccessDenied},
		{cause: auth.ErrKeychainAccessDenied, config: storedCopy, wantBypass: true},
		{cause: auth.ErrKeychainReadFailed, wantBypass: true},
	}
	previous := getCredentialsWithSourceFn
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })
	for _, test := range tests {
		configPath := filepath.Join(t.TempDir(), "config.json")
		t.Setenv("ASC_CONFIG_PATH", configPath)
		if test.config != nil {
			if err := config.SaveAt(configPath, test.config); err != nil {
				t.Fatalf("SaveAt() error: %v", err)
			}
		}
		getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
			return nil, "", fmt.Errorf("%w: broken", test.cause)
		}

		_, err := resolveCredentials()
		diagnostic, _ := DiagnosticFromError(err)
		if !errors.Is(err, test.cause) || !errors.Is(err, ErrMissingAuth) || diagnostic.Code != DiagnosticDependencyFailed {
			t.Errorf("resolveCredentials() error = %v with diagnostic %q, want missing authentication caused by %v with diagnostic %q", err, diagnostic.Code, test.cause, DiagnosticDependencyFailed)
		}
		if strings.Contains(err.Error(), "set ASC_BYPASS_KEYCHAIN=1 to bypass") != test.wantBypass {
			t.Errorf("resolveCredentials() error = %v, want the bypass advice: %t", err, test.wantBypass)
		}
	}
}

func TestResolveCredentials_KeychainGenericErrorStopsEnvFallback(t *testing.T) {
	tempDir := t.TempDir()
	keyPath := filepath.Join(tempDir, "AuthKey.p8")
	writeECDSAPEM(t, keyPath)

	// Partial env credentials (no issuer ID) force the stored-credential
	// lookup; complete env credentials skip the keychain entirely.
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", keyPath)
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previousStrict := strictAuth
	strictAuth = false
	t.Cleanup(func() { strictAuth = previousStrict })
	t.Setenv(strictAuthEnvVar, "")

	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		return nil, "", errors.New("some other keychain error")
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	_, err := resolveCredentials()
	if err == nil {
		t.Fatal("expected generic stored-credential error, got nil")
	}
	if !strings.Contains(err.Error(), "some other keychain error") {
		t.Fatalf("expected generic stored-credential error, got %v", err)
	}
}

func TestResolveCredentials_StaleDefaultProfileIsMissingAuth(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	// A default_key_name that names neither a keychain item nor a config
	// credential surfaces from the keychain lookup as a missing profile.
	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
		return nil, "", fmt.Errorf("%w for profile %q", auth.ErrProfileNotFound, "gone")
	}
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })
	previousList := listCredentialSummariesFn
	listCredentialSummariesFn = func() ([]auth.Credential, error) {
		return []auth.Credential{{Name: "work"}, {Name: "personal"}}, nil
	}
	t.Cleanup(func() { listCredentialSummariesFn = previousList })

	_, err := resolveCredentials()
	diagnostic, _ := DiagnosticFromError(err)
	if !errors.Is(err, ErrMissingAuth) || err.Error() != `missing authentication: credentials not found for profile "gone"; available profiles: personal, work` || diagnostic.Code != DiagnosticRequiredInputMissing {
		t.Fatalf("resolveCredentials() error = %v with diagnostic %q, want missing authentication naming the stale default profile", err, diagnostic.Code)
	}
}

func TestNoDefaultProfileErrorSurvivesProfileListing(t *testing.T) {
	listingFailed := func() ([]auth.Credential, error) {
		return nil, errors.New("keychain item could not be read")
	}
	listingNamesProfiles := func() ([]auth.Credential, error) {
		return []auth.Credential{{Name: "work"}, {Name: "personal"}}, nil
	}
	const withNames = "missing authentication: no default profile is selected; available profiles: personal, work"
	const withListingReason = "missing authentication: no default profile is selected; listing saved profiles failed: keychain item could not be read"

	tests := []struct {
		name    string
		list    func() ([]auth.Credential, error)
		resolve func() error
		want    string
	}{
		{
			name: "resolve credentials when listing fails",
			list: listingFailed,
			resolve: func() error {
				_, err := resolveCredentials()
				return err
			},
			want: withListingReason,
		},
		{
			name: "credential metadata lists saved profiles",
			list: listingNamesProfiles,
			resolve: func() error {
				_, err := ResolveAuthCredentialsMetadata("")
				return err
			},
			want: withNames,
		},
		{
			name: "credential metadata when listing fails",
			list: listingFailed,
			resolve: func() error {
				_, err := ResolveAuthCredentialsMetadata("")
				return err
			},
			want: withListingReason,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("ASC_CONFIG_PATH", configPath)
			t.Setenv("ASC_BYPASS_KEYCHAIN", "")
			t.Setenv("ASC_PROFILE", "")
			t.Setenv("ASC_KEY_ID", "")
			t.Setenv("ASC_ISSUER_ID", "")
			previousProfile := selectedProfile
			selectedProfile = ""
			t.Cleanup(func() { selectedProfile = previousProfile })

			if err := config.SaveAt(configPath, &config.Config{KeychainMetadata: []config.KeychainMetadata{
				{Name: "work", KeyID: "WORKKEY", IssuerID: "ISS"},
				{Name: "personal", KeyID: "PERSONALKEY", IssuerID: "ISS"},
			}}); err != nil {
				t.Fatalf("config.SaveAt() error: %v", err)
			}

			previousGet := getCredentialsWithSourceFn
			getCredentialsWithSourceFn = func(string) (*config.Config, string, error) {
				return nil, "", auth.ErrDefaultCredentialsNotFound
			}
			previousList := listCredentialSummariesFn
			listCredentialSummariesFn = tt.list
			t.Cleanup(func() {
				getCredentialsWithSourceFn = previousGet
				listCredentialSummariesFn = previousList
			})

			err := tt.resolve()
			diagnostic, _ := DiagnosticFromError(err)
			if !errors.Is(err, ErrMissingAuth) || err.Error() != tt.want || diagnostic.Code != DiagnosticRequiredInputMissing {
				t.Fatalf("error = %v with diagnostic %q, want %q with %q", err, diagnostic.Code, tt.want, DiagnosticRequiredInputMissing)
			}
		})
	}
}

func TestResolveCredentials_IncompleteEnvNamesMissingVariables(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "AuthKey.p8")
	writeECDSAPEM(t, keyPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_TYPE", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })
	previous := getCredentialsWithSourceFn
	getCredentialsWithSourceFn = func(string) (*config.Config, string, error) { return nil, "", config.ErrNotFound }
	t.Cleanup(func() { getCredentialsWithSourceFn = previous })

	tests := []struct {
		name, keyPath string
		want          string
	}{
		{"issuer ID missing", keyPath, "environment credentials are incomplete: set ASC_ISSUER_ID (or ASC_KEY_TYPE=individual for an individual key)"},
		{"issuer ID and key missing", "", "set ASC_ISSUER_ID (or ASC_KEY_TYPE=individual for an individual key) and one of ASC_PRIVATE_KEY_PATH, ASC_PRIVATE_KEY, ASC_PRIVATE_KEY_B64"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_KEY_ID", "ENVKEY")
			t.Setenv("ASC_ISSUER_ID", "")
			t.Setenv("ASC_PRIVATE_KEY_PATH", test.keyPath)

			_, err := resolveCredentials()
			diagnostic, _ := DiagnosticFromError(err)
			if !errors.Is(err, ErrMissingAuth) || diagnostic.Code != DiagnosticRequiredInputMissing || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("resolveCredentials() error = %v with diagnostic %q, want missing authentication naming %q", err, diagnostic.Code, test.want)
			}
		})
	}
}

func TestResolveAuthCredentialsMetadata_UsesKeychainMetadataDefault(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "client",
		KeychainMetadata: []config.KeychainMetadata{{
			Name:     "client",
			KeyID:    "METAKEY",
			IssuerID: "METAISS",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "METAKEY" || resolved.IssuerID != "METAISS" || resolved.Profile != "client" {
		t.Fatalf("unexpected resolved metadata: %+v", resolved)
	}
}

func TestResolveAuthCredentialsMetadata_CompleteEnvMatchesSigningSelection(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", filepath.Join(t.TempDir(), "AuthKey-Env.p8"))
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv(keyTypeEnvVar, "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "stored",
		KeychainMetadata: []config.KeychainMetadata{{
			Name:     "stored",
			KeyID:    "STOREDKEY",
			IssuerID: "STOREDISS",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "ENVKEY" || resolved.IssuerID != "ENVISS" || resolved.Profile != "" {
		t.Fatalf("expected complete env metadata to match signing selection, got %+v", resolved)
	}
}

func TestResolveAuthCredentialsMetadata_InvalidEnvKeyMaterialUsesStoredSelection(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "not-base64")
	t.Setenv(keyTypeEnvVar, "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "stored",
		KeychainMetadata: []config.KeychainMetadata{{
			Name:     "stored",
			KeyID:    "STOREDKEY",
			IssuerID: "STOREDISS",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "STOREDKEY" || resolved.IssuerID != "STOREDISS" || resolved.Profile != "stored" {
		t.Fatalf("expected invalid env key material to fall back to stored metadata, got %+v", resolved)
	}
}

func TestResolveCompleteEnvCredentialMetadataDoesNotMaterializeInlineKey(t *testing.T) {
	resetPrivateKeyTemp(t)
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_B64", base64.StdEncoding.EncodeToString([]byte("inline-key")))
	t.Setenv(keyTypeEnvVar, "")

	resolved, ok := resolveCompleteEnvCredentialMetadata()
	if !ok || resolved.KeyID != "ENVKEY" || resolved.IssuerID != "ENVISS" {
		t.Fatalf("expected complete inline env metadata, got ok=%t metadata=%+v", ok, resolved)
	}
	if privateKeyTempPath != "" || len(privateKeyTempPaths) != 0 {
		t.Fatalf("metadata resolution materialized private key files: %q %#v", privateKeyTempPath, privateKeyTempPaths)
	}
}

func TestHasCompleteEnvironmentCredentialsRejectsInvalidBase64(t *testing.T) {
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "not-base64")
	t.Setenv(keyTypeEnvVar, "")

	if HasCompleteEnvironmentCredentials() {
		t.Fatal("expected invalid base64 key material to be ineligible for the environment fast path")
	}
}

func TestResolveAuthCredentialsMetadata_PrefersKeychainMetadataOverConfigDuplicate(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "client",
		Keys: []config.Credential{{
			Name:     "client",
			KeyID:    "CONFIGKEY",
			IssuerID: "CONFIGISS",
		}},
		KeychainMetadata: []config.KeychainMetadata{{
			Name:     "client",
			KeyID:    "METAKEY",
			IssuerID: "METAISS",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "METAKEY" || resolved.IssuerID != "METAISS" || resolved.Profile != "client" {
		t.Fatalf("expected keychain metadata to win over stale config duplicate, got %+v", resolved)
	}
}

func TestResolveAuthCredentialsMetadata_FollowsTheKeyRequestsUse(t *testing.T) {
	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	configKey := config.Credential{Name: "client", KeyID: "CONFIGKEY", IssuerID: "CONFIGISS", PrivateKeyPath: "/tmp/config.p8"}
	tests := []struct {
		name        string
		bearerKeyID string
		keys        []config.Credential
		envKeyPath  string
		want        ResolvedAuthCredentials
	}{
		{name: "bearer token", bearerKeyID: "TOKENKEY", keys: []config.Credential{configKey}, want: ResolvedAuthCredentials{KeyID: "TOKENKEY"}},
		{name: "config key while the keychain is bypassed", keys: []config.Credential{configKey}, envKeyPath: "/tmp/env.p8", want: ResolvedAuthCredentials{KeyID: "CONFIGKEY", IssuerID: "CONFIGISS", Profile: "client"}},
		{name: "environment key while the keychain is bypassed", envKeyPath: "/tmp/env.p8", want: ResolvedAuthCredentials{KeyID: "ENVKEY", IssuerID: "ENVISS"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.json")
			t.Setenv("HOME", t.TempDir())
			t.Setenv("ASC_CONFIG_PATH", configPath)
			t.Setenv("ASC_PROFILE", "")
			t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
			t.Setenv("ASC_KEY_ID", "ENVKEY")
			t.Setenv("ASC_ISSUER_ID", "ENVISS")
			t.Setenv("ASC_PRIVATE_KEY_PATH", tt.envKeyPath)
			t.Setenv("ASC_PRIVATE_KEY", "")
			t.Setenv("ASC_PRIVATE_KEY_B64", "")
			t.Setenv(keyTypeEnvVar, "")
			t.Setenv(bearerTokenCommandEnv, "")
			t.Setenv(bearerTokenEnvVar, "")
			if tt.bearerKeyID != "" {
				token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"exp": time.Now().Add(time.Hour).Unix()})
				token.Header["kid"] = tt.bearerKeyID
				signed, err := token.SignedString([]byte("test"))
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv(bearerTokenEnvVar, signed)
			}
			if err := config.SaveAt(configPath, &config.Config{
				DefaultKeyName:   "client",
				Keys:             tt.keys,
				KeychainMetadata: []config.KeychainMetadata{{Name: "client", KeyID: "METAKEY", IssuerID: "METAISS"}},
			}); err != nil {
				t.Fatal(err)
			}

			got, err := ResolveAuthCredentialsMetadata("")
			if err != nil || got != tt.want {
				t.Fatalf("ResolveAuthCredentialsMetadata() = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestResolveAuthCredentialsMetadata_KeychainKeyComesBeforeRepoConfigKeyOfTheSameName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(t.TempDir())
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("ASC_BYPASS_KEYCHAIN", "0")
	t.Setenv("ASC_BEARER_TOKEN", "")
	t.Setenv("ASC_BEARER_TOKEN_COMMAND", "")
	for path, cfg := range map[string]*config.Config{
		filepath.Join(".asc", "config.json"): {
			Keys: []config.Credential{{Name: "work", KeyID: "CONFIGKEY", IssuerID: "CONFIGISS", PrivateKeyPath: "/tmp/config.p8"}},
		},
		filepath.Join(home, ".asc", "config.json"): {
			KeychainMetadata: []config.KeychainMetadata{{Name: "work", KeyID: "KEYCHAINKEY", IssuerID: "KEYCHAINISS"}},
		},
	} {
		if err := config.SaveAt(path, cfg); err != nil {
			t.Fatalf("config.SaveAt() error: %v", err)
		}
	}

	resolved, err := ResolveAuthCredentialsMetadata("work")
	if err != nil || resolved.KeyID != "KEYCHAINKEY" {
		t.Fatalf("ResolveAuthCredentialsMetadata() = %+v, %v; want the keychain key that requests use", resolved, err)
	}
}

func TestResolveAuthCredentialsMetadata_UsesSelectedProfileMetadata(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")

	previousProfile := selectedProfile
	selectedProfile = "team"
	t.Cleanup(func() { selectedProfile = previousProfile })

	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "client",
		KeychainMetadata: []config.KeychainMetadata{
			{Name: "client", KeyID: "CLIENTKEY", IssuerID: "CLIENTISS"},
			{Name: "team", KeyID: "TEAMKEY", IssuerID: "TEAMISS"},
		},
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "TEAMKEY" || resolved.IssuerID != "TEAMISS" || resolved.Profile != "team" {
		t.Fatalf("unexpected selected-profile metadata: %+v", resolved)
	}
}

func TestResolveAuthCredentialsMetadata_FallsBackToEnvKeyID(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing-config.json"))
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "ENVKEY")
	t.Setenv("ASC_ISSUER_ID", "ENVISS")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "ENVKEY" || resolved.IssuerID != "ENVISS" || resolved.Profile != "" {
		t.Fatalf("unexpected env metadata: %+v", resolved)
	}
}

func TestResolveAuthCredentialsMetadata_FallsBackToStoredCredentialsWhenMetadataMissing(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "client",
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	previousList := listCredentialSummariesFn
	previousGet := getCredentialsWithSourceFn
	listCredentialSummariesFn = func() ([]auth.Credential, error) {
		return []auth.Credential{{
			Name:      "client",
			KeyID:     "KEYCHAINKEY",
			IssuerID:  "KEYCHAINISS",
			IsDefault: true,
			Source:    "keychain",
		}}, nil
	}
	getCredentialsWithSourceFn = func(profile string) (*config.Config, string, error) {
		if profile != "" {
			t.Fatalf("expected empty profile override, got %q", profile)
		}
		t.Fatal("did not expect metadata fallback to read full keychain credentials")
		return nil, "", nil
	}
	t.Cleanup(func() {
		listCredentialSummariesFn = previousList
		getCredentialsWithSourceFn = previousGet
	})

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "KEYCHAINKEY" || resolved.IssuerID != "KEYCHAINISS" || resolved.Profile != "client" {
		t.Fatalf("unexpected keychain fallback metadata: %+v", resolved)
	}
}

func TestResolveAuthCredentialsMetadata_FallsBackToStoredKeyIDWithoutIssuerMetadata(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	if err := config.SaveAt(configPath, &config.Config{
		DefaultKeyName: "client",
	}); err != nil {
		t.Fatalf("config.SaveAt() error: %v", err)
	}

	previousList := listCredentialSummariesFn
	previousGet := getCredentialsWithSourceFn
	listCredentialSummariesFn = func() ([]auth.Credential, error) {
		return []auth.Credential{{
			Name:      "client",
			KeyID:     "KEYCHAINKEY",
			IssuerID:  "",
			IsDefault: true,
			Source:    "keychain",
		}}, nil
	}
	getCredentialsWithSourceFn = func(profile string) (*config.Config, string, error) {
		if profile != "" {
			t.Fatalf("expected empty profile override, got %q", profile)
		}
		t.Fatal("did not expect metadata fallback to read full keychain credentials")
		return nil, "", nil
	}
	t.Cleanup(func() {
		listCredentialSummariesFn = previousList
		getCredentialsWithSourceFn = previousGet
	})

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "KEYCHAINKEY" || resolved.IssuerID != "" || resolved.Profile != "client" {
		t.Fatalf("unexpected partial keychain fallback metadata: %+v", resolved)
	}
}

func TestResolveAuthCredentialsMetadata_PrefersActiveLocalConfigOverGlobalMetadataFallback(t *testing.T) {
	homeDir := t.TempDir()
	repoDir := t.TempDir()
	subdir := filepath.Join(repoDir, "nested")
	if err := os.MkdirAll(subdir, 0o700); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("HOME", homeDir)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	if err := os.Chdir(subdir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}

	localPath := filepath.Join(repoDir, ".asc", "config.json")
	if err := os.MkdirAll(filepath.Dir(localPath), 0o700); err != nil {
		t.Fatalf("mkdir local config dir: %v", err)
	}
	if err := config.SaveAt(localPath, &config.Config{
		DefaultKeyName: "local",
	}); err != nil {
		t.Fatalf("config.SaveAt(local) error: %v", err)
	}

	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatalf("config.GlobalPath() error: %v", err)
	}
	if err := config.SaveAt(globalPath, &config.Config{
		DefaultKeyName: "global",
		KeychainMetadata: []config.KeychainMetadata{{
			Name:     "global",
			KeyID:    "GLOBALKEY",
			IssuerID: "GLOBALISS",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt(global) error: %v", err)
	}

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	previousList := listCredentialSummariesFn
	previousGet := getCredentialsWithSourceFn
	listCredentialSummariesFn = func() ([]auth.Credential, error) {
		return []auth.Credential{{
			Name:      "local",
			KeyID:     "LOCALKEY",
			IssuerID:  "LOCALISS",
			IsDefault: true,
			Source:    "keychain",
		}}, nil
	}
	getCredentialsWithSourceFn = func(profile string) (*config.Config, string, error) {
		if profile != "" {
			t.Fatalf("expected empty profile override, got %q", profile)
		}
		t.Fatal("did not expect local metadata fallback to read full keychain credentials")
		return nil, "", nil
	}
	t.Cleanup(func() {
		listCredentialSummariesFn = previousList
		getCredentialsWithSourceFn = previousGet
	})

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "LOCALKEY" || resolved.IssuerID != "LOCALISS" || resolved.Profile != "local" {
		t.Fatalf("unexpected local-preferred metadata: %+v", resolved)
	}
}

func TestResolveAuthCredentialsMetadata_FallsBackToGlobalMetadataWhenLocalConfigHasNoAuth(t *testing.T) {
	homeDir := t.TempDir()
	repoDir := t.TempDir()
	subdir := filepath.Join(repoDir, "nested")
	if err := os.MkdirAll(subdir, 0o700); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}

	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("HOME", homeDir)
	t.Setenv("ASC_PROFILE", "")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(cwd) })
	if err := os.Chdir(subdir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}

	localPath := filepath.Join(repoDir, ".asc", "config.json")
	if err := os.MkdirAll(filepath.Dir(localPath), 0o700); err != nil {
		t.Fatalf("mkdir local config dir: %v", err)
	}
	if err := config.SaveAt(localPath, &config.Config{
		AppID: "123456789",
	}); err != nil {
		t.Fatalf("config.SaveAt(local) error: %v", err)
	}

	globalPath, err := config.GlobalPath()
	if err != nil {
		t.Fatalf("config.GlobalPath() error: %v", err)
	}
	if err := config.SaveAt(globalPath, &config.Config{
		DefaultKeyName: "global",
		KeychainMetadata: []config.KeychainMetadata{{
			Name:     "global",
			KeyID:    "GLOBALKEY",
			IssuerID: "GLOBALISS",
		}},
	}); err != nil {
		t.Fatalf("config.SaveAt(global) error: %v", err)
	}

	previousProfile := selectedProfile
	selectedProfile = ""
	t.Cleanup(func() { selectedProfile = previousProfile })

	resolved, err := ResolveAuthCredentialsMetadata("")
	if err != nil {
		t.Fatalf("ResolveAuthCredentialsMetadata() error: %v", err)
	}
	if resolved.KeyID != "GLOBALKEY" || resolved.IssuerID != "GLOBALISS" || resolved.Profile != "global" {
		t.Fatalf("unexpected global-fallback metadata: %+v", resolved)
	}
}

func resetPrivateKeyTemp(t *testing.T) {
	t.Helper()
	CleanupTempPrivateKeys()
	t.Cleanup(func() {
		CleanupTempPrivateKeys()
	})
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_PRIVATE_KEY_B64", "")
	t.Setenv("ASC_PRIVATE_KEY", "")
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
}

func writeECDSAPEM(t *testing.T, path string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key error: %v", err)
	}
	data := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if data == nil {
		t.Fatal("failed to encode PEM")
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write key file error: %v", err)
	}
}

func TestContextWithoutTimeoutUnwrapsNestedSharedTimeouts(t *testing.T) {
	parent, parentCancel := context.WithCancel(context.Background())
	t.Cleanup(parentCancel)

	firstCtx, firstCancel := ContextWithTimeoutDuration(parent, time.Minute)
	t.Cleanup(firstCancel)

	nestedCtx, nestedCancel := ContextWithResolvedTimeout(firstCtx, time.Minute)
	t.Cleanup(nestedCancel)

	baseCtx := ContextWithoutTimeout(nestedCtx)
	if _, ok := baseCtx.Deadline(); ok {
		t.Fatal("expected timeout wrapper to be removed")
	}

	parentCancel()
	if !errors.Is(baseCtx.Err(), context.Canceled) {
		t.Fatalf("expected parent cancellation to be preserved, got %v", baseCtx.Err())
	}
}

func TestValidateNextURL_RejectsUserinfoAndFragments(t *testing.T) {
	tests := []struct {
		name    string
		next    string
		wantErr string
	}{
		{
			name:    "userinfo",
			next:    "https://user:pass@api.appstoreconnect.apple.com/v1/apps",
			wantErr: "--next must not contain userinfo",
		},
		{
			name:    "username only",
			next:    "https://user@api.appstoreconnect.apple.com/v1/apps",
			wantErr: "--next must not contain userinfo",
		},
		{
			name:    "fragment",
			next:    "https://api.appstoreconnect.apple.com/v1/apps#section",
			wantErr: "--next must not contain a fragment",
		},
		{
			name:    "empty trailing hash",
			next:    "https://api.appstoreconnect.apple.com/v1/apps#",
			wantErr: "--next must not contain a fragment",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateNextURL(tc.next)
			if err == nil {
				t.Fatalf("validateNextURL(%q) expected error %q, got nil", tc.next, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateNextURL(%q) error = %q, want substring %q", tc.next, err.Error(), tc.wantErr)
			}
		})
	}
}

func TestMissingAuthenticationErrorPointsToLoginWhenKeychainIsInUse(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte(`{"app_id":"123"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")

	want := "missing authentication: " + configPath + " has no API key. Run 'asc auth login'"
	if err := missingAuthenticationError(); err.Error() != want {
		t.Fatalf("missingAuthenticationError() = %q, want %q", err, want)
	}
}

func TestReadOnlyFlagFalseCannotDisableEarlierTrue(t *testing.T) {
	t.Cleanup(func() { readonly.SetFlagEnabled(false) })
	t.Setenv("ASC_READ_ONLY", "")

	fs := flag.NewFlagSet("asc", flag.ContinueOnError)
	BindRootFlags(fs)
	if err := fs.Parse([]string{"--read-only", "--read-only=false"}); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !readonly.Enabled() {
		t.Fatal("expected --read-only=false to leave an earlier --read-only in effect")
	}
}
