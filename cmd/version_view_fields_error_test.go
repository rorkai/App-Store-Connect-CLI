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

func TestRunVersionsViewFieldsRecovery(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("DO_NOT_TRACK", "1")
	const sparseQuery = "fields[appStoreVersions]=versionString,platform"

	for _, tt := range []struct {
		name     string
		args     []string
		wantHint bool
	}{
		{"separate value", []string{"versions", "view", "--version-id", "fixture-id", "--fields", "private-fixture"}, true},
		{"inline value", []string{"versions", "view", "--version-id", "fixture-id", "--fields=private-fixture"}, true},
		{"other command", []string{"versions", "list", "--app", "123456789", "--fields", "private-fixture"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, mode := range []string{"text", "json"} {
				t.Run(mode, func(t *testing.T) {
					deps := shared.DefaultDeps()
					deps.Client = func() (*asc.Client, error) {
						t.Fatal("parse refusal must not construct the API client")
						return nil, nil
					}
					var stdout, stderr bytes.Buffer
					deps.IO.Out, deps.IO.ErrOut = &stdout, &stderr
					args := append([]string{"--error-format", mode}, tt.args...)
					if code := RunWithDeps(args, "test-version", deps); code != ExitUsage || stdout.Len() != 0 {
						t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
					}
					got := stderr.String()
					if strings.Contains(got, "private-fixture") {
						t.Fatalf("rejected value leaked to %s stderr: %q", mode, got)
					}
					if mode == "json" {
						var envelope struct {
							Error jsonError `json:"error"`
						}
						if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
							t.Fatalf("decode JSON stderr %q: %v", got, err)
						}
						if envelope.Error.Type != "invalid_flag" || envelope.Error.ExitCode != ExitUsage || envelope.Error.HTTPStatus != 0 {
							t.Fatalf("unexpected JSON error %+v", envelope.Error)
						}
						got = envelope.Error.Hint
					} else if !strings.Contains(got, "unknown flag") {
						t.Fatalf("text stderr = %q, want unknown flag", got)
					}
					if tt.wantHint {
						for _, want := range []string{"Omit --fields", "asc api GET /v1/appStoreVersions/VERSION_ID", sparseQuery} {
							if !strings.Contains(got, want) {
								t.Errorf("guidance = %q, missing %q", got, want)
							}
						}
					} else if strings.Contains(got, sparseQuery) {
						t.Errorf("unrelated refusal received version view guidance: %q", got)
					}
				})
			}
		})
	}
}
