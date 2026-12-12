//go:build !windows

package assets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"golang.org/x/sys/unix"
)

func TestScreenshotHelpersCloseRootDescriptors(t *testing.T) {
	previousGCPercent := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(previousGCPercent)

	t.Run("validateScreenshotSourceAncestry", func(t *testing.T) {
		rootDir := t.TempDir()
		files := make([]string, 0, 64)
		for i := range 64 {
			files = append(files, writeAssetsTestPNG(t, rootDir, fmt.Sprintf("shot-%02d.png", i)))
		}
		deps := newAssetsUploadTestDeps()

		if err := validateScreenshotSourceAncestry(deps, files[:1]); err != nil {
			t.Fatalf("warmup validateScreenshotSourceAncestry() error: %v", err)
		}

		before := countOpenAssetsDescriptors(t)
		if err := validateScreenshotSourceAncestry(deps, files); err != nil {
			t.Fatalf("validateScreenshotSourceAncestry() error: %v", err)
		}
		after := countOpenAssetsDescriptors(t)
		if leaked := after - before; leaked > 0 {
			t.Fatalf("validateScreenshotSourceAncestry leaked %d file descriptors across %d files", leaked, len(files))
		}
	})

	t.Run("resolveScreenshotUploadRoot explicit", func(t *testing.T) {
		rootDir := t.TempDir()
		filePath := writeAssetsTestPNG(t, rootDir, "shot.png")
		deps := newAssetsUploadTestDeps()

		assertNoAssetsDescriptorLeak(t, func() {
			if _, err := resolveScreenshotUploadRoot(deps, rootDir, []string{filePath}); err != nil {
				t.Fatalf("resolveScreenshotUploadRoot() error: %v", err)
			}
		})
	})

	t.Run("resolveScreenshotUploadRoot inferred", func(t *testing.T) {
		rootDir := t.TempDir()
		filePath := writeAssetsTestPNG(t, rootDir, "shot.png")
		deps := newAssetsUploadTestDeps()

		assertNoAssetsDescriptorLeak(t, func() {
			if _, err := resolveScreenshotUploadRoot(deps, "", []string{filePath}); err != nil {
				t.Fatalf("resolveScreenshotUploadRoot() error: %v", err)
			}
		})
	})

	t.Run("openResumedScreenshotFiles", func(t *testing.T) {
		rootDir := t.TempDir()
		filePath := writeAssetsTestPNGWithSize(t, rootDir, "shot.png", 1242, 2688)
		if err := os.Truncate(filePath, 56); err != nil {
			t.Fatal(err)
		}
		assertNoAssetsDescriptorLeak(t, func() {
			if _, err := openResumedScreenshotFiles(rootDir, "APP_IPHONE_65", []string{filePath}); err == nil {
				t.Fatal("expected truncated screenshot to fail")
			}
		})
	})

	t.Run("computeFileChecksumInRoot", func(t *testing.T) {
		rootDir := t.TempDir()
		filePath := writeAssetsTestPNG(t, rootDir, "shot.png")

		assertNoAssetsDescriptorLeak(t, func() {
			if _, err := computeFileChecksumInRoot(rootDir, filepath.Base(filePath)); err != nil {
				t.Fatalf("computeFileChecksumInRoot() error: %v", err)
			}
		})
	})

	t.Run("openAndValidateScreenshotFiles", func(t *testing.T) {
		rootDir := t.TempDir()
		filePath := writeAssetsTestPNGWithSize(t, rootDir, "shot.png", 1242, 2688)

		assertNoAssetsDescriptorLeak(t, func() {
			opened, err := openAndValidateScreenshotFiles(rootDir, "APP_IPHONE_65", []string{filePath})
			if err != nil {
				t.Fatalf("openAndValidateScreenshotFiles() error: %v", err)
			}
			closeOpenedScreenshotFiles(opened)
		})
	})
}

func assertNoAssetsDescriptorLeak(t *testing.T, operation func()) {
	t.Helper()
	operation()
	before := countOpenAssetsDescriptors(t)
	for range 16 {
		operation()
	}
	after := countOpenAssetsDescriptors(t)
	if leaked := after - before; leaked > 0 {
		t.Fatalf("operation leaked %d file descriptors", leaked)
	}
}

func countOpenAssetsDescriptors(t *testing.T) int {
	t.Helper()
	var limit unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &limit); err != nil {
		t.Fatal(err)
	}
	maximum := 4096
	if limit.Cur < uint64(maximum) {
		maximum = int(limit.Cur)
	}
	count := 0
	for descriptor := range maximum {
		if _, err := unix.FcntlInt(uintptr(descriptor), unix.F_GETFD, 0); err == nil {
			count++
		} else if !errors.Is(err, unix.EBADF) {
			t.Fatalf("inspect descriptor %d: %v", descriptor, err)
		}
	}
	return count
}
