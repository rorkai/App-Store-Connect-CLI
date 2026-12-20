package shared

import (
	"context"
	"errors"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func TestExecuteVersionLocalizationImportCapturesFirstFailureAndPrefersReadOnlyRefusal(t *testing.T) {
	t.Parallel()

	timeout := func(ctx context.Context) (context.Context, context.CancelFunc) {
		return context.WithCancel(ctx)
	}

	t.Run("multiple failures return first failure", func(t *testing.T) {
		t.Parallel()

		errFirst := errors.New("first locale failed")
		errSecond := errors.New("second locale failed")
		ops := VersionLocalizationImportOps{
			Create: func(_ context.Context, _, locale string, _ map[string]string) (string, error) {
				if locale == "en-US" {
					return "", errFirst
				}
				return "", errSecond
			},
		}
		plan := []versionLocalizationImportStep{
			{LocalizationImportLocaleResult: asc.LocalizationImportLocaleResult{Locale: "en-US", Action: "create"}},
			{LocalizationImportLocaleResult: asc.LocalizationImportLocaleResult{Locale: "de-DE", Action: "create"}},
		}
		result := &asc.LocalizationImportResult{Total: len(plan)}

		got := executeVersionLocalizationImport(context.Background(), timeout, ops, "ver-1", plan, result)
		if !errors.Is(got, errFirst) {
			t.Fatalf("executeVersionLocalizationImport() = %v, want %v", got, errFirst)
		}
		if result.Failed != 2 {
			t.Fatalf("result.Failed = %d, want 2", result.Failed)
		}
	})

	t.Run("read-only refusal overrides earlier failure", func(t *testing.T) {
		t.Parallel()

		errFirst := errors.New("first locale failed")
		errRefused := readonly.ErrRefused
		ops := VersionLocalizationImportOps{
			Create: func(_ context.Context, _, locale string, _ map[string]string) (string, error) {
				if locale == "en-US" {
					return "", errFirst
				}
				return "", errRefused
			},
		}
		plan := []versionLocalizationImportStep{
			{LocalizationImportLocaleResult: asc.LocalizationImportLocaleResult{Locale: "en-US", Action: "create"}},
			{LocalizationImportLocaleResult: asc.LocalizationImportLocaleResult{Locale: "de-DE", Action: "create"}},
		}
		result := &asc.LocalizationImportResult{Total: len(plan)}

		got := executeVersionLocalizationImport(context.Background(), timeout, ops, "ver-1", plan, result)
		if !errors.Is(got, errRefused) {
			t.Fatalf("executeVersionLocalizationImport() = %v, want %v", got, errRefused)
		}
	})
}
