package web

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// newWebAppsMotionCommand returns the command group for the App Motion
// Information of a visionOS App Store version.
func newWebAppsMotionCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web apps motion", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "motion",
		ShortUsage: "asc web apps motion <subcommand> [flags]",
		ShortHelp:  "Read or answer the App Motion Information of a visionOS version.",
		LongHelp: `WEB SESSION WORKFLOWS

Read or answer the App Motion Information question of a visionOS App Store
version: whether the app contains experiences with high or frequent motion,
such as sudden changes in camera movement or quick turns. App Store Connect
shows the answer on the app's product page and refuses to submit a visionOS
version until it is set. The public App Store Connect API does not expose it.

Both commands take --version-id and accept only VISION_OS versions. List a
visionOS app's versions with asc versions list --app "APP_ID" --platform VISION_OS.

Examples:
  asc web apps motion view --version-id "VERSION_ID"
  asc web apps motion set --version-id "VERSION_ID" --high-motion false --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newWebAppsMotionViewCommand(d),
			newWebAppsMotionSetCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// newWebAppsMotionViewCommand reads the App Motion Information of one
// visionOS version.
func newWebAppsMotionViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web apps motion view", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "visionOS App Store version ID (required)")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: `asc web apps motion view --version-id "VERSION_ID" [flags]`,
		ShortHelp:  "View the App Motion Information of a visionOS version.",
		LongHelp: `WEB SESSION WORKFLOWS

View whether a visionOS version is declared to contain high motion: Yes, No,
or Not set when the question has not been answered. JSON output preserves
Apple's raw JSON:API envelope, where an unanswered question is
"hasHighMotionLabel": null.

Example:
  asc web apps motion view --version-id "VERSION_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			version, err := validateWebAppsMotionInput(d, output, *versionID)
			if err != nil {
				return err
			}
			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, "web apps motion view")
			}
			client := newWebClientFn(session)

			var motion *webcore.AppStoreVersionMotion
			err = withWebSpinnerWith(d, "Loading App Motion Information", func() error {
				motion, err = readWebAppsMotion(requestCtx, client, version)
				return err
			})
			if err != nil {
				return withWebAuthHint(err, "web apps motion view")
			}
			rows := [][]string{
				{"Version ID", motion.VersionID},
				{"Platform", motion.Platform},
				{"High Motion", asc.WebAppMotionLabelText(motion.HasHighMotionLabel)},
			}
			return d.PrintOutputRows(motion, *output.Output, *output.Pretty, []string{"Field", "Value"}, rows)
		},
	}
}

// newWebAppsMotionSetCommand answers the App Motion Information question of
// one visionOS version and verifies the answer with a fresh read.
func newWebAppsMotionSetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web apps motion set", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "visionOS App Store version ID (required)")
	var highMotion shared.OptionalBool
	fs.Var(&highMotion, "high-motion", "Whether the app contains high motion: true or false (required)")
	confirm := fs.Bool("confirm", false, "Confirm writing the App Motion Information (required)")
	authFlags := bindWebSessionFlags(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "set",
		ShortUsage: `asc web apps motion set --version-id "VERSION_ID" --high-motion true|false --confirm [flags]`,
		ShortHelp:  "Answer the App Motion Information of a visionOS version.",
		LongHelp: `WEB SESSION WORKFLOWS

Answer the App Motion Information question of a visionOS version, as the Edit
App Motion Information dialog of App Store Connect does: --high-motion true for
"Yes, this app contains high motion", false for "No, this app doesn't contain
high motion". App Store Connect cannot clear an answer once it is set; it can
only be changed.

The command reads the stored answer first and writes nothing when it already
matches. The result is verified with a fresh read, so rerunning the command is
safe.

Examples:
  asc web apps motion set --version-id "VERSION_ID" --high-motion false --confirm
  asc web apps motion set --version-id "VERSION_ID" --high-motion true --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			version, err := validateWebAppsMotionInput(d, output, *versionID)
			if err != nil {
				return err
			}
			if !highMotion.IsSet() {
				return d.UsageError("--high-motion is required (supported values: true, false)")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			want := highMotion.Value()
			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return withWebAuthHint(err, "web apps motion set")
			}
			client := newWebClientFn(session)

			var receipt *asc.WebAppMotionResult
			acknowledged := false
			err = withWebSpinnerWith(d, "Setting App Motion Information", func() error {
				before, err := readWebAppsMotion(requestCtx, client, version)
				if err != nil {
					return err
				}
				receipt = &asc.WebAppMotionResult{
					VersionID:                  before.VersionID,
					Platform:                   before.Platform,
					HasHighMotionLabel:         want,
					PreviousHasHighMotionLabel: before.HasHighMotionLabel,
					Status:                     "unchanged",
				}
				if before.HasHighMotionLabel != nil && *before.HasHighMotionLabel == want {
					return nil
				}

				if err := client.UpdateAppStoreVersionHighMotionLabel(requestCtx, version, want); err != nil {
					return err
				}
				acknowledged = true
				after, err := client.GetAppStoreVersionMotion(requestCtx, version)
				if err != nil {
					return fmt.Errorf("could not verify the App Motion Information: %w", err)
				}
				if after.HasHighMotionLabel == nil || *after.HasHighMotionLabel != want {
					return fmt.Errorf("version %q does not hold the requested App Motion Information after the write; rerun the command to reconcile", version)
				}
				receipt.Changed, receipt.Status = true, "updated"
				return nil
			})
			if err != nil {
				err = withWebAuthHint(err, "web apps motion set")
				if acknowledged {
					hint := "Apple acknowledged the update. Read the current answer with asc web apps motion view --version-id VERSION_ID. Rerun the original set command only if the answer differs."
					if causeHint := shared.JSONRecoveryHint(err); causeHint != "" {
						hint += " " + causeHint
					}
					err = shared.WithJSONRecoveryHint(err, hint)
				}
				return err
			}
			return d.PrintOutput(receipt, *output.Output, *output.Pretty)
		},
	}
}

func validateWebAppsMotionInput(d *shared.Deps, output shared.OutputFlags, versionID string) (string, error) {
	if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
		return "", d.UsageError(err.Error())
	}
	version := strings.TrimSpace(versionID)
	if version == "" {
		return "", d.UsageError("--version-id is required")
	}
	return version, nil
}

// readWebAppsMotion reads the App Motion Information of a version and refuses
// versions of platforms other than visionOS.
func readWebAppsMotion(ctx context.Context, client *webcore.Client, versionID string) (*webcore.AppStoreVersionMotion, error) {
	motion, err := client.GetAppStoreVersionMotion(ctx, versionID)
	if err != nil {
		return nil, err
	}
	if motion.Platform != string(asc.PlatformVisionOS) {
		return nil, fmt.Errorf("version %q is on platform %q; App Motion Information applies only to %s versions", versionID, motion.Platform, asc.PlatformVisionOS)
	}
	return motion, nil
}
