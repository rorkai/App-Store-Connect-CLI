package shots

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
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

func TestFrameSnapshotResumeMissingInputPreservesInputClassification(t *testing.T) {
	dir := t.TempDir()
	missingIn := filepath.Join(dir, "missing.png")
	out := filepath.Join(dir, "output.png")
	state := screenshots.FrameResumeState{
		Files: map[string]screenshots.FrameResumeEntry{
			out: {Fingerprint: "prev", OutputHash: "prev"},
		},
	}
	store := &frameResumeStore{state: &state}
	open := func(ctx context.Context) (*screenshots.FrameInputSnapshot, error) {
		return screenshots.OpenFrameInputSnapshot(ctx, missingIn)
	}

	_, err := frameSnapshot(t.Context(), open, screenshots.FrameRequest{InputPath: missingIn, OutputPath: out}, frameRenderSettings{}, store, nil)
	if err == nil {
		t.Fatal("expected error for missing input")
	}
	classified := classifyFrameError(err)
	var inputErr *screenshots.FrameInputError
	if !errors.As(classified, &inputErr) {
		t.Fatalf("expected *screenshots.FrameInputError, got %T: %v", classified, classified)
	}
	diag, ok := shared.DiagnosticFromError(classified)
	if !ok || diag.Code != shared.DiagnosticFileNotFound || diag.Parameter != "--input" {
		t.Fatalf("diagnostic = (%+v, %t), want (%q, --input)", diag, ok, shared.DiagnosticFileNotFound)
	}
}

func TestFrameResumeStoreFlushPreservesPendingOnError(t *testing.T) {
	dir := t.TempDir()
	root, err := rootfs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	blocker := filepath.Join(dir, filepath.FromSlash(screenshots.FrameResumeStateRel))
	if err := os.MkdirAll(blocker, 0o755); err != nil {
		t.Fatal(err)
	}

	state := screenshots.FrameResumeState{Files: map[string]screenshots.FrameResumeEntry{}}
	store := &frameResumeStore{state: &state, root: root}
	entry := screenshots.FrameResumeEntry{Fingerprint: "fp-1", OutputHash: "hash-1"}
	if err := store.record("framed/home.png", entry); err == nil {
		t.Fatal("expected initial flush to fail when state path is a directory")
	}
	if store.pending == 0 {
		t.Fatal("store.pending = 0 after failed flush, want > 0 so retry flush writes buffered entries")
	}

	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := store.flush(); err != nil {
		t.Fatalf("retry flush() error: %v", err)
	}
	if store.pending != 0 {
		t.Fatalf("store.pending = %d after successful flush, want 0", store.pending)
	}
	loaded, err := screenshots.LoadFrameResumeState(root, screenshots.FrameResumeStateRel)
	if err != nil {
		t.Fatalf("LoadFrameResumeState() error: %v", err)
	}
	if got := loaded.Files["framed/home.png"]; got != entry {
		t.Fatalf("loaded entry = %+v, want %+v", got, entry)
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
