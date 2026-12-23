package screenshots

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

type FrameResumeEntry struct {
	Fingerprint string      `json:"fingerprint"`
	OutputHash  string      `json:"outputHash"`
	Result      FrameResult `json:"result"`
}

// FrameResumeState records completed framed outputs.
type FrameResumeState struct {
	Files map[string]FrameResumeEntry `json:"files"`
}

const (
	// FrameResumeStateRel is the repo-local resume file.
	FrameResumeStateRel = ".asc/reports/screenshots-frame/state.json"

	maxFrameResumeStateBytes = 16 << 20
	frameResumeLockName      = ".asc-screenshots-frame.lock"
)

// HashFile returns the SHA-256 hex digest of path.
func HashFile(ctx context.Context, path string) (digest string, returnErr error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	root, err := rootfs.New(filepath.Dir(absolute))
	if err != nil {
		return "", err
	}
	defer func() {
		returnErr = errors.Join(returnErr, root.Close())
	}()
	return HashFrameInput(ctx, root, filepath.Base(absolute))
}

func HashFrameInput(ctx context.Context, root rootfs.Root, name string) (string, error) {
	artifact, err := inspectMatrixArtifactWithContext(ctx, root, root.Path(), filepath.Join(root.Path(), name))
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(artifact.digest[:]), nil
}

// LoadFrameResumeState reads state through root, returning an empty map when
// the file is missing. The path must stay inside the operator-selected root.
func LoadFrameResumeState(root rootfs.Root, name string) (FrameResumeState, error) {
	var state FrameResumeState
	if err := readResumeState(root, name, maxFrameResumeStateBytes, &state); err != nil {
		return FrameResumeState{}, err
	}
	if state.Files == nil {
		state.Files = map[string]FrameResumeEntry{}
	}
	return state, nil
}

// readResumeState decodes name into state, leaving state unchanged when the
// file is missing.
func readResumeState(root rootfs.Root, name string, limit int64, state any) error {
	data, err := root.ReadFileLimited(name, limit)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, state)
}

// SaveFrameResumeState writes state beneath root without following a symlink
// at the destination.
func SaveFrameResumeState(root rootfs.Root, name string, state FrameResumeState) error {
	if state.Files == nil {
		state.Files = map[string]FrameResumeEntry{}
	}
	return writeResumeState(root, name, maxFrameResumeStateBytes, state)
}

func writeResumeState(root rootfs.Root, name string, limit int64, state any) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if int64(len(data)) > limit {
		return fmt.Errorf("resume state exceeds the %d-byte size limit", limit)
	}
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return root.WriteFile(name, data, 0o644)
}

// FrameResumeFingerprint is the render-affecting resume key.
type FrameResumeFingerprint struct {
	Renderer      string
	SourceHash    string
	Device        string
	Title         string
	Subtitle      string
	TitleColor    string
	SubtitleColor string
	Background    string
	OverlayHash   string
	FrameColor    string
	Font          string
	TextPosition  string
	TextBox       string // TextBoxOptions settings; empty when no box is drawn
	FontFileHash  string // SHA-256 of a --font file; empty for a family name
}

// FingerprintFrameResume hashes every input that changes the framed image.
const (
	// frameResumeSchema changes when framed output generation changes without
	// a corresponding Koubou pin bump.
	frameResumeSchema = "4"
)

func FrameRendererVersion(ctx context.Context) string {
	if _, err := ensurePinnedKoubouVersion(ctx, compatibleKoubouVersion); err != nil {
		return "unavailable"
	}
	koubouVersionCacheMu.Lock()
	defer koubouVersionCacheMu.Unlock()
	return cachedKoubouVersion
}

func FingerprintFrameResume(fp FrameResumeFingerprint) string {
	if fp.Renderer == "" {
		fp.Renderer = pinnedKoubouVersion
	}
	fields := []string{
		frameResumeSchema,
		fp.Renderer,
		fp.SourceHash,
		fp.Device,
		fp.Title,
		fp.Subtitle,
		fp.TitleColor,
		fp.SubtitleColor,
		fp.Background,
		fp.OverlayHash,
		fp.FrameColor,
		fp.Font,
		fp.TextPosition,
	}
	// Append the text box and font file only when used, so existing resume
	// state for renders without them keeps matching.
	if fp.TextBox != "" || fp.FontFileHash != "" {
		fields = append(fields, "textBox="+fp.TextBox, "fontFile="+fp.FontFileHash)
	}
	sum := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return hex.EncodeToString(sum[:])
}

// WithFrameResumeLock serializes resume-state read-modify-write for one
// working tree.
func WithFrameResumeLock(ctx context.Context, root rootfs.Root, fn func() error) (returnErr error) {
	if ctx == nil {
		return errors.New("matrix lock context is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(frameResumeLockName), 0o755); err != nil {
		return err
	}
	release, err := acquireMatrixNamedLock(ctx, root, frameResumeLockName)
	if err != nil {
		return err
	}
	defer func() {
		returnErr = errors.Join(returnErr, release())
	}()
	return fn()
}

// ResumeEntry returns the stored frame result when the fingerprint still
// matches and the framed file still contains the completed render's bytes.
func ResumeEntry(ctx context.Context, state FrameResumeState, outputPath, fingerprint string) (FrameResult, bool) {
	if state.Files == nil || fingerprint == "" {
		return FrameResult{}, false
	}
	entry, ok := state.Files[outputPath]
	if !ok || entry.Fingerprint != fingerprint || entry.OutputHash == "" {
		return FrameResult{}, false
	}
	info, err := os.Lstat(outputPath)
	if err != nil || !info.Mode().IsRegular() {
		return FrameResult{}, false
	}
	outputHash, err := HashFile(ctx, outputPath)
	if err != nil || outputHash != entry.OutputHash {
		return FrameResult{}, false
	}
	result := entry.Result
	result.Path = outputPath
	result.Skipped = true
	return result, true
}
