package publish

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublishJournalPathAndReloadProperties(t *testing.T) {
	rng := rand.New(rand.NewPCG(1301, 1302))
	hostile := []string{
		"../../etc/passwd", "12345", "1.2.3", "IOS", "MAC_OS",
		"a/b\\c", "bad\x00id", "  spaced  ", "..", "",
	}
	expectedPrefix := filepath.Join(".asc", "publish", "journals") + string(filepath.Separator)

	for range 60 {
		appID := hostile[rng.IntN(len(hostile))]
		ver := hostile[rng.IntN(len(hostile))]
		plat := hostile[rng.IntN(len(hostile))]
		p := publishJournalPath(appID, ver, plat)
		cleaned := filepath.Clean(p)
		if !strings.HasPrefix(cleaned, expectedPrefix) {
			t.Fatalf("publishJournalPath(%q,%q,%q) = %q escaped %q", appID, ver, plat, cleaned, expectedPrefix)
		}
		if filepath.Dir(cleaned) != filepath.Join(".asc", "publish", "journals") {
			t.Fatalf("publishJournalPath(%q,%q,%q) = %q escaped journals dir", appID, ver, plat, cleaned)
		}
		base := filepath.Base(cleaned)
		if base == "." || base == ".." || strings.ContainsAny(base, "/\\") {
			t.Fatalf("publishJournalPath(%q,%q,%q) produced unsafe filename %q", appID, ver, plat, base)
		}
	}

	rootDir := t.TempDir()
	t.Cleanup(SetJournalRootForTest(rootDir))
	var stderr bytes.Buffer
	d := newPublishTestDeps()
	d.IO.ErrOut = &stderr
	d.Now = func() time.Time { return time.Date(2026, 12, 7, 14, 0, 0, 0, time.UTC) }

	for iter := range 15 {
		path := publishJournalPath(fmt.Sprintf("app%d", iter), "1.0.0", "IOS")
		want := &publishJournal{
			SchemaVersion: publishJournalSchemaVersion,
			AppID:         fmt.Sprintf("app%d", iter),
			Version:       "1.0.0",
			Platform:      "IOS",
			BuildNumber:   fmt.Sprintf("%d", 100+iter),
			BuildID:       fmt.Sprintf("b-%d", iter),
			Completed:     []string{"upload", "wait"},
		}
		if err := savePublishJournal(d, path, want); err != nil {
			t.Fatalf("iter %d savePublishJournal: %v", iter, err)
		}
		got, err := loadPublishJournal(d, path, want.BuildNumber, false)
		if err != nil || got == nil {
			t.Fatalf("iter %d loadPublishJournal = (%+v, %v)", iter, got, err)
		}
		if got.BuildID != want.BuildID || len(got.Completed) != len(want.Completed) {
			t.Fatalf("iter %d journal round-trip mismatch: got %+v want %+v", iter, got, want)
		}

		other, err := loadPublishJournal(d, path, want.BuildNumber+"-next", false)
		if err != nil || other != nil {
			t.Fatalf("iter %d different build expected (nil, nil), got (%+v, %v)", iter, other, err)
		}

		abs := filepath.Join(rootDir, path)
		if err := os.WriteFile(abs, []byte("{corrupt"), 0o600); err != nil {
			t.Fatalf("corrupt journal: %v", err)
		}
		if _, err := loadPublishJournal(d, path, want.BuildNumber, false); err == nil {
			t.Fatalf("iter %d corrupted journal unexpectedly succeeded", iter)
		}
	}
}
