package shared

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestVersionLocalizationImportInputErrorCarriesDiagnostic(t *testing.T) {
	dir := t.TempDir()
	invalidPath := filepath.Join(dir, "localizations.json")
	if err := os.WriteFile(invalidPath, []byte(`{"en-US": {"name": ""}}`), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	missingPath := filepath.Join(dir, "missing.json")

	tests := []struct {
		name     string
		filePath string
		wantCode DiagnosticCode
	}{
		{
			name:     "invalid file contents",
			filePath: invalidPath,
			wantCode: DiagnosticInvalidInput,
		},
		{
			name:     "missing file",
			filePath: missingPath,
			wantCode: DiagnosticFileNotFound,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stderr bytes.Buffer
			d := &Deps{IO: &IO{Out: &bytes.Buffer{}, ErrOut: &stderr}}
			cmd := NewVersionLocalizationImportCommand(VersionLocalizationImportConfig{
				CommandPath:         "iap versions localizations import",
				VersionResourceType: "inAppPurchaseVersions",
				VersionFlagUsage:    "IAP version ID",
				ResourceType:        "inAppPurchaseLocalizations",
				OptionalField:       "description",
				ExampleValues:       `{"en-US": {"name": "Pro"}}`,
				Deps:                d,
			})

			err := cmd.ParseAndRun(context.Background(), []string{
				"--version-id", "ver-1",
				"--file", test.filePath,
				"--dry-run",
			})
			if err == nil {
				t.Fatal("expected input validation error, got nil")
			}
			if !IsReportedUsageError(err) {
				t.Fatalf("expected reported usage error, got %T (%v)", err, err)
			}
			diagnostic, ok := DiagnosticFromError(err)
			if !ok || diagnostic.Code != test.wantCode || diagnostic.Parameter != "--file" {
				t.Fatalf("diagnostic = %+v (ok=%v), want %q on --file", diagnostic, ok, test.wantCode)
			}
		})
	}
}
