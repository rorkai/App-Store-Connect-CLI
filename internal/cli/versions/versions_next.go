package versions

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func newVersionsNextCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("versions next", flag.ExitOnError)

	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID, bundle ID, or exact app name (required, or ASC_APP_ID env)")
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (required)")
	bump := fs.String("bump", shared.VersionBumpPatch, "Version component to increment: major, minor, patch")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "next",
		ShortUsage: "asc versions next --app APP --platform PLATFORM [flags]",
		ShortHelp:  "Calculate the next App Store version string for an app.",
		LongHelp: `Calculate the next App Store version string for an app.

App Store Connect accepts a new App Store version only when its version string
is higher than every existing version on that platform, compared numerically
component by component (1.10 is higher than 1.9, and 1.2 equals 1.2.0). This
command reads the platform's versions and bumps the highest one by --bump,
keeping its number of components.

App Store Connect also refuses a new version while another one on the platform
is still unreleased. In that case nextVersion is that version's string,
existing is true, and existingVersionId names the version to update instead.

Examples:
  asc versions next --app "123456789" --platform IOS
  asc versions next --app "123456789" --platform MAC_OS --bump minor`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}
			normalizedPlatform, err := shared.NormalizeAppStoreVersionPlatform(*platform)
			if err != nil {
				return d.UsageErrorFor(fmt.Errorf("versions next: %w", err))
			}
			bumpValue := strings.ToLower(strings.TrimSpace(*bump))
			switch bumpValue {
			case shared.VersionBumpMajor, shared.VersionBumpMinor, shared.VersionBumpPatch:
			default:
				return d.UsageErrorf("versions next: --bump must be one of major, minor, patch (got %q)", *bump)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("versions next: %w", err)
			}

			requestCtx, cancel := d.ReadSequenceTimeout(ctx)
			defer cancel()

			resolvedAppID, err = shared.ResolveAppIDWithLookup(requestCtx, client, resolvedAppID)
			if err != nil {
				return fmt.Errorf("versions next: %w", err)
			}
			result, err := shared.NextAppStoreVersion(requestCtx, client, resolvedAppID, normalizedPlatform, bumpValue)
			if err != nil {
				return fmt.Errorf("versions next: %w", err)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}
