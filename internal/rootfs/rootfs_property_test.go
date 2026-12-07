package rootfs

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRootfsContainmentProperties(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink containment graph test")
	}
	t.Parallel()

	rng := rand.New(rand.NewPCG(1201, 1202))
	for iter := range 25 {
		base := t.TempDir()
		rootDir := filepath.Join(base, "root")
		outsideDir := filepath.Join(base, "outside")
		if err := os.MkdirAll(filepath.Join(rootDir, "sub", "nested"), 0o755); err != nil {
			t.Fatalf("mkdir root: %v", err)
		}
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatalf("mkdir outside: %v", err)
		}

		sentinelPath := filepath.Join(outsideDir, "sentinel.txt")
		sentinelBody := []byte(fmt.Sprintf("outside-secret-%d", iter))
		if err := os.WriteFile(sentinelPath, sentinelBody, 0o600); err != nil {
			t.Fatalf("write sentinel: %v", err)
		}

		escapeFileLink := filepath.Join(rootDir, "escape-file")
		if err := os.Symlink(sentinelPath, escapeFileLink); err != nil {
			t.Fatalf("symlink file: %v", err)
		}
		escapeDirLink := filepath.Join(rootDir, "sub", "escape-dir")
		if err := os.Symlink(outsideDir, escapeDirLink); err != nil {
			t.Fatalf("symlink dir: %v", err)
		}
		danglingLink := filepath.Join(rootDir, "dangling")
		if err := os.Symlink(filepath.Join(outsideDir, "new-outside.txt"), danglingLink); err != nil {
			t.Fatalf("symlink dangling: %v", err)
		}

		root, err := New(rootDir)
		if err != nil {
			t.Fatalf("rootfs.New: %v", err)
		}

		escapingRelPaths := []string{
			"../outside/sentinel.txt",
			"sub/../../outside/sentinel.txt",
			"escape-file",
			"sub/escape-dir/sentinel.txt",
			"sub/escape-dir/created.txt",
			"dangling",
			"",
			"bad\x00name",
		}
		rng.Shuffle(len(escapingRelPaths), func(i, j int) {
			escapingRelPaths[i], escapingRelPaths[j] = escapingRelPaths[j], escapingRelPaths[i]
		})

		for _, rel := range escapingRelPaths {
			if f, openErr := root.OpenFile(rel); openErr == nil {
				_ = f.Close()
				_ = root.Close()
				t.Fatalf("iter %d root.OpenFile(%q) unexpectedly succeeded", iter, rel)
			}
			if createErr := root.CreateNewFileAtomic(rel, []byte("overwrite"), 0o600); createErr == nil {
				_ = root.Close()
				t.Fatalf("iter %d root.CreateNewFileAtomic(%q) unexpectedly succeeded", iter, rel)
			}
			if checkErr := root.CheckCreateNewFile(rel); checkErr == nil {
				_ = root.Close()
				t.Fatalf("iter %d root.CheckCreateNewFile(%q) unexpectedly succeeded", iter, rel)
			}
			if containErr := root.CheckContained(rel); containErr == nil {
				_ = root.Close()
				t.Fatalf("iter %d root.CheckContained(%q) unexpectedly succeeded", iter, rel)
			}
		}

		for _, abs := range []string{sentinelPath, escapeFileLink, filepath.Join(escapeDirLink, "sentinel.txt")} {
			contained, containsErr := root.ContainsPath(abs)
			if containsErr == nil && contained {
				_ = root.Close()
				t.Fatalf("iter %d root.ContainsPath(%q) = true, want false/err", iter, abs)
			}
		}

		legitRel := filepath.Join("sub", "nested", fmt.Sprintf("ok-%d.txt", iter))
		wantData := []byte(fmt.Sprintf("payload-%d-%d", iter, rng.IntN(10000)))
		if err := root.CreateNewFileAtomic(legitRel, wantData, 0o600); err != nil {
			_ = root.Close()
			t.Fatalf("iter %d legitimate CreateNewFileAtomic(%q) failed: %v", iter, legitRel, err)
		}
		gotData, err := root.ReadFile(legitRel)
		if err != nil {
			_ = root.Close()
			t.Fatalf("iter %d legitimate ReadFile(%q) failed: %v", iter, legitRel, err)
		}
		if !bytes.Equal(gotData, wantData) {
			_ = root.Close()
			t.Fatalf("iter %d round-trip mismatch: got %q want %q", iter, gotData, wantData)
		}
		if err := root.Close(); err != nil {
			t.Fatalf("iter %d root.Close: %v", iter, err)
		}

		afterSentinel, err := os.ReadFile(sentinelPath)
		if err != nil || !bytes.Equal(afterSentinel, sentinelBody) {
			t.Fatalf("iter %d outside sentinel was modified: err=%v body=%q", iter, err, afterSentinel)
		}
		if _, err := os.Stat(filepath.Join(outsideDir, "new-outside.txt")); err == nil {
			t.Fatalf("iter %d dangling symlink created file outside root", iter)
		}
		if _, err := os.Stat(filepath.Join(outsideDir, "created.txt")); err == nil {
			t.Fatalf("iter %d escaping dir symlink created file outside root", iter)
		}
	}
}
