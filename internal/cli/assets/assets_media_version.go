package assets

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// mediaVersion is the App Store version a media command works on.
type mediaVersion struct {
	AppID, ID, Version, Platform string
}

// selectMediaVersion checks the --app, --version and --version-id flags and
// returns the version string or the version ID, whichever was selected. The app
// is optional with a version ID unless requireApp is set.
func selectMediaVersion(d *shared.Deps, app, version, versionID string, requireApp bool, appHint shared.JSONHint) (string, string, error) {
	versionIDSelected := versionID != "" || (version != "" && !shared.IsAppStoreVersionString(version))
	if app == "" && (requireApp || !versionIDSelected) {
		fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
		return "", "", shared.WithJSONRecoveryHint(shared.MissingRequiredUsageError("--app"), appHint)
	}
	const versionHint = "With --app, pass either --version VERSION or --version-id VERSION_ID."
	if version == "" && versionID == "" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --version or --version-id is required with --app")
		return "", "", d.WithUsageHint(shared.MissingRequiredUsageError(""), versionHint)
	}
	if version != "" && versionID != "" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --version and --version-id are mutually exclusive")
		return "", "", d.WithUsageHint(shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--version-id"), versionHint)
	}
	version, versionID, err := normalizeScreenshotVersionSelector(version, versionID)
	if err != nil {
		return "", "", screenshotUsageError(d, err.Error(), shared.DiagnosticInvalidInput, "--version")
	}
	return version, versionID, nil
}

// resolveMediaVersion reads the selected version from App Store Connect.
// verifiedAppID is a numeric app ID to use as is; without it appSelector is
// resolved, and a version ID without any app reads its app from the version.
// Only reads pass retryCommand.
func resolveMediaVersion(ctx context.Context, client *asc.Client, appSelector shared.AppSelector, verifiedAppID, version, versionID, platform string, retryCommand shared.AppStoreVersionRetryCommand) (mediaVersion, error) {
	target := mediaVersion{AppID: verifiedAppID, ID: versionID}
	var err error
	if verifiedAppID == "" {
		// A default app never picks the target of a read that names its version.
		if retryCommand != nil {
			appSelector = appSelector.ForRead(versionID)
		}
		if strings.TrimSpace(appSelector.Value) == "" {
			var version asc.Resource[asc.AppStoreVersionAttributes]
			target.AppID, version, err = shared.ResolveAppStoreVersionForRead(ctx, client, appSelector, versionID, platform)
			target.Version, target.Platform = strings.TrimSpace(version.Attributes.VersionString), strings.TrimSpace(string(version.Attributes.Platform))
			return target, err
		}
		if target.AppID, err = shared.ResolveScopedAppID(ctx, client, appSelector); err != nil {
			return target, err
		}
	}
	target.ID, target.Version, target.Platform, err = resolveScreenshotPlanVersion(ctx, client, target.AppID, version, versionID, platform, retryCommand)
	return target, err
}
