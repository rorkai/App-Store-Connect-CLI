package screenshots

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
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

func TestWatchAndRegenerate_ConcurrentStderrDoesNotRace(t *testing.T) {
	resetKoubouVersionCacheForTest()
	t.Cleanup(resetKoubouVersionCacheForTest)
	t.Setenv("PATH", t.TempDir())

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stderrBuf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cycle1Done := make(chan struct{})
	cycle2Started := make(chan struct{})
	releaseCycle2 := make(chan struct{})
	cycle3Done := make(chan struct{})

	var cycles atomic.Int32
	onCycle := func(_ []WatchCycleResult, _ error) {
		switch cycles.Add(1) {
		case 1:
			close(cycle1Done)
		case 2:
			close(cycle2Started)
			<-releaseCycle2
		case 3:
			close(cycle3Done)
		}
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- WatchAndRegenerate(ctx, configPath, 2*time.Millisecond, onCycle, &WatchOptions{
			Stderr: &stderrBuf,
		})
	}()

	select {
	case <-cycle1Done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for initial watch cycle")
	}

	if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n# change 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-cycle2Started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second watch cycle")
	}

	// Trigger another change while cycle 2 is blocked in onCycle so the debounce
	// timer callback writes to stderr and queues a pending run concurrently.
	if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n# change 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	<-time.After(20 * time.Millisecond)
	close(releaseCycle2)

	select {
	case <-cycle3Done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for coalesced third watch cycle")
	}

	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("WatchAndRegenerate() error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WatchAndRegenerate to return")
	}

	if stderrBuf.Len() == 0 {
		t.Fatal("expected non-empty watch stderr output")
	}
}

func TestWatchAndRegenerate_CancelStopsTimerAndWaitsForInFlight(t *testing.T) {
	t.Run("stops pending debounce timer before returning", func(t *testing.T) {
		resetKoubouVersionCacheForTest()
		t.Cleanup(resetKoubouVersionCacheForTest)
		t.Setenv("PATH", t.TempDir())

		dir := t.TempDir()
		configPath := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var stderrBuf bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cycle1Done := make(chan struct{})
		var returned atomic.Bool
		var postReturnCycles atomic.Int32
		var cycles atomic.Int32

		onCycle := func(_ []WatchCycleResult, _ error) {
			if returned.Load() {
				postReturnCycles.Add(1)
			}
			if cycles.Add(1) == 1 {
				close(cycle1Done)
			}
		}

		errCh := make(chan error, 1)
		go func() {
			errCh <- WatchAndRegenerate(ctx, configPath, 40*time.Millisecond, onCycle, &WatchOptions{
				Stderr: &stderrBuf,
			})
		}()

		select {
		case <-cycle1Done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial watch cycle")
		}

		// Schedule a debounce timer, give fsnotify a moment to arm it, then cancel
		// before the 40ms debounce expires.
		if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n# pending\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		<-time.After(15 * time.Millisecond)
		cancel()

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("WatchAndRegenerate() error = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for WatchAndRegenerate to return")
		}
		returned.Store(true)

		// Wait past the debounce window and inspect stderrBuf; any leaked timer
		// writing to stderrBuf or invoking onCycle fails here and under -race.
		<-time.After(60 * time.Millisecond)
		_ = stderrBuf.String()
		if got := postReturnCycles.Load(); got != 0 {
			t.Fatalf("expected 0 onCycle calls after WatchAndRegenerate returned, got %d", got)
		}
	})

	t.Run("waits for in-flight generation and skips pending coalesced run", func(t *testing.T) {
		resetKoubouVersionCacheForTest()
		t.Cleanup(resetKoubouVersionCacheForTest)
		t.Setenv("PATH", t.TempDir())

		dir := t.TempDir()
		configPath := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var stderrBuf bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cycle1Done := make(chan struct{})
		cycle2Started := make(chan struct{})
		releaseCycle2 := make(chan struct{})
		var releaseOnce sync.Once
		release := func() {
			releaseOnce.Do(func() {
				close(releaseCycle2)
			})
		}
		defer release()

		var returned atomic.Bool
		var postReturnCycles atomic.Int32
		var cycles atomic.Int32

		onCycle := func(_ []WatchCycleResult, _ error) {
			if returned.Load() {
				postReturnCycles.Add(1)
			}
			switch cycles.Add(1) {
			case 1:
				close(cycle1Done)
			case 2:
				close(cycle2Started)
				<-releaseCycle2
			}
		}

		errCh := make(chan error, 1)
		go func() {
			errCh <- WatchAndRegenerate(ctx, configPath, 2*time.Millisecond, onCycle, &WatchOptions{
				Stderr: &stderrBuf,
			})
		}()

		select {
		case <-cycle1Done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for initial watch cycle")
		}

		if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n# change 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		select {
		case <-cycle2Started:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for second watch cycle")
		}

		// Queue a pending coalesced run while cycle 2 is still in flight.
		if err := os.WriteFile(configPath, []byte("project:\n  output_size: iPhone6_9\n# change 2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		<-time.After(20 * time.Millisecond)

		cancel()

		select {
		case err := <-errCh:
			release()
			t.Fatalf("WatchAndRegenerate() returned (%v) while cycle 2 was still in flight", err)
		case <-time.After(25 * time.Millisecond):
		}

		release()

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("WatchAndRegenerate() error = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for WatchAndRegenerate to return")
		}
		returned.Store(true)

		_ = stderrBuf.String()
		if got := postReturnCycles.Load(); got != 0 {
			t.Fatalf("expected 0 onCycle calls after WatchAndRegenerate returned, got %d", got)
		}
		if got := cycles.Load(); got != 2 {
			t.Fatalf("expected canceled watcher to skip pending coalesced run (want 2 cycles, got %d)", got)
		}
	})
}
