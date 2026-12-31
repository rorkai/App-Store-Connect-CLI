package xcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

type ArchiveOptions struct {
	WorkspacePath    string
	ProjectPath      string
	Scheme           string
	Configuration    string
	Destination      string
	DerivedDataPath  string
	ResultBundlePath string
	ArchivePath      string
	Clean            bool
	NoCodeSigning    bool
	SourceProvenance bool
	Overwrite        bool
	XcodebuildArgs   []string
	LogWriter        io.Writer
}

type ArchiveResult struct {
	ArchivePath     string                    `json:"archive_path"`
	BundleID        string                    `json:"bundle_id,omitempty"`
	Version         string                    `json:"version,omitempty"`
	BuildNumber     string                    `json:"build_number,omitempty"`
	Scheme          string                    `json:"scheme,omitempty"`
	Configuration   string                    `json:"configuration,omitempty"`
	DisplayName     string                    `json:"displayName,omitempty"`
	ProjectCheckout *asc.XcodeProjectCheckout `json:"projectCheckout,omitempty"`
}

func Archive(ctx context.Context, opts ArchiveOptions) (*ArchiveResult, error) {
	opts = normalizeArchiveOptions(opts)
	if err := validateArchiveOptions(opts); err != nil {
		return nil, err
	}
	resultBundlePath, err := resolveBuildResultBundlePath(opts.ResultBundlePath)
	if err != nil {
		return nil, err
	}
	opts.ResultBundlePath = resultBundlePath
	if err := validateBuildResultBundleDestination(resultBundlePath); err != nil {
		return nil, err
	}
	if err := ensureXcodeAvailable(ctx); err != nil {
		return nil, err
	}
	if err := validateArchiveInputPaths(opts); err != nil {
		return nil, err
	}
	var checkout *asc.XcodeProjectCheckout
	if opts.SourceProvenance {
		checkout, err = readArchiveProjectCheckout(ctx, opts.ProjectPath)
		if err != nil {
			return nil, inputErrorFrom("--source-provenance", err)
		}
	}
	destination := opts.ArchivePath
	replace, err := prepareArchiveDestination(destination, opts.Overwrite)
	if err != nil {
		return nil, err
	}
	var replacement *archiveReplacement
	if replace {
		if err := validateResultBundleOutsideArchive("--result-bundle-path", opts.ResultBundlePath, destination); err != nil {
			return nil, err
		}
		if err := validateResultBundleOutsideArchive("--xcodebuild-flag", passthroughResultBundlePath(opts.XcodebuildArgs), destination); err != nil {
			return nil, err
		}
		replacement, err = stageArchiveReplacement(destination)
		if err != nil {
			return nil, err
		}
		defer replacement.cleanup(opts.LogWriter)
		opts.ArchivePath = replacement.path
	}

	args := buildArchiveCommand(opts)
	if err := runXcodebuild(ctx, args, opts.LogWriter); err != nil {
		return nil, err
	}

	info, err := readArchiveBundleInfo(opts.ArchivePath)
	if err != nil {
		return nil, err
	}

	if replacement != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := replacement.publish(); err != nil {
			return nil, fmt.Errorf("replace existing archive: %w", err)
		}
	}

	return &ArchiveResult{
		ArchivePath:     destination,
		BundleID:        info.BundleID,
		Version:         info.Version,
		BuildNumber:     info.BuildNumber,
		Scheme:          strings.TrimSpace(opts.Scheme),
		Configuration:   strings.TrimSpace(opts.Configuration),
		DisplayName:     info.DisplayName,
		ProjectCheckout: checkout,
	}, nil
}

// InferArchivePlatform returns the App Store platform for the archived app by
// reading the embedded app Info.plist inside the .xcarchive.
func InferArchivePlatform(archivePath string) (string, error) {
	info, err := readArchiveBundleInfo(archivePath)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(info.Platform) == "" {
		return "", fmt.Errorf("could not infer App Store platform from archive")
	}
	return info.Platform, nil
}

func validateArchiveOptions(opts ArchiveOptions) error {
	if err := validateWorkspaceProjectPair(opts.WorkspacePath, opts.ProjectPath); err != nil {
		return err
	}
	if opts.SourceProvenance && opts.ProjectPath == "" {
		return fmt.Errorf("--source-provenance requires --project; a workspace does not identify the producing checkout")
	}
	if opts.Scheme == "" {
		return missingFlag("--scheme")
	}
	if opts.ArchivePath == "" {
		return missingFlag("--archive-path")
	}
	if !strings.EqualFold(filepath.Ext(opts.ArchivePath), ".xcarchive") {
		return fmt.Errorf("--archive-path must end with .xcarchive")
	}
	return nil
}

func validateArchiveInputPaths(opts ArchiveOptions) error {
	if opts.WorkspacePath != "" {
		if err := validateExistingPath(opts.WorkspacePath, ".xcworkspace", "--workspace"); err != nil {
			return err
		}
	}
	if opts.ProjectPath != "" {
		if err := validateExistingPath(opts.ProjectPath, ".xcodeproj", "--project"); err != nil {
			return err
		}
	}
	return nil
}

// ValidateArchiveXcodebuildArgs rejects a passthrough argument that names the
// same xcodebuild argument as a typed archive flag that is also set.
func ValidateArchiveXcodebuildArgs(opts ArchiveOptions) error {
	opts = normalizeArchiveOptions(opts)
	for _, typed := range []struct {
		set      bool
		flag     string
		flags    []string
		settings []string
	}{
		{set: opts.Destination != "", flag: "--destination", flags: []string{"-destination"}},
		{set: opts.DerivedDataPath != "", flag: "--derived-data-path", flags: []string{"-deriveddatapath"}},
		{set: opts.ResultBundlePath != "", flag: "--result-bundle-path", flags: []string{"-resultbundlepath"}},
		{set: opts.NoCodeSigning, flag: "--no-code-signing", settings: []string{"code_signing_allowed"}},
	} {
		if !typed.set {
			continue
		}
		if raw := firstReservedPassthroughArgument(opts.XcodebuildArgs, typed.flags, nil, typed.settings); raw != "" {
			return fmt.Errorf("%s conflicts with --xcodebuild-flag %q; use one", typed.flag, raw)
		}
	}
	return nil
}

func normalizeArchiveOptions(opts ArchiveOptions) ArchiveOptions {
	opts.WorkspacePath = normalizeDirectoryPath(opts.WorkspacePath)
	opts.ProjectPath = normalizeDirectoryPath(opts.ProjectPath)
	opts.Scheme = strings.TrimSpace(opts.Scheme)
	opts.Configuration = strings.TrimSpace(opts.Configuration)
	opts.Destination = strings.TrimSpace(opts.Destination)
	opts.DerivedDataPath = normalizeDirectoryPath(opts.DerivedDataPath)
	opts.ResultBundlePath = normalizeDirectoryPath(opts.ResultBundlePath)
	opts.ArchivePath = normalizeDirectoryPath(opts.ArchivePath)
	return opts
}

func buildArchiveCommand(opts ArchiveOptions) []string {
	args := make([]string, 0, 16+len(opts.XcodebuildArgs))
	if trimmed := strings.TrimSpace(opts.WorkspacePath); trimmed != "" {
		args = append(args, "-workspace", trimmed)
	}
	if trimmed := strings.TrimSpace(opts.ProjectPath); trimmed != "" {
		args = append(args, "-project", trimmed)
	}
	args = append(args, "-scheme", strings.TrimSpace(opts.Scheme))
	if trimmed := strings.TrimSpace(opts.Configuration); trimmed != "" {
		args = append(args, "-configuration", trimmed)
	}
	if opts.Destination != "" {
		args = append(args, "-destination", opts.Destination)
	}
	if opts.DerivedDataPath != "" {
		args = append(args, "-derivedDataPath", opts.DerivedDataPath)
	}
	if opts.ResultBundlePath != "" {
		args = append(args, "-resultBundlePath", opts.ResultBundlePath)
	}
	args = append(args, cloneStrings(opts.XcodebuildArgs)...)
	if opts.NoCodeSigning {
		args = append(args, "CODE_SIGNING_ALLOWED=NO")
	}
	if opts.Clean {
		args = append(args, "clean")
	}
	args = append(args, "archive", "-archivePath", strings.TrimSpace(opts.ArchivePath))
	return args
}

func passthroughResultBundlePath(args []string) string {
	for index, arg := range args {
		if strings.EqualFold(strings.TrimSpace(arg), "-resultBundlePath") && index+1 < len(args) {
			return normalizeDirectoryPath(args[index+1])
		}
	}
	return ""
}

// validateResultBundleOutsideArchive refuses a result bundle inside the archive
// being replaced, because replacing the archive would delete the bundle too.
func validateResultBundleOutsideArchive(flagName, resultBundlePath, archivePath string) error {
	if resultBundlePath == "" {
		return nil
	}
	archive, err := os.Lstat(archivePath)
	if err != nil {
		return fmt.Errorf("stat archive path: %w", err)
	}
	parent, err := filepath.Abs(filepath.Dir(resultBundlePath))
	if err != nil {
		return fmt.Errorf("resolve result bundle path: %w", err)
	}
	for {
		if resolved, err := filepath.EvalSymlinks(parent); err == nil {
			parent = resolved
		}
		if info, err := os.Stat(parent); err == nil && os.SameFile(info, archive) {
			return inputErrorf(flagName, "%s: result bundle %s is inside the archive that --overwrite replaces; choose a path outside %s", flagName, resultBundlePath, archivePath)
		}
		next := filepath.Dir(parent)
		if next == parent {
			return nil
		}
		parent = next
	}
}

func prepareArchiveDestination(archivePath string, overwrite bool) (bool, error) {
	parent := filepath.Dir(archivePath)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return false, fmt.Errorf("create archive output directory: %w", err)
	}
	_, err := os.Lstat(archivePath)
	switch {
	case err == nil && !overwrite:
		return false, fmt.Errorf("--archive-path already exists: %s (use --overwrite to replace it)", archivePath)
	case err == nil:
		return true, nil
	case !errors.Is(err, os.ErrNotExist):
		return false, fmt.Errorf("stat archive path: %w", err)
	}
	return false, nil
}
