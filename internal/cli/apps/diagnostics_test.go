package apps

import (
	"context"
	"errors"
	"flag"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPublicRankPlatformDiagnostics(t *testing.T) {
	for _, tt := range []struct {
		platform string
		code     shared.DiagnosticCode
	}{
		{"", shared.DiagnosticRequiredInputMissing},
		{"unsupported", shared.DiagnosticInvalidInput},
	} {
		d, _ := newAppsTestDeps()
		args := []string{"--app", "123", "--term", "sample"}
		if tt.platform != "" {
			args = append(args, "--platform", tt.platform)
		}
		err := newAppsPublicRankCommand(d).ParseAndRun(context.Background(), args)
		diagnostic, ok := shared.DiagnosticFromError(err)
		if !errors.Is(err, flag.ErrHelp) || !ok || diagnostic.Code != tt.code || diagnostic.Parameter != "--platform" {
			t.Errorf("platform %q: error %v, diagnostic %+v, want %s for --platform", tt.platform, err, diagnostic, tt.code)
		}
	}
}

func TestAppsMissingRequiredInputExposesStructuredDiagnostic(t *testing.T) {
	d, _ := newAppsTestDeps()
	err := newAppsGetCommand(d).ParseAndRun(context.Background(), nil)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp contract", err)
	}

	diagnostic, ok := shared.DiagnosticFromError(err)
	if !ok {
		t.Fatalf("DiagnosticFromError(%v) did not find metadata", err)
	}
	if diagnostic.Code != shared.DiagnosticRequiredInputMissing || diagnostic.Parameter != "--id" {
		t.Fatalf("diagnostic = %+v, want required_input_missing for --id", diagnostic)
	}
}
