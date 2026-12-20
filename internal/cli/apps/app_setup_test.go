package apps

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func TestAppSetupInfoSetCommand_MissingApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	d, _ := newAppsTestDeps()
	cmd := newAppSetupInfoSetCommand(d)

	if err := cmd.FlagSet.Parse([]string{}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --app is missing, got %v", err)
	}
}

func TestAppSetupInfoSetCommand_MissingLocale(t *testing.T) {
	d, _ := newAppsTestDeps()
	cmd := newAppSetupInfoSetCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--app", "APP", "--name", "My App"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when locale is missing, got %v", err)
	}
}

func TestAppSetupCategoriesSetCommand_MissingFlags(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	tests := []struct {
		name string
		args []string
	}{
		{name: "missing app", args: []string{"--primary", "GAMES"}},
		{name: "missing primary", args: []string{"--app", "APP"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, _ := newAppsTestDeps()
			cmd := newAppSetupCategoriesSetCommand(d)
			if err := cmd.FlagSet.Parse(test.args); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			if err := cmd.Exec(context.Background(), []string{}); err == nil {
				t.Fatal("expected error for missing flags")
			}
		})
	}
}

func TestAppSetupAvailabilitySetCommand_MissingFlags(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	tests := []struct {
		name string
		args []string
	}{
		{name: "missing app", args: []string{"--territory", "USA", "--available", "true", "--available-in-new-territories", "true"}},
		{name: "missing territory", args: []string{"--app", "APP", "--available", "true", "--available-in-new-territories", "true"}},
		{name: "invalid territory csv", args: []string{"--app", "APP", "--territory", ",,,", "--available", "true", "--available-in-new-territories", "true"}},
		{name: "missing available", args: []string{"--app", "APP", "--territory", "USA", "--available-in-new-territories", "true"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, _ := newAppsTestDeps()
			cmd := newAppSetupAvailabilitySetCommand(d)
			if err := cmd.FlagSet.Parse(test.args); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", err)
			}
		})
	}
}

func TestAppSetupPricingSetCommand_MissingFlags(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	tests := []struct {
		name string
		args []string
	}{
		{name: "missing app", args: []string{"--price-point", "PP"}},
		{name: "missing price point", args: []string{"--app", "APP"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, _ := newAppsTestDeps()
			cmd := newAppSetupPricingSetCommand(d)
			if err := cmd.FlagSet.Parse(test.args); err != nil {
				t.Fatalf("failed to parse flags: %v", err)
			}

			if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", err)
			}
		})
	}
}

func TestAppSetupLocalizationsUploadCommand_MissingPath(t *testing.T) {
	d, _ := newAppsTestDeps()
	cmd := newAppSetupLocalizationsUploadCommand(d)

	if err := cmd.FlagSet.Parse([]string{"--version", "VERSION_ID"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when --path is missing, got %v", err)
	}
}

func TestAppSetupCommands_DefaultOutputJSON(t *testing.T) {
	commands := []*struct {
		name string
		cmd  func(*shared.Deps) *ffcli.Command
	}{
		{"info set", newAppSetupInfoSetCommand},
		{"categories set", newAppSetupCategoriesSetCommand},
		{"availability set", newAppSetupAvailabilitySetCommand},
		{"pricing set", newAppSetupPricingSetCommand},
		{"localizations upload", newAppSetupLocalizationsUploadCommand},
	}

	for _, tc := range commands {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := newAppsTestDeps()
			cmd := tc.cmd(d)
			f := cmd.FlagSet.Lookup("output")
			if f == nil {
				t.Fatalf("expected --output flag to be defined")
				return
			}
			if f.DefValue != "json" {
				t.Fatalf("expected --output default to be 'json', got %q", f.DefValue)
			}
		})
	}
}

func TestAppSetupLocalizationUploadReportedErrorPreservesReadOnlyRefusal(t *testing.T) {
	err := appSetupLocalizationUploadReportedError(1, readonly.ErrRefused, "")
	if !errors.Is(err, readonly.ErrRefused) {
		t.Fatalf("expected readonly.ErrRefused to be preserved, got %v", err)
	}
}

func TestAppSetupInfoSetCanonicalizesPrimaryLocaleBeforeDefaultingLocale(t *testing.T) {
	var createdLocale string
	client := newAppInfoTestClient(t, appInfoRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/apps/123456789":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":{"type":"apps","id":"123456789","attributes":{"primaryLocale":"en-US"}}}`)),
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/apps/123456789/appInfos":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"appInfos","id":"info-1","attributes":{"appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`)),
			}, nil
		case req.Method == http.MethodGet && req.URL.Path == "/v1/appInfos/info-1/appInfoLocalizations":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":[]}`)),
			}, nil
		case req.Method == http.MethodPost && req.URL.Path == "/v1/appInfoLocalizations":
			var body struct {
				Data struct {
					Attributes struct {
						Locale string `json:"locale"`
					} `json:"attributes"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatalf("decode create body: %v", err)
			}
			createdLocale = body.Data.Attributes.Locale
			return &http.Response{
				StatusCode: http.StatusCreated,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"en-US","name":"Example"}}}`)),
			}, nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	}))

	d, _ := newAppsTestDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }
	d.Timeout = shared.ContextWithTimeout
	cmd := newAppSetupInfoSetCommand(d)
	if err := cmd.FlagSet.Parse([]string{"--app", "123456789", "--primary-locale", "en_US", "--name", "Example", "--output", "json"}); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	if err := cmd.Exec(context.Background(), nil); err != nil {
		t.Fatalf("Exec() error: %v", err)
	}
	if createdLocale != "en-US" {
		t.Fatalf("created localization locale = %q, want en-US", createdLocale)
	}
}
