package appclips

import (
	"context"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAppClipDefaultExperienceRelationshipsCommand returns the default experience links command group.
func newAppClipDefaultExperienceRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "links",
		ShortUsage: "asc app-clips default-experiences links <subcommand> [flags]",
		ShortHelp:  "Manage default experience relationships.",
		LongHelp: `Manage default experience relationships.

Examples:
  asc app-clips default-experiences links app-store-review-detail --experience-id "EXP_ID"
  asc app-clips default-experiences links release-with-app-store-version --experience-id "EXP_ID"`,
	},
		newAppClipDefaultExperienceReviewDetailRelationshipCommand(d),
		newAppClipDefaultExperienceReleaseWithAppStoreVersionRelationshipCommand(d),
	)
}

// newAppClipDefaultExperienceReviewDetailRelationshipCommand fetches review detail relationship.
func newAppClipDefaultExperienceReviewDetailRelationshipCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "app-store-review-detail",
		ShortUsage: "asc app-clips default-experiences links app-store-review-detail --experience-id \"EXP_ID\"",
		ShortHelp:  "Get review detail relationship for a default experience.",
		LongHelp: `Get review detail relationship for a default experience.

Examples:
  asc app-clips default-experiences links app-store-review-detail --experience-id "EXP_ID"`,
		IDFlag:             "experience-id",
		IDUsage:            "Default experience ID",
		IDType:             "appClipDefaultExperiences",
		RequiredDiagnostic: true,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppClipDefaultExperienceReviewDetailRelationship(ctx, id)
		},
		Deps: d,
	})
}

// newAppClipDefaultExperienceReleaseWithAppStoreVersionRelationshipCommand fetches releaseWithAppStoreVersion relationship.
func newAppClipDefaultExperienceReleaseWithAppStoreVersionRelationshipCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "release-with-app-store-version",
		ShortUsage: "asc app-clips default-experiences links release-with-app-store-version --experience-id \"EXP_ID\"",
		ShortHelp:  "Get release with App Store version relationship for a default experience.",
		LongHelp: `Get release with App Store version relationship for a default experience.

Examples:
  asc app-clips default-experiences links release-with-app-store-version --experience-id "EXP_ID"`,
		IDFlag:             "experience-id",
		IDUsage:            "Default experience ID",
		IDType:             "appClipDefaultExperiences",
		RequiredDiagnostic: true,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppClipDefaultExperienceReleaseWithAppStoreVersionRelationship(ctx, id)
		},
		Deps: d,
	})
}
