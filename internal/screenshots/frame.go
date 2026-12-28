package screenshots

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"
)

const (
	pinnedKoubouVersion     = "0.21.0"
	compatibleKoubouVersion = "0.20.0"
)

const (
	canvasTitleFontSize    = 60
	canvasSubtitleFontSize = 28
	canvasWindowHeightFrac = 0.70 // max window height as fraction of canvas height when text overlays are present

	canvasTitleY        = "12%"
	canvasSubtitleY     = "16%"
	canvasSubtitleSoloY = "12%" // subtitle Y when no title is present
	canvasWindowCenterY = "50%"
	canvasWindowTextY   = "60%" // window pushed down to make room for text overlays

	canvasBGColorFrom = "#0d0c1e"
	canvasBGColorTo   = "#140f2d"
	canvasBGAngle     = 135.0

	canvasDefaultTitleColor    = "#ffffff"
	canvasDefaultSubtitleColor = "#aaaaaa"
)

var koubouVersionPattern = &lazyregexp.Regexp{Expr: `(?i)\bv?(\d+\.\d+\.\d+)\b`}

var (
	// koubouSetupMu serializes the uncached version check and frame setup, so
	// concurrent renders (screenshots frame --parallel-workers) run each once
	// instead of racing several `kou setup-frames` downloads.
	koubouSetupMu            sync.Mutex
	koubouVersionCacheMu     sync.Mutex
	cachedKoubouBinaryPath   string
	cachedKoubouResolvedPATH string
	cachedKoubouVersion      string
	cachedKoubouFramesReady  bool
)

// CanvasOptions controls title/subtitle/color overlays and backgrounds. They
// apply to every device: canvas devices (e.g. --device mac) and bezel frames.
// All fields are optional; zero values use defaults.
type CanvasOptions struct {
	Title         string
	Subtitle      string
	BGColor       string       // solid background hex color (e.g. "#ffffff"); text overlays default to a dark gradient
	TitleColor    string       // title text color; defaults to canvasDefaultTitleColor
	SubtitleColor string       // subtitle text color; defaults to canvasDefaultSubtitleColor
	Font          string       // font family for title and subtitle; empty uses Koubou's default (Arial)
	TextPosition  TextPosition // top (default) or bottom

	// TextBox draws a box behind each title and subtitle; nil draws none.
	TextBox *TextBoxOptions
	// FontFile, when set, replaces Font: the file is copied into the private
	// Koubou work root and referenced from the generated YAML.
	FontFile *FontFile
}

func (o CanvasOptions) hasText() bool { return o.Title != "" || o.Subtitle != "" }

// FrameRequest holds options for composing one screenshot.
type FrameRequest struct {
	InputPath  string         // required when ConfigPath is empty
	OutputPath string         // optional for custom config mode; required for input mode
	Device     string         // device slug; defaults to iphone-air when empty
	FrameColor string         // frame color variant; empty selects the device default
	ConfigPath string         // optional Koubou YAML config path
	Canvas     *CanvasOptions // optional text overlays and background
}

// matrixFrameRootBeforePublishForTest is a narrow test seam for replacing the
// destination pathname after rendering but before the rooted publication.
// Production always leaves it nil.
var matrixFrameRootBeforePublishForTest func(string)

// matrixFrameWorkRootBeforeReadForTest is a narrow test seam for replacing the
// Koubou work directory after generation but before rooted source validation.
// Production always leaves it nil.
var matrixFrameWorkRootBeforeReadForTest func(string)

// matrixFrameWorkRootBeforeAnchorForTest is a narrow test seam for replacing
// the Koubou work directory after creation but before it is anchored. A
// failed anchor must leave the uncertain pathname untouched.
var matrixFrameWorkRootBeforeAnchorForTest func(string)

// matrixFrameInputBeforeCopyForTest is a narrow test seam for replacing the
// selected input pathname immediately before the rooted input is opened.
// Production always leaves it nil.
var matrixFrameInputBeforeCopyForTest func(string)

// matrixFrameInputAfterFileLockForTest is a narrow test seam for replacing the
// pinned input between file protection and directory protection. Production
// always leaves it nil.
var matrixFrameInputAfterFileLockForTest func(string)

// matrixFrameInputBeforeGenerateForTest is a narrow test seam for replacing
// the pinned input after it has been copied but before Koubou receives the
// generated configuration. Production always leaves it nil.
var matrixFrameInputBeforeGenerateForTest func(string)

type matrixPreparedFrameInput struct {
	path     string
	root     rootfs.Root
	anchor   *os.Root
	identity os.FileInfo
	size     int64
	digest   [sha256.Size]byte
	fileDACL *matrixPrivateAttemptDACLHandle
	attempt  *matrixPrivateAttemptRoot
}

func (input *matrixPreparedFrameInput) close() error {
	if input == nil {
		return nil
	}
	var cleanupErr error
	if input.fileDACL != nil {
		// The input directory is read-only while Koubou runs so its pathname
		// cannot be replaced by a concurrent path-based writer. Restore the
		// private objects through the DACL-capable handles acquired before the
		// lock. Reopening a read-only pathname is not a reliable cleanup path
		// on Windows.
		cleanupErr = errors.Join(cleanupErr, finalizeMatrixPrivateAttemptFile(input.fileDACL))
	}
	if input.attempt != nil {
		cleanupErr = errors.Join(cleanupErr, cleanupMatrixPrivateAttemptForExecution(input.attempt))
		cleanupErr = errors.Join(cleanupErr, closeMatrixPrivateAttemptForExecution(input.attempt))
		return cleanupErr
	}
	cleanupErr = errors.Join(cleanupErr, cleanupMatrixProviderScratch(input.anchor, filepath.Dir(input.path)))
	if input.anchor != nil {
		cleanupErr = errors.Join(cleanupErr, input.anchor.Close())
	}
	cleanupErr = errors.Join(cleanupErr, input.root.Close())
	return cleanupErr
}

// FrameInputSnapshot is a bounded, regular-file copy of a frame input. The
// copy stays protected until Close, so hashing it and handing its path to an
// external renderer describe the same bytes.
type FrameInputSnapshot struct {
	input     *matrixPreparedFrameInput
	closeOnce sync.Once
	closeErr  error
}

// OpenFrameInputSnapshot validates and copies inputPath into a private,
// protected staging file.
func OpenFrameInputSnapshot(ctx context.Context, inputPath string) (*FrameInputSnapshot, error) {
	input, err := prepareMatrixFrameInput(ctx, inputPath)
	if err != nil {
		return nil, err
	}
	return &FrameInputSnapshot{input: input}, nil
}

// OpenFrameInputSnapshotInRoot validates and copies the regular file name,
// opened beneath the caller-owned root without following symlinks, into a
// private, protected staging file. The caller keeps ownership of root.
func OpenFrameInputSnapshotInRoot(ctx context.Context, root rootfs.Root, name string) (*FrameInputSnapshot, error) {
	input, err := prepareMatrixFrameInputInRoot(ctx, root, name)
	if err != nil {
		return nil, err
	}
	return &FrameInputSnapshot{input: input}, nil
}

// Path returns the protected path suitable for a renderer invocation.
func (snapshot *FrameInputSnapshot) Path() string {
	if snapshot == nil || snapshot.input == nil {
		return ""
	}
	return snapshot.input.path
}

// SourceHash returns the SHA-256 digest of the exact bytes in Path.
func (snapshot *FrameInputSnapshot) SourceHash() string {
	if snapshot == nil || snapshot.input == nil {
		return ""
	}
	return hex.EncodeToString(snapshot.input.digest[:])
}

// Close releases the protected staging file and its private directory.
func (snapshot *FrameInputSnapshot) Close() error {
	if snapshot == nil || snapshot.input == nil {
		return nil
	}
	snapshot.closeOnce.Do(func() { snapshot.closeErr = snapshot.input.close() })
	return snapshot.closeErr
}

func (input *matrixPreparedFrameInput) verify(ctx context.Context) error {
	if input == nil {
		return errors.New("prepared frame input is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	opened, err := input.root.OpenRoot()
	if err != nil {
		return fmt.Errorf("frame input root changed: %w", err)
	}
	openErr := opened.Close()
	if openErr != nil {
		return fmt.Errorf("close frame input root verification: %w", openErr)
	}
	currentFile, err := input.root.OpenFile(filepath.Base(input.path))
	if err != nil {
		return fmt.Errorf("open frame input identity: %w", err)
	}
	currentIdentity, statErr := currentFile.Stat()
	closeErr := currentFile.Close()
	if statErr != nil || closeErr != nil {
		return errors.Join(statErr, closeErr)
	}
	if input.identity == nil || !os.SameFile(input.identity, currentIdentity) {
		return errors.New("frame input identity changed during framing")
	}
	current, err := inspectMatrixArtifactWithContext(ctx, input.root, input.root.Path(), input.path)
	if err != nil {
		return fmt.Errorf("verify frame input: %w", err)
	}
	if current.size != input.size || current.digest != input.digest {
		return errors.New("frame input changed during framing")
	}
	return nil
}

func prepareMatrixFrameInput(ctx context.Context, inputPath string) (*matrixPreparedFrameInput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absInputPath, err := filepath.Abs(inputPath)
	if err != nil {
		return nil, fmt.Errorf("resolve input path: %w", err)
	}
	sourceRoot, err := rootfs.New(filepath.Dir(absInputPath))
	if err != nil {
		return nil, fmt.Errorf("open frame input directory: %w", err)
	}
	prepared, err := prepareMatrixFrameInputInRoot(ctx, sourceRoot, filepath.Base(absInputPath))
	if closeErr := sourceRoot.Close(); closeErr != nil {
		if err != nil {
			return nil, errors.Join(err, fmt.Errorf("close frame input directory: %w", closeErr))
		}
		return nil, errors.Join(fmt.Errorf("close frame input directory: %w", closeErr), prepared.close())
	}
	return prepared, err
}

// prepareMatrixFrameInputInRoot copies the regular file name, opened beneath
// the caller-owned sourceRoot without following symlinks, into a protected
// staging file. The caller keeps ownership of sourceRoot.
func prepareMatrixFrameInputInRoot(ctx context.Context, sourceRoot rootfs.Root, name string) (*matrixPreparedFrameInput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absInputPath := filepath.Join(sourceRoot.Path(), name)
	sourceFile, err := func() (*os.File, error) {
		if matrixFrameInputBeforeCopyForTest != nil {
			matrixFrameInputBeforeCopyForTest(absInputPath)
		}
		return sourceRoot.OpenFile(name)
	}()
	if err != nil {
		return nil, newFrameInputError(FrameInputScreenshot, fmt.Errorf("open frame input: %w", err))
	}
	if _, err := sourceFile.Stat(); err != nil {
		_ = sourceFile.Close()
		return nil, fmt.Errorf("stat frame input: %w", err)
	}
	if _, err := readMatrixImageDimensions(sourceFile, absInputPath); err != nil {
		_ = sourceFile.Close()
		return nil, newFrameInputError(FrameInputScreenshot, fmt.Errorf("read input screenshot: %w", err))
	}
	if _, err := sourceFile.Seek(0, io.SeekStart); err != nil {
		_ = sourceFile.Close()
		return nil, fmt.Errorf("rewind frame input: %w", err)
	}
	hasher := sha256.New()
	size, err := io.Copy(hasher, io.LimitReader(&matrixContextReader{ctx: ctx, reader: sourceFile}, maxMatrixArtifactBytes+1))
	if err != nil {
		_ = sourceFile.Close()
		if contextErr := ctx.Err(); contextErr != nil {
			return nil, contextErr
		}
		return nil, fmt.Errorf("hash frame input: %w", err)
	}
	if size > maxMatrixArtifactBytes {
		_ = sourceFile.Close()
		return nil, errors.New("frame input exceeds the size limit")
	}
	var digest [sha256.Size]byte
	copy(digest[:], hasher.Sum(nil))
	if _, err := sourceFile.Seek(0, io.SeekStart); err != nil {
		_ = sourceFile.Close()
		return nil, fmt.Errorf("rewind frame input: %w", err)
	}

	scratchAttempt, err := createMatrixPrivateAttemptRoot()
	if err != nil {
		_ = sourceFile.Close()
		return nil, fmt.Errorf("create frame input scratch: %w", err)
	}
	prepared := &matrixPreparedFrameInput{
		path:    filepath.Join(scratchAttempt.path, "input.png"),
		root:    scratchAttempt.root,
		anchor:  scratchAttempt.pinned,
		size:    size,
		digest:  digest,
		attempt: &scratchAttempt,
	}
	fail := func(primary error) (*matrixPreparedFrameInput, error) {
		_ = sourceFile.Close()
		return nil, errors.Join(primary, prepared.close())
	}
	protectedFile, err := createMatrixPrivateAttemptFileInRoot(scratchAttempt.pinned, "input.png", prepared.path)
	if err != nil {
		return fail(fmt.Errorf("create protected frame input: %w", err))
	}
	written, err := io.Copy(protectedFile, &matrixContextReader{ctx: ctx, reader: io.LimitReader(sourceFile, maxMatrixArtifactBytes+1)})
	if err != nil {
		return fail(errors.Join(fmt.Errorf("copy frame input: %w", err), protectedFile.Close()))
	}
	if written != size {
		return fail(errors.Join(fmt.Errorf("copy frame input: wrote %d bytes, expected %d", written, size), protectedFile.Close()))
	}
	if err := protectedFile.Sync(); err != nil {
		return fail(errors.Join(fmt.Errorf("sync protected frame input: %w", err), protectedFile.Close()))
	}
	protectedIdentity, err := protectedFile.Stat()
	if err != nil {
		return fail(errors.Join(fmt.Errorf("stat protected frame input: %w", err), protectedFile.Close()))
	}
	prepared.identity = protectedIdentity
	if err := sourceFile.Close(); err != nil {
		return nil, errors.Join(fmt.Errorf("close frame input: %w", err), protectedFile.Close(), prepared.close())
	}
	if err := prepared.verify(ctx); err != nil {
		return nil, errors.Join(err, protectedFile.Close(), prepared.close())
	}
	fileDACL, err := lockMatrixPrivateAttemptFileRetained(protectedFile)
	if err != nil {
		return fail(fmt.Errorf("protect frame input file: %w", err))
	}
	prepared.fileDACL = fileDACL
	if matrixFrameInputAfterFileLockForTest != nil {
		matrixFrameInputAfterFileLockForTest(prepared.path)
	}
	if err := lockMatrixPrivateAttemptChild(&scratchAttempt); err != nil {
		return fail(fmt.Errorf("protect frame input scratch: %w", err))
	}
	prepared.attempt = &scratchAttempt
	// Revalidate only after both protection handles are in place. A pathname
	// replacement between the file and directory DACL operations must fail
	// closed before the snapshot path is handed to the renderer.
	if err := prepared.verify(ctx); err != nil {
		return fail(err)
	}
	return prepared, nil
}

func finalizeMatrixPrivateAttemptFile(handle *matrixPrivateAttemptDACLHandle) error {
	firstErr := unlockMatrixPrivateAttemptFileRetained(handle)
	if firstErr == nil {
		return finalizeMatrixPrivateAttemptDACLHandle(handle)
	}
	retryErr := unlockMatrixPrivateAttemptFileRetained(handle)
	if retryErr == nil {
		return finalizeMatrixPrivateAttemptDACLHandle(handle)
	}
	return errors.Join(firstErr, retryErr, finalizeMatrixPrivateAttemptDACLHandle(handle))
}

// FrameResult is the structured output for one composed frame image.
type FrameResult struct {
	OutputHash   string `json:"-"` // Digest of bytes published by this render.
	Path         string `json:"path"`
	FramePath    string `json:"frame_path"`
	Device       string `json:"device"`
	DisplayType  string `json:"display_type,omitempty"`
	UploadWidth  int    `json:"upload_width,omitempty"`
	UploadHeight int    `json:"upload_height,omitempty"`
	Normalized   bool   `json:"normalized"`
	Skipped      bool   `json:"skipped,omitempty"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
}

type koubouGenerateResult struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Success bool   `json:"success"`
	Error   string `json:"error"`
}

type frameExecutionMetadata struct {
	FrameRef             string
	DisplayType          string
	UploadWidth          int
	UploadHeight         int
	MinimumKoubouVersion string
}

type koubouDefaultConfig struct {
	Project     koubouProjectConfig                    `yaml:"project"`
	Screenshots map[string]koubouDefaultScreenshotSpec `yaml:"screenshots"`
}

// koubouOutputSize is either a named size string (e.g. "iPhone6_9") or an explicit
// [width, height] pixel list (used for canvas devices like Mac). It implements
// yaml.Marshaler so the correct YAML type is always emitted — no any needed.
type koubouOutputSize struct {
	named string // non-empty for named sizes (iOS)
	w, h  int    // non-zero for explicit pixel dimensions (Mac canvas)
}

func namedOutputSize(name string) koubouOutputSize { return koubouOutputSize{named: name} }
func dimsOutputSize(w, h int) koubouOutputSize     { return koubouOutputSize{w: w, h: h} }

func (s koubouOutputSize) MarshalYAML() (interface{}, error) {
	if s.named != "" {
		return s.named, nil
	}
	return []int{s.w, s.h}, nil
}

type koubouProjectConfig struct {
	Name       string           `yaml:"name"`
	OutputDir  string           `yaml:"output_dir"`
	Device     string           `yaml:"device"`
	OutputSize koubouOutputSize `yaml:"output_size"`
}

type koubouGradientConfig struct {
	Type      string   `yaml:"type"`
	Colors    []string `yaml:"colors"`
	Direction float64  `yaml:"direction,omitempty"`
}

type koubouDefaultScreenshotSpec struct {
	Background *koubouGradientConfig      `yaml:"background,omitempty"`
	Content    []koubouDefaultContentItem `yaml:"content"`
}

type koubouDefaultContentItem struct {
	Type       string         `yaml:"type"`
	Asset      string         `yaml:"asset,omitempty"`
	Content    string         `yaml:"content,omitempty"`
	Position   [2]string      `yaml:"position"`
	Scale      float64        `yaml:"scale,omitempty"`
	Frame      *bool          `yaml:"frame,omitempty"`
	Color      string         `yaml:"color,omitempty"`
	Size       int            `yaml:"size,omitempty"`
	Weight     string         `yaml:"weight,omitempty"`
	FontFamily string         `yaml:"font_family,omitempty"`
	Alignment  string         `yaml:"alignment,omitempty"`
	MaxWidth   int            `yaml:"max_width,omitempty"`
	Box        *koubouTextBox `yaml:"box,omitempty"`
}

// Frame composes screenshots through Koubou's YAML pipeline. The directory of
// req.OutputPath is anchored before Koubou runs, so replacing it or a parent
// with a symlink during the render cannot redirect the published image.
func Frame(ctx context.Context, req FrameRequest) (result *FrameResult, returnErr error) {
	if strings.TrimSpace(req.OutputPath) == "" {
		return frame(ctx, req, nil, false)
	}
	absOutputPath, err := filepath.Abs(req.OutputPath)
	if err != nil {
		return nil, fmt.Errorf("resolve output path: %w", err)
	}
	outputRoot, err := rootfs.New(filepath.Dir(absOutputPath))
	if err != nil {
		return nil, fmt.Errorf("open output directory: %w", err)
	}
	defer func() {
		if closeErr := outputRoot.Close(); closeErr != nil {
			result = nil
			returnErr = errors.Join(returnErr, fmt.Errorf("close output directory: %w", closeErr))
		}
	}()
	return frame(ctx, req, &outputRoot, false)
}

// FrameIntoOutputRoot is Frame for callers that anchor the operator-selected
// output directory once and publish several images into it. req.OutputPath
// must lie beneath outputRoot; the caller keeps ownership of outputRoot.
func FrameIntoOutputRoot(ctx context.Context, req FrameRequest, outputRoot rootfs.Root) (*FrameResult, error) {
	return frame(ctx, req, &outputRoot, false)
}

// frameIntoRoot is the matrix-only framing path. Koubou still renders into a
// process-private scratch directory, and the input is additionally pinned into
// a protected staging copy before the final image is published through the
// retained rooted destination.
func frameIntoRoot(ctx context.Context, req FrameRequest, destination rootfs.Root) (*FrameResult, error) {
	return frame(ctx, req, &destination, true)
}

// frame renders req and publishes the image through rootedOutput, which may be
// nil only when req.OutputPath is empty. pinInput stages the input into a
// protected copy first, for matrix inputs that were not already snapshotted.
func frame(ctx context.Context, req FrameRequest, rootedOutput *rootfs.Root, pinInput bool) (result *FrameResult, returnErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	device, err := ParseFrameDevice(req.Device)
	if err != nil {
		return nil, err
	}

	// Validate path emptiness without changing a caller-supplied path. A
	// trailing space can be a legitimate filename component on supported
	// filesystems.
	outputPath := req.OutputPath
	configPath := req.ConfigPath
	resultDevice := string(device)
	metadata := frameExecutionMetadata{
		FrameRef: string(device),
	}
	var generatedWorkRoot *rootfs.Root
	var generatedWorkAttempt matrixPrivateAttemptRoot
	var preparedInput *matrixPreparedFrameInput

	if strings.TrimSpace(configPath) == "" {
		inputPath := req.InputPath
		if strings.TrimSpace(inputPath) == "" {
			return nil, fmt.Errorf("input path is required")
		}
		if strings.TrimSpace(outputPath) == "" {
			return nil, fmt.Errorf("output path is required")
		}

		spec, _, err := resolveFrameSpec(device, req.FrameColor)
		if err != nil {
			return nil, err
		}
		if req.Canvas != nil {
			if _, err := ParseTextPosition(string(req.Canvas.TextPosition)); err != nil {
				return nil, err
			}
			if err := req.Canvas.TextBox.validate(); err != nil {
				return nil, err
			}
		}

		absInputPath, err := filepath.Abs(inputPath)
		if err != nil {
			return nil, fmt.Errorf("resolve input path: %w", err)
		}
		if !pinInput {
			if err := asc.ValidateImageFile(absInputPath); err != nil {
				return nil, newFrameInputError(FrameInputScreenshot, fmt.Errorf("read input screenshot: %w", err))
			}
		} else {
			preparedInput, err = prepareMatrixFrameInput(ctx, absInputPath)
			if err != nil {
				return nil, err
			}
			defer func() {
				if cleanupErr := preparedInput.close(); cleanupErr != nil {
					result = nil
					returnErr = errors.Join(returnErr, cleanupErr)
				}
			}()
			absInputPath = preparedInput.path
			if matrixFrameInputBeforeGenerateForTest != nil {
				matrixFrameInputBeforeGenerateForTest(absInputPath)
			}
			if err := preparedInput.verify(ctx); err != nil {
				return nil, err
			}
		}

		var generatedConfigPath string
		var generatedMetadata frameExecutionMetadata
		generatedWorkAttempt, err = createMatrixPrivateAttemptRoot()
		if err != nil {
			if !pinInput {
				return nil, fmt.Errorf("create temp config directory: %w", err)
			}
			return nil, fmt.Errorf("create Koubou work directory: %w", err)
		}
		generatedConfigPath, generatedMetadata, err = createDefaultKoubouConfigAtRoot(absInputPath, spec, req.Canvas, generatedWorkAttempt.path, &generatedWorkAttempt)
		if err != nil {
			cleanupErr := cleanupMatrixPrivateAttemptForExecution(&generatedWorkAttempt)
			closeErr := closeMatrixPrivateAttemptForExecution(&generatedWorkAttempt)
			return nil, errors.Join(err, cleanupErr, closeErr)
		}
		generatedWorkRoot = &generatedWorkAttempt.root
		if err := lockMatrixPrivateAttemptChild(&generatedWorkAttempt); err != nil {
			cleanupErr := cleanupMatrixPrivateAttemptForExecution(&generatedWorkAttempt)
			closeErr := closeMatrixPrivateAttemptForExecution(&generatedWorkAttempt)
			return nil, errors.Join(fmt.Errorf("lock Koubou work directory: %w", err), cleanupErr, closeErr)
		}
		defer func() {
			cleanupErr := cleanupMatrixPrivateAttemptForExecution(&generatedWorkAttempt)
			closeErr := closeMatrixPrivateAttemptForExecution(&generatedWorkAttempt)
			if resourceErr := errors.Join(cleanupErr, closeErr); resourceErr != nil {
				result = nil
				returnErr = errors.Join(returnErr, resourceErr)
			}
		}()
		configPath = generatedConfigPath
		metadata = generatedMetadata
	} else {
		absConfigPath, err := filepath.Abs(configPath)
		if err != nil {
			return nil, fmt.Errorf("resolve config path: %w", err)
		}
		configPath = absConfigPath
		if _, err := os.Stat(configPath); err != nil {
			return nil, newFrameInputError(FrameInputConfig, fmt.Errorf("read config file: %w", err))
		}
		if parsed := parseKoubouConfigMetadata(configPath); parsed != nil {
			metadata = *parsed
			resultDevice = resolveFrameDeviceForConfig(metadata.FrameRef, resultDevice)
		}
	}

	generatedResults, err := runKoubouGenerate(ctx, configPath)
	if err != nil {
		return nil, err
	}
	if preparedInput != nil {
		if err := preparedInput.verify(ctx); err != nil {
			return nil, err
		}
	}
	generatedPath, err := selectGeneratedScreenshot(configPath, generatedResults)
	if err != nil {
		return nil, err
	}
	var generatedRelativePath string
	if generatedWorkRoot != nil {
		if matrixFrameWorkRootBeforeReadForTest != nil {
			matrixFrameWorkRootBeforeReadForTest(generatedWorkRoot.Path())
		}
		// Publish only an image Koubou wrote inside the private work root.
		verifiedWorkRoot, verifyErr := generatedWorkRoot.OpenRoot()
		if verifyErr != nil {
			return nil, fmt.Errorf("koubou work directory changed during generation: %w", verifyErr)
		}
		if closeErr := verifiedWorkRoot.Close(); closeErr != nil {
			return nil, fmt.Errorf("verify Koubou work directory: %w", closeErr)
		}
		generatedRelativePath, err = relativeMatrixOutputPath(generatedWorkRoot.Path(), generatedPath)
		if err != nil {
			return nil, fmt.Errorf("koubou output escapes rooted work directory: %w", err)
		}
	}

	finalPath := generatedPath
	var outputHash string
	var rootedOutputPath string
	if outputPath != "" {
		absOutputPath, err := filepath.Abs(outputPath)
		if err != nil {
			return nil, fmt.Errorf("resolve output path: %w", err)
		}
		if rootedOutput == nil {
			return nil, errors.New("output root is required to publish the framed screenshot")
		}
		rootedOutputPath, err = relativeMatrixOutputPath(rootedOutput.Path(), absOutputPath)
		if err != nil {
			return nil, fmt.Errorf("frame output escapes rooted destination: %w", err)
		}
		if matrixFrameRootBeforePublishForTest != nil {
			matrixFrameRootBeforePublishForTest(absOutputPath)
		}
		var sourceFile *os.File
		var openErr error
		if generatedWorkRoot != nil {
			sourceFile, openErr = generatedWorkRoot.OpenFile(generatedRelativePath)
		} else {
			sourceFile, openErr = os.Open(generatedPath)
		}
		if openErr != nil {
			return nil, fmt.Errorf("open generated screenshot: %w", openErr)
		}
		if _, err := readMatrixImageDimensions(sourceFile, generatedPath); err != nil {
			return nil, errors.Join(fmt.Errorf("read output image dimensions: %w", err), sourceFile.Close())
		}
		if _, err := sourceFile.Seek(0, io.SeekStart); err != nil {
			return nil, errors.Join(err, sourceFile.Close())
		}
		outputHash, err = publishGeneratedScreenshot(ctx, sourceFile, *rootedOutput, rootedOutputPath, maxMatrixArtifactBytes)
		closeErr := sourceFile.Close()
		if err != nil {
			return nil, errors.Join(err, closeErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close generated screenshot: %w", closeErr)
		}
		absOutputPath = filepath.Join(rootedOutput.Path(), rootedOutputPath)
		finalPath = absOutputPath
	}

	var dimensions asc.ImageDimensions
	if rootedOutput == nil || rootedOutputPath == "" {
		if err := asc.ValidateImageFile(finalPath); err != nil {
			return nil, fmt.Errorf("koubou output invalid: %w", err)
		}
		dimensions, err = asc.ReadImageDimensions(finalPath)
	} else {
		outputFile, openErr := rootedOutput.OpenFile(rootedOutputPath)
		if openErr != nil {
			return nil, fmt.Errorf("open framed screenshot: %w", openErr)
		}
		dimensions, err = readMatrixImageDimensions(outputFile, finalPath)
		closeErr := outputFile.Close()
		if err == nil {
			err = closeErr
		}
	}
	if err != nil {
		return nil, fmt.Errorf("read output image dimensions: %w", err)
	}
	if metadata.UploadWidth == 0 || metadata.UploadHeight == 0 {
		metadata.UploadWidth = dimensions.Width
		metadata.UploadHeight = dimensions.Height
	}

	normalized := dimensions.Width == metadata.UploadWidth && dimensions.Height == metadata.UploadHeight
	absFinalPath, _ := filepath.Abs(finalPath)
	return &FrameResult{
		OutputHash:   outputHash,
		Path:         absFinalPath,
		FramePath:    metadata.FrameRef,
		Device:       resultDevice,
		DisplayType:  metadata.DisplayType,
		UploadWidth:  metadata.UploadWidth,
		UploadHeight: metadata.UploadHeight,
		Normalized:   normalized,
		Width:        dimensions.Width,
		Height:       dimensions.Height,
	}, nil
}

// boolPtr returns a pointer to b. Used for YAML fields that require *bool for omitempty.
func boolPtr(b bool) *bool { return &b }

// createDefaultKoubouConfigAtRoot creates generated directories and files
// relative to the already-pinned attempt root. The path arguments remain only
// for the external Koubou contract and diagnostics; they are not used to
// resolve the generated objects.
func createDefaultKoubouConfigAtRoot(
	absInputPath string,
	spec frameDeviceKoubouSpec,
	canvas *CanvasOptions,
	workDir string,
	workAttempt *matrixPrivateAttemptRoot,
) (string, frameExecutionMetadata, error) {
	if strings.TrimSpace(workDir) == "" {
		return "", frameExecutionMetadata{}, errors.New("koubou work directory is required")
	}

	kouOutputDir := filepath.Join(workDir, "output")
	var outputErr error
	var workRoot *os.Root
	if workAttempt != nil {
		workRoot = workAttempt.pinned
		workAttempt.outputCreator, outputErr = createMatrixPrivateAttemptOutputDirInRootRetained(workRoot)
	} else {
		outputErr = createMatrixPrivateAttemptOutputDir(workDir)
	}
	if outputErr != nil {
		return "", frameExecutionMetadata{}, fmt.Errorf("create temp output directory: %w", outputErr)
	}

	scale := 1.0
	kouOutputSize := spec.koubouOutputSize()
	opts := canvas
	if opts == nil {
		opts = &CanvasOptions{}
	}

	if spec.Canvas {
		if cw, ch, ok := spec.outputDimensions(); ok {
			kouOutputSize = dimsOutputSize(cw, ch)
			if dims, err := asc.ReadImageDimensions(absInputPath); err == nil && dims.Width > 0 && dims.Height > 0 {
				maxH := float64(ch)
				if opts.hasText() {
					maxH = float64(ch) * canvasWindowHeightFrac
				}
				scaleByW := float64(cw) / float64(dims.Width)
				scaleByH := maxH / float64(dims.Height)
				if scaleByW < scaleByH {
					scale = scaleByW
				} else {
					scale = scaleByH
				}
			}
		}
	}

	var background *koubouGradientConfig
	var contentItems []koubouDefaultContentItem
	windowY := canvasWindowCenterY

	switch {
	case opts.BGColor != "":
		background = &koubouGradientConfig{
			Type:   "linear",
			Colors: []string{opts.BGColor, opts.BGColor},
		}
	case spec.Canvas || opts.hasText():
		// White default text needs a dark backdrop. Bezel frames without text
		// keep Koubou's transparent canvas.
		background = &koubouGradientConfig{
			Type:      "linear",
			Colors:    []string{canvasBGColorFrom, canvasBGColorTo},
			Direction: canvasBGAngle,
		}
	}

	if spec.Canvas {
		if opts.hasText() {
			windowY = canvasWindowTextY
			if opts.TextPosition == TextPositionBottom {
				windowY = canvasWindowBottomTextY
			}
		}
		contentItems = append(contentItems, textContentItems(opts, canvasTextLayout(opts.TextPosition))...)
		contentItems = append(contentItems, koubouDefaultContentItem{
			Type:      "image",
			Asset:     absInputPath,
			Position:  [2]string{"50%", windowY},
			Scale:     scale,
			Frame:     boolPtr(false),
			Alignment: koubouCenterAlignment,
		})
	} else {
		contentItems = bezelContentItems(absInputPath, spec, opts)
	}

	if opts.FontFile != nil {
		if err := writeKoubouWorkFile(workRoot, workAttempt, workDir, opts.FontFile.workName(), opts.FontFile.Data); err != nil {
			return "", frameExecutionMetadata{}, fmt.Errorf("copy font file: %w", err)
		}
	}

	configPath := filepath.Join(workDir, "frame.yaml")
	config := koubouDefaultConfig{
		Project: koubouProjectConfig{
			Name:       "ASC Shots Frame",
			OutputDir:  kouOutputDir,
			Device:     spec.FrameName,
			OutputSize: kouOutputSize,
		},
		Screenshots: map[string]koubouDefaultScreenshotSpec{
			"framed": {
				Background: background,
				Content:    contentItems,
			},
		},
	}

	data, err := yaml.Marshal(config)
	if err != nil {
		return "", frameExecutionMetadata{}, fmt.Errorf("marshal default Koubou YAML: %w", err)
	}
	if err := writeKoubouWorkFile(workRoot, workAttempt, workDir, "frame.yaml", data); err != nil {
		return "", frameExecutionMetadata{}, fmt.Errorf("default Koubou YAML: %w", err)
	}

	metadata := frameExecutionMetadata{
		FrameRef:    spec.FrameName,
		DisplayType: spec.DisplayType,
	}
	if width, height, ok := spec.outputDimensions(); ok {
		metadata.UploadWidth = width
		metadata.UploadHeight = height
	}
	return configPath, metadata, nil
}

// writeKoubouWorkFile creates name beneath the Koubou work directory, writes
// data, and protects the file for the rest of the render. With a pinned
// attempt root the file is created relative to that root and its protection
// handle is retained until the attempt is cleaned up.
func writeKoubouWorkFile(workRoot *os.Root, workAttempt *matrixPrivateAttemptRoot, workDir, name string, data []byte) error {
	path := filepath.Join(workDir, name)
	var file *os.File
	var err error
	if workRoot != nil {
		file, err = createMatrixPrivateAttemptFileInRoot(workRoot, name, path)
	} else {
		file, err = createMatrixPrivateAttemptFile(path)
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if workAttempt != nil {
		handle, err := lockMatrixPrivateAttemptFileRetained(file)
		if err != nil {
			return fmt.Errorf("protect %s: %w", name, err)
		}
		workAttempt.fileDACLs = append(workAttempt.fileDACLs, handle)
		return nil
	}
	if err := lockMatrixPrivateAttemptFileHandle(file); err != nil {
		_ = file.Close()
		return fmt.Errorf("protect %s: %w", name, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	return nil
}

// ResolveFrameDeviceFromConfig resolves the config device to a supported CLI slug.
func ResolveFrameDeviceFromConfig(configPath, fallback string) string {
	parsed := parseKoubouConfigMetadata(configPath)
	if parsed == nil {
		return fallback
	}
	resolved := resolveFrameDeviceForConfig(parsed.FrameRef, fallback)
	device, err := ParseFrameDevice(resolved)
	if err != nil {
		return fallback
	}
	return string(device)
}

func parseKoubouConfigMetadata(configPath string) *frameExecutionMetadata {
	type project struct {
		Device     string `yaml:"device"`
		OutputSize any    `yaml:"output_size"`
	}
	type parsedConfig struct {
		Project project `yaml:"project"`
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil
	}
	var parsed parsedConfig
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return nil
	}

	metadata := &frameExecutionMetadata{
		FrameRef: strings.TrimSpace(parsed.Project.Device),
	}
	if strings.HasPrefix(metadata.FrameRef, "iPhone Duo - ") {
		metadata.MinimumKoubouVersion = pinnedKoubouVersion
	}
	if width, height, ok := resolveKoubouOutputSize(parsed.Project.OutputSize); ok {
		metadata.UploadWidth = width
		metadata.UploadHeight = height
	}
	if outputSizeName, ok := parsed.Project.OutputSize.(string); ok {
		if displayType, mapped := koubouDisplayTypeForSizeName(outputSizeName); mapped {
			metadata.DisplayType = displayType
			if displayType == "APP_IPHONE_DUO" {
				metadata.MinimumKoubouVersion = pinnedKoubouVersion
			}
		}
	}
	if metadata.DisplayType == "" {
		if displayType, ok := displayTypeForDimensions(metadata.UploadWidth, metadata.UploadHeight); ok {
			metadata.DisplayType = displayType
		}
	}
	return metadata
}

func koubouDisplayTypeForSizeName(sizeName string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(sizeName)) {
	case "iphone6_9", "iphone6_9_alt":
		return "APP_IPHONE_69", true
	case "iphone6_7":
		return "APP_IPHONE_67", true
	case "iphone6_3":
		return "APP_IPHONE_61", true
	case "iphone6_1":
		return "APP_IPHONE_61", true
	case "iphone5_8":
		return "APP_IPHONE_58", true
	case "iphone5_5":
		return "APP_IPHONE_55", true
	case "iphoneduo_outer", "iphoneduo_outer_landscape", "iphoneduo_inner", "iphoneduo_inner_landscape":
		return "APP_IPHONE_DUO", true
	case "ipadpro13", "ipadpro12_9":
		return "APP_IPAD_PRO_3GEN_129", true
	case "ipadpro11":
		return "APP_IPAD_PRO_3GEN_11", true
	default:
		return "", false
	}
}

func resolveKoubouOutputSize(value any) (int, int, bool) {
	namedSizes := map[string]struct {
		Width  int
		Height int
	}{
		"iphone6_9":     {Width: 1320, Height: 2868},
		"iphone6_9_alt": {Width: 1260, Height: 2736},
		"iphone6_3":     {Width: 1206, Height: 2622},
		"iphone6_7":     {Width: 1290, Height: 2796},
		"iphone6_1":     {Width: 1179, Height: 2556},
		"iphone5_8":     {Width: 1170, Height: 2532},
		"iphone5_5":     {Width: 1242, Height: 2208},
		"ipadpro13":     {Width: 2064, Height: 2752},
		"ipadpro12_9":   {Width: 2048, Height: 2732},
		"ipadpro11":     {Width: 1668, Height: 2388},

		"iphoneduo_outer":           {Width: 1398, Height: 2034},
		"iphoneduo_outer_landscape": {Width: 2034, Height: 1398},
		"iphoneduo_inner":           {Width: 2007, Height: 2853},
		"iphoneduo_inner_landscape": {Width: 2853, Height: 2007},

		// Mac App Store desktop (16:10)
		"appdesktop_1280": {Width: 1280, Height: 800},
		"appdesktop_1440": {Width: 1440, Height: 900},
		"appdesktop_2560": {Width: 2560, Height: 1600},
		"appdesktop_2880": {Width: 2880, Height: 1800},
	}

	switch typed := value.(type) {
	case string:
		entry, ok := namedSizes[strings.ToLower(strings.TrimSpace(typed))]
		if !ok {
			return 0, 0, false
		}
		return entry.Width, entry.Height, true
	case []any:
		if len(typed) != 2 {
			return 0, 0, false
		}
		width, ok := toInt(typed[0])
		if !ok {
			return 0, 0, false
		}
		height, ok := toInt(typed[1])
		if !ok {
			return 0, 0, false
		}
		return width, height, true
	default:
		return 0, 0, false
	}
}

func displayTypeForDimensions(width, height int) (string, bool) {
	// Mac — Apple's four required 16:10 screenshot sizes
	macSizes := [][2]int{{1280, 800}, {1440, 900}, {2560, 1600}, {2880, 1800}}
	for _, sz := range macSizes {
		if width == sz[0] && height == sz[1] {
			return "APP_DESKTOP", true
		}
	}

	iphoneDisplayTypes := []string{
		"APP_IPHONE_DUO",
		"APP_IPHONE_69",
		"APP_IPHONE_67",
		"APP_IPHONE_61",
		"APP_IPHONE_58",
		"APP_IPHONE_55",
		"APP_IPHONE_47",
		"APP_IPHONE_40",
		"APP_IPHONE_35",
	}
	for _, displayType := range iphoneDisplayTypes {
		dimensions, ok := asc.ScreenshotDimensions(displayType)
		if !ok {
			continue
		}
		for _, dimension := range dimensions {
			if dimension.Width == width && dimension.Height == height {
				return displayType, true
			}
		}
	}
	return "", false
}

func toInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case float64:
		return int(typed), true
	case float32:
		return int(typed), true
	case string:
		number, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, false
		}
		return number, true
	default:
		return 0, false
	}
}

func runKoubouGenerate(ctx context.Context, configPath string) ([]koubouGenerateResult, error) {
	minimumVersion := compatibleKoubouVersion
	if metadata := parseKoubouConfigMetadata(configPath); metadata != nil && metadata.MinimumKoubouVersion != "" {
		minimumVersion = metadata.MinimumKoubouVersion
	}
	kouBinaryPath, err := ensurePinnedKoubouVersion(ctx, minimumVersion)
	if err != nil {
		return nil, err
	}
	if koubouConfigNeedsDeviceFrames(configPath) {
		if err := ensurePinnedKoubouFrames(ctx, kouBinaryPath); err != nil {
			return nil, err
		}
	}

	cmd := exec.CommandContext(ctx, kouBinaryPath, "generate", configPath, "--output", "json")
	cmd.Env = sanitizedScreenshotChildEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errKoubouNotFound()
		}
		errorOutput := strings.TrimSpace(stderr.String())
		if errorOutput == "" {
			errorOutput = strings.TrimSpace(string(output))
		}
		return nil, fmt.Errorf("kou: %w (output: %s)", err, errorOutput)
	}

	// Koubou may emit log lines to stdout before the JSON array.
	jsonBytes := extractJSONArray(output)
	if jsonBytes == nil {
		return nil, fmt.Errorf("kou: no JSON array found in output: %s", strings.TrimSpace(string(output)))
	}

	var results []koubouGenerateResult
	if err := json.Unmarshal(jsonBytes, &results); err != nil {
		return nil, fmt.Errorf("kou: parse JSON output: %w", err)
	}
	return results, nil
}

func ensurePinnedKoubouVersion(ctx context.Context, minimumVersion string) (string, error) {
	resolvedPATH := os.Getenv("PATH")
	kouBinaryPath, err := exec.LookPath("kou")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errKoubouNotFound()
		}
		return "", fmt.Errorf("kou lookup failed: %w", err)
	}

	versionCached := func() bool {
		koubouVersionCacheMu.Lock()
		defer koubouVersionCacheMu.Unlock()
		return cachedKoubouVersion != "" && semver.Compare("v"+cachedKoubouVersion, "v"+minimumVersion) >= 0 &&
			cachedKoubouResolvedPATH == resolvedPATH &&
			cachedKoubouBinaryPath == kouBinaryPath
	}
	if versionCached() {
		return kouBinaryPath, nil
	}
	koubouSetupMu.Lock()
	defer koubouSetupMu.Unlock()
	if versionCached() {
		return kouBinaryPath, nil
	}

	cmd := exec.CommandContext(ctx, kouBinaryPath, "--version")
	cmd.Env = sanitizedScreenshotChildEnv()
	output, err := cmd.CombinedOutput()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", errKoubouNotFound()
		}
		trimmedOutput := strings.TrimSpace(string(output))
		if trimmedOutput == "" {
			return "", fmt.Errorf("kou --version: %w", err)
		}
		return "", fmt.Errorf("kou --version: %w (output: %s)", err, trimmedOutput)
	}

	detectedVersion, ok := parseKoubouVersion(output)
	if !ok {
		return "", fmt.Errorf("kou --version output does not include a semantic version: %q", strings.TrimSpace(string(output)))
	}
	if (detectedVersion != pinnedKoubouVersion && detectedVersion != compatibleKoubouVersion) || semver.Compare("v"+detectedVersion, "v"+minimumVersion) < 0 {
		nextStep := fmt.Sprintf("Install the supported Koubou version with `%s`.", pinnedKoubouInstallCommand())
		if semver.Compare("v"+detectedVersion, "v"+pinnedKoubouVersion) < 0 {
			return "", &KoubouSetupError{NextStep: nextStep, Err: fmt.Errorf(
				"unsupported Koubou version %s; this ASC release is pinned to %s. Upgrade with: %s (Homebrew: %s)",
				detectedVersion,
				pinnedKoubouVersion,
				pinnedKoubouUpgradeCommand(),
				pinnedKoubouBrewUpgradeCommand,
			)}
		}
		return "", &KoubouSetupError{NextStep: nextStep, Err: fmt.Errorf(
			"unsupported Koubou version %s; this ASC release is pinned to %s. Install with: %s",
			detectedVersion,
			pinnedKoubouVersion,
			pinnedKoubouInstallCommand(),
		)}
	}

	koubouVersionCacheMu.Lock()
	cacheTargetChanged := cachedKoubouResolvedPATH != resolvedPATH || cachedKoubouBinaryPath != kouBinaryPath || cachedKoubouVersion != detectedVersion
	cachedKoubouBinaryPath = kouBinaryPath
	cachedKoubouResolvedPATH = resolvedPATH
	cachedKoubouVersion = detectedVersion
	if cacheTargetChanged {
		cachedKoubouFramesReady = false
	}
	koubouVersionCacheMu.Unlock()
	return kouBinaryPath, nil
}

func ensurePinnedKoubouFrames(ctx context.Context, kouBinaryPath string) error {
	resolvedPATH := os.Getenv("PATH")

	framesCached := func() bool {
		koubouVersionCacheMu.Lock()
		defer koubouVersionCacheMu.Unlock()
		return cachedKoubouFramesReady &&
			cachedKoubouResolvedPATH == resolvedPATH &&
			cachedKoubouBinaryPath == kouBinaryPath
	}
	if framesCached() {
		return nil
	}
	koubouSetupMu.Lock()
	defer koubouSetupMu.Unlock()
	if framesCached() {
		return nil
	}

	cmd := exec.CommandContext(ctx, kouBinaryPath, "setup-frames")
	cmd.Env = sanitizedScreenshotChildEnv()
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return fmt.Errorf("kou setup-frames: %w", ctx.Err())
	}
	if err != nil {
		trimmedOutput := strings.TrimSpace(string(output))
		setupHint := fmt.Sprintf(
			"Koubou requires downloaded device frames; run `%s` with network access once before framing",
			pinnedKoubouSetupFramesCommand(),
		)
		if trimmedOutput != "" {
			err = fmt.Errorf("%w (output: %s)", err, trimmedOutput)
		}
		return &KoubouSetupError{
			Err:      fmt.Errorf("kou setup-frames: %w. %s", err, setupHint),
			NextStep: fmt.Sprintf("Run `%s` with network access once before framing.", pinnedKoubouSetupFramesCommand()),
		}
	}

	koubouVersionCacheMu.Lock()
	cachedKoubouBinaryPath = kouBinaryPath
	cachedKoubouResolvedPATH = resolvedPATH
	cachedKoubouFramesReady = true
	koubouVersionCacheMu.Unlock()
	return nil
}

func parseKoubouVersion(output []byte) (string, bool) {
	matches := koubouVersionPattern.FindSubmatch(output)
	if len(matches) < 2 {
		return "", false
	}
	raw := strings.TrimSpace(string(matches[1]))
	normalized := "v" + strings.TrimPrefix(raw, "v")
	if !semver.IsValid(normalized) {
		return "", false
	}
	return strings.TrimPrefix(normalized, "v"), true
}

func pinnedKoubouInstallCommand() string {
	return fmt.Sprintf("pip install koubou==%s", pinnedKoubouVersion)
}

// pinnedKoubouBrewUpgradeCommand upgrades a Homebrew install from Koubou's tap.
const pinnedKoubouBrewUpgradeCommand = "brew upgrade bitomule/tap/koubou"

func pinnedKoubouUpgradeCommand() string {
	return fmt.Sprintf("pip install -U koubou==%s", pinnedKoubouVersion)
}

func pinnedKoubouSetupFramesCommand() string {
	return "kou setup-frames"
}

func koubouConfigNeedsDeviceFrames(configPath string) bool {
	type parsedContentItem struct {
		Type  string `yaml:"type"`
		Frame *bool  `yaml:"frame,omitempty"`
	}
	type parsedScreenshotSpec struct {
		Content []parsedContentItem `yaml:"content"`
	}
	type parsedConfig struct {
		Screenshots map[string]parsedScreenshotSpec `yaml:"screenshots"`
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		return true
	}
	var parsed parsedConfig
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return true
	}

	for _, screenshot := range parsed.Screenshots {
		for _, item := range screenshot.Content {
			if !strings.EqualFold(strings.TrimSpace(item.Type), "image") {
				continue
			}
			if item.Frame == nil || *item.Frame {
				return true
			}
		}
	}
	return false
}

func extractJSONArray(raw []byte) []byte {
	var empty []byte
	for len(raw) > 0 {
		start := bytes.IndexByte(raw, '[')
		if start < 0 {
			break
		}
		raw = raw[start:]
		body := bytes.TrimSpace(raw[1:])
		if len(body) > 0 && (body[0] == '{' || body[0] == ']') {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			var value json.RawMessage
			if decoder.Decode(&value) == nil {
				if body[0] == '{' {
					return value
				}
				empty = value
				raw = raw[decoder.InputOffset():]
				continue
			}
		}
		raw = raw[1:]
	}
	return empty
}

func selectGeneratedScreenshot(configPath string, results []koubouGenerateResult) (string, error) {
	failures := make([]string, 0)
	for _, result := range results {
		if result.Success && strings.TrimSpace(result.Path) != "" {
			path := strings.TrimSpace(result.Path)
			if !filepath.IsAbs(path) {
				cleanPath := filepath.Clean(path)
				parentPrefix := ".." + string(filepath.Separator)
				if cleanPath == ".." || strings.HasPrefix(cleanPath, parentPrefix) {
					return "", fmt.Errorf("koubou output path %q escapes config directory", path)
				}
				path = filepath.Join(filepath.Dir(configPath), cleanPath)
			}
			return path, nil
		}
		if !result.Success && strings.TrimSpace(result.Error) != "" {
			failures = append(failures, strings.TrimSpace(result.Error))
		}
	}

	if len(failures) > 0 {
		return "", fmt.Errorf("koubou generation failed: %s", strings.Join(failures, "; "))
	}
	return "", fmt.Errorf("koubou generation produced no successful output")
}

type matrixArtifactLimitReader struct {
	reader    io.Reader
	remaining int64
}

func (reader *matrixArtifactLimitReader) Read(buffer []byte) (int, error) {
	if reader.remaining == 0 {
		var probe [1]byte
		n, err := reader.reader.Read(probe[:])
		if n > 0 {
			return 0, errors.New("framed screenshot exceeds the artifact size limit")
		}
		return 0, err
	}
	if int64(len(buffer)) > reader.remaining {
		buffer = buffer[:reader.remaining]
	}
	n, err := reader.reader.Read(buffer)
	reader.remaining -= int64(n)
	return n, err
}

// publishGeneratedScreenshot atomically writes the Koubou output in source to
// name beneath the retained output root and returns its SHA-256. A source that
// is not a regular file or exceeds limit is rejected before any byte is
// published. The caller keeps ownership of source.
func publishGeneratedScreenshot(ctx context.Context, source *os.File, outputRoot rootfs.Root, name string, limit int64) (string, error) {
	sourceInfo, err := source.Stat()
	if err != nil {
		return "", fmt.Errorf("inspect generated screenshot: %w", err)
	}
	if !sourceInfo.Mode().IsRegular() {
		return "", errors.New("generated screenshot is not a regular file")
	}
	if sourceInfo.Size() > limit {
		return "", errors.New("framed screenshot exceeds the artifact size limit")
	}
	limited := &matrixArtifactLimitReader{
		reader:    &matrixContextReader{ctx: ctx, reader: source},
		remaining: limit,
	}
	hasher := sha256.New()
	written, err := outputRoot.WriteFromPreservingMode(name, io.TeeReader(limited, hasher), 0o644)
	if err != nil {
		return "", fmt.Errorf("publish framed screenshot: %w", err)
	}
	if written > limit {
		return "", errors.New("framed screenshot exceeds the artifact size limit")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func resetKoubouVersionCacheForTest() {
	koubouVersionCacheMu.Lock()
	defer koubouVersionCacheMu.Unlock()

	cachedKoubouBinaryPath = ""
	cachedKoubouResolvedPATH = ""
	cachedKoubouVersion = ""
	cachedKoubouFramesReady = false
}
