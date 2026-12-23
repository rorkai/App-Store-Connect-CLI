package screenshots

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	// matrixResumeStateName sits in the review directory, whose lock is held for
	// the whole run.
	matrixResumeStateName = ".asc-matrix-resume.json"
	// matrixResumeSchema changes when captured or framed output changes without a
	// change to any fingerprinted value.
	matrixResumeSchema = "1"
	// maxMatrixResumeStateBytes leaves the review as the first limit a run can
	// reach: both list every image path twice, and the state adds two hashes.
	maxMatrixResumeStateBytes = 2 * maxMatrixReviewBytes
)

type matrixResumeEntry struct {
	Fingerprint string                   `json:"fingerprint"`
	OutputHash  map[string]string        `json:"outputHash"`
	Screenshots []MatrixScreenshotResult `json:"screenshots"`
}

// matrixResume records completed cells and restores the unchanged ones.
type matrixResume struct {
	mu           sync.Mutex
	root         rootfs.Root
	Cells        map[string]matrixResumeEntry `json:"cells"`
	fingerprints map[string]string
	err          error
}

// loadMatrixResume reads the state in reviewRoot, forgets cells that are not in
// planned, the IDs of the whole plan, and fingerprints the selected cells.
func loadMatrixResume(ctx context.Context, reviewRoot rootfs.Root, base *Plan, plan *MatrixPlan, cells []MatrixCell, planned map[string]bool, inputs []string, models map[string]string) (*matrixResume, error) {
	resume := &matrixResume{root: reviewRoot, Cells: map[string]matrixResumeEntry{}, fingerprints: make(map[string]string, len(cells))}
	if err := readResumeState(reviewRoot, matrixResumeStateName, maxMatrixResumeStateBytes, resume); err != nil {
		return nil, fmt.Errorf("read resume state %q: %w; delete the file to capture every cell again", filepath.Join(reviewRoot.Path(), matrixResumeStateName), err)
	}
	if resume.Cells == nil {
		resume.Cells = map[string]matrixResumeEntry{}
	}
	saved := len(resume.Cells)
	maps.DeleteFunc(resume.Cells, func(id string, _ matrixResumeEntry) bool { return !planned[id] })
	if len(resume.Cells) != saved {
		// A run that skips every cell saves nothing later.
		resume.save()
	}
	capture := *base
	capture.App.UDID, capture.App.OutputDir = "", ""
	var renderer string
	if plan.Output.Frame.Enabled {
		renderer = frameResumeSchema + "/" + FrameRendererVersion(ctx)
	}
	for _, cell := range cells {
		capture.Steps = planWithSteps(base, cell.Steps).Steps
		var frame string
		if plan.Output.Frame.Enabled {
			frame, _ = matrixFrameMappingForDevice(plan.Output.Frame.DeviceByMatrixDevice, cell.Device)
		}
		data, err := json.Marshal(struct {
			Schema, Model, Appearance, Frame, Renderer string
			Plan                                       Plan
			LaunchArguments, Inputs                    []string
		}{matrixResumeSchema, models[cell.Device], cell.Appearance, frame, renderer, capture, cell.LaunchArguments, inputs})
		if err != nil {
			return nil, fmt.Errorf("fingerprint matrix cell: %w", err)
		}
		sum := sha256.Sum256(data)
		resume.fingerprints[cell.ID] = hex.EncodeToString(sum[:])
	}
	return resume, nil
}

// restore returns the skipped result of a cell whose fingerprint still matches
// and whose images still contain the completed capture's bytes.
func (r *matrixResume) restore(ctx context.Context, cell MatrixCell, roots matrixOutputRoots) (MatrixCellResult, bool) {
	entry, ok := r.Cells[cell.ID]
	if !ok || entry.Fingerprint != r.fingerprints[cell.ID] {
		return MatrixCellResult{}, false
	}
	verify := func(root rootfs.Root, rootPath string, paths []string) (map[string]matrixArtifactInfo, bool) {
		artifacts := make(map[string]matrixArtifactInfo, len(paths))
		for _, path := range paths {
			artifact, err := inspectMatrixArtifactWithContext(ctx, root, rootPath, path)
			if err != nil || hex.EncodeToString(artifact.digest[:]) != entry.OutputHash[path] {
				return nil, false
			}
			artifacts[path] = artifact
		}
		return artifacts, true
	}
	result := newMatrixCellResult(cell)
	if result.rawArtifacts, ok = verify(roots.raw, roots.rawPath, cell.RawPaths); !ok {
		return MatrixCellResult{}, false
	}
	result.RawPaths = cell.RawPaths
	if roots.hasFramed {
		if result.framedArtifacts, ok = verify(roots.framed, roots.framedPath, cell.FramedPaths); !ok {
			return MatrixCellResult{}, false
		}
		result.FramedPaths = cell.FramedPaths
	}
	result.Status = MatrixCellSuccess
	result.Skipped = true
	for i := range result.Screenshots {
		screenshot := &result.Screenshots[i]
		screenshot.Status, screenshot.RawPath = MatrixCellSuccess, cell.RawPaths[i]
		if roots.hasFramed {
			screenshot.FramedPath = cell.FramedPaths[i]
		}
		if i < len(entry.Screenshots) {
			screenshot.Width, screenshot.Height = entry.Screenshots[i].Width, entry.Screenshots[i].Height
		}
	}
	return result, true
}

// record saves a completed cell at once, so an interrupted run keeps it.
func (r *matrixResume) record(cell MatrixCellResult) {
	if r == nil || cell.Status != MatrixCellSuccess {
		return
	}
	entry := matrixResumeEntry{Fingerprint: r.fingerprints[cell.ID], OutputHash: map[string]string{}, Screenshots: cell.Screenshots}
	for _, artifacts := range []map[string]matrixArtifactInfo{cell.rawArtifacts, cell.framedArtifacts} {
		for path, artifact := range artifacts {
			entry.OutputHash[path] = hex.EncodeToString(artifact.digest[:])
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Cells[cell.ID] = entry
	r.save()
}

// save writes every cell, so a later success makes up for an earlier failure.
func (r *matrixResume) save() {
	r.err = writeResumeState(r.root, matrixResumeStateName, maxMatrixResumeStateBytes, r)
}

// hashMatrixInputs returns one digest per plan input, resolved from baseDir.
func hashMatrixInputs(ctx context.Context, baseDir string, inputs []string) ([]string, error) {
	digests := make([]string, len(inputs))
	for i, input := range inputs {
		digest, err := hashMatrixInput(ctx, resolveMatrixArtifactPath(baseDir, input))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("inputs[%d] %q: %w", i, input, err)
		}
		digests[i] = digest
	}
	return digests, nil
}

// hashMatrixInput hashes a file, or every name, type, and content in a
// directory. Symlinks are hashed by target and never followed.
func hashMatrixInput(ctx context.Context, path string) (digest string, returnErr error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return HashFile(ctx, path)
	}
	root, err := rootfs.New(path)
	if err != nil {
		return "", err
	}
	defer func() { returnErr = errors.Join(returnErr, root.Close()) }()
	opened, err := root.OpenRoot()
	if err != nil {
		return "", err
	}
	defer func() { returnErr = errors.Join(returnErr, opened.Close()) }()
	hasher := sha256.New()
	err = fs.WalkDir(opened.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var content string
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			content, err = opened.Readlink(filepath.FromSlash(name))
		case !entry.IsDir():
			content, err = HashFrameInput(ctx, root, filepath.FromSlash(name))
		}
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(hasher, "%q %v %q\n", name, entry.Type(), content)
		return err
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// selectMatrixCells narrows an expanded plan to the devices, locales, and
// content variants named in options.
func selectMatrixCells(plan *MatrixPlan, cells []MatrixCell, options MatrixOptions) (*MatrixPlan, []MatrixCell, error) {
	selected := *plan
	var err error
	selected.Devices, err = selectMatrixAxis("--device", options.Devices, plan.Devices, func(device MatrixDevice) string { return device.ID })
	if err != nil {
		return nil, nil, err
	}
	locales := slices.Clone(options.Locales)
	for i, locale := range locales {
		if normalized, err := normalizeMatrixLocale(locale); err == nil {
			locales[i] = normalized
		}
	}
	selected.Locales, err = selectMatrixAxis("--locale", locales, plan.Locales, func(locale string) string { return locale })
	if err != nil {
		return nil, nil, err
	}
	selected.ContentVariants, err = selectMatrixAxis("--content-variant", options.ContentVariants, plan.ContentVariants, func(variant MatrixContentVariant) string { return variant.ID })
	if err != nil {
		return nil, nil, err
	}
	cells = slices.DeleteFunc(cells, func(cell MatrixCell) bool {
		return !slices.ContainsFunc(selected.Devices, func(device MatrixDevice) bool { return device.ID == cell.Device }) ||
			!slices.Contains(selected.Locales, cell.Locale) ||
			!slices.ContainsFunc(selected.ContentVariants, func(variant MatrixContentVariant) bool { return variant.ID == cell.Content })
	})
	return &selected, cells, nil
}

func selectMatrixAxis[T any](flag string, wanted []string, values []T, id func(T) string) ([]T, error) {
	if len(wanted) == 0 {
		return values, nil
	}
	for _, name := range wanted {
		if !slices.ContainsFunc(values, func(value T) bool { return strings.EqualFold(id(value), name) }) {
			return nil, &MatrixValidationError{Flag: flag, Err: fmt.Errorf("%s %q is not in the matrix plan", flag, name)}
		}
	}
	return slices.DeleteFunc(slices.Clone(values), func(value T) bool {
		return !slices.ContainsFunc(wanted, func(name string) bool { return strings.EqualFold(id(value), name) })
	}), nil
}
