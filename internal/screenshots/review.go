package screenshots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/screenshotcatalog"
)

const (
	defaultReviewOutputDir        = "./screenshots/review"
	defaultReviewManifestName     = "manifest.json"
	defaultReviewHTMLName         = "index.html"
	defaultReviewApprovalsName    = "approved.json"
	reviewStatusReady             = "ready"
	reviewStatusMissingRaw        = "missing_raw"
	reviewStatusInvalidSize       = "invalid_size"
	reviewStatusMissingAndInvalid = "missing_raw_invalid_size"
)

// ReviewRequest configures generation of screenshot review artifacts.
type ReviewRequest struct {
	RawDir       string // optional; missing raw files are reported
	FramedDir    string // required
	OutputDir    string // optional, defaults to ./screenshots/review
	ApprovalPath string // optional, defaults to <output-dir>/approved.json
}

// ReviewSummary aggregates status/approval totals across all entries.
type ReviewSummary struct {
	Total           int `json:"total"`
	Ready           int `json:"ready"`
	MissingRaw      int `json:"missing_raw"`
	InvalidSize     int `json:"invalid_size"`
	Approved        int `json:"approved"`
	PendingApproval int `json:"pending_approval"`
}

// ReviewEntry represents one framed screenshot row in review artifacts.
type ReviewEntry struct {
	Key               string   `json:"key"`
	ScreenshotID      string   `json:"screenshot_id"`
	Locale            string   `json:"locale,omitempty"`
	Device            string   `json:"device,omitempty"`
	FramedPath        string   `json:"framed_path"`
	FramedHash        string   `json:"framed_sha256,omitempty"`
	FramedRelative    string   `json:"framed_relative_path"`
	RawPath           string   `json:"raw_path,omitempty"`
	RawRelative       string   `json:"raw_relative_path,omitempty"`
	Width             int      `json:"width"`
	Height            int      `json:"height"`
	DisplayTypes      []string `json:"display_types,omitempty"`
	ValidAppStoreSize bool     `json:"valid_app_store_size"`
	Status            string   `json:"status"`
	Approved          bool     `json:"approved"`
	ApprovalState     string   `json:"approval_state"`
}

// ReviewManifest is the JSON artifact for agent/human checks.
type ReviewManifest struct {
	GeneratedAt  string        `json:"generated_at"`
	RawDir       string        `json:"raw_dir,omitempty"`
	FramedDir    string        `json:"framed_dir"`
	OutputDir    string        `json:"output_dir"`
	ApprovalPath string        `json:"approval_path"`
	Summary      ReviewSummary `json:"summary"`
	Entries      []ReviewEntry `json:"entries"`
}

// ReviewResult is printed by CLI after artifacts are written.
type ReviewResult struct {
	ManifestPath string `json:"manifest_path"`
	HTMLPath     string `json:"html_path"`
	ApprovalPath string `json:"approval_path"`
	FramedDir    string `json:"framed_dir"`
	Total        int    `json:"total"`
	Ready        int    `json:"ready"`
	MissingRaw   int    `json:"missing_raw"`
	InvalidSize  int    `json:"invalid_size"`
	Approved     int    `json:"approved"`
	Pending      int    `json:"pending"`
}

// GenerateReview creates manifest and HTML side-by-side report artifacts.
func GenerateReview(ctx context.Context, req ReviewRequest) (*ReviewResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	framedDir := req.FramedDir
	if strings.TrimSpace(framedDir) == "" {
		return nil, fmt.Errorf("framed directory is required")
	}
	absFramedDir, err := reviewSourceDir(framedDir)
	if err != nil {
		return nil, fmt.Errorf("resolve framed directory: %w", err)
	}
	framedInfo, err := os.Stat(absFramedDir)
	if err != nil {
		return nil, &FramedDirectoryError{Err: err}
	}
	if !framedInfo.IsDir() {
		return nil, fmt.Errorf("framed directory must be a directory")
	}

	outputDir := req.OutputDir
	if strings.TrimSpace(outputDir) == "" {
		outputDir = defaultReviewOutputDir
	}
	absOutputDir, err := filepath.Abs(outputDir)
	if err != nil {
		return nil, fmt.Errorf("resolve output directory: %w", err)
	}
	outputRoot, err := rootfs.New(absOutputDir)
	if err != nil {
		return nil, fmt.Errorf("open output directory: %w", err)
	}
	defer outputRoot.Close()
	if err := outputRoot.MkdirAll(".", 0o755); err != nil {
		return nil, fmt.Errorf("create output directory: %w", err)
	}

	// Validate path emptiness without changing a caller-supplied path. A
	// trailing space can be a legitimate filename component on supported
	// filesystems.
	approvalPath := req.ApprovalPath
	if strings.TrimSpace(approvalPath) == "" {
		approvalPath = filepath.Join(absOutputDir, defaultReviewApprovalsName)
	}
	if !filepath.IsAbs(approvalPath) {
		approvalPath = filepath.Join(absOutputDir, approvalPath)
	}
	if sameMatrixPath(approvalPath, filepath.Join(absOutputDir, defaultReviewManifestName)) || sameMatrixPath(approvalPath, filepath.Join(absOutputDir, defaultReviewHTMLName)) {
		return nil, fmt.Errorf("approval path conflicts with a review artifact")
	}
	hashes := make(map[string]string)
	approvals, err := readReviewApprovals(approvalPath, hashes)
	if err != nil {
		return nil, err
	}

	rawAvailable := false
	absRawDir := ""
	rawDir := req.RawDir
	if strings.TrimSpace(rawDir) != "" {
		absRawDir, err = reviewSourceDir(rawDir)
		if err != nil {
			return nil, fmt.Errorf("resolve raw directory: %w", err)
		}
		rawInfo, statErr := os.Stat(absRawDir)
		if statErr == nil && rawInfo.IsDir() {
			rawAvailable = true
		}
	}

	rawIndex, err := buildRawIndex(absRawDir, rawAvailable)
	if err != nil {
		return nil, err
	}
	entries, err := buildReviewEntries(ctx, absFramedDir, absRawDir, rawAvailable, rawIndex, approvals, hashes)
	if err != nil {
		return nil, err
	}

	manifest := ReviewManifest{
		GeneratedAt:  time.Now().UTC().Format(time.RFC3339),
		RawDir:       absRawDir,
		FramedDir:    absFramedDir,
		OutputDir:    absOutputDir,
		ApprovalPath: approvalPath,
		Summary:      summarizeReviewEntries(entries),
		Entries:      entries,
	}
	if !rawAvailable {
		manifest.RawDir = ""
	}

	manifestPath := filepath.Join(absOutputDir, defaultReviewManifestName)
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal manifest JSON: %w", err)
	}
	if err := outputRoot.WriteFile(defaultReviewManifestName, append(manifestData, '\n'), 0o644); err != nil {
		return nil, fmt.Errorf("write manifest JSON: %w", err)
	}

	htmlPath := filepath.Join(absOutputDir, defaultReviewHTMLName)
	htmlContent := renderReviewHTML(manifest)
	if err := outputRoot.WriteFile(defaultReviewHTMLName, []byte(htmlContent), 0o644); err != nil {
		return nil, fmt.Errorf("write review HTML: %w", err)
	}

	return &ReviewResult{
		ManifestPath: manifestPath,
		HTMLPath:     htmlPath,
		ApprovalPath: approvalPath,
		FramedDir:    absFramedDir,
		Total:        manifest.Summary.Total,
		Ready:        manifest.Summary.Ready,
		MissingRaw:   manifest.Summary.MissingRaw,
		InvalidSize:  manifest.Summary.InvalidSize,
		Approved:     manifest.Summary.Approved,
		Pending:      manifest.Summary.PendingApproval,
	}, nil
}

// reviewSourceDir follows a selected directory that is itself a symlink,
// because neither the directory scan nor the image reads go through one.
func reviewSourceDir(dir string) (string, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if info, err := os.Lstat(absDir); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return absDir, nil
	}
	if resolved, err := filepath.EvalSymlinks(absDir); err == nil {
		return resolved, nil
	}
	return absDir, nil
}

// ResolveReviewOutputDir resolves output dir with defaults and ensures absolute path.
func ResolveReviewOutputDir(outputDir string) (string, error) {
	dir := outputDir
	if strings.TrimSpace(dir) == "" {
		dir = defaultReviewOutputDir
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve output directory: %w", err)
	}
	return absDir, nil
}

// LoadReviewManifest parses a generated review manifest from disk.
func LoadReviewManifest(path string) (*ReviewManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read review manifest: %w", err)
	}
	var manifest ReviewManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("parse review manifest JSON: %w", err)
	}
	return &manifest, nil
}

// RelocateFramedPaths points the entries at the framed images beside outputDir,
// or beside the manifest when outputDir is empty, when the review was moved or
// copied together with them. Once that directory exists, an image missing from
// it is not taken from the original one. An entry without a hash cannot prove
// that both images are the same, so it keeps its original path.
func (manifest *ReviewManifest) RelocateFramedPaths(manifestPath, outputDir string) {
	manifestDir := filepath.Dir(manifestPath)
	if manifest.OutputDir == "" || manifest.FramedDir == "" || sameMatrixPath(manifestDir, manifest.OutputDir) {
		return
	}
	if outputDir == "" || sameMatrixPath(outputDir, manifest.OutputDir) {
		outputDir = manifestDir
	}
	framedFromOutput, ok := relativePhysicalPath(manifest.OutputDir, manifest.FramedDir)
	physicalOutput, resolved := resolveMatrixPhysicalPath(outputDir)
	if !ok || !resolved {
		return
	}
	framedDir := filepath.Join(physicalOutput, framedFromOutput)
	if _, err := os.Stat(framedDir); errors.Is(err, os.ErrNotExist) {
		return
	}
	if spelled := filepath.Join(outputDir, framedFromOutput); sameMatrixPath(spelled, framedDir) {
		framedDir = spelled
	}
	for i := range manifest.Entries {
		entry := &manifest.Entries[i]
		if entry.FramedRelative != "" && entry.FramedHash != "" {
			entry.FramedPath = filepath.Join(framedDir, filepath.FromSlash(entry.FramedRelative))
		}
	}
}

func relativePhysicalPath(base, target string) (string, bool) {
	physicalBase, baseOK := resolveMatrixPhysicalPath(base)
	physicalTarget, targetOK := resolveMatrixPhysicalPath(target)
	if !baseOK || !targetOK {
		return "", false
	}
	relative, err := filepath.Rel(physicalBase, physicalTarget)
	return relative, err == nil
}

// reviewImageURL links an image relative to the review, so a copied review
// shows its own images. It falls back to an absolute path when a relative link
// would not lead to the same file.
func reviewImageURL(outputDir, path string) string {
	if relative, ok := relativePhysicalPath(outputDir, path); ok && sameMatrixPath(filepath.Join(outputDir, relative), path) {
		link := filepath.ToSlash(relative)
		if !strings.HasPrefix(link, "../") {
			link = "./" + link
		}
		return (&url.URL{Path: link}).String()
	}
	return localFileURL(path)
}

func buildReviewEntries(
	ctx context.Context,
	framedDir string,
	rawDir string,
	rawAvailable bool,
	rawIndex map[string]string,
	approvals map[string]bool, hashes map[string]string,
) ([]ReviewEntry, error) {
	framedFiles, err := collectImageFiles(framedDir)
	if err != nil {
		return nil, err
	}

	entries := make([]ReviewEntry, 0, len(framedFiles))
	seen := make(map[string]bool)
	verifiedRaw := make(map[string]matrixArtifactInfo)
	for _, framedPath := range framedFiles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		relPath, err := filepath.Rel(framedDir, framedPath)
		if err != nil {
			return nil, fmt.Errorf("resolve framed relative path: %w", err)
		}
		screenshotID := strings.TrimSuffix(filepath.Base(framedPath), filepath.Ext(framedPath))
		locale, device := inferLocaleAndDevice(relPath)
		identity := reviewImageID(relPath)
		reviewKey := makeReviewKey(locale, device, identity)
		if seen[reviewKey] {
			return nil, fmt.Errorf("ambiguous framed screenshot key %q", reviewKey)
		}
		seen[reviewKey] = true

		dimensions, err := reviewImageDimensions(framedPath)
		if err != nil {
			return nil, fmt.Errorf("read screenshot dimensions for %q: %w", framedPath, err)
		}
		displayTypes := matchingAppDisplayTypes(dimensions.Width, dimensions.Height)
		hasValidSize := len(displayTypes) > 0

		rawPath := ""
		rawRelative := ""
		if rawAvailable {
			rawPath = rawIndex[rawIndexReviewKey(locale, device, identity)]
			if rawPath == "" && identity == screenshotID {
				candidate := rawIndex[rawIndexScreenshotKey(screenshotID)]
				if candidate != "" {
					if locale == "" && device == "" {
						rawPath = candidate
					} else {
						candidateRelative, relErr := filepath.Rel(rawDir, candidate)
						if relErr != nil {
							return nil, fmt.Errorf("resolve raw relative path: %w", relErr)
						}
						candidateLocale, candidateDevice := inferLocaleAndDevice(candidateRelative)
						candidateIsGeneric := candidateLocale == "" && candidateDevice == ""
						if candidateIsGeneric || ((locale == "" || locale == candidateLocale) && (device == "" || device == candidateDevice)) {
							rawPath = candidate
						}
					}
				}
			}
			if rawPath == "" {
				for _, frame := range FrameDeviceValues() {
					if source, ok := strings.CutSuffix(identity, "-"+frame); ok && source != "" && !strings.HasSuffix(source, "/") {
						rawPath = rawIndex[rawIndexReviewKey(locale, device, source)]
						if rawPath == "" && identity == screenshotID {
							rawPath = rawIndex[rawIndexReviewKey("", "", source)]
						}
						break
					}
				}
			}
			if rawPath != "" {
				if err := verifyReviewRaw(ctx, rawPath, verifiedRaw); err != nil {
					return nil, fmt.Errorf("read raw screenshot %q: %w", rawPath, err)
				}
				rawRelative, err = filepath.Rel(rawDir, rawPath)
				if err != nil {
					return nil, fmt.Errorf("resolve raw relative path: %w", err)
				}
			}
		}

		digest, err := HashFile(ctx, framedPath)
		if err != nil {
			return nil, fmt.Errorf("hash framed screenshot: %w", err)
		}
		approved := approvals[reviewKey] && (hashes[reviewKey] == "" || hashes[reviewKey] == digest)
		entry := ReviewEntry{
			Key:          reviewKey,
			ScreenshotID: screenshotID,
			Locale:       locale,
			Device:       device,
			FramedPath:   framedPath, FramedHash: digest,
			FramedRelative:    filepath.ToSlash(relPath),
			RawPath:           rawPath,
			RawRelative:       filepath.ToSlash(rawRelative),
			Width:             dimensions.Width,
			Height:            dimensions.Height,
			DisplayTypes:      displayTypes,
			ValidAppStoreSize: hasValidSize,
			Status:            deriveReviewStatus(rawPath != "", hasValidSize),
			Approved:          approved,
			ApprovalState:     approvalState(approved),
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func summarizeReviewEntries(entries []ReviewEntry) ReviewSummary {
	summary := ReviewSummary{Total: len(entries)}
	for _, entry := range entries {
		if entry.Status == reviewStatusReady {
			summary.Ready++
		}
		if strings.Contains(entry.Status, reviewStatusMissingRaw) {
			summary.MissingRaw++
		}
		if strings.Contains(entry.Status, reviewStatusInvalidSize) {
			summary.InvalidSize++
		}
		if entry.Approved {
			summary.Approved++
		} else {
			summary.PendingApproval++
		}
	}
	return summary
}

func collectImageFiles(root string) ([]string, error) {
	files := make([]string, 0)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if !isImageFile(path) {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan screenshot directory: %w", err)
	}
	sort.Strings(files)
	return files, nil
}

func buildRawIndex(rawDir string, rawAvailable bool) (map[string]string, error) {
	index := make(map[string]string)
	ambiguousScreenshotIDs := make(map[string]bool)
	if !rawAvailable {
		return index, nil
	}

	rawFiles, err := collectImageFiles(rawDir)
	if err != nil {
		return nil, fmt.Errorf("scan raw screenshot directory: %w", err)
	}
	for _, rawPath := range rawFiles {
		base := strings.TrimSuffix(filepath.Base(rawPath), filepath.Ext(rawPath))
		idKey := rawIndexScreenshotKey(base)
		if ambiguousScreenshotIDs[idKey] {
			delete(index, idKey)
		} else if existingPath, exists := index[idKey]; !exists {
			index[idKey] = rawPath
		} else if existingPath != rawPath {
			delete(index, idKey)
			ambiguousScreenshotIDs[idKey] = true
		}

		relPath, relErr := filepath.Rel(rawDir, rawPath)
		if relErr != nil {
			return nil, fmt.Errorf("resolve raw relative path: %w", relErr)
		}
		locale, device := inferLocaleAndDevice(relPath)
		reviewKey := rawIndexReviewKey(locale, device, reviewImageID(relPath))
		if _, exists := index[reviewKey]; exists {
			return nil, fmt.Errorf("ambiguous raw screenshot key %q", reviewKey)
		}
		index[reviewKey] = rawPath
	}
	return index, nil
}

func rawIndexReviewKey(locale, device, screenshotID string) string {
	return "review|" + makeReviewKey(locale, device, screenshotID)
}

func rawIndexScreenshotKey(screenshotID string) string {
	return "id|" + strings.TrimSpace(screenshotID)
}

func verifyReviewRaw(ctx context.Context, path string, verified map[string]matrixArtifactInfo) error {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return err
	}
	defer file.Close()
	current, err := inspectMatrixFile(ctx, file)
	if err != nil {
		return err
	}
	if previous, ok := verified[path]; ok && previous.digest == current.digest {
		return nil
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := readMatrixImageDimensions(file, path); err != nil {
		return err
	}
	after, err := file.Stat()
	if err != nil {
		return err
	}
	if current.size != after.Size() || !current.identity.ModTime().Equal(after.ModTime()) {
		return errors.New("raw image changed during review")
	}
	verified[path] = current
	return nil
}

func reviewImageDimensions(path string) (asc.ImageDimensions, error) {
	file, err := rootfs.OpenFile(path)
	if err != nil {
		return asc.ImageDimensions{}, err
	}
	defer file.Close()
	return readMatrixImageDimensions(file, path)
}

func matchingAppDisplayTypes(width, height int) []string {
	matches := make([]string, 0)
	seen := make(map[string]struct{})
	for _, displayType := range asc.ScreenshotDisplayTypes() {
		if !strings.HasPrefix(displayType, "APP_") {
			continue
		}
		dimensions, ok := asc.ScreenshotDimensions(displayType)
		if !ok {
			continue
		}
		for _, dimension := range dimensions {
			if dimension.Width == width && dimension.Height == height {
				canonical := asc.CanonicalScreenshotDisplayTypeForAPI(displayType)
				if _, exists := seen[canonical]; !exists {
					seen[canonical] = struct{}{}
					matches = append(matches, canonical)
				}
				break
			}
		}
	}
	return screenshotcatalog.PreferCurrentDisplayTypes(matches)
}

func makeReviewKey(locale, device, screenshotID string) string {
	return fmt.Sprintf("%s|%s|%s", strings.TrimSpace(locale), strings.TrimSpace(device), strings.TrimSpace(screenshotID))
}

func deriveReviewStatus(hasRaw bool, hasValidSize bool) string {
	switch {
	case hasRaw && hasValidSize:
		return reviewStatusReady
	case !hasRaw && hasValidSize:
		return reviewStatusMissingRaw
	case hasRaw && !hasValidSize:
		return reviewStatusInvalidSize
	default:
		return reviewStatusMissingAndInvalid
	}
}

func approvalState(approved bool) string {
	if approved {
		return "approved"
	}
	return "pending"
}

func reviewImageID(relative string) string {
	parts := strings.Split(filepath.ToSlash(strings.TrimSuffix(relative, filepath.Ext(relative))), "/")
	if len(parts) > 3 {
		return strings.Join(parts[2:], "/")
	}
	return parts[len(parts)-1]
}

func inferLocaleAndDevice(relPath string) (string, string) {
	parts := strings.Split(filepath.ToSlash(relPath), "/")
	if len(parts) >= 3 {
		return parts[0], parts[1]
	}
	if len(parts) == 2 {
		if looksLikeLocale(parts[0]) {
			return parts[0], ""
		}
		return "", parts[0]
	}
	return "", ""
}

func looksLikeLocale(token string) bool {
	clean := strings.TrimSpace(strings.ReplaceAll(token, "_", "-"))
	if clean == "" {
		return false
	}
	parts := strings.Split(clean, "-")
	if len(parts) > 3 {
		return false
	}
	for index, part := range parts {
		if part == "" {
			return false
		}
		minLen, maxLen := 2, 3
		if index > 0 {
			maxLen = 8
		}
		if len(part) < minLen || len(part) > maxLen {
			return false
		}
		for _, char := range part {
			if !unicode.IsLetter(char) {
				return false
			}
		}
	}
	return true
}

func isImageFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp":
		return true
	default:
		return false
	}
}

func loadApprovals(path string) (map[string]bool, error) {
	return readReviewApprovals(path, nil)
}

func readReviewApprovals(path string, hashes map[string]string) (map[string]bool, error) {
	approvals := make(map[string]bool)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return approvals, nil
		}
		return nil, fmt.Errorf("read approvals file: %w", err)
	}

	var mapFormat map[string]bool
	if err := json.Unmarshal(data, &mapFormat); err == nil && mapFormat != nil {
		for key, approved := range mapFormat {
			if approved {
				approvals[strings.TrimSpace(key)] = true
			}
		}
		return approvals, nil
	}

	var listFormat []string
	if err := json.Unmarshal(data, &listFormat); err == nil && listFormat != nil {
		for _, key := range listFormat {
			key = strings.TrimSpace(key)
			if key != "" {
				approvals[key] = true
			}
		}
		return approvals, nil
	}

	var wrapped struct {
		Hashes   map[string]string `json:"framed_sha256,omitempty"`
		Approved []string          `json:"approved"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wrapped); err == nil && wrapped.Approved != nil && json.Valid(data) {
		if hashes != nil {
			for key, hash := range wrapped.Hashes {
				hashes[key] = hash
			}
		}
		for _, key := range wrapped.Approved {
			key = strings.TrimSpace(key)
			if key != "" {
				approvals[key] = true
			}
		}
		return approvals, nil
	}

	return nil, fmt.Errorf("parse approvals file %q: expected map[string]bool, []string, or {\"approved\":[]}", path)
}

func (entry ReviewEntry) verifyImage(ctx context.Context, expected string) error {
	if expected == "" {
		if _, err := os.Lstat(entry.FramedPath); entry.FramedPath != "" && errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("screenshot %q has no image hash and its image %q no longer exists; generate the review again and approve it again", entry.Key, entry.FramedPath)
		}
		return nil
	}
	if entry.FramedHash == expected {
		digest, err := HashFile(ctx, entry.FramedPath)
		if err != nil {
			return err
		}
		if digest == expected {
			return nil
		}
	}
	return fmt.Errorf("screenshot %q changed, regenerate review and approve it again", entry.Key)
}

func VerifiedReviewApprovals(ctx context.Context, path string, manifest *ReviewManifest) (map[string]bool, error) {
	hashes := make(map[string]string)
	keys, err := readReviewApprovals(path, hashes)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, entry := range manifest.Entries {
		key := strings.TrimSpace(entry.Key)
		if !keys[key] {
			continue
		}
		if seen[key] {
			return nil, fmt.Errorf("duplicate approved key %q, regenerate review", key)
		}
		seen[key] = true
		expected := hashes[key]
		if expected == "" {
			expected = entry.FramedHash
		}
		if err := entry.verifyImage(ctx, expected); err != nil {
			return nil, err
		}
	}
	return keys, nil
}

// LoadApprovals reads approved review keys from disk.
func LoadApprovals(path string) (map[string]bool, error) {
	return loadApprovals(path)
}

// SaveApprovals writes approved keys to disk in a stable JSON format.
func SaveApprovals(path string, approvals map[string]bool) error {
	return saveReviewApprovals(path, approvals, nil)
}

func saveReviewApprovals(path string, approvals map[string]bool, hashes map[string]string) error {
	keys := make([]string, 0, len(approvals))
	for key, approved := range approvals {
		if !approved {
			continue
		}
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		keys = append(keys, trimmed)
	}
	sort.Strings(keys)

	payload := struct {
		Hashes   map[string]string `json:"framed_sha256,omitempty"`
		Approved []string          `json:"approved"`
	}{
		Approved: keys, Hashes: hashes,
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal approvals JSON: %w", err)
	}
	root, err := rootfs.New(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open approvals directory: %w", err)
	}
	defer root.Close()
	if err := root.MkdirAll(".", 0o755); err != nil {
		return fmt.Errorf("create approvals directory: %w", err)
	}
	if err := root.WriteFile(filepath.Base(path), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write approvals file: %w", err)
	}
	return nil
}

func renderReviewHTML(manifest ReviewManifest) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>ASC Shots Review</title>
  <style>
    body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; margin: 20px; color: #1f2937; }
    h1 { margin: 0 0 8px 0; }
    .meta { margin-bottom: 18px; color: #4b5563; font-size: 14px; }
    .summary { display: grid; grid-template-columns: repeat(6, minmax(120px, 1fr)); gap: 8px; margin-bottom: 18px; }
    .card { border: 1px solid #e5e7eb; border-radius: 8px; padding: 10px; background: #ffffff; }
    .label { font-size: 12px; color: #6b7280; text-transform: uppercase; letter-spacing: 0.04em; }
    .value { font-size: 22px; font-weight: 700; margin-top: 4px; }
    table { width: 100%%; border-collapse: collapse; }
    th, td { border: 1px solid #e5e7eb; padding: 8px; vertical-align: top; text-align: left; font-size: 13px; }
    th { background: #f9fafb; position: sticky; top: 0; z-index: 1; }
    .status-ready { color: #166534; font-weight: 600; }
    .status-missing { color: #92400e; font-weight: 600; }
    .status-invalid { color: #991b1b; font-weight: 600; }
    .approval-approved { color: #166534; font-weight: 600; }
    .approval-pending { color: #6b7280; font-weight: 600; }
    .shot { max-height: 340px; max-width: 220px; border: 1px solid #d1d5db; border-radius: 8px; background: #ffffff; }
    .missing { color: #9ca3af; font-style: italic; }
    code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; }
  </style>
</head>
<body>
  <h1>ASC Shots Review</h1>
  <div class="meta">
    Generated at %s<br />
    Framed: <code>%s</code><br />
    `, escapeReviewHTML(manifest.GeneratedAt), escapeReviewHTML(manifest.FramedDir))
	if manifest.RawDir != "" {
		fmt.Fprintf(&builder, `Raw: <code>%s</code><br />`, escapeReviewHTML(manifest.RawDir))
	}
	fmt.Fprintf(&builder, `
    Manifest: <code>%s/manifest.json</code>
  </div>

  <div class="summary">
    <div class="card"><div class="label">Total</div><div class="value">%d</div></div>
    <div class="card"><div class="label">Ready</div><div class="value">%d</div></div>
    <div class="card"><div class="label">Missing Raw</div><div class="value">%d</div></div>
    <div class="card"><div class="label">Invalid Size</div><div class="value">%d</div></div>
    <div class="card"><div class="label">Approved</div><div class="value">%d</div></div>
    <div class="card"><div class="label">Pending</div><div class="value">%d</div></div>
  </div>

  <table>
    <thead>
      <tr>
        <th>ID</th>
        <th>Locale</th>
        <th>Device</th>
        <th>Status</th>
        <th>Approval</th>
        <th>Dimensions</th>
        <th>Display Types</th>
        <th>Raw</th>
        <th>Framed</th>
      </tr>
    </thead>
    <tbody>
      `, escapeReviewHTML(manifest.OutputDir), manifest.Summary.Total, manifest.Summary.Ready, manifest.Summary.MissingRaw, manifest.Summary.InvalidSize, manifest.Summary.Approved, manifest.Summary.PendingApproval)
	for _, entry := range manifest.Entries {
		fmt.Fprintf(&builder, `
      <tr>
        <td><code>%s</code></td>
        <td>`, escapeReviewHTML(entry.ScreenshotID))
		if entry.Locale != "" {
			fmt.Fprintf(&builder, `<code>%s</code>`, escapeReviewHTML(entry.Locale))
		} else {
			builder.WriteString(`<span class="missing">-</span>`)
		}
		builder.WriteString(`</td>
        <td>`)
		if entry.Device != "" {
			fmt.Fprintf(&builder, `<code>%s</code>`, escapeReviewHTML(entry.Device))
		} else {
			builder.WriteString(`<span class="missing">-</span>`)
		}
		builder.WriteString(`</td>
        <td>
          `)
		if entry.Status == "ready" {
			fmt.Fprintf(&builder, `<span class="status-ready">%s</span>`, escapeReviewHTML(entry.Status))
		}
		builder.WriteString(`
          `)
		if entry.Status == "missing_raw" {
			fmt.Fprintf(&builder, `<span class="status-missing">%s</span>`, escapeReviewHTML(entry.Status))
		}
		builder.WriteString(`
          `)
		if entry.Status == "invalid_size" {
			fmt.Fprintf(&builder, `<span class="status-invalid">%s</span>`, escapeReviewHTML(entry.Status))
		}
		builder.WriteString(`
          `)
		if entry.Status == "missing_raw_invalid_size" {
			fmt.Fprintf(&builder, `<span class="status-invalid">%s</span>`, escapeReviewHTML(entry.Status))
		}
		builder.WriteString(`
        </td>
        <td>
          `)
		if entry.Approved {
			builder.WriteString(`<span class="approval-approved">approved</span>`)
		} else {
			builder.WriteString(`<span class="approval-pending">pending</span>`)
		}
		fmt.Fprintf(&builder, `
        </td>
        <td><code>%dx%d</code></td>
        <td>
          `, entry.Width, entry.Height)
		if len(entry.DisplayTypes) != 0 {
			builder.WriteString(`
            `)
			for _, displayType := range entry.DisplayTypes {
				fmt.Fprintf(&builder, `<code>%s</code><br />`, escapeReviewHTML(displayType))
			}
			builder.WriteString(`
          `)
		} else {
			builder.WriteString(`
            <span class="missing">none</span>
          `)
		}
		builder.WriteString(`
        </td>
        <td>
          `)
		if entry.RawPath != "" {
			rawURL := escapeReviewURLAttr(reviewImageURL(manifest.OutputDir, entry.RawPath))
			fmt.Fprintf(&builder, `
            <a href="%s" target="_blank" rel="noopener">
              <img class="shot" src="%s" alt="raw %s" />
            </a><br />
            <code>%s</code>
          `, rawURL, rawURL, escapeReviewHTML(entry.ScreenshotID), escapeReviewHTML(entry.RawRelative))
		} else {
			builder.WriteString(`
            <span class="missing">missing</span>
          `)
		}
		framedURL := escapeReviewURLAttr(reviewImageURL(manifest.OutputDir, entry.FramedPath))
		fmt.Fprintf(&builder, `
        </td>
        <td>
          <a href="%s" target="_blank" rel="noopener">
            <img class="shot" src="%s" alt="framed %s" />
          </a><br />
          <code>%s</code>
        </td>
      </tr>
      `, framedURL, framedURL, escapeReviewHTML(entry.ScreenshotID), escapeReviewHTML(entry.FramedRelative))
	}
	builder.WriteString(`
    </tbody>
  </table>
</body>
</html>
`)
	return builder.String()
}

var reviewHTMLEscaper = strings.NewReplacer("+", "&#43;", "\x00", "\uFFFD")

func escapeReviewHTML(s string) string {
	return reviewHTMLEscaper.Replace(html.EscapeString(s))
}

func escapeReviewURLAttr(s string) string {
	// Require a leading slash (including Windows UNC //server/share paths) or a
	// dot segment to rule out URL schemes while preserving local file links.
	local := strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../")
	if s != "" && (!local || strings.ContainsAny(s, "?#\\\t\r\n")) {
		return "#ZgotmplZ"
	}
	return escapeReviewHTML(s)
}

func localFileURL(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	absolutePath, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	// Use an absolute path-only URL for local image links.
	return (&url.URL{
		Path: pathOnlyURLPath(absolutePath),
	}).String()
}

func pathOnlyURLPath(absolutePath string) string {
	urlPath := filepath.ToSlash(absolutePath)
	if len(urlPath) >= 3 && urlPath[1] == ':' && urlPath[2] == '/' {
		first := urlPath[0]
		if (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z') {
			return "/" + urlPath
		}
	}
	return urlPath
}
