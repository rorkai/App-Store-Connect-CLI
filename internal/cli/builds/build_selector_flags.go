package builds

import (
	"context"
	"flag"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type buildSelectorFlags struct {
	d              *shared.Deps
	buildID        *string
	appID          *string
	latest         *bool
	version        *string
	buildNumber    *string
	platform       *string
	excludeExpired *bool
	notExpired     *bool
	fs             *flag.FlagSet
	reads          bool
}

type buildSelectorFlagOptions struct {
	buildIDUsage     string
	appUsage         string
	latestUsage      string
	versionUsage     string
	buildNumberUsage string
	platformUsage    string
	// reads marks a command that changes nothing: it may leave out --platform
	// with --build-number when the app has one platform.
	reads bool
}

const readPlatformUsage = "Platform filter for --app selectors (required with --build-number when the app has several platforms): IOS, MAC_OS, TV_OS, VISION_OS"

func bindBuildSelectorFlags(d *shared.Deps, fs *flag.FlagSet, opts buildSelectorFlagOptions) buildSelectorFlags {
	buildIDUsage := strings.TrimSpace(opts.buildIDUsage)
	if buildIDUsage == "" {
		buildIDUsage = "Build ID"
	}
	appUsage := strings.TrimSpace(opts.appUsage)
	if appUsage == "" {
		appUsage = "App Store Connect app ID, bundle ID, or exact app name (required when --build-id is not provided)"
	}
	latestUsage := strings.TrimSpace(opts.latestUsage)
	if latestUsage == "" {
		latestUsage = "Select the latest matching build for --app context"
	}
	versionUsage := strings.TrimSpace(opts.versionUsage)
	if versionUsage == "" {
		versionUsage = "Optional marketing version filter (CFBundleShortVersionString) for --app selectors"
	}
	buildNumberUsage := strings.TrimSpace(opts.buildNumberUsage)
	if buildNumberUsage == "" {
		buildNumberUsage = "Select a unique build by build number (CFBundleVersion) for --app context"
	}
	platformUsage := strings.TrimSpace(opts.platformUsage)
	if platformUsage == "" {
		platformUsage = "Platform filter for --app selectors (required with --build-number): IOS, MAC_OS, TV_OS, VISION_OS"
		if opts.reads {
			platformUsage = readPlatformUsage
		}
	}

	flags := buildSelectorFlags{
		d:              d,
		buildID:        shared.BindResourceIDFlag(fs, "build-id", "builds", buildIDUsage),
		appID:          shared.BindResourceIDFlag(fs, "app", "apps", appUsage),
		latest:         fs.Bool("latest", false, latestUsage),
		version:        fs.String("version", "", versionUsage),
		buildNumber:    fs.String("build-number", "", buildNumberUsage),
		platform:       fs.String("platform", "", platformUsage),
		excludeExpired: fs.Bool("exclude-expired", false, "Exclude expired builds when selecting --latest"),
		notExpired:     fs.Bool("not-expired", false, "Alias for --exclude-expired"),
		fs:             fs,
		reads:          opts.reads,
	}
	shared.BindBuildFlagAlias(fs)
	shared.RefuseBlankFlags(fs, "platform")
	return flags
}

func (s buildSelectorFlags) resolveOptions() ResolveBuildOptions {
	return ResolveBuildOptions{
		BuildID:     strings.TrimSpace(s.value(s.buildID)),
		AppID:       strings.TrimSpace(s.value(s.appID)),
		Version:     strings.TrimSpace(s.value(s.version)),
		BuildNumber: strings.TrimSpace(s.value(s.buildNumber)),
		Platform:    strings.TrimSpace(s.value(s.platform)),
		Latest:      s.latest != nil && *s.latest,
		ExcludeExpired: (s.excludeExpired != nil && *s.excludeExpired) ||
			(s.notExpired != nil && *s.notExpired),
		InferPlatform: s.reads && !shared.FlagProvided(s.fs, "platform"),
	}
}

func (s buildSelectorFlags) validate() error {
	return validateResolveBuildOptions(s.d, s.resolveOptions())
}

// validateForWrite is validate for a command that changes the build it selects:
// a blank --version or --platform must not widen --latest or --build-number.
func (s buildSelectorFlags) validateForWrite(fs *flag.FlagSet) error {
	if strings.TrimSpace(*s.buildID) == "" {
		if err := s.d.RejectBlankFlags(fs, "version", "platform"); err != nil {
			return err
		}
	}
	return s.validate()
}

func excludeExpiredRequiresLatestError(d *shared.Deps) error {
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(
			d.UsageError("--exclude-expired and --not-expired require --latest"),
			"Pass --latest with --exclude-expired or --not-expired (for example --app APP_ID --latest --exclude-expired), or omit them.",
		),
		shared.DiagnosticConflictingInput,
		"--exclude-expired",
	)
}

func (s buildSelectorFlags) validateNextPageSelectorFlags() error {
	opts := s.resolveOptions()
	if opts.ExcludeExpired && !opts.Latest {
		return excludeExpiredRequiresLatestError(s.d)
	}
	return nil
}

func (s buildSelectorFlags) resolveBuild(ctx context.Context, client *asc.Client) (*asc.BuildResponse, error) {
	return ResolveBuild(ctx, s.d, client, s.resolveOptions())
}

func (s buildSelectorFlags) resolveBuildID(ctx context.Context, client *asc.Client) (string, error) {
	buildID := strings.TrimSpace(s.value(s.buildID))
	if buildID != "" {
		return buildID, requireBuildOfApp(ctx, client, s.value(s.appID), buildID)
	}

	buildResp, err := s.resolveBuild(ctx, client)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(buildResp.Data.ID), nil
}

// parameter names the selector flag the caller used to pick the build.
func (s buildSelectorFlags) parameter() string {
	opts := s.resolveOptions()
	switch {
	case opts.BuildID != "":
		return "--build-id"
	case opts.Latest:
		return "--latest"
	default:
		return "--build-number"
	}
}

func (s buildSelectorFlags) value(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return *ptr
}

// BuildSelector selects a build for a command outside this package that only
// reads, by --build-id, or by --app with --latest or --build-number.
type BuildSelector struct {
	flags buildSelectorFlags
}

// BindBuildSelector binds the build selector flags, including --build, on fs.
func BindBuildSelector(d *shared.Deps, fs *flag.FlagSet, buildIDUsage string) BuildSelector {
	return BuildSelector{flags: bindBuildSelectorFlags(d, fs, buildSelectorFlagOptions{buildIDUsage: buildIDUsage, reads: true})}
}

// Validate checks the selector flags before any request.
func (s BuildSelector) Validate() error {
	return s.flags.validate()
}

// ResolveBuildID returns --build-id as given, or the ID of the build the
// --app selector names.
func (s BuildSelector) ResolveBuildID(ctx context.Context, client *asc.Client) (string, error) {
	return s.flags.resolveBuildID(ctx, client)
}

// BuildID returns --build-id as given, or "" when the --app selector is used.
func (s BuildSelector) BuildID() string {
	return strings.TrimSpace(s.flags.value(s.flags.buildID))
}
