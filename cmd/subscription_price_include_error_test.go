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

func TestRunSubscriptionPriceIncludeJSONRecovery(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")

	for _, tt := range []struct {
		name     string
		flags    []string
		wantHint bool
	}{
		{"unknown include", []string{"--include", "private-fixture-value"}, true},
		{"empty include", []string{"--include", ""}, true},
		{"include with resolved", []string{"--include", "territory", "--resolved"}, false},
		{"invalid fields", []string{"--fields", "private-fixture-value"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			deps := shared.DefaultDeps()
			deps.Client = func() (*asc.Client, error) {
				t.Fatal("invalid input must stop before building the API client")
				return nil, nil
			}
			var stdout, stderr bytes.Buffer
			deps.IO.Out, deps.IO.ErrOut = &stdout, &stderr
			args := append([]string{"--error-format=json", "subscriptions", "pricing", "prices", "list", "--subscription-id", "123456789"}, tt.flags...)
			if code := RunWithDeps(args, "test-version", deps); code != ExitUsage || stdout.Len() != 0 {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
			}
			var envelope struct {
				Error jsonError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
				t.Fatalf("decode JSON stderr %q: %v", stderr.String(), err)
			}
			failure := envelope.Error
			if failure.Type != "usage_error" || failure.ExitCode != ExitUsage || failure.HTTPStatus != 0 {
				t.Fatalf("unexpected JSON error %+v", failure)
			}
			if strings.Contains(stderr.String(), "private-fixture-value") {
				t.Fatalf("rejected value leaked in JSON stderr: %q", stderr.String())
			}
			if tt.wantHint {
				for _, want := range []string{"--include", "comma-separated", "territory", "subscriptionPricePoint", "additionalPriceTiers", "omit"} {
					if !strings.Contains(failure.Hint, want) {
						t.Errorf("hint = %q, missing %q", failure.Hint, want)
					}
				}
			} else if strings.Contains(failure.Hint, "subscriptionPricePoint") {
				t.Errorf("unrelated error received price include guidance: %q", failure.Hint)
			}
		})
	}
}
