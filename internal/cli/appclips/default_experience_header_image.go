package appclips

import (
	"context"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAppClipDefaultExperienceHeaderImageCommand returns the default experience header image command group.
func newAppClipDefaultExperienceHeaderImageCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "header-image",
		ShortUsage: "asc app-clips default-experiences header-image <subcommand> [flags]",
		ShortHelp:  "Manage default experience header images.",
		LongHelp: `Manage default experience header images.

Examples:
  asc app-clips default-experiences header-image view --localization-id "LOCALIZATION_ID"`,
	},
		newAppClipDefaultExperienceHeaderImageGetCommand(d),
	)
}

// newAppClipDefaultExperienceHeaderImageGetCommand retrieves the header image for a localization.
func newAppClipDefaultExperienceHeaderImageGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		FlagSetName: "header-image view",
		Name:        "view",
		ShortUsage:  "asc app-clips default-experiences header-image view --localization-id \"LOCALIZATION_ID\"",
		ShortHelp:   "View the header image for a localization.",
		LongHelp: `View the header image for a localization.

Examples:
  asc app-clips default-experiences header-image view --localization-id "LOCALIZATION_ID"`,
		IDFlag:             "localization-id",
		IDUsage:            "Default experience localization ID",
		IDType:             "appClipDefaultExperienceLocalizations",
		RequiredDiagnostic: true,
		Deps:               d,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppClipDefaultExperienceLocalizationHeaderImage(ctx, id)
		},
	})
}
