// Package extension finds, describes and runs asc-<name> executables.
package extension

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
)

// MetadataArgument asks an extension to print its Metadata as JSON.
const MetadataArgument = "__asc-extension-metadata"

const (
	metadataSchemaVersion = 1
	metadataTimeout       = 5 * time.Second
	metadataLimit         = 1 << 20
)

// Source says where an extension was found.
type Source string

const (
	SourceInstalled Source = "installed"
	SourceASCDir    Source = "asc-dir"
	SourcePath      Source = "path"
)

// Extension is an asc-<name> executable.
type Extension struct {
	Name   string
	Path   string
	Source Source
}

// Command is one command an extension adds.
type Command struct {
	Path      string `json:"path"`
	ShortHelp string `json:"shortHelp,omitempty"`
}

// Metadata is what an extension prints for MetadataArgument.
type Metadata struct {
	SchemaVersion int       `json:"schemaVersion"`
	Name          string    `json:"name"`
	Vendor        string    `json:"vendor,omitempty"`
	Version       string    `json:"version"`
	ShortHelp     string    `json:"shortHelp,omitempty"`
	MinASCVersion string    `json:"minAscVersion,omitempty"`
	Commands      []Command `json:"commands,omitempty"`
}

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ValidName reports whether name can name an extension.
func ValidName(name string) bool {
	return validName.MatchString(name)
}

func fileName(name string) string {
	if runtime.GOOS == "windows" {
		return "asc-" + name + ".exe"
	}
	return "asc-" + name
}

func installedDir() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "extensions"), nil
}

func ascDir() (string, bool) {
	executable, err := os.Executable()
	if err != nil {
		return "", false
	}
	return filepath.Dir(executable), true
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0
}

// Find returns the extension that runs for name: an installed one, then one
// next to the running asc, then one on PATH outside the current directory.
func Find(name string) (Extension, bool) {
	if !ValidName(name) {
		return Extension{}, false
	}
	if dir, err := installedDir(); err == nil {
		path := filepath.Join(dir, name, fileName(name))
		if isExecutable(path) {
			return Extension{Name: name, Path: path, Source: SourceInstalled}, true
		}
	}
	if dir, ok := ascDir(); ok {
		path := filepath.Join(dir, fileName(name))
		if isExecutable(path) {
			return Extension{Name: name, Path: path, Source: SourceASCDir}, true
		}
	}
	path, err := exec.LookPath("asc-" + name)
	if err != nil {
		return Extension{}, false
	}
	return Extension{Name: name, Path: path, Source: SourcePath}, true
}

// Discover returns every extension Find would run, sorted by name.
func Discover() []Extension {
	found := map[string]Extension{}
	add := func(name, path string, source Source) {
		if _, ok := found[name]; ok || !ValidName(name) || !isExecutable(path) {
			return
		}
		found[name] = Extension{Name: name, Path: path, Source: source}
	}
	if dir, err := installedDir(); err == nil {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			add(entry.Name(), filepath.Join(dir, entry.Name(), fileName(entry.Name())), SourceInstalled)
		}
	}
	scan := func(dir string, source Source) {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			name, ok := strings.CutPrefix(entry.Name(), "asc-")
			if runtime.GOOS == "windows" {
				name, ok = strings.CutSuffix(strings.ToLower(name), ".exe")
			}
			if ok {
				add(name, filepath.Join(dir, entry.Name()), source)
			}
		}
	}
	if dir, ok := ascDir(); ok {
		scan(dir, SourceASCDir)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(dir) {
			scan(dir, SourcePath)
		}
	}
	extensions := make([]Extension, 0, len(found))
	for _, extension := range found {
		extensions = append(extensions, extension)
	}
	slices.SortFunc(extensions, func(a, b Extension) int { return strings.Compare(a.Name, b.Name) })
	return extensions
}

type cacheEntry struct {
	Size     int64     `json:"size"`
	ModTime  time.Time `json:"modTime"`
	Metadata Metadata  `json:"metadata"`
}

type cacheFile struct {
	Entries map[string]cacheEntry `json:"entries"`
}

func cachePath() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cache", "extensions.json"), nil
}

func loadCache(path string) cacheFile {
	cache := cacheFile{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &cache)
	}
	if cache.Entries == nil {
		cache.Entries = map[string]cacheEntry{}
	}
	return cache
}

// ReadMetadata returns the metadata of ext, from the cache while the
// executable's size and modification time are unchanged. env is the
// environment the handshake runs with.
func ReadMetadata(ctx context.Context, ext Extension, env []string) (Metadata, error) {
	info, err := os.Stat(ext.Path)
	if err != nil {
		return Metadata{}, err
	}
	path, pathErr := cachePath()
	cache := cacheFile{Entries: map[string]cacheEntry{}}
	if pathErr == nil {
		cache = loadCache(path)
		if entry, ok := cache.Entries[ext.Path]; ok && entry.Size == info.Size() && entry.ModTime.Equal(info.ModTime()) {
			return entry.Metadata, validateMetadata(entry.Metadata)
		}
	}
	metadata, err := handshake(ctx, ext.Path, env)
	if err != nil {
		return Metadata{}, err
	}
	if pathErr == nil {
		cache.Entries[ext.Path] = cacheEntry{Size: info.Size(), ModTime: info.ModTime(), Metadata: metadata}
		if data, err := json.Marshal(cache); err == nil {
			_ = config.WriteFile(path, data)
		}
	}
	return metadata, nil
}

var errMetadataTooLarge = errors.New("metadata is larger than 1 MiB")

type cappedBuffer struct {
	bytes.Buffer
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > metadataLimit {
		return 0, errMetadataTooLarge
	}
	return b.Buffer.Write(p)
}

func handshake(ctx context.Context, path string, env []string) (Metadata, error) {
	ctx, cancel := context.WithTimeout(ctx, metadataTimeout)
	defer cancel()
	var stdout cappedBuffer
	cmd := exec.CommandContext(ctx, path, MetadataArgument)
	cmd.Env = env
	cmd.Stdout = &stdout
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Metadata{}, fmt.Errorf("metadata handshake timed out after %s", metadataTimeout)
		}
		return Metadata{}, fmt.Errorf("metadata handshake failed: %w", err)
	}
	var metadata Metadata
	if err := json.Unmarshal(stdout.Bytes(), &metadata); err != nil {
		return Metadata{}, fmt.Errorf("metadata is not valid JSON: %w", err)
	}
	return metadata, validateMetadata(metadata)
}

func validateMetadata(metadata Metadata) error {
	if metadata.SchemaVersion != metadataSchemaVersion {
		return fmt.Errorf("metadata schemaVersion %d is not supported (this asc reads %d); upgrade asc or the extension", metadata.SchemaVersion, metadataSchemaVersion)
	}
	return nil
}

// Run runs ext with args, env and the given streams, and returns its exit
// code. While it runs, asc ignores interrupts, which the terminal already
// delivers to the extension, and forwards SIGTERM and SIGHUP to it on Unix.
func Run(ext Extension, args, env []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	cmd := exec.Command(ext.Path, args...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-signals:
				if sig != os.Interrupt && runtime.GOOS != "windows" {
					_ = cmd.Process.Signal(sig)
				}
			case <-done:
				return
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if code := exitErr.ExitCode(); code >= 0 {
			return code, nil
		}
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal()), nil
		}
	}
	return 0, err
}
