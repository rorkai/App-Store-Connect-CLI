package localizations

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// mediaSetViewIncludes are the relationships of one media set.
func mediaSetViewIncludes(media string) []string {
	return []string{"appStoreVersionLocalization", "appCustomProductPageLocalization", "appStoreVersionExperimentTreatmentLocalization", media}
}

// mediaSetIncludeFlags binds --include for a read of media sets and stores the
// validated relationships in include.
func mediaSetIncludeFlags(d *shared.Deps, command string, allowed []string, include *[]string) func(*flag.FlagSet) func() error {
	return func(fs *flag.FlagSet) func() error {
		value := shared.BindOnceCSVFlag(fs, "include", "Include related resources, comma-separated: "+strings.Join(allowed, ", "))
		return func() (err error) {
			if *include, err = shared.NormalizeSelection(value.String(), allowed, "--include"); err != nil {
				return d.UsageErr(fmt.Errorf("%s: %w", command, err))
			}
			if value.Provided() && len(*include) == 0 {
				return d.InvalidUsageErrorf("%s: --include must not be empty", command)
			}
			return nil
		}
	}
}

// LocalizationsPreviewSetsCommand returns the preview sets command group.
func newLocalizationsPreviewSetsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "preview-sets",
		ShortUsage: "asc localizations preview-sets <subcommand> [flags]",
		ShortHelp:  "Manage preview sets for an App Store localization.",
		LongHelp: `Manage preview sets for an App Store localization.

Examples:
  asc localizations preview-sets list --localization-id "LOCALIZATION_ID"
  asc localizations preview-sets view --id "PREVIEW_SET_ID"
  asc localizations preview-sets links --localization-id "LOCALIZATION_ID"`,
	},
		newLocalizationsPreviewSetsListCommand(d),
		newLocalizationsPreviewSetsGetCommand(d),
		newLocalizationsPreviewSetsRelationshipsCommand(d),
	)
}

// LocalizationsPreviewSetsListCommand returns the preview sets list subcommand.
func newLocalizationsPreviewSetsListCommand(d *shared.Deps) *ffcli.Command {
	var include []string
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "localizations preview-sets list",
		Name:        "list",
		ShortUsage:  "asc localizations preview-sets list --localization-id \"LOCALIZATION_ID\" [--include appPreviews]",
		ShortHelp:   "List preview sets for an App Store localization.",
		LongHelp: `List preview sets for an App Store localization.

--include appPreviews adds each set's previews to the response's "included"
array.

Examples:
  asc localizations preview-sets list --localization-id "LOCALIZATION_ID"
  asc localizations preview-sets list --localization-id "LOCALIZATION_ID" --include appPreviews`,
		ParentFlag:       "localization-id",
		ParentUsage:      "App Store version localization ID",
		ParentType:       "appStoreVersionLocalizations",
		LimitMax:         200,
		FetchErrorPrefix: "localizations preview-sets list",
		NextConflicts:    []string{"include"},
		Flags:            mediaSetIncludeFlags(d, "localizations preview-sets list", []string{"appPreviews"}, &include),
		FetchPage: func(ctx context.Context, client *asc.Client, localizationID string, limit int, next string) (asc.PaginatedResponse, error) {
			opts := []asc.AppStoreVersionLocalizationPreviewSetsOption{
				asc.Limit[asc.AppStoreVersionLocalizationPreviewSetsOption](limit),
				asc.NextURL[asc.AppStoreVersionLocalizationPreviewSetsOption](next),
			}
			if len(include) > 0 {
				opts = append(opts, asc.WithAppStoreVersionLocalizationPreviewSetsIncludePreviews())
			}
			resp, err := client.GetAppStoreVersionLocalizationPreviewSets(ctx, localizationID, opts...)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch: %w", err)
			}
			return resp, nil
		},
	})
}

// LocalizationsPreviewSetsGetCommand returns the preview sets get subcommand.
func newLocalizationsPreviewSetsGetCommand(d *shared.Deps) *ffcli.Command {
	var include []string
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "localizations preview-sets view",
		Name:        "view",
		ShortUsage:  "asc localizations preview-sets view --id \"PREVIEW_SET_ID\" [--include appPreviews]",
		ShortHelp:   "View an app preview set by ID.",
		LongHelp: `View an app preview set by ID.

--include appPreviews adds the set's previews to the response's "included"
array.

Examples:
  asc localizations preview-sets view --id "PREVIEW_SET_ID"
  asc localizations preview-sets view --id "PREVIEW_SET_ID" --include appPreviews`,
		IDFlag:           "id",
		IDUsage:          "App preview set ID",
		IDType:           "appPreviewSets",
		FetchErrorPrefix: "localizations preview-sets view",
		Flags:            mediaSetIncludeFlags(d, "localizations preview-sets view", mediaSetViewIncludes("appPreviews"), &include),
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppPreviewSet(ctx, id, asc.WithAppMediaSetInclude(include))
		},
	})
}

// LocalizationsPreviewSetsRelationshipsCommand returns the preview sets links subcommand.
func newLocalizationsPreviewSetsRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "localizations preview-sets links",
		Name:        "links",
		ShortUsage:  "asc localizations preview-sets links --localization-id \"LOCALIZATION_ID\"",
		ShortHelp:   "List preview set relationships for an App Store localization.",
		LongHelp: `List preview set relationships for an App Store localization.

Examples:
  asc localizations preview-sets links --localization-id "LOCALIZATION_ID"`,
		ParentFlag:       "localization-id",
		ParentUsage:      "App Store version localization ID",
		ParentType:       "appStoreVersionLocalizations",
		LimitMax:         200,
		FetchErrorPrefix: "localizations preview-sets links",
		FetchPage: func(ctx context.Context, client *asc.Client, localizationID string, limit int, next string) (asc.PaginatedResponse, error) {
			opts := []asc.LinkagesOption{
				asc.Limit[asc.LinkagesOption](limit),
				asc.NextURL[asc.LinkagesOption](next),
			}
			resp, err := client.GetAppStoreVersionLocalizationPreviewSetsRelationships(ctx, localizationID, opts...)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch: %w", err)
			}
			return resp, nil
		},
	})
}

// LocalizationsScreenshotSetsCommand returns the screenshot sets command group.
func newLocalizationsScreenshotSetsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "screenshot-sets",
		ShortUsage: "asc localizations screenshot-sets <subcommand> [flags]",
		ShortHelp:  "Manage screenshot sets for an App Store localization.",
		LongHelp: `Manage screenshot sets for an App Store localization.

Examples:
  asc localizations screenshot-sets list --localization-id "LOCALIZATION_ID"
  asc localizations screenshot-sets view --id "SCREENSHOT_SET_ID"
  asc localizations screenshot-sets delete --id "SCREENSHOT_SET_ID" --confirm
  asc localizations screenshot-sets links --localization-id "LOCALIZATION_ID"`,
	},
		newLocalizationsScreenshotSetsListCommand(d),
		newLocalizationsScreenshotSetsGetCommand(d),
		newLocalizationsScreenshotSetsDeleteCommand(d),
		newLocalizationsScreenshotSetsRelationshipsCommand(d),
	)
}

// LocalizationsScreenshotSetsGetCommand returns the screenshot sets get subcommand.
func newLocalizationsScreenshotSetsGetCommand(d *shared.Deps) *ffcli.Command {
	var include []string
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "localizations screenshot-sets view",
		Name:        "view",
		ShortUsage:  "asc localizations screenshot-sets view --id \"SCREENSHOT_SET_ID\" [--include appScreenshots]",
		ShortHelp:   "View an app screenshot set by ID.",
		LongHelp: `View an app screenshot set by ID.

--include appScreenshots adds the set's screenshots to the response's "included"
array.

Examples:
  asc localizations screenshot-sets view --id "SCREENSHOT_SET_ID"
  asc localizations screenshot-sets view --id "SCREENSHOT_SET_ID" --include appScreenshots`,
		IDFlag:           "id",
		IDUsage:          "App screenshot set ID",
		IDType:           "appScreenshotSets",
		FetchErrorPrefix: "localizations screenshot-sets view",
		Flags:            mediaSetIncludeFlags(d, "localizations screenshot-sets view", mediaSetViewIncludes("appScreenshots"), &include),
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppScreenshotSet(ctx, id, asc.WithAppMediaSetInclude(include))
		},
	})
}

// LocalizationsScreenshotSetsDeleteCommand returns the screenshot sets delete subcommand.
func newLocalizationsScreenshotSetsDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "localizations screenshot-sets delete",
		Name:        "delete",
		ShortUsage:  "asc localizations screenshot-sets delete --id \"SCREENSHOT_SET_ID\" --confirm",
		ShortHelp:   "Delete a screenshot set by ID.",
		LongHelp: `Delete a screenshot set by ID.

Examples:
  asc localizations screenshot-sets delete --id "SCREENSHOT_SET_ID" --confirm`,
		IDFlag:            "id",
		IDUsage:           "App screenshot set ID",
		IDType:            "appScreenshotSets",
		DeleteErrorPrefix: "localizations screenshot-sets delete",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteAppScreenshotSet(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
}

// LocalizationsScreenshotSetsListCommand returns the screenshot sets list subcommand.
func newLocalizationsScreenshotSetsListCommand(d *shared.Deps) *ffcli.Command {
	include := new(string)
	var included asc.IncludedFields
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "localizations screenshot-sets list",
		Name:        "list",
		ShortUsage:  "asc localizations screenshot-sets list --localization-id \"LOCALIZATION_ID\" [--include appScreenshots]",
		ShortHelp:   "List screenshot sets for an App Store localization.",
		LongHelp: `List screenshot sets for an App Store localization.

--include appScreenshots adds each set's screenshots to the response's
"included" array.

Examples:
  asc localizations screenshot-sets list --localization-id "LOCALIZATION_ID"
  asc localizations screenshot-sets list --localization-id "LOCALIZATION_ID" --include appScreenshots`,
		ParentFlag:       "localization-id",
		ParentUsage:      "App Store version localization ID",
		ParentType:       "appStoreVersionLocalizations",
		LimitMax:         200,
		FetchErrorPrefix: "localizations screenshot-sets list",
		Flags: func(fs *flag.FlagSet) func() error {
			fs.StringVar(include, "include", "", "Include related resources: appScreenshots")
			includedFields := shared.BindIncludedFieldFlags(fs, map[string]string{"appScreenshots": "appScreenshots"})
			return func() error {
				next := fs.Lookup("next").Value.String()
				*include = strings.TrimSpace(*include)
				if *include != "" && strings.TrimSpace(next) != "" {
					return d.InvalidUsageError("localizations screenshot-sets list: --next cannot be combined with --include")
				}
				if *include != "" && *include != "appScreenshots" {
					return d.InvalidUsageError("localizations screenshot-sets list: --include must be appScreenshots")
				}
				var err error
				included, err = includedFields.ResolveWith(d, "localizations screenshot-sets list", next, shared.SplitCSV(*include))
				return err
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, localizationID string, limit int, next string) (asc.PaginatedResponse, error) {
			opts := []asc.AppStoreVersionLocalizationScreenshotSetsOption{
				asc.Limit[asc.AppStoreVersionLocalizationScreenshotSetsOption](limit),
				asc.NextURL[asc.AppStoreVersionLocalizationScreenshotSetsOption](next),
			}
			if *include != "" {
				opts = append(opts, asc.WithAppStoreVersionLocalizationScreenshotSetsIncludeScreenshots(), asc.WithIncludedFields[asc.AppStoreVersionLocalizationScreenshotSetsOption](included))
			}
			resp, err := client.GetAppStoreVersionLocalizationScreenshotSets(ctx, localizationID, opts...)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch: %w", err)
			}
			return resp, nil
		},
	})
}

// LocalizationsScreenshotSetsRelationshipsCommand returns the screenshot sets links subcommand.
func newLocalizationsScreenshotSetsRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "localizations screenshot-sets links",
		Name:        "links",
		ShortUsage:  "asc localizations screenshot-sets links --localization-id \"LOCALIZATION_ID\"",
		ShortHelp:   "List screenshot set relationships for an App Store localization.",
		LongHelp: `List screenshot set relationships for an App Store localization.

Examples:
  asc localizations screenshot-sets links --localization-id "LOCALIZATION_ID"`,
		ParentFlag:       "localization-id",
		ParentUsage:      "App Store version localization ID",
		ParentType:       "appStoreVersionLocalizations",
		LimitMax:         200,
		FetchErrorPrefix: "localizations screenshot-sets links",
		FetchPage: func(ctx context.Context, client *asc.Client, localizationID string, limit int, next string) (asc.PaginatedResponse, error) {
			opts := []asc.LinkagesOption{
				asc.Limit[asc.LinkagesOption](limit),
				asc.NextURL[asc.LinkagesOption](next),
			}
			resp, err := client.GetAppStoreVersionLocalizationScreenshotSetsRelationships(ctx, localizationID, opts...)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch: %w", err)
			}
			return resp, nil
		},
	})
}
