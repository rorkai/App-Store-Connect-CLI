package cmd

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunAPIInputFlagGuidance(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	const privateValue = "private-payload-value"
	const wantHint = "Use --body-file PATH for a JSON file, or --body-file - for stdin. Use --body '<json>' for inline JSON. Request bodies are supported only for POST, PATCH, and DELETE, which require --confirm."
	for _, test := range []struct {
		name string
		args []string
		kind string
	}{
		{"before method", []string{"api", "--input", privateValue, "PATCH", "/v1/apps/fixture", "--confirm"}, "invalid_flag"},
		{"before method equals", []string{"api", "--input=" + privateValue, "PATCH", "/v1/apps/fixture", "--confirm"}, "invalid_flag"},
		{"after path", []string{"api", "PATCH", "/v1/apps/fixture", "--input", privateValue, "--confirm"}, "usage_error"},
		{"after path equals", []string{"api", "PATCH", "/v1/apps/fixture", "--input=" + privateValue, "--confirm"}, "usage_error"},
	} {
		for _, format := range []string{"text", "json"} {
			t.Run(test.name+"/"+format, func(t *testing.T) {
				deps := shared.DefaultDeps()
				calls := 0
				deps.Client = func() (*asc.Client, error) {
					calls++
					return nil, shared.ErrMissingAuth
				}
				var stdout, stderr bytes.Buffer
				deps.IO.Out, deps.IO.ErrOut = &stdout, &stderr
				args := append([]string{"--error-format", format}, test.args...)
				if code := RunWithDeps(args, "test-version", deps); code != ExitUsage || stdout.Len() != 0 || calls != 0 {
					t.Fatalf("exit=%d stdout=%q stderr=%q client calls=%d", code, stdout.String(), stderr.String(), calls)
				}
				if strings.Contains(stderr.String(), privateValue) {
					t.Fatalf("diagnostic contains the input value: %q", stderr.String())
				}
				if format == "json" {
					var envelope struct {
						Error jsonError `json:"error"`
					}
					if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
						t.Fatalf("decode stderr %q: %v", stderr.String(), err)
					}
					if envelope.Error.Type != test.kind || envelope.Error.ExitCode != ExitUsage || envelope.Error.Hint != wantHint {
						t.Fatalf("unexpected guidance: %+v", envelope.Error)
					}
				} else if !strings.Contains(stderr.String(), "api: --input is not supported. "+wantHint) {
					t.Fatalf("missing request-body guidance: %q", stderr.String())
				}
			})
		}
	}
}
