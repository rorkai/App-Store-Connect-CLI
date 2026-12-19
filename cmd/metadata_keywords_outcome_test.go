package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

func TestRunMetadataKeywordsImportIssuesAreInvalidInput(t *testing.T) {
	resetReportFlags(t)
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(dir, "config.json"))
	input := filepath.Join(dir, "keywords.txt")
	if err := os.WriteFile(input, []byte(strings.Repeat("keywordtoolong", 12)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, gotContext := captureOutcomeTelemetry(t)
	captureCommandOutput(t, func() {
		Run([]string{"metadata", "keywords", "import", "--dir", filepath.Join(dir, "metadata"), "--version", "1.0", "--input", input, "--format", "text", "--locale", "en-US", "--dry-run", "--output", "json"}, "5.15.0")
	})
	if gotContext.OutcomeKind != telemetry.OutcomeExpectedNegative || gotContext.FailureParameter != "--input" {
		t.Fatalf("context = %+v, want expected_negative on --input", *gotContext)
	}
}
