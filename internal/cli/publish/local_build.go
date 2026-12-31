package publish

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

const defaultPublishExportOptionsPath = ".asc/export-options-app-store.plist"

var (
	runPublishArchiveFn            = localxcode.Archive
	runPublishExportFn             = localxcode.Export
	preflightPublishXcodeFn        = localxcode.PreflightExport
	generatePublishExportOptionsFn = func(ctx context.Context, opts localxcode.ExportOptionsGenerateOptions) (*localxcode.ExportOptionsGenerateResult, error) {
		return localxcode.GenerateExportOptions(ctx, opts)
	}
	validatePublishIPAPathFn        = shared.ValidateIPAPath
	validatePublishPKGPathFn        = shared.ValidatePKGPath
	resolvePublishNextBuildNumberFn = func(ctx context.Context, d *shared.Deps, client *asc.Client, opts shared.NextBuildNumberOptions) (*asc.BuildsNextBuildNumberResult, error) {
		return d.ResolveNextBuildNumber(ctx, client, opts)
	}
	uploadBuildAndWaitForIDFn       = uploadBuildAndWaitForID
	uploadPKGBuildAndWaitForIDFn    = uploadPKGBuildAndWaitForID
	resolvePublishScopedAppIDFn     = shared.ResolveScopedAppID
	resolvePublishAppIDWithLookupFn = func(ctx context.Context, client *asc.Client, appID string) (string, error) {
		return shared.ResolveAppIDWithLookup(ctx, client, appID)
	}
	waitForPublishBuildProcessingFn = (*shared.Deps).WaitForBuildProcessingWithDetails
	applyPublishVersionMetadataFn   = applyPublishVersionMetadata
)

type publishLocalBuildFlagValues struct {
	workspacePath        *string
	projectPath          *string
	scheme               *string
	configuration        *string
	exportOptionsPath    *string
	signingStyle         *string
	teamID               *string
	archivePath          *string
	ipaPath              *string
	pkgPath              *string
	clean                *bool
	sourceProvenance     *bool
	initialBuildNumber   *int
	archiveXcodebuildArg shared.MultiStringFlag
	exportXcodebuildArg  shared.MultiStringFlag
	generationFlagsSet   bool

	localBuildNumberFloor *bool
	target                *string
	resolvedFloor         *localxcode.ArchiveBuildNumberFloor
}

type publishLocalBuildConfig struct {
	BuildNumberFloor      *localxcode.ArchiveBuildNumberFloor
	WorkspacePath         string
	ProjectPath           string
	Scheme                string
	Configuration         string
	ExportOptionsPath     string
	SigningStyle          string
	TeamID                string
	ArchivePath           string
	IPAPath               string
	PKGPath               string
	Clean                 bool
	SourceProvenance      bool
	ArchiveXcodebuildArgs []string
	ExportXcodebuildArgs  []string
	// beforeUpload can stop the upload of the exported version.
	beforeUpload func(ctx context.Context, version string) error
}

type publishLocalBuildExecutionResult struct {
	Archive     *asc.PublishArchiveStageResult
	Export      *asc.PublishExportStageResult
	Build       *asc.BuildResponse
	Version     string
	BuildNumber string
	Uploaded    bool
}

func bindPublishLocalBuildFlags(fs *flag.FlagSet) *publishLocalBuildFlagValues {
	values := &publishLocalBuildFlagValues{}
	values.workspacePath = fs.String("workspace", "", "Path to .xcworkspace directory for local-build mode")
	values.projectPath = fs.String("project", "", "Path to .xcodeproj directory for local-build mode")
	values.scheme = fs.String("scheme", "", "Xcode scheme name for local-build mode")
	values.configuration = fs.String("configuration", "", "Build configuration for local-build mode (defaults to Release)")
	values.exportOptionsPath = fs.String("export-options", "", "Path to ExportOptions.plist for local-build mode")
	values.signingStyle = fs.String("signing-style", "automatic", "Signing style for generated local-build options: automatic or manual")
	values.teamID = fs.String("team-id", "", "Apple Developer team ID for generated local-build options (overrides archive metadata)")
	values.archivePath = fs.String("archive-path", "", "Destination path for the .xcarchive output in local-build mode; replaces an archive that is already there")
	values.ipaPath = fs.String("ipa-path", "", "Destination path for the .ipa output in local-build mode; replaces a file that is already there")
	values.pkgPath = fs.String("pkg-path", "", "Destination path for the macOS .pkg output in local-build mode; replaces a file that is already there")
	values.clean = fs.Bool("clean", false, "Run clean before local-build archive")
	values.sourceProvenance = fs.Bool("source-provenance", false, "Include Git revision and dirty state observed in the --project checkout at build start; unavailable for workspaces or prebuilt inputs")
	values.initialBuildNumber = fs.Int("initial-build-number", 1, "Initial build number when local-build mode auto-resolves a build number")
	values.localBuildNumberFloor = fs.Bool("local-build-number-floor", false, "Choose an automatic build number above the selected project app target (requires --project)")
	values.target = fs.String("target", "", "Application target for --local-build-number-floor (required when ambiguous)")
	fs.Var(&values.archiveXcodebuildArg, "archive-xcodebuild-flag", "Pass a raw argument through to xcodebuild during local-build archive (repeatable)")
	fs.Var(&values.exportXcodebuildArg, "export-xcodebuild-flag", "Pass a raw argument through to xcodebuild during local-build export (repeatable)")
	return values
}

func (v *publishLocalBuildFlagValues) trimmedWorkspacePath() string {
	if v == nil || v.workspacePath == nil {
		return ""
	}
	return strings.TrimSpace(*v.workspacePath)
}

func (v *publishLocalBuildFlagValues) trimmedProjectPath() string {
	if v == nil || v.projectPath == nil {
		return ""
	}
	return strings.TrimSpace(*v.projectPath)
}

func (v *publishLocalBuildFlagValues) trimmedScheme() string {
	if v == nil || v.scheme == nil {
		return ""
	}
	return strings.TrimSpace(*v.scheme)
}

func (v *publishLocalBuildFlagValues) localBuildMode() bool {
	return v.trimmedWorkspacePath() != "" || v.trimmedProjectPath() != ""
}

func validateLocalBuildFlagUsage(d *shared.Deps, values *publishLocalBuildFlagValues, setFlags map[string]bool) error {
	if values.localBuildMode() {
		if setFlags["target"] && !*values.localBuildNumberFloor {
			return d.UsageError("--target requires --local-build-number-floor")
		}
		return nil
	}
	if setFlags["source-provenance"] {
		return d.UsageError("--source-provenance requires --project; prebuilt artifacts and existing builds do not identify their source checkout")
	}
	for _, flagName := range []string{
		"archive-path",
		"ipa-path",
		"pkg-path",
		"export-options",
		"signing-style",
		"team-id",
		"configuration",
		"clean",
		"initial-build-number",
		"local-build-number-floor",
		"target",
		"archive-xcodebuild-flag",
		"export-xcodebuild-flag",
		"scheme",
	} {
		if setFlags[flagName] {
			return d.MissingUsageErrorf("--%s requires --workspace or --project", flagName)
		}
	}
	return nil
}

func validateLocalBuildArtifactFlags(d *shared.Deps, values *publishLocalBuildFlagValues, setFlags map[string]bool, platform string) error {
	if values == nil {
		return nil
	}
	if setFlags["pkg-path"] && strings.TrimSpace(*values.pkgPath) == "" {
		return d.InvalidUsageError("--pkg-path must not be empty")
	}
	hasIPAPath := setFlags["ipa-path"] || strings.TrimSpace(*values.ipaPath) != ""
	hasPKGPath := setFlags["pkg-path"] || strings.TrimSpace(*values.pkgPath) != ""
	if hasIPAPath && hasPKGPath {
		return d.InvalidUsageError("--ipa-path and --pkg-path are mutually exclusive")
	}
	if strings.EqualFold(strings.TrimSpace(platform), "MAC_OS") {
		if hasIPAPath {
			return d.InvalidUsageError("--ipa-path is not supported with --platform MAC_OS; use --pkg-path")
		}
		return nil
	}
	if hasPKGPath {
		return d.UsageError("--pkg-path is only supported with --platform MAC_OS")
	}
	return nil
}

func validatePublishExportOptionsFlags(d *shared.Deps, values *publishLocalBuildFlagValues, setFlags map[string]bool) error {
	signingStyleSet := setFlags["signing-style"]
	teamIDSet := setFlags["team-id"]
	values.generationFlagsSet = signingStyleSet || teamIDSet
	if signingStyleSet && strings.TrimSpace(*values.signingStyle) == "" {
		return d.InvalidUsageError("--signing-style must be one of: automatic, manual")
	}
	if teamIDSet && strings.TrimSpace(*values.teamID) == "" {
		return d.InvalidUsageError("--team-id must not be empty")
	}
	if strings.TrimSpace(*values.exportOptionsPath) != "" && values.generationFlagsSet {
		return d.InvalidUsageError("--export-options cannot be combined with --signing-style or --team-id")
	}
	style, err := localxcode.NormalizeExportOptionsSigningStyle(*values.signingStyle)
	if err != nil {
		return d.UsageErr(err)
	}
	*values.signingStyle = style
	*values.teamID = strings.TrimSpace(*values.teamID)
	return nil
}

func validatePublishExportXcodebuildArgs(d *shared.Deps, args []string) error {
	if err := localxcode.ValidateExportXcodebuildArgs(args); err != nil {
		message := strings.Replace(err.Error(), "--xcodebuild-flag", "--export-xcodebuild-flag", 1)
		return d.InvalidUsageError(message)
	}
	return nil
}

func validateLocalBuildSelectors(d *shared.Deps, values *publishLocalBuildFlagValues, explicitBuildNumber string) error {
	if values == nil {
		return d.MissingUsageError("exactly one of --workspace or --project is required")
	}
	workspacePath := values.trimmedWorkspacePath()
	projectPath := values.trimmedProjectPath()
	if values.sourceProvenance != nil && *values.sourceProvenance && projectPath == "" {
		return d.UsageError("--source-provenance requires --project; a workspace does not identify the producing checkout")
	}
	if workspacePath == "" && projectPath == "" {
		return d.MissingUsageError("exactly one of --workspace or --project is required")
	}
	if workspacePath != "" && projectPath != "" {
		return shared.WithDiagnostic(d.InvalidUsageError("exactly one of --workspace or --project is required"), shared.DiagnosticConflictingInput, "--workspace")
	}
	if values.trimmedScheme() == "" {
		return d.RequiredFlagError("--scheme", "--scheme is required")
	}
	values.resolvedFloor = nil
	if values.localBuildNumberFloor == nil || !*values.localBuildNumberFloor {
		return nil
	}
	if workspacePath != "" {
		return d.InvalidUsageError("--local-build-number-floor requires --project; workspace target selection is unsupported")
	}
	if strings.TrimSpace(explicitBuildNumber) != "" {
		return d.InvalidUsageError("--local-build-number-floor cannot be combined with --build-number")
	}
	configuration := shared.FirstNonEmpty(strings.TrimSpace(*values.configuration), "Release")
	floor, err := localxcode.ReadArchiveBuildNumberFloor(publishOSPath(d, projectPath), *values.target, configuration, values.archiveXcodebuildArg)
	if err == nil {
		_, err = shared.ApplyBuildNumberFloor("1", floor.BuildNumber)
	}
	if err != nil {
		return d.UsageErr(fmt.Errorf("--local-build-number-floor: %w; select a resolvable app target/configuration or omit the flag and use --build-number", err))
	}
	values.resolvedFloor = floor
	return nil
}

func resolveLocalBuildConfig(d *shared.Deps, values *publishLocalBuildFlagValues, platform, version, buildNumber string) (publishLocalBuildConfig, error) {
	config := publishLocalBuildConfig{
		BuildNumberFloor:      values.resolvedFloor,
		WorkspacePath:         publishOSPath(d, values.trimmedWorkspacePath()),
		ProjectPath:           publishOSPath(d, values.trimmedProjectPath()),
		Scheme:                values.trimmedScheme(),
		Configuration:         "Release",
		Clean:                 values.clean != nil && *values.clean,
		SourceProvenance:      values.sourceProvenance != nil && *values.sourceProvenance,
		ArchiveXcodebuildArgs: append([]string(nil), values.archiveXcodebuildArg...),
		ExportXcodebuildArgs:  append([]string(nil), values.exportXcodebuildArg...),
		SigningStyle:          strings.TrimSpace(*values.signingStyle),
		TeamID:                strings.TrimSpace(*values.teamID),
	}
	if trimmedConfiguration := strings.TrimSpace(*values.configuration); trimmedConfiguration != "" {
		config.Configuration = trimmedConfiguration
	}

	explicitExportOptionsPath := publishOSPath(d, strings.TrimSpace(*values.exportOptionsPath))
	exportOptionsPath := ""
	var err error
	if !values.generationFlagsSet {
		exportOptionsPath, err = resolvePublishExportOptionsPath(d, explicitExportOptionsPath)
	} else {
		exportOptionsPath = explicitExportOptionsPath
	}
	if err != nil {
		return publishLocalBuildConfig{}, err
	}
	if exportOptionsPath != "" && localxcode.IsDirectUploadMode(exportOptionsPath) {
		return publishLocalBuildConfig{}, d.InvalidUsageError("--export-options with destination=upload is not supported by publish; use export options that produce a local artifact")
	}
	config.ExportOptionsPath = exportOptionsPath
	if strings.EqualFold(strings.TrimSpace(platform), "MAC_OS") && exportOptionsPath == "" && config.SigningStyle == "manual" {
		return publishLocalBuildConfig{}, d.UsageError("manual signing for a macOS local build requires an explicit --export-options plist")
	}

	config.ArchivePath = strings.TrimSpace(*values.archivePath)
	if config.ArchivePath == "" {
		config.ArchivePath = defaultPublishArchivePath(config.Scheme, platform, version, buildNumber)
	}
	config.ArchivePath = d.OSPath(config.ArchivePath)

	if strings.EqualFold(strings.TrimSpace(platform), "MAC_OS") {
		config.PKGPath = strings.TrimSpace(*values.pkgPath)
		if config.PKGPath == "" {
			config.PKGPath = defaultPublishPKGPath(config.Scheme, platform, version, buildNumber)
		}
		config.PKGPath = d.OSPath(config.PKGPath)
		if err := localxcode.ValidateExportPKGDestination(config.PKGPath, true, false); err != nil {
			if localxcode.IsExportDestinationUsageError(err) {
				return publishLocalBuildConfig{}, d.UsageErr(err)
			}
			return publishLocalBuildConfig{}, fmt.Errorf("validate local-build PKG destination: %w", err)
		}
	} else {
		config.IPAPath = strings.TrimSpace(*values.ipaPath)
		if config.IPAPath == "" {
			config.IPAPath = defaultPublishIPAPath(config.Scheme, platform, version, buildNumber)
		}
		config.IPAPath = d.OSPath(config.IPAPath)
	}

	return config, nil
}

func resolvePublishBuildNumber(ctx context.Context, d *shared.Deps, client *asc.Client, appID, version, platform string, values *publishLocalBuildFlagValues, explicitBuildNumber string) (string, error) {
	buildNumber := strings.TrimSpace(explicitBuildNumber)
	if buildNumber != "" {
		return buildNumber, nil
	}

	result, err := resolvePublishNextBuildNumberFn(ctx, d, client, shared.NextBuildNumberOptions{
		LatestBuildSelectionOptions: shared.LatestBuildSelectionOptions{
			AppID:          appID,
			Version:        strings.TrimSpace(version),
			Platform:       strings.TrimSpace(platform),
			ExcludeExpired: false,
		},
		InitialBuildNumber: *values.initialBuildNumber,
	})
	if err != nil {
		return "", err
	}
	next := strings.TrimSpace(result.NextBuildNumber)
	if values.resolvedFloor != nil {
		return shared.ApplyBuildNumberFloor(next, values.resolvedFloor.BuildNumber)
	}
	return next, nil
}

func runPublishLocalBuild(ctx context.Context, d *shared.Deps, client *asc.Client, appID, platform, version, buildNumber string, pollInterval, timeout time.Duration, timeoutOverride bool, config publishLocalBuildConfig) (*publishLocalBuildExecutionResult, error) {
	if err := validatePublishExportXcodebuildArgs(d, config.ExportXcodebuildArgs); err != nil {
		return nil, err
	}
	if strings.TrimSpace(config.SigningStyle) == "" {
		config.SigningStyle = "automatic"
	}
	signingStyle, err := localxcode.NormalizeExportOptionsSigningStyle(config.SigningStyle)
	if err != nil {
		return nil, d.UsageErr(err)
	}
	config.SigningStyle = signingStyle
	isPKG := strings.EqualFold(strings.TrimSpace(platform), "MAC_OS")
	artifactPath := config.IPAPath
	validateExportDestination := localxcode.ValidateExportDestination
	preflightExportDestination := localxcode.PreflightExportDestination
	if isPKG {
		artifactPath = config.PKGPath
		validateExportDestination = localxcode.ValidateExportPKGDestination
		preflightExportDestination = localxcode.PreflightExportPKGDestination
	}
	if err := validateExportDestination(artifactPath, true, false); err != nil {
		if localxcode.IsExportDestinationUsageError(err) {
			return nil, d.UsageErr(err)
		}
		return nil, fmt.Errorf("validate local-build export destination: %w", err)
	}
	if err := preflightPublishXcodeFn(ctx); err != nil {
		return nil, fmt.Errorf("preflight local-build Xcode: %w", err)
	}
	if err := preflightExportDestination(artifactPath, true, false); err != nil {
		if localxcode.IsExportDestinationUsageError(err) {
			return nil, d.UsageErr(err)
		}
		return nil, fmt.Errorf("preflight local-build export destination: %w", err)
	}
	archiveResult, err := runPublishArchiveFn(ctx, localxcode.ArchiveOptions{
		WorkspacePath:    config.WorkspacePath,
		ProjectPath:      config.ProjectPath,
		Scheme:           config.Scheme,
		Configuration:    config.Configuration,
		ArchivePath:      config.ArchivePath,
		Clean:            config.Clean,
		SourceProvenance: config.SourceProvenance,
		Overwrite:        true,
		XcodebuildArgs:   publishArchiveXcodebuildArgs(platform, version, buildNumber, config.ArchiveXcodebuildArgs),
		LogWriter:        d.IO.ChildStderr(),
	})
	if err != nil {
		return nil, fmt.Errorf("archive local build: %w", err)
	}

	if err := validatePublishFloorArtifact(config.BuildNumberFloor, buildNumber, archiveResult.BundleID, archiveResult.BuildNumber, "archive"); err != nil {
		return nil, err
	}

	exportOptionsPath := strings.TrimSpace(config.ExportOptionsPath)
	if exportOptionsPath == "" {
		generatedPath, err := localxcode.UniqueExportOptionsPathForArchive(archiveResult.ArchivePath)
		if err != nil {
			return nil, fmt.Errorf("select export options path for local build: %w", err)
		}
		generated, err := generatePublishExportOptionsFn(ctx, localxcode.ExportOptionsGenerateOptions{
			ArchivePath:  archiveResult.ArchivePath,
			OutputPath:   generatedPath,
			Destination:  "export",
			SigningStyle: config.SigningStyle,
			TeamID:       config.TeamID,
			Overwrite:    false,
		})
		if err != nil {
			return nil, fmt.Errorf("generate export options for local build: %w", err)
		}
		if generated == nil || strings.TrimSpace(generated.Path) == "" {
			return nil, fmt.Errorf("generate export options for local build: generator returned an empty path")
		}
		exportOptionsPath = strings.TrimSpace(generated.Path)
	}

	exportResult, err := runPublishExportFn(ctx, localxcode.ExportOptions{
		ArchivePath:    archiveResult.ArchivePath,
		ExportOptions:  exportOptionsPath,
		IPAPath:        config.IPAPath,
		PKGPath:        config.PKGPath,
		Overwrite:      true,
		XcodebuildArgs: publishExportXcodebuildArgs(config.ExportXcodebuildArgs),
		LogWriter:      d.IO.ChildStderr(),
	})
	if err != nil {
		return nil, fmt.Errorf("export local build: %w", err)
	}
	if err := validatePublishFloorArtifact(config.BuildNumberFloor, buildNumber, exportResult.BundleID, exportResult.BuildNumber, "export"); err != nil {
		return nil, err
	}
	result := &publishLocalBuildExecutionResult{
		Archive: &asc.PublishArchiveStageResult{
			ArchivePath:     strings.TrimSpace(archiveResult.ArchivePath),
			BundleID:        shared.FirstNonEmpty(strings.TrimSpace(archiveResult.BundleID), strings.TrimSpace(exportResult.BundleID)),
			Version:         shared.FirstNonEmpty(strings.TrimSpace(archiveResult.Version), strings.TrimSpace(exportResult.Version), strings.TrimSpace(version)),
			BuildNumber:     shared.FirstNonEmpty(strings.TrimSpace(archiveResult.BuildNumber), strings.TrimSpace(exportResult.BuildNumber), strings.TrimSpace(buildNumber)),
			Scheme:          strings.TrimSpace(archiveResult.Scheme),
			Configuration:   strings.TrimSpace(archiveResult.Configuration),
			DisplayName:     archiveResult.DisplayName,
			ProjectCheckout: archiveResult.ProjectCheckout,
		},
		Export: &asc.PublishExportStageResult{
			ArchivePath:       strings.TrimSpace(exportResult.ArchivePath),
			IPAPath:           strings.TrimSpace(exportResult.IPAPath),
			PKGPath:           strings.TrimSpace(exportResult.PKGPath),
			BundleID:          shared.FirstNonEmpty(strings.TrimSpace(exportResult.BundleID), strings.TrimSpace(archiveResult.BundleID)),
			Version:           shared.FirstNonEmpty(strings.TrimSpace(exportResult.Version), strings.TrimSpace(archiveResult.Version), strings.TrimSpace(version)),
			BuildNumber:       shared.FirstNonEmpty(strings.TrimSpace(exportResult.BuildNumber), strings.TrimSpace(archiveResult.BuildNumber), strings.TrimSpace(buildNumber)),
			DisplayName:       exportResult.DisplayName,
			ExportOptionsPath: exportOptionsPath,
			DirectUpload:      strings.TrimSpace(exportResult.IPAPath) == "" && strings.TrimSpace(exportResult.PKGPath) == "",
		},
		Version:     shared.FirstNonEmpty(strings.TrimSpace(exportResult.Version), strings.TrimSpace(archiveResult.Version), strings.TrimSpace(version)),
		BuildNumber: shared.FirstNonEmpty(strings.TrimSpace(exportResult.BuildNumber), strings.TrimSpace(archiveResult.BuildNumber), strings.TrimSpace(buildNumber)),
	}

	exportedArtifactPath := strings.TrimSpace(exportResult.IPAPath)
	validateArtifactPath := validatePublishIPAPathFn
	uploadArtifact := uploadBuildAndWaitForIDFn
	artifactName := "IPA"
	if isPKG {
		exportedArtifactPath = strings.TrimSpace(exportResult.PKGPath)
		validateArtifactPath = validatePublishPKGPathFn
		uploadArtifact = uploadPKGBuildAndWaitForIDFn
		artifactName = "PKG"
	}
	if exportedArtifactPath == "" {
		return nil, fmt.Errorf("export local build: expected a local %s artifact for publish upload", artifactName)
	}

	fileInfo, err := validateArtifactPath(exportedArtifactPath)
	if err != nil {
		return nil, fmt.Errorf("validate exported %s: %w", artifactName, err)
	}
	if config.beforeUpload != nil {
		if err := config.beforeUpload(ctx, result.Version); err != nil {
			return nil, err
		}
	}
	uploadRequestCtx, cancel := shared.ContextWithTimeoutDuration(ctx, timeout)
	defer cancel()
	uploadResult, err := uploadArtifact(
		uploadRequestCtx,
		d,
		client,
		appID,
		exportedArtifactPath,
		fileInfo,
		result.Version,
		result.BuildNumber,
		asc.Platform(platform),
		pollInterval,
		timeout,
		timeoutOverride,
	)
	if err != nil {
		return nil, err
	}
	result.Build = uploadResult.Build
	result.Version = uploadResult.Version
	result.BuildNumber = uploadResult.BuildNumber
	result.Uploaded = true
	result.Export.Version = uploadResult.Version
	result.Export.BuildNumber = uploadResult.BuildNumber
	result.Archive.Version = shared.FirstNonEmpty(result.Archive.Version, uploadResult.Version)
	result.Archive.BuildNumber = shared.FirstNonEmpty(result.Archive.BuildNumber, uploadResult.BuildNumber)
	return result, nil
}

func publishArchiveXcodebuildArgs(platform, version, buildNumber string, extra []string) []string {
	args := []string{
		"-destination", defaultPublishArchiveDestination(platform),
		"MARKETING_VERSION=" + strings.TrimSpace(version),
		"CURRENT_PROJECT_VERSION=" + strings.TrimSpace(buildNumber),
		"-allowProvisioningUpdates",
	}
	return append(args, extra...)
}

func publishExportXcodebuildArgs(extra []string) []string {
	args := []string{"-allowProvisioningUpdates"}
	return append(args, extra...)
}

func resolvePublishExportOptionsPath(d *shared.Deps, explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return trimmed, nil
	}
	defaultPath := d.OSPath(defaultPublishExportOptionsPath)
	info, err := os.Stat(defaultPath)
	if err == nil && !info.IsDir() {
		return defaultPath, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("stat %s: %w", defaultPublishExportOptionsPath, err)
	}
	return "", nil
}

func defaultPublishArchivePath(scheme, platform, version, buildNumber string) string {
	fileName := fmt.Sprintf(
		"%s-%s-%s-%s.xcarchive",
		sanitizePublishArtifactToken(scheme),
		sanitizePublishArtifactToken(platform),
		sanitizePublishArtifactToken(version),
		sanitizePublishArtifactToken(buildNumber),
	)
	return filepath.Join(".asc", "artifacts", fileName)
}

func defaultPublishIPAPath(scheme, platform, version, buildNumber string) string {
	fileName := fmt.Sprintf(
		"%s-%s-%s-%s.ipa",
		sanitizePublishArtifactToken(scheme),
		sanitizePublishArtifactToken(platform),
		sanitizePublishArtifactToken(version),
		sanitizePublishArtifactToken(buildNumber),
	)
	return filepath.Join(".asc", "artifacts", fileName)
}

func defaultPublishPKGPath(scheme, platform, version, buildNumber string) string {
	fileName := fmt.Sprintf(
		"%s-%s-%s-%s.pkg",
		sanitizePublishArtifactToken(scheme),
		sanitizePublishArtifactToken(platform),
		sanitizePublishArtifactToken(version),
		sanitizePublishArtifactToken(buildNumber),
	)
	return filepath.Join(".asc", "artifacts", fileName)
}

func defaultPublishArchiveDestination(platform string) string {
	switch strings.ToUpper(strings.TrimSpace(platform)) {
	case "MAC_OS":
		return "generic/platform=macOS"
	case "TV_OS":
		return "generic/platform=tvOS"
	case "VISION_OS":
		return "generic/platform=visionOS"
	default:
		return "generic/platform=iOS"
	}
}

func sanitizePublishArtifactToken(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "artifact"
	}
	var builder strings.Builder
	lastDash := false
	for _, r := range trimmed {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '.', r == '_':
			builder.WriteRune(r)
			lastDash = false
		case r == '-' || unicode.IsSpace(r) || r == '/' || r == '\\':
			if !lastDash && builder.Len() > 0 {
				builder.WriteByte('-')
				lastDash = true
			}
		}
	}
	result := strings.Trim(builder.String(), "-")
	if result == "" {
		return "artifact"
	}
	return result
}

// publishOSPath is d.OSPath for a path flag that may be empty.
func publishOSPath(d *shared.Deps, path string) string {
	if path == "" {
		return ""
	}
	return d.OSPath(path)
}

// publishClient returns d's client whose HTTP timeout is timeout, or d's
// request-timeout client when timeout is not positive.
func publishClient(d *shared.Deps, timeout time.Duration) (*asc.Client, error) {
	if timeout > 0 {
		return d.ClientWithTimeout(timeout)
	}
	return d.Client()
}

func collectSetFlags(fs *flag.FlagSet) map[string]bool {
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})
	return setFlags
}

func validatePublishFloorArtifact(floor *localxcode.ArchiveBuildNumberFloor, expectedBuild, bundle, build, stage string) error {
	if floor != nil && (strings.TrimSpace(bundle) != floor.BundleID || strings.TrimSpace(build) != expectedBuild) {
		return fmt.Errorf("%s local build: app identity does not match --local-build-number-floor target %q configuration %q: expected bundle %q build %q, got bundle %q build %q; check --scheme, --target, --configuration and Info.plist build settings before publishing", stage, floor.Target, floor.Configuration, floor.BundleID, expectedBuild, bundle, build)
	}
	return nil
}
