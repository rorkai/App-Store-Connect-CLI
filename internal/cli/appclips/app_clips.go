package appclips

import (
	"context"
	"flag"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewAppClipsCommand returns the app-clips command group.
func NewAppClipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "app-clips",
		ShortUsage: "asc app-clips <subcommand> [flags]",
		ShortHelp:  "Manage App Clip experiences and invocations.",
		LongHelp: `Manage App Clip experiences and invocations.

Examples:
  asc app-clips list --app "APP_ID"
  asc app-clips view --id "CLIP_ID"
  asc app-clips default-experiences list --app-clip-id "CLIP_ID"
  asc app-clips advanced-experiences create --app "APP_ID" --bundle-id "com.example.clip" --link "https://example.com" --default-language EN --is-powered-by --header-image-id "IMAGE_ID" --localization-id "LOCALIZATION_ID"
  asc app-clips invocations list --build-bundle-id "BUILD_BUNDLE_ID"`,
	},
		newAppClipsListCommand(d),
		newAppClipsGetCommand(d),
		newAppClipDefaultExperiencesCommand(d),
		newAppClipAdvancedExperiencesCommand(d),
		newAppClipDefaultExperiencesRelationshipsCommand(d),
		newAppClipAdvancedExperiencesRelationshipsCommand(d),
		newAppClipHeaderImagesCommand(d),
		newAppClipInvocationsCommand(d),
		newAppClipDomainStatusCommand(d),
		newAppClipReviewDetailsCommand(d),
	)
}

// newAppClipsListCommand returns the app clips list subcommand.
func newAppClipsListCommand(d *shared.Deps) *ffcli.Command {
	var bundleID *string
	var userNext *flag.Flag

	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Name:       "list",
		ShortUsage: "asc app-clips list --app \"APP_ID\" [flags]",
		ShortHelp:  "List App Clips for an app.",
		LongHelp: `List App Clips for an app.

Examples:
  asc app-clips list --app "APP_ID"
  asc app-clips list --app "APP_ID" --bundle-id "com.example.clip"
  asc app-clips list --app "APP_ID" --limit 50
  asc app-clips list --app "APP_ID" --paginate`,
		ParentFlag:           "app",
		ParentUsage:          "App Store Connect app ID (or ASC_APP_ID env)",
		ResolveApp:           true,
		NoSpinner:            true,
		PaginateIgnoresLimit: true,
		NextConflicts:        []string{"bundle-id"},
		Deps:                 d,
		Flags: func(fs *flag.FlagSet) func() error {
			bundleID = fs.String("bundle-id", "", "Filter by bundle ID(s), comma-separated")
			userNext = fs.Lookup("next")
			return nil
		},
		FetchPage: func(ctx context.Context, client *asc.Client, appID string, limit int, next string) (asc.PaginatedResponse, error) {
			resp, err := client.GetAppClips(ctx, appID,
				asc.Limit[asc.AppClipsOption](limit),
				asc.NextURL[asc.AppClipsOption](next),
				asc.WithAppClipsBundleIDs(shared.SplitCSV(*bundleID)),
			)
			if isFirstPageNotFound(err, asc.ResourceTypeApps, next, userNext) {
				return &asc.AppClipsResponse{Data: []asc.Resource[asc.AppClipAttributes]{}}, nil
			}
			return resp, err
		},
	})
}

// newAppClipsGetCommand returns the app clips get subcommand.
func newAppClipsGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "view",
		ShortUsage: "asc app-clips view --id \"CLIP_ID\"",
		ShortHelp:  "View App Clip details by ID.",
		LongHelp: `View App Clip details by ID.

Examples:
  asc app-clips view --id "CLIP_ID"`,
		IDUsage: "App Clip ID",
		IDType:  "appClips",
		Deps:    d,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppClip(ctx, id)
		},
	})
}

// isFirstPageNotFound reports a 404 on the page the command started from that
// does not name the parent resource. It lists as empty, while an unknown parent
// ID and a 404 on a later page stay errors.
func isFirstPageNotFound(err error, parentType asc.ResourceType, next string, userNext *flag.Flag) bool {
	return asc.IsNotFoundWithParent(err, parentType) && (next == "" || next == userNext.Value.String())
}
