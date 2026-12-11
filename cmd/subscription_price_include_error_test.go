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

func TestRunSubscriptionPriceListJSONRecovery(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("DO_NOT_TRACK", "1")

	includeHints := []string{"--include", "comma-separated", "territory", "subscriptionPricePoint", "additionalPriceTiers", "omit"}
	for _, tt := range []struct {
		name      string
		flags     []string
		wantType  string
		wantHints []string
	}{
		{"unknown include", []string{"--include", "private-fixture-value"}, "invalid_input", includeHints},
		{"empty include", []string{"--include", ""}, "invalid_input", includeHints},
		{"include with resolved", []string{"--include", "territory", "--resolved"}, "conflicting_input", []string{"Keep --resolved", "current price, proceeds, and currency", "omit --include", "omit --resolved"}},
		{"price point with resolved", []string{"--price-point-id", "private-fixture-value", "--resolved"}, "conflicting_input", []string{"Keep --resolved", "current price, proceeds, and currency", "omit --price-point-id", "omit --resolved"}},
		{"next with resolved", []string{"--next", "https://api.appstoreconnect.apple.com/v1/subscriptions/123456789/prices?cursor=private-fixture-value", "--resolved"}, "conflicting_input", []string{"Keep --resolved", "current price, proceeds, and currency", "omit --next", "omit --resolved"}},
		{"invalid fields", []string{"--fields", "private-fixture-value"}, "invalid_input", []string{"--fields", "startDate", "subscriptionPricePoint"}},
		{"invalid price point fields", []string{"--price-point-fields", "private-fixture-value"}, "invalid_input", []string{"--price-point-fields", "customerPrice", "proceeds", "proceedsYear2", "territory"}},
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
			if failure.Type != tt.wantType || failure.ExitCode != ExitUsage || failure.HTTPStatus != 0 {
				t.Fatalf("unexpected JSON error %+v, want type %q", failure, tt.wantType)
			}
			if strings.Contains(stderr.String(), "private-fixture-value") {
				t.Fatalf("rejected value leaked in JSON stderr: %q", stderr.String())
			}
			for _, want := range tt.wantHints {
				if !strings.Contains(failure.Hint, want) {
					t.Errorf("hint = %q, missing %q", failure.Hint, want)
				}
			}
		})
	}
}
