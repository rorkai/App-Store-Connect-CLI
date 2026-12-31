package screenshots

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
)

func TestCollectAssetDirs_ParsesKoubouYAML(t *testing.T) {
	dir := t.TempDir()
	rawDir := filepath.Join(dir, "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config.yaml")
	yaml := `screenshots:
  home:
    content:
      - type: "image"
        asset: "` + filepath.ToSlash(filepath.Join(rawDir, "home.png")) + `"
      - type: "text"
        content: "Hello"
  settings:
    content:
      - type: "image"
        asset: "` + filepath.ToSlash(filepath.Join(rawDir, "settings.png")) + `"
`
	if err := os.WriteFile(configPath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}

	dirs := collectAssetDirs(configPath)
	if len(dirs) != 1 {
		t.Fatalf("expected 1 unique dir, got %d: %v", len(dirs), dirs)
	}
	if dirs[0] != rawDir {
		t.Fatalf("expected %q, got %q", rawDir, dirs[0])
	}
}

func TestCollectAssetDirs_EmptyOnMissingFile(t *testing.T) {
	dirs := collectAssetDirs("/nonexistent/config.yaml")
	if len(dirs) != 0 {
		t.Fatalf("expected 0 dirs for missing file, got %d", len(dirs))
	}
}

func TestCollectAssetDirs_ResolvesRelativeAssetPathsFromConfigDir(t *testing.T) {
	baseDir := t.TempDir()
	projectDir := filepath.Join(baseDir, "project")
	rawDir := filepath.Join(projectDir, "raw")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(projectDir, "config.yaml")
	yaml := `screenshots:
  home:
    content:
      - type: "image"
        asset: "raw/home.png"
`
	if err := os.WriteFile(configPath, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if chdirErr := os.Chdir(cwd); chdirErr != nil {
			t.Fatalf("restore cwd: %v", chdirErr)
		}
	}()
	otherDir := filepath.Join(baseDir, "other")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(otherDir); err != nil {
		t.Fatal(err)
	}

	dirs := collectAssetDirs(configPath)
	if len(dirs) != 1 {
		t.Fatalf("expected 1 unique dir, got %d: %v", len(dirs), dirs)
	}
	if dirs[0] != rawDir {
		t.Fatalf("expected %q, got %q", rawDir, dirs[0])
	}
}

func TestIsRelevantChange_ConfigWrite(t *testing.T) {
	configPath := "/projects/screenshots/config.yaml"
	event := fsnotify.Event{
		Name: configPath,
		Op:   fsnotify.Write,
	}
	if !isRelevantChange(event, configPath, nil) {
		t.Fatal("expected config write to be relevant")
	}
}

func TestIsRelevantChange_AssetPNG(t *testing.T) {
	assetDir := "/projects/screenshots/raw"
	event := fsnotify.Event{
		Name: filepath.Join(assetDir, "home.png"),
		Op:   fsnotify.Create,
	}
	if !isRelevantChange(event, "/projects/screenshots/config.yaml", []string{assetDir}) {
		t.Fatal("expected PNG create in asset dir to be relevant")
	}
}

func TestIsRelevantChange_IgnoresUnrelatedFile(t *testing.T) {
	event := fsnotify.Event{
		Name: "/projects/screenshots/notes.txt",
		Op:   fsnotify.Write,
	}
	if isRelevantChange(event, "/projects/screenshots/config.yaml", []string{"/projects/screenshots/raw"}) {
		t.Fatal("expected .txt file to be ignored")
	}
}

func TestIsRelevantChange_IgnoresRemoveOp(t *testing.T) {
	event := fsnotify.Event{
		Name: "/projects/screenshots/config.yaml",
		Op:   fsnotify.Remove,
	}
	if isRelevantChange(event, "/projects/screenshots/config.yaml", nil) {
		t.Fatal("expected remove op to be ignored")
	}
}

func TestGenerationCoalescer_TriggersSerialRuns(t *testing.T) {
	var runCount int32
	var concurrent int32
	var maxConcurrent int32

	firstRunStarted := make(chan struct{})
	releaseFirstRun := make(chan struct{})
	coalescer := newGenerationCoalescer(func() {
		current := atomic.AddInt32(&concurrent, 1)
		for {
			previous := atomic.LoadInt32(&maxConcurrent)
			if current <= previous || atomic.CompareAndSwapInt32(&maxConcurrent, previous, current) {
				break
			}
		}

		runNumber := atomic.AddInt32(&runCount, 1)
		if runNumber == 1 {
			close(firstRunStarted)
			<-releaseFirstRun
		}
		atomic.AddInt32(&concurrent, -1)
	})

	var firstTrigger sync.WaitGroup
	firstTrigger.Add(1)
	go func() {
		defer firstTrigger.Done()
		coalescer.Trigger()
	}()
	<-firstRunStarted

	var extraTriggers sync.WaitGroup
	for i := 0; i < 3; i++ {
		extraTriggers.Add(1)
		go func() {
			defer extraTriggers.Done()
			coalescer.Trigger()
		}()
	}
	extraTriggers.Wait()

	if got := atomic.LoadInt32(&runCount); got != 1 {
		t.Fatalf("expected first run still in progress, got %d run(s)", got)
	}

	close(releaseFirstRun)
	firstTrigger.Wait()

	if got := atomic.LoadInt32(&runCount); got != 2 {
		t.Fatalf("expected coalesced follow-up run, got %d run(s)", got)
	}
	if got := atomic.LoadInt32(&maxConcurrent); got != 1 {
		t.Fatalf("expected serialized execution, max concurrency %d", got)
	}
}

func TestWatchAndRegenerate_DebounceCallbackAfterReturnDoesNothing(t *testing.T) {
	resetKoubouVersionCacheForTest()
	t.Cleanup(resetKoubouVersionCacheForTest)
	t.Setenv("PATH", t.TempDir())

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	callbacks := make(chan func(), 1)
	originalAfterFunc := watchAfterFunc
	watchAfterFunc = func(_ time.Duration, callback func()) *time.Timer {
		select {
		case callbacks <- callback:
		default:
		}
		return time.AfterFunc(time.Hour, func() {})
	}
	t.Cleanup(func() { watchAfterFunc = originalAfterFunc })

	initialCycle := make(chan struct{})
	var cycles atomic.Int32
	onCycle := func(_ []WatchCycleResult, _ error) {
		if cycles.Add(1) == 1 {
			close(initialCycle)
		}
	}

	var stderr bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- WatchAndRegenerate(ctx, configPath, time.Millisecond, onCycle, &WatchOptions{Stderr: &stderr})
	}()

	<-initialCycle
	if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n# changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fire := <-callbacks

	cancel()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("WatchAndRegenerate() error = %v, want context.Canceled", err)
	}

	// A debounce timer that fired as the watcher stopped must not regenerate or write.
	fire()
	if got := cycles.Load(); got != 1 {
		t.Fatalf("expected no generation after WatchAndRegenerate returned, got %d cycles", got)
	}
	if strings.Contains(stderr.String(), "change detected") {
		t.Fatalf("expected no stderr writes after WatchAndRegenerate returned, got %q", stderr.String())
	}
}

// Catches a config edit leaving the watcher on the old asset directory and the
// review on the old output directory.
func TestWatchAndRegenerate_ConfigEditMovesAssetAndReviewDirectories(t *testing.T) {
	skipWindowsUnixExecutableFixtures(t)
	resetKoubouVersionCacheForTest()
	t.Cleanup(resetKoubouVersionCacheForTest)
	binDir, dir := t.TempDir(), t.TempDir()
	writeExecutable(t, filepath.Join(binDir, "kou"), `#!/bin/sh
case "$1" in
--version) echo "kou 0.20.0" ;;
generate) echo '[{"name":"home","path":"home.png","success":true}]' ;;
esac
`)
	t.Setenv("PATH", binDir)
	for _, name := range []string{"raw-a", "raw-b", "out-a", "out-b"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(dir, "config.yaml")
	writeConfig := func(suffix string) {
		config := "project:\n  output_size: iPhone6_9\n  output_dir: out-" + suffix + "\nscreenshots:\n  home:\n    content:\n      - type: image\n        asset: raw-" + suffix + "/home.png\n"
		if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig("a")

	callbacks := make(chan func(), 64)
	originalAfterFunc := watchAfterFunc
	watchAfterFunc = func(_ time.Duration, callback func()) *time.Timer {
		callbacks <- callback
		return time.AfterFunc(time.Hour, func() {})
	}
	t.Cleanup(func() { watchAfterFunc = originalAfterFunc })

	ready := make(chan struct{})
	var once sync.Once
	var stderr bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	errCh := make(chan error, 1)
	reviewDir := filepath.Join(dir, "review")
	go func() {
		errCh <- WatchAndRegenerate(ctx, configPath, time.Millisecond, func([]WatchCycleResult, error) { once.Do(func() { close(ready) }) }, &WatchOptions{ReviewOutputDir: reviewDir, Stderr: &stderr})
	}()
	<-ready

	writeConfig("b")
	fire := <-callbacks
	fire()
	manifest, err := LoadReviewManifest(filepath.Join(reviewDir, defaultReviewManifestName))
	if err != nil || manifest.FramedDir != filepath.Join(dir, "out-b") || manifest.RawDir != filepath.Join(dir, "raw-b") {
		t.Fatalf("review after the config edit = %+v, %v, want out-b and raw-b", manifest, err)
	}

	// Rewrite the image until an event names it: the watcher adds the new
	// directory in its own goroutine.
	image := filepath.Join(dir, "raw-b", "home.png")
	for deadline := time.After(10 * time.Second); !strings.Contains(stderr.String(), "change detected: "+image); {
		if err := os.WriteFile(image, []byte("image"), 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case fire := <-callbacks:
			fire()
		case <-time.After(50 * time.Millisecond):
		case <-deadline:
			t.Fatal("an image change in the new asset directory did not regenerate")
		}
	}
	cancel()
	<-errCh
}
