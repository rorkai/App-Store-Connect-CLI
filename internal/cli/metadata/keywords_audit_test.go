package metadata

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadKeywordAuditBlockedTermsTrimsCommentsAndCommaSeparatedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blocked-terms.txt")
	if err := os.WriteFile(path, []byte("free,premium\n# comment\nsale\nPremium\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	terms, err := loadKeywordAuditBlockedTerms([]string{"free", "  review bomb  "}, path)
	if err != nil {
		t.Fatalf("loadKeywordAuditBlockedTerms() error: %v", err)
	}

	if got := strings.Join(terms, ","); got != "free,review bomb,free,premium,sale,Premium" {
		t.Fatalf("expected trimmed blocked terms in input order, got %q", got)
	}
}
