package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestRunMetadataReviewPlanFailuresAreClassified(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plan.json"), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}

	runLocalInputOutcomeCase(t, localInputOutcomeCase{
		name:             "malformed plan",
		args:             []string{"metadata", "status", "--review-dir", dir},
		wantStderrPrefix: "Error: metadata plan: parse " + filepath.Join(dir, "plan.json") + ": invalid character 'b'",
		wantDiagnosis:    shared.DiagnosticFileInvalidFormat,
		wantParameter:    "--review-dir",
	})
}
