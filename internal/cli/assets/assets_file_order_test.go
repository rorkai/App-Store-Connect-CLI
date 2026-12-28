package assets

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Catches 10.png landing second in the set, and padded names or names without
// numbers changing their order.
func TestCollectedMediaFilesReadNumbersInNames(t *testing.T) {
	for name, want := range map[string][]string{
		"plain numbers":        {"1.png", "2.png", "10.png"},
		"numbers inside names": {"iphone-6.5-2.png", "iphone-6.5-10.png", "iphone-6.7-1.png"},
		"padded numbers":       {"01.png", "02.png", "10.png"},
		"same number":          {"01.png", "1.png", "1a.png"},
		"no numbers":           {"about.png", "home-dark.png", "home.png"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, file := range want {
				if err := os.WriteFile(filepath.Join(dir, file), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			flat, _, err := collectAssetPaths(dir)
			if err != nil {
				t.Fatal(err)
			}
			nested, err := collectSupportedScreenshotCandidateFiles(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, files := range [][]string{flat, nested} {
				got := make([]string, len(files))
				for i, path := range files {
					got[i] = filepath.Base(path)
				}
				if !slices.Equal(got, want) {
					t.Errorf("files = %v, want %v", got, want)
				}
			}
		})
	}
}
