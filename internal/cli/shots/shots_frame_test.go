package shots

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshots"
)

func TestResumeHitDoesNotOpenProtectedSnapshot(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "source.png"), filepath.Join(dir, "output.png")
	for _, path := range []string{in, out} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	digest, err := screenshots.HashFile(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	settings := frameRenderSettings{}
	state := screenshots.FrameResumeState{Files: map[string]screenshots.FrameResumeEntry{out: {Fingerprint: frameResumeFingerprint(digest, settings, nil), OutputHash: digest}}}
	store := &frameResumeStore{state: &state}
	open := func(context.Context) (*screenshots.FrameInputSnapshot, error) {
		t.Fatal("unexpected snapshot on resume hit")
		return nil, nil
	}
	result, err := frameSnapshot(t.Context(), open, screenshots.FrameRequest{InputPath: in, OutputPath: out}, settings, store, nil)
	if err != nil || !result.Skipped {
		t.Fatalf("resume hit: %+v %v", result, err)
	}
}

func TestResolveOutputPath_ConfigModeDefaultsToScreenshotName(t *testing.T) {
	outputDir := t.TempDir()

	got, err := resolveOutputPath(newShotsTestDepsOnly(), "", outputDir, "", "", "iphone-air")
	if err != nil {
		t.Fatalf("resolveOutputPath() error = %v", err)
	}

	want := filepath.Join(outputDir, "screenshot-iphone-air.png")
	if got != want {
		t.Fatalf("resolveOutputPath() = %q, want %q", got, want)
	}
}

func TestResolveOutputPath_RejectsNameWithPathSeparators(t *testing.T) {
	outputDir := t.TempDir()

	testCases := []string{
		"../outside",
		"..\\outside",
		"nested/name",
		"nested\\name",
		".",
		"..",
	}

	for _, tc := range testCases {
		_, err := resolveOutputPath(newShotsTestDepsOnly(), "", outputDir, tc, "", "iphone-air")
		if err == nil {
			t.Fatalf("resolveOutputPath() error = nil for name %q", tc)
		}
		if !strings.Contains(err.Error(), "file name without path separators") {
			t.Fatalf("resolveOutputPath() error = %v, want name validation error for %q", err, tc)
		}
	}
}

func TestPathFoldsCaseMatchesFilesystem(t *testing.T) {
	base := t.TempDir()
	probe := filepath.Join(base, "Probe")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	original, err := os.Stat(probe)
	if err != nil {
		t.Fatal(err)
	}
	swapped, swappedErr := os.Stat(filepath.Join(base, "pROBE"))
	want := swappedErr == nil && os.SameFile(original, swapped)

	if got := pathFoldsCase(probe); got != want {
		t.Fatalf("pathFoldsCase(existing) = %v, want %v", got, want)
	}
	// A missing output directory is judged by its nearest existing ancestor.
	if got := pathFoldsCase(filepath.Join(probe, "missing", "framed")); got != want {
		t.Fatalf("pathFoldsCase(missing) = %v, want %v", got, want)
	}
}
