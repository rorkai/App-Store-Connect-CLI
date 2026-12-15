package iap

import (
	"context"
	"errors"
	"flag"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestWithIAPSetupPricePointHint(t *testing.T) {
	baseErr := shared.WithDiagnostic(
		shared.NewValidationError(errors.New("no price point found matching price 0 in this territory")),
		shared.DiagnosticInvalidInput,
		"--price",
	)

	t.Run("zero price explains Apple may not offer 0 and names list command", func(t *testing.T) {
		err := withIAPSetupPricePointHint(baseErr, "iap-123", "USA", "0")
		hinted, ok := errors.AsType[*shared.HintedError](err)
		if !ok {
			t.Fatalf("expected HintedError, got %T", err)
		}
		for _, want := range []string{
			"Apple may not offer a 0 price point",
			"USA",
			"asc iap pricing price-points list --iap-id iap-123 --territory USA",
		} {
			if !strings.Contains(hinted.Hint, want) {
				t.Fatalf("hint = %q, want %q", hinted.Hint, want)
			}
		}
		jsonHint := shared.JSONRecoveryHint(err)
		if !strings.Contains(jsonHint, "--iap-id IAP_ID --territory TERRITORY") {
			t.Fatalf("JSONRecoveryHint = %q, want static placeholders", jsonHint)
		}
		if strings.Contains(jsonHint, "iap-123") || strings.Contains(jsonHint, "USA") {
			t.Fatalf("JSONRecoveryHint leaked invocation values: %q", jsonHint)
		}
		if diag, ok := shared.DiagnosticFromError(err); !ok || diag.Code != shared.DiagnosticInvalidInput || diag.Parameter != "--price" {
			t.Fatalf("diagnostic = (%+v, %v), want (%q, %q)", diag, ok, shared.DiagnosticInvalidInput, "--price")
		}
	})

	t.Run("non-zero unmatched price names list command", func(t *testing.T) {
		err := withIAPSetupPricePointHint(baseErr, "iap-123", "USA", "12.34")
		hinted, ok := errors.AsType[*shared.HintedError](err)
		if !ok {
			t.Fatalf("expected HintedError, got %T", err)
		}
		want := "List available price points with asc iap pricing price-points list --iap-id iap-123 --territory USA."
		if hinted.Hint != want {
			t.Fatalf("hint = %q, want %q", hinted.Hint, want)
		}
		wantJSON := "List available price points with asc iap pricing price-points list --iap-id IAP_ID --territory TERRITORY."
		if got := shared.JSONRecoveryHint(err); got != wantJSON {
			t.Fatalf("JSONRecoveryHint = %q, want %q", got, wantJSON)
		}
	})
}

func TestIAPSetupAvailableInNewTerritoriesRequiresTerritoriesHint(t *testing.T) {
	d, _, stderr := newTestDeps(nil)
	cmd := newIAPSetupCommand(d)
	if err := cmd.Parse([]string{
		"--app", "app-1",
		"--type", "CONSUMABLE",
		"--reference-name", "Coins",
		"--product-id", "com.example.coins",
		"--available-in-new-territories",
	}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	err := cmd.Run(context.Background())
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{
		"--territories is required when --available-in-new-territories is provided",
		"asc pricing territories list",
		"asc iap pricing availability set --iap-id IAP_ID --all-territories --available-in-new-territories",
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("stderr = %q, want %q", stderr.String(), want)
		}
	}
	hinted, ok := errors.AsType[*shared.HintedError](err)
	if !ok {
		t.Fatalf("expected HintedError, got %T", err)
	}
	for _, want := range []string{
		"asc pricing territories list",
		"asc iap pricing availability set --iap-id IAP_ID --all-territories --available-in-new-territories",
	} {
		if !strings.Contains(hinted.Hint, want) {
			t.Fatalf("hint = %q, want %q", hinted.Hint, want)
		}
	}
	if got := shared.JSONRecoveryHint(err); got != hinted.Hint {
		t.Fatalf("JSONRecoveryHint = %q, want %q", got, hinted.Hint)
	}
	if diag, ok := shared.DiagnosticFromError(err); !ok || diag.Code != shared.DiagnosticRequiredInputMissing || diag.Parameter != "--territories" {
		t.Fatalf("diagnostic = (%+v, %v), want (%q, %q)", diag, ok, shared.DiagnosticRequiredInputMissing, "--territories")
	}
}
