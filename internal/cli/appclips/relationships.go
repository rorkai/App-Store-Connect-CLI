package appclips

import (
	"context"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAppClipDefaultExperiencesRelationshipsCommand returns the default experiences links subcommand.
func newAppClipDefaultExperiencesRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Name:       "default-experiences-links",
		ShortUsage: "asc app-clips default-experiences-links --app-clip-id \"CLIP_ID\" [flags]",
		ShortHelp:  "List default experience relationships for an App Clip.",
		LongHelp: `List default experience relationships for an App Clip.

Examples:
  asc app-clips default-experiences-links --app-clip-id "CLIP_ID"
  asc app-clips default-experiences-links --app-clip-id "CLIP_ID" --paginate`,
		ParentFlag:           "app-clip-id",
		ParentUsage:          "App Clip ID",
		ParentType:           "appClips",
		RequiredDiagnostic:   true,
		NoSpinner:            true,
		PaginateIgnoresLimit: true,
		FetchErrorPrefix:     "app-clips default-experiences-links",
		Deps:                 d,
		FetchPage: func(ctx context.Context, client *asc.Client, appClipID string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetAppClipDefaultExperiencesRelationships(ctx, appClipID,
				asc.Limit[asc.LinkagesOption](limit),
				asc.NextURL[asc.LinkagesOption](next),
			)
		},
	})
}

// newAppClipAdvancedExperiencesRelationshipsCommand returns the advanced experiences links subcommand.
func newAppClipAdvancedExperiencesRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Name:       "advanced-experiences-links",
		ShortUsage: "asc app-clips advanced-experiences-links --app-clip-id \"CLIP_ID\" [flags]",
		ShortHelp:  "List advanced experience relationships for an App Clip.",
		LongHelp: `List advanced experience relationships for an App Clip.

Examples:
  asc app-clips advanced-experiences-links --app-clip-id "CLIP_ID"
  asc app-clips advanced-experiences-links --app-clip-id "CLIP_ID" --paginate`,
		ParentFlag:           "app-clip-id",
		ParentUsage:          "App Clip ID",
		ParentType:           "appClips",
		RequiredDiagnostic:   true,
		NoSpinner:            true,
		PaginateIgnoresLimit: true,
		FetchErrorPrefix:     "app-clips advanced-experiences-links",
		Deps:                 d,
		FetchPage: func(ctx context.Context, client *asc.Client, appClipID string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetAppClipAdvancedExperiencesRelationships(ctx, appClipID,
				asc.Limit[asc.LinkagesOption](limit),
				asc.NextURL[asc.LinkagesOption](next),
			)
		},
	})
}
