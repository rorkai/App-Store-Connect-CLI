package xcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"howett.net/plist"
)

type ExportOptions struct {
	ArchivePath    string
	ExportOptions  string
	IPAPath        string
	PKGPath        string
	ExportDir      string
	Overwrite      bool
	XcodebuildArgs []string
	Environment    []string
	LogWriter      io.Writer
	// terminateProcessGroup is reserved for the exact release-testing seam.
	// Ordinary CLI exports retain their established subprocess behavior.
	terminateProcessGroup   bool
	strictExportedIPASource bool
}

type ExportResult struct {
	ArchivePath string `json:"archive_path"`
	IPAPath     string `json:"ipa_path"`
	PKGPath     string `json:"pkg_path,omitempty"`
	BundleID    string `json:"bundle_id,omitempty"`
	Version     string `json:"version,omitempty"`
	BuildNumber string `json:"build_number,omitempty"`
	DisplayName string `json:"displayName,omitempty"`

	ExportDir   string   `json:"exportDir,omitempty"`
	ExportFiles []string `json:"exportFiles,omitempty"`
}

type exportDestinationUsageError struct {
	message string
	cause   error
}

func (e exportDestinationUsageError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.message
}

func (e exportDestinationUsageError) Unwrap() error { return e.cause }

// IsExportDestinationUsageError reports whether destination preflight failed
// because of deterministic CLI input rather than a filesystem access error.
func IsExportDestinationUsageError(err error) bool {
	var usageErr exportDestinationUsageError
	return errors.As(err, &usageErr)
}

// PreflightExport verifies that local Xcode export tooling is available before
// callers perform any preparatory filesystem mutation.
func PreflightExport(ctx context.Context) error {
	return ensureXcodeAvailable(ctx)
}

// ValidateExportDestination checks an IPA destination without mutating the
// filesystem.
func ValidateExportDestination(ipaPath string, overwrite, directUpload bool) error {
	return validateExportArtifactDestination(ipaPath, "--ipa-path", ".ipa", "ipa path", overwrite, directUpload)
}

func validateExportArtifactDestination(path, flagName, ext, description string, overwrite, directUpload bool) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return exportDestinationUsageError{cause: missingFlag(flagName)}
	}
	if !strings.EqualFold(filepath.Ext(path), ext) {
		return exportDestinationUsageError{message: fmt.Sprintf("%s must end with %s", flagName, ext)}
	}
	if directUpload {
		return nil
	}
	return validateAvailableExportDestination(path, flagName, description, overwrite)
}

func validateAvailableExportDestination(path, flagName, description string, overwrite bool) error {
	info, err := os.Lstat(path)
	switch {
	case err == nil && info.IsDir():
		return exportDestinationUsageError{message: fmt.Sprintf("%s must not be a directory: %s", flagName, path)}
	case err == nil && !overwrite:
		return exportDestinationUsageError{message: fmt.Sprintf("%s already exists: %s (use --overwrite to replace it)", flagName, path)}
	case err == nil && overwrite:
		return nil
	case errors.Is(err, os.ErrNotExist):
		return nil
	default:
		return fmt.Errorf("lstat %s: %w", description, err)
	}
}

func preflightExportArtifactDestination(path, flagName, ext, destDesc, parentDesc string, overwrite, directUpload bool) error {
	if err := validateExportArtifactDestination(path, flagName, ext, destDesc, overwrite, directUpload); err != nil {
		return err
	}
	return preflightWritableParent(strings.TrimSpace(path), parentDesc)
}

// PreflightExportDestination validates an IPA destination and proves its
// parent writable with a transient probe. Export repeats the check before the
// final mutation.
func PreflightExportDestination(ipaPath string, overwrite, directUpload bool) error {
	return preflightExportArtifactDestination(ipaPath, "--ipa-path", ".ipa", "ipa path", "ipa output", overwrite, directUpload)
}

// ValidateExportPKGDestination checks a PKG destination without mutating the
// filesystem.
func ValidateExportPKGDestination(pkgPath string, overwrite, directUpload bool) error {
	return validateExportArtifactDestination(pkgPath, "--pkg-path", ".pkg", "pkg path", overwrite, directUpload)
}

// PreflightExportPKGDestination validates a PKG destination and proves its
// parent writable with a transient probe.
func PreflightExportPKGDestination(pkgPath string, overwrite, directUpload bool) error {
	return preflightExportArtifactDestination(pkgPath, "--pkg-path", ".pkg", "pkg path", "pkg output", overwrite, directUpload)
}

// ValidateExportDir checks an --export-dir destination without mutating the
// filesystem. It must be missing or empty unless overwrite is set.
func ValidateExportDir(dir, ipaPath, pkgPath string, overwrite, directUpload bool) error {
	if dir = strings.TrimSpace(dir); dir == "" {
		return nil
	}
	if directUpload {
		return exportDestinationUsageError{message: "--export-dir cannot be used when ExportOptions.plist uses destination=upload"}
	}
	for flagName, artifactPath := range map[string]string{"--ipa-path": ipaPath, "--pkg-path": pkgPath} {
		if artifactPath = strings.TrimSpace(artifactPath); artifactPath != "" && sameAbsolutePath(dir, artifactPath) {
			return exportDestinationUsageError{message: "--export-dir must not be the same path as " + flagName}
		}
	}
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("lstat export dir: %w", err)
	case !info.IsDir():
		return exportDestinationUsageError{message: fmt.Sprintf("--export-dir must be a directory: %s", dir)}
	case overwrite:
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read export dir: %w", err)
	}
	if len(entries) > 0 && !holdsOnlyParentsOf(dir, ipaPath) && !holdsOnlyParentsOf(dir, pkgPath) {
		return exportDestinationUsageError{message: fmt.Sprintf("--export-dir is not empty: %s (use --overwrite to replace matching entries)", dir)}
	}
	return nil
}

// holdsOnlyParentsOf reports whether dir contains nothing but the empty
// directories that lead to artifactPath. The export preflight creates them.
func holdsOnlyParentsOf(dir, artifactPath string) bool {
	if artifactPath = strings.TrimSpace(artifactPath); artifactPath == "" {
		return false
	}
	current, dirErr := filepath.EvalSymlinks(dir)
	if dirErr == nil {
		current, dirErr = filepath.Abs(current)
	}
	artifact, artifactErr := rootfs.ResolveProspectivePath(normalizeDirectoryPath(artifactPath))
	if dirErr != nil || artifactErr != nil {
		return false
	}
	for {
		entries, err := os.ReadDir(current)
		if err != nil || len(entries) == 0 {
			return err == nil
		}
		current = filepath.Join(current, entries[0].Name())
		if len(entries) != 1 || !entries[0].IsDir() || !strings.HasPrefix(artifact, current+string(filepath.Separator)) {
			return false
		}
	}
}

func sameAbsolutePath(first, second string) bool {
	firstAbs, firstErr := filepath.Abs(first)
	secondAbs, secondErr := filepath.Abs(second)
	return firstErr == nil && secondErr == nil && firstAbs == secondAbs
}

// PreflightExportDir creates an --export-dir destination and proves a file can
// be written inside it before the export runs.
func PreflightExportDir(dir string) error {
	if dir = strings.TrimSpace(dir); dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create export dir: %w", err)
	}
	return preflightWritableParent(filepath.Join(dir, "probe"), "export dir")
}

// keepExportOutputs copies everything xcodebuild wrote except the main
// artifact into opts.ExportDir and returns the top-level names it kept.
func keepExportOutputs(opts ExportOptions, tempExportDir, artifactPath string) ([]string, error) {
	if opts.ExportDir == "" {
		return nil, nil
	}
	root, err := rootfs.New(opts.ExportDir)
	if err != nil {
		return nil, fmt.Errorf("open export dir: %w", err)
	}
	defer root.Close()
	if err := root.MkdirAll(".", 0o755); err != nil {
		return nil, fmt.Errorf("create export dir: %w", err)
	}
	kept := []string{}
	err = filepath.WalkDir(tempExportDir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || path == tempExportDir || path == artifactPath {
			return walkErr
		}
		rel, err := filepath.Rel(tempExportDir, path)
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			err = root.MkdirAll(rel, 0o755)
		case entry.Type().IsRegular():
			err = copyExportOutput(root, path, rel, opts.Overwrite)
		default:
			if opts.LogWriter != nil {
				fmt.Fprintf(opts.LogWriter, "Warning: --export-dir skipped %s: not a regular file or directory\n", rel)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("keep export output %s: %w", rel, err)
		}
		if !strings.ContainsRune(rel, filepath.Separator) {
			kept = append(kept, rel)
		}
		return nil
	})
	return kept, err
}

func copyExportOutput(root rootfs.Root, sourcePath, rel string, overwrite bool) error {
	source, err := os.Open(sourcePath)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if overwrite {
		_, err = root.WriteFrom(rel, source, info.Mode().Perm())
	} else {
		_, err = root.CreateNewFrom(rel, source, info.Mode().Perm())
	}
	return err
}

func preflightWritableParent(path, description string) error {
	parent := filepath.Dir(normalizeDirectoryPath(path))
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create %s parent directory: %w", description, err)
	}
	probe, err := os.CreateTemp(parent, ".asc-output-preflight-*")
	if err != nil {
		return fmt.Errorf("preflight %s parent: %w", description, err)
	}
	probePath := probe.Name()
	closeErr := probe.Close()
	removeErr := os.Remove(probePath)
	if err := errors.Join(closeErr, removeErr); err != nil {
		return fmt.Errorf("clean up %s parent preflight: %w", description, err)
	}
	return nil
}

func Export(ctx context.Context, opts ExportOptions) (*ExportResult, error) {
	opts = normalizeExportOptions(opts)
	// Later steps take these paths apart, which is only safe without "..".
	for flagName, path := range map[string]*string{"--ipa-path": &opts.IPAPath, "--pkg-path": &opts.PKGPath, "--export-dir": &opts.ExportDir} {
		if strings.Contains(*path, "..") {
			cleaned, err := cleanFollowingSymlinks(*path, true)
			if err != nil {
				return nil, inputErrorFrom(flagName, fmt.Errorf("%s: %w", flagName, err))
			}
			*path = cleaned
		}
	}
	if err := validateExportOptions(opts); err != nil {
		return nil, err
	}
	uploadMode := isDirectUploadMode(opts.ExportOptions)
	if opts.IPAPath == "" && opts.PKGPath == "" && !uploadMode {
		return nil, fmt.Errorf("--ipa-path or --pkg-path is required unless ExportOptions.plist uses destination=upload")
	}
	if uploadMode {
		if err := readonly.Check(ctx, http.MethodPost, "App Store Connect upload via xcodebuild -exportArchive"); err != nil {
			return nil, err
		}
	}
	if err := ensureXcodeAvailableWithEnvironment(ctx, opts.Environment, opts.terminateProcessGroup); err != nil {
		return nil, err
	}
	if err := validateExportInputPaths(opts); err != nil {
		return nil, err
	}
	if err := ValidateExportDir(opts.ExportDir, opts.IPAPath, opts.PKGPath, opts.Overwrite, uploadMode); err != nil {
		return nil, err
	}
	if !uploadMode {
		if err := PreflightExportDir(opts.ExportDir); err != nil {
			return nil, err
		}
	}

	// When the ExportOptions plist has destination=upload, xcodebuild uploads
	// directly to App Store Connect and does not produce a local artifact.
	// This is the normal path for tvOS and some macOS exports. Detect this
	// mode before preparing a destination that will never be written.

	if !uploadMode {
		switch {
		case opts.PKGPath != "":
			if err := prepareExportArtifactPath(opts.PKGPath, "--pkg-path", "pkg", opts.Overwrite); err != nil {
				return nil, err
			}
		default:
			if err := prepareIPAPath(opts.IPAPath, opts.Overwrite); err != nil {
				return nil, err
			}
		}
	}
	maybeWarnAboutBetaXcodeForAppStoreExport(ctx, opts.ExportOptions, opts.LogWriter)

	tempParent := ""
	if !uploadMode {
		tempParent = filepath.Dir(exportArtifactPath(opts))
	}
	tempExportDir, err := os.MkdirTemp(tempParent, ".asc-xcode-export-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary export directory: %w", err)
	}
	defer os.RemoveAll(tempExportDir)

	args := buildExportCommand(opts, tempExportDir)
	if err := runXcodebuildWithEnvironment(ctx, args, opts.Environment, opts.LogWriter, opts.terminateProcessGroup); err != nil {
		return nil, err
	}

	if uploadMode {
		// xcodebuild uploaded directly — no local artifact produced.
		info, err := readArchiveBundleInfo(opts.ArchivePath)
		if err != nil {
			return nil, fmt.Errorf("read archive bundle info after direct upload: %w", err)
		}
		return &ExportResult{
			ArchivePath: opts.ArchivePath,
			IPAPath:     "",
			PKGPath:     "",
			BundleID:    info.BundleID,
			Version:     info.Version,
			BuildNumber: info.BuildNumber,
		}, nil
	}
	if opts.PKGPath != "" {
		exportedPKGPath, err := findExportedArtifact(tempExportDir, ".pkg", "PKG")
		if err != nil {
			return nil, err
		}
		info, err := readArchiveBundleInfo(opts.ArchivePath)
		if err != nil {
			return nil, fmt.Errorf("read archive bundle info after PKG export: %w", err)
		}
		exportFiles, err := keepExportOutputs(opts, tempExportDir, exportedPKGPath)
		if err != nil {
			return nil, err
		}
		if err := moveExportedArtifact(exportedPKGPath, opts.PKGPath, "PKG", opts.Overwrite); err != nil {
			return nil, err
		}
		return &ExportResult{
			ArchivePath: opts.ArchivePath,
			PKGPath:     opts.PKGPath,
			BundleID:    info.BundleID,
			Version:     info.Version,
			BuildNumber: info.BuildNumber,
			ExportDir:   opts.ExportDir,
			ExportFiles: exportFiles,
		}, nil
	}

	exportedIPAPath, err := findExportedIPA(tempExportDir)
	if err != nil {
		return nil, err
	}
	exportFiles, err := keepExportOutputs(opts, tempExportDir, exportedIPAPath)
	if err != nil {
		return nil, err
	}
	var info bundleInfo
	if opts.strictExportedIPASource {
		info, err = finalizeExactExportedIPA(exportedIPAPath, opts.IPAPath)
		if err != nil {
			return nil, err
		}
	} else {
		info, err = readIPABundleInfo(exportedIPAPath)
		if err != nil {
			return nil, fmt.Errorf("inspect exported IPA before installation: %w", err)
		}
		if err := moveExportedIPA(exportedIPAPath, opts.IPAPath, opts.Overwrite); err != nil {
			return nil, err
		}
	}

	return &ExportResult{
		ArchivePath: opts.ArchivePath,
		IPAPath:     opts.IPAPath,
		BundleID:    info.BundleID,
		Version:     info.Version,
		BuildNumber: info.BuildNumber,
		DisplayName: info.DisplayName,
		ExportDir:   opts.ExportDir,
		ExportFiles: exportFiles,
	}, nil
}

// IsDirectUploadMode reports whether ExportOptions.plist uploads directly to
// App Store Connect instead of producing a local artifact.
func IsDirectUploadMode(exportOptionsPlistPath string) bool {
	return isDirectUploadMode(exportOptionsPlistPath)
}

func validateExportOptions(opts ExportOptions) error {
	if opts.ArchivePath == "" {
		return missingFlag("--archive-path")
	}
	if opts.ExportOptions == "" {
		return missingFlag("--export-options")
	}
	if opts.IPAPath != "" && opts.PKGPath != "" {
		return fmt.Errorf("--ipa-path and --pkg-path are mutually exclusive")
	}
	if opts.IPAPath != "" && !strings.EqualFold(filepath.Ext(opts.IPAPath), ".ipa") {
		return fmt.Errorf("--ipa-path must end with .ipa")
	}
	if opts.PKGPath != "" && !strings.EqualFold(filepath.Ext(opts.PKGPath), ".pkg") {
		return fmt.Errorf("--pkg-path must end with .pkg")
	}
	if err := ValidateExportXcodebuildArgs(opts.XcodebuildArgs); err != nil {
		return err
	}
	if opts.Environment != nil {
		if err := validateProcessEnvironment(opts.Environment); err != nil {
			return err
		}
	}
	return nil
}

// ValidateExportXcodebuildArgs rejects passthrough arguments that would switch
// xcodebuild away from the export operation or override paths managed by asc.
func ValidateExportXcodebuildArgs(args []string) error {
	for _, arg := range args {
		if strings.TrimSpace(arg) == "" {
			return fmt.Errorf("--xcodebuild-flag cannot be empty")
		}
	}
	if reserved := reservedExportPassthroughArgument(args); reserved != "" {
		return fmt.Errorf("--xcodebuild-flag cannot override asc-managed argument %q", reserved)
	}
	return nil
}

func reservedExportPassthroughArgument(args []string) string {
	if reserved := reservedBuildPassthroughArgument(args); reserved != "" {
		return reserved
	}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		trimmed := strings.TrimSpace(arg)
		normalized := strings.ToLower(trimmed)
		if xcodebuildPassthroughArgumentTakesValue(normalized) {
			index++
			continue
		}
		for _, managed := range []string{"-exportpath", "-exportoptionsplist"} {
			if normalized == managed || strings.HasPrefix(normalized, managed+"=") {
				return strings.SplitN(trimmed, "=", 2)[0]
			}
		}
	}
	return ""
}

func validateExportInputPaths(opts ExportOptions) error {
	if err := validateExistingPath(opts.ArchivePath, ".xcarchive", "--archive-path"); err != nil {
		return err
	}
	if err := validateExistingFile(opts.ExportOptions, "--export-options"); err != nil {
		return err
	}
	return nil
}

func normalizeExportOptions(opts ExportOptions) ExportOptions {
	opts.ArchivePath = normalizeDirectoryPath(opts.ArchivePath)
	opts.ExportOptions = strings.TrimSpace(opts.ExportOptions)
	opts.IPAPath = strings.TrimSpace(opts.IPAPath)
	opts.PKGPath = strings.TrimSpace(opts.PKGPath)
	opts.ExportDir = strings.TrimSpace(opts.ExportDir)
	opts.Environment = cloneEnvironment(opts.Environment)
	return opts
}

func maybeWarnAboutBetaXcodeForAppStoreExport(ctx context.Context, exportOptionsPath string, logWriter io.Writer) {
	if logWriter == nil || !isAppStoreExport(exportOptionsPath) {
		return
	}
	developerDir, err := activeDeveloperDirFn(ctx)
	if err != nil || !isBetaXcodePath(developerDir) {
		return
	}
	fmt.Fprintf(
		logWriter,
		"Warning: active Xcode developer directory %q appears to be a beta build. App Store Connect may accept uploads from beta Xcode, but App Store review can later reject builds for unsupported SDK/Xcode. Prefer a stable Xcode via DEVELOPER_DIR or xcode-select for App Store submission exports.\n",
		developerDir,
	)
}

func readExportOptionsPlist(path string) (map[string]any, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var payload map[string]any
	if _, err := plist.Unmarshal(data, &payload); err != nil {
		return nil, false
	}
	return payload, true
}

func isAppStoreExport(exportOptionsPath string) bool {
	payload, ok := readExportOptionsPlist(strings.TrimSpace(exportOptionsPath))
	if !ok {
		return false
	}

	method, _ := payload["method"].(string)
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "app-store", "app-store-connect":
		return true
	}

	destination, _ := payload["destination"].(string)
	return strings.EqualFold(strings.TrimSpace(destination), "upload")
}

func buildExportCommand(opts ExportOptions, exportDir string) []string {
	args := []string{
		"-exportArchive",
		"-archivePath", strings.TrimSpace(opts.ArchivePath),
		"-exportPath", exportDir,
		"-exportOptionsPlist", strings.TrimSpace(opts.ExportOptions),
	}
	args = append(args, cloneStrings(opts.XcodebuildArgs)...)
	return args
}

func prepareIPAPath(ipaPath string, overwrite bool) error {
	return prepareExportArtifactPath(ipaPath, "--ipa-path", "ipa", overwrite)
}

func prepareExportArtifactPath(path, flagName, description string, overwrite bool) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create %s output directory: %w", description, err)
	}
	_, err := os.Stat(path)
	switch {
	case err == nil && !overwrite:
		return fmt.Errorf("%s already exists: %s (use --overwrite to replace it)", flagName, path)
	case err == nil && overwrite:
		return nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("stat %s path: %w", description, err)
	}
	return nil
}

func findExportedIPA(exportDir string) (string, error) {
	return findExportedArtifact(exportDir, ".ipa", "IPA")
}

func findExportedArtifact(exportDir, extension, artifactName string) (string, error) {
	entries, err := os.ReadDir(exportDir)
	if err != nil {
		return "", fmt.Errorf("scan exported %s: %w", strings.ToLower(artifactName), err)
	}
	var matches []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), extension) {
			matches = append(matches, filepath.Join(exportDir, entry.Name()))
		}
	}
	if len(matches) == 0 {
		return "", &CommandFailureError{message: fmt.Sprintf("xcodebuild export did not produce a %s file", extension)}
	}
	if len(matches) > 1 {
		return "", &CommandFailureError{message: fmt.Sprintf("xcodebuild export produced multiple %s files", extension)}
	}
	return matches[0], nil
}

func exportArtifactPath(opts ExportOptions) string {
	if opts.PKGPath != "" {
		return opts.PKGPath
	}
	return opts.IPAPath
}

// isDirectUploadMode reads the ExportOptions plist and returns true when
// destination is set to "upload". In this mode xcodebuild uploads the build
// directly to App Store Connect and does not produce a local artifact.
func isDirectUploadMode(exportOptionsPlistPath string) bool {
	payload, ok := readExportOptionsPlist(exportOptionsPlistPath)
	if !ok {
		return false
	}
	dest, _ := payload["destination"].(string)
	return strings.EqualFold(dest, "upload")
}

func moveExportedIPA(sourcePath, destinationPath string, overwrite bool) error {
	return moveExportedArtifact(sourcePath, destinationPath, "IPA", overwrite)
}

func moveExportedArtifact(sourcePath, destinationPath, artifactName string, overwrite bool) error {
	artifactLower := strings.ToLower(artifactName)
	pathInfo, err := os.Lstat(sourcePath)
	if err != nil {
		return fmt.Errorf("inspect exported %s: %w", artifactName, err)
	}
	if !pathInfo.Mode().IsRegular() {
		return fmt.Errorf("exported %s is not a regular file", artifactName)
	}
	if pathInfo.Size() == 0 {
		return fmt.Errorf("exported %s is empty", artifactName)
	}
	if !overwrite {
		source, err := os.Open(sourcePath)
		if err != nil {
			return fmt.Errorf("open exported %s: %w", artifactName, err)
		}
		defer source.Close()
		info, err := source.Stat()
		if err != nil {
			return fmt.Errorf("inspect exported %s: %w", artifactName, err)
		}
		root, err := rootfs.New(filepath.Dir(destinationPath))
		if err != nil {
			return fmt.Errorf("open %s output root: %w", artifactLower, err)
		}
		defer root.Close()
		if _, err := root.CreateNewFrom(filepath.Base(destinationPath), source, info.Mode().Perm()); err != nil {
			return newDestinationExistsError(destinationPath, err)
		}
		// Publication is the commit point. The source lives in Export's owned
		// temporary directory, whose deferred cleanup handles best-effort removal.
		return nil
	}
	// Export runs only on macOS, where rename replaces an existing regular file
	// atomically. Do not unlink the old artifact first: if the final move fails,
	// the caller's prior artifact remains intact.
	if err := os.Rename(sourcePath, destinationPath); err != nil {
		return fmt.Errorf("move exported %s: %w", artifactLower, err)
	}
	return nil
}
