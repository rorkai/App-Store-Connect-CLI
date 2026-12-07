package publish

import (
	"path/filepath"
	"testing"
)

func TestPublishJournalPathStaysInJournalsDir(t *testing.T) {
	want := filepath.Join(".asc", "publish", "journals")
	for _, v := range []string{"../../x", "a/b\\c", "..", "bad\x00id"} {
		for _, path := range []string{publishJournalPath(v, "1.0", "IOS"), publishJournalPath("123", v, "IOS"), publishJournalPath("123", "1.0", v)} {
			if got := filepath.Dir(path); got != want {
				t.Fatalf("value %q: journal path %q is in %q, want %q", v, path, got, want)
			}
		}
	}
}
