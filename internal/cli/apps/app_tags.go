package apps

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// NewAppTagsCommand returns the app-tags command with subcommands.
func NewAppTagsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "app-tags",
		ShortUsage: "asc app-tags <subcommand> [flags]",
		ShortHelp:  "Inspect Apple-generated App Store discoverability tags.",
		LongHelp: `Inspect Apple-generated App Store discoverability tags linked to an app.

Each app tag resource currently exposes:
  - name
  - visibleInAppStore
  - territory relationships

Apple uses app tags as glanceable discoverability labels that can appear in
search results and on an app's product page. Use these commands to audit which
tags are attached to an app, inspect one tag, toggle whether it is visible in
the App Store, and inspect territory coverage.

Examples:
  asc app-tags list --app "APP_ID"
  asc app-tags view --app "APP_ID" --id "TAG_ID"
  asc app-tags update --id "TAG_ID" --visible-in-app-store=false --confirm
  asc app-tags territories --id "TAG_ID"
  asc app-tags territories-links --id "TAG_ID"
  asc app-tags links --app "APP_ID"`,
	},
		newAppTagsListCommand(d),
		newAppTagsGetCommand(d),
		newAppTagsUpdateCommand(d),
		newAppTagsTerritoriesCommand(d),
		newAppTagsTerritoriesRelationshipsCommand(d),
		newAppTagsRelationshipsCommand(d),
	)
}

// newAppTagsListCommand returns the list subcommand.
func newAppTagsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("app-tags list", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	visible := fs.String("visible-in-app-store", "", "Filter by visibility (true/false), comma-separated")
	sort := fs.String("sort", "", "Sort by name or -name")
	fields := fs.String("fields", "", "Fields to include: name, visibleInAppStore, territories")
	include := fs.String("include", "", "Include related resources: territories")
	territoryFields := fs.String("territory-fields", "", "Territory fields to include: currency")
	territoryLimit := fs.Int("territory-limit", 0, "Maximum territories per tag when including territories (1-50)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc app-tags list [flags]",
		ShortHelp:  "List app tags for an app.",
		LongHelp: `List app tags for an app.

Examples:
  asc app-tags list --app "APP_ID"
  asc app-tags list --app "APP_ID" --visible-in-app-store true
  asc app-tags list --app "APP_ID" --include territories --territory-fields currency
  asc app-tags list --app "APP_ID" --sort -name --limit 10
  asc app-tags list --next "<links.next>"
  asc app-tags list --app "APP_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "app-tags list", 200, "visible-in-app-store", "sort", "fields", "include", "territory-fields", "territory-limit"); err != nil {
				return err
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" && strings.TrimSpace(*next) == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}

			if err := shared.ValidateSort(*sort, "name", "-name"); err != nil {
				return d.UsageErr(fmt.Errorf("app-tags list: %w", err))
			}
			if *territoryLimit != 0 && (*territoryLimit < 1 || *territoryLimit > 50) {
				return d.InvalidUsageErrorf("app-tags list: --territory-limit must be between 1 and 50")
			}

			visibleValues, err := normalizeAppTagVisibilityFilter(*visible)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-tags list: %w", err))
			}

			fieldsValue, err := normalizeAppTagFields(*fields)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-tags list: %w", err))
			}

			includeValues, err := normalizeAppTagInclude(*include)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-tags list: %w", err))
			}

			territoryFieldsValue, err := normalizeTerritoryFields(*territoryFields)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-tags list: %w", err))
			}

			if len(territoryFieldsValue) > 0 && !shared.HasInclude(includeValues, "territories") {
				return shared.WithDiagnostic(
					d.UsageErrorf("--territory-fields requires --include territories"),
					shared.DiagnosticConflictingInput,
					"--territory-fields",
				)
			}
			if *territoryLimit != 0 && !shared.HasInclude(includeValues, "territories") {
				return shared.WithDiagnostic(
					d.UsageErrorf("--territory-limit requires --include territories"),
					shared.DiagnosticConflictingInput,
					"--territory-limit",
				)
			}

			if appTagTerritoriesRequested(fieldsValue, includeValues, *next) {
				warnAppTagTerritoryDeprecation(d)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-tags list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.AppTagsOption{
				asc.WithAppTagsVisibleInAppStore(visibleValues),
				asc.Limit[asc.AppTagsOption](*limit),
				asc.NextURL[asc.AppTagsOption](*next),
			}
			if strings.TrimSpace(*sort) != "" {
				opts = append(opts, asc.WithAppTagsSort(*sort))
			}
			if len(fieldsValue) > 0 {
				opts = append(opts, asc.WithAppTagsFields(fieldsValue))
			}
			if len(includeValues) > 0 {
				opts = append(opts, asc.WithAppTagsInclude(includeValues))
			}
			if len(territoryFieldsValue) > 0 {
				opts = append(opts, asc.WithAppTagsTerritoryFields(territoryFieldsValue))
			}
			if *territoryLimit > 0 {
				opts = append(opts, asc.WithAppTagsTerritoryLimit(*territoryLimit))
			}

			if *paginate {
				paginateOpts := append([]asc.AppTagsOption{asc.Limit[asc.AppTagsOption](200)}, opts...)
				firstPage, err := client.GetAppTags(requestCtx, resolvedAppID, paginateOpts...)
				if err != nil {
					return fmt.Errorf("app-tags list: failed to fetch: %w", err)
				}

				paginated, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppTags(ctx, resolvedAppID, asc.NextURL[asc.AppTagsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("app-tags list: %w", err)
				}

				return d.PrintOutput(paginated, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppTags(requestCtx, resolvedAppID, opts...)
			if err != nil {
				return fmt.Errorf("app-tags list: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppTagsGetCommand returns the get subcommand.
func newAppTagsGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("app-tags view", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	tagID := shared.BindResourceIDFlag(fs, "id", "appTags", "App tag ID")
	fields := fs.String("fields", "", "Fields to include: name, visibleInAppStore, territories")
	include := fs.String("include", "", "Include related resources: territories")
	territoryFields := fs.String("territory-fields", "", "Territory fields to include: currency")
	territoryLimit := fs.Int("territory-limit", 0, "Maximum territories per tag when including territories (1-50)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc app-tags view [flags]",
		ShortHelp:  "View an app tag by ID.",
		LongHelp: `View an app tag by ID.

This command searches the app's tags for the specified ID.

Examples:
  asc app-tags view --app "APP_ID" --id "TAG_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedID := strings.TrimSpace(*tagID)
			if trimmedID == "" {
				return d.RequiredFlag("--id")
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			if *territoryLimit != 0 && (*territoryLimit < 1 || *territoryLimit > 50) {
				return d.InvalidUsageError("app-tags view: --territory-limit must be between 1 and 50")
			}

			fieldsValue, err := normalizeAppTagFields(*fields)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-tags view: %w", err))
			}

			includeValues, err := normalizeAppTagInclude(*include)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-tags view: %w", err))
			}

			territoryFieldsValue, err := normalizeTerritoryFields(*territoryFields)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-tags view: %w", err))
			}

			includeTerritories := shared.HasInclude(includeValues, "territories")
			if len(territoryFieldsValue) > 0 && !includeTerritories {
				fmt.Fprintf(d.IO.ErrOut, "Error: --territory-fields requires --include territories\n\n")
				return flag.ErrHelp
			}
			if *territoryLimit != 0 && !includeTerritories {
				fmt.Fprintf(d.IO.ErrOut, "Error: --territory-limit requires --include territories\n\n")
				return flag.ErrHelp
			}

			if appTagTerritoriesRequested(fieldsValue, includeValues, "") {
				warnAppTagTerritoryDeprecation(d)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-tags view: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.AppTagsOption{}
			if len(fieldsValue) > 0 {
				opts = append(opts, asc.WithAppTagsFields(fieldsValue))
			}
			if !includeTerritories {
				if len(includeValues) > 0 {
					opts = append(opts, asc.WithAppTagsInclude(includeValues))
				}
				if len(territoryFieldsValue) > 0 {
					opts = append(opts, asc.WithAppTagsTerritoryFields(territoryFieldsValue))
				}
				if *territoryLimit > 0 {
					opts = append(opts, asc.WithAppTagsTerritoryLimit(*territoryLimit))
				}
			}

			resp, err := findAppTagByID(requestCtx, client, resolvedAppID, trimmedID, opts...)
			if err != nil {
				return fmt.Errorf("app-tags view: %w", err)
			}

			if includeTerritories {
				territoryOpts := []asc.TerritoriesOption{}
				if len(territoryFieldsValue) > 0 {
					territoryOpts = append(territoryOpts, asc.WithTerritoriesFields(territoryFieldsValue))
				}
				pageLimit := 200
				if *territoryLimit > 0 {
					pageLimit = *territoryLimit
				}
				territoryOpts = append(territoryOpts, asc.Limit[asc.TerritoriesOption](pageLimit))

				territories, err := client.GetAppTagTerritories(requestCtx, trimmedID, territoryOpts...)
				if err != nil {
					return fmt.Errorf("app-tags view: failed to fetch territories: %w", err)
				}
				territoryData := territories.Data
				if *territoryLimit == 0 {
					all, err := asc.PaginateAll(requestCtx, territories, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetAppTagTerritories(ctx, trimmedID, asc.NextURL[asc.TerritoriesOption](nextURL))
					})
					if err != nil {
						return fmt.Errorf("app-tags view: failed to fetch territories: %w", err)
					}
					typed, ok := all.(*asc.TerritoriesResponse)
					if !ok {
						return fmt.Errorf("app-tags view: unexpected territories response type %T", all)
					}
					territoryData = typed.Data
				}
				if len(territoryData) > 0 {
					included, err := json.Marshal(territoryData)
					if err != nil {
						return fmt.Errorf("app-tags view: %w", err)
					}
					resp.Included = included
				}
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppTagsUpdateCommand returns the update subcommand.
func newAppTagsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("app-tags update", flag.ExitOnError)

	tagID := shared.BindResourceIDFlag(fs, "id", "appTags", "App tag ID")
	visibleInAppStore := fs.Bool("visible-in-app-store", false, "Set visibility in the App Store")
	confirm := fs.Bool("confirm", false, "Confirm update")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc app-tags update --id TAG_ID --visible-in-app-store [true|false] --confirm",
		ShortHelp:  "Update an app tag.",
		LongHelp: `Update an app tag.

Examples:
  asc app-tags update --id "TAG_ID" --visible-in-app-store --confirm
  asc app-tags update --id "TAG_ID" --visible-in-app-store=false --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedID := strings.TrimSpace(*tagID)
			if trimmedID == "" {
				return d.RequiredFlag("--id")
			}

			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})
			if !visited["visible-in-app-store"] {
				return d.RequiredFlag("--visible-in-app-store")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-tags update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.AppTagUpdateAttributes{}
			if visited["visible-in-app-store"] {
				attrs.VisibleInAppStore = visibleInAppStore
			}

			resp, err := client.UpdateAppTag(requestCtx, trimmedID, attrs)
			if err != nil {
				return fmt.Errorf("app-tags update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppTagsTerritoriesCommand returns the app tag territories subcommand.
func newAppTagsTerritoriesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("app-tags territories", flag.ExitOnError)

	tagID := shared.BindResourceIDFlag(fs, "id", "appTags", "App tag ID")
	fields := fs.String("fields", "", "Fields to include: currency")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "territories",
		ShortUsage: "asc app-tags territories --id TAG_ID [flags]",
		ShortHelp:  "List territories for an app tag (deprecated in API 4.5).",
		LongHelp: `List territories for an app tag.

Deprecated in API 4.5. Requests remain available for compatibility and emit a stderr warning.

Examples:
  asc app-tags territories --id "TAG_ID"
  asc app-tags territories --id "TAG_ID" --fields currency
  asc app-tags territories --id "TAG_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "app-tags territories", 200, "fields"); err != nil {
				return err
			}
			trimmedID := strings.TrimSpace(*tagID)
			if trimmedID == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--id")
			}

			fieldsValue, err := normalizeTerritoryFields(*fields)
			if err != nil {
				return d.UsageErr(fmt.Errorf("app-tags territories: %w", err))
			}

			warnAppTagTerritoryDeprecation(d)

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-tags territories: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.TerritoriesOption{
				asc.Limit[asc.TerritoriesOption](*limit),
				asc.NextURL[asc.TerritoriesOption](*next),
			}
			if len(fieldsValue) > 0 {
				opts = append(opts, asc.WithTerritoriesFields(fieldsValue))
			}

			if *paginate {
				paginateOpts := append([]asc.TerritoriesOption{asc.Limit[asc.TerritoriesOption](200)}, opts...)
				firstPage, err := client.GetAppTagTerritories(requestCtx, trimmedID, paginateOpts...)
				if err != nil {
					return fmt.Errorf("app-tags territories: failed to fetch: %w", err)
				}

				territories, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppTagTerritories(ctx, trimmedID, asc.NextURL[asc.TerritoriesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("app-tags territories: %w", err)
				}

				return d.PrintOutput(territories, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppTagTerritories(requestCtx, trimmedID, opts...)
			if err != nil {
				return fmt.Errorf("app-tags territories: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppTagsTerritoriesRelationshipsCommand returns the app tag territory links subcommand.
func newAppTagsTerritoriesRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("app-tags territories-links", flag.ExitOnError)

	tagID := shared.BindResourceIDFlag(fs, "id", "appTags", "App tag ID")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "territories-links",
		ShortUsage: "asc app-tags territories-links --id TAG_ID [flags]",
		ShortHelp:  "List territory relationships for an app tag (deprecated in API 4.5).",
		LongHelp: `List territory relationships for an app tag.

Deprecated in API 4.5. Requests remain available for compatibility and emit a stderr warning.

Examples:
  asc app-tags territories-links --id "TAG_ID"
  asc app-tags territories-links --id "TAG_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "app-tags territories-links", 200); err != nil {
				return err
			}
			trimmedID := strings.TrimSpace(*tagID)
			if trimmedID == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--id")
			}

			warnAppTagTerritoryDeprecation(d)

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-tags territories-links: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.LinkagesOption{
				asc.Limit[asc.LinkagesOption](*limit),
				asc.NextURL[asc.LinkagesOption](*next),
			}

			if *paginate {
				paginateOpts := append([]asc.LinkagesOption{asc.Limit[asc.LinkagesOption](200)}, opts...)
				firstPage, err := client.GetAppTagTerritoriesRelationships(requestCtx, trimmedID, paginateOpts...)
				if err != nil {
					return fmt.Errorf("app-tags territories-links: failed to fetch: %w", err)
				}

				linkages, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppTagTerritoriesRelationships(ctx, trimmedID, asc.NextURL[asc.LinkagesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("app-tags territories-links: %w", err)
				}

				return d.PrintOutput(linkages, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppTagTerritoriesRelationships(requestCtx, trimmedID, opts...)
			if err != nil {
				return fmt.Errorf("app-tags territories-links: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newAppTagsRelationshipsCommand returns the app tag links subcommand.
func newAppTagsRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("app-tags links", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "links",
		ShortUsage: "asc app-tags links --app APP_ID [flags]",
		ShortHelp:  "List app tag relationships for an app.",
		LongHelp: `List app tag relationships for an app.

This returns relationship IDs only. Use ` + "`asc app-tags list`" + ` or ` + "`asc app-tags view`" + `
when you need full tag attributes such as name or visibleInAppStore.

Examples:
  asc app-tags links --app "APP_ID"
  asc app-tags links --app "APP_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "app-tags links", 200); err != nil {
				return err
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" && strings.TrimSpace(*next) == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("app-tags links: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.LinkagesOption{
				asc.Limit[asc.LinkagesOption](*limit),
				asc.NextURL[asc.LinkagesOption](*next),
			}

			if *paginate {
				paginateOpts := append([]asc.LinkagesOption{asc.Limit[asc.LinkagesOption](200)}, opts...)
				firstPage, err := client.GetAppTagsRelationshipsForApp(requestCtx, resolvedAppID, paginateOpts...)
				if err != nil {
					return fmt.Errorf("app-tags links: failed to fetch: %w", err)
				}

				linkages, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppTagsRelationshipsForApp(ctx, resolvedAppID, asc.NextURL[asc.LinkagesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("app-tags links: %w", err)
				}

				return d.PrintOutput(linkages, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppTagsRelationshipsForApp(requestCtx, resolvedAppID, opts...)
			if err != nil {
				return fmt.Errorf("app-tags links: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func normalizeAppTagVisibilityFilter(value string) ([]string, error) {
	values := shared.SplitCSV(value)
	if len(values) == 0 {
		return nil, nil
	}

	normalized := make([]string, 0, len(values))
	for _, item := range values {
		lower := strings.ToLower(strings.TrimSpace(item))
		switch lower {
		case "true", "false":
			normalized = append(normalized, lower)
		default:
			return nil, fmt.Errorf("--visible-in-app-store must be true or false")
		}
	}

	return normalized, nil
}

func normalizeAppTagFields(value string) ([]string, error) {
	fields := shared.SplitCSV(value)
	if len(fields) == 0 {
		return nil, nil
	}

	allowed := map[string]struct{}{}
	for _, field := range appTagFieldsList() {
		allowed[field] = struct{}{}
	}
	for _, field := range fields {
		if _, ok := allowed[field]; !ok {
			return nil, fmt.Errorf("--fields must be one of: %s", strings.Join(appTagFieldsList(), ", "))
		}
	}

	return fields, nil
}

func normalizeAppTagInclude(value string) ([]string, error) {
	values := shared.SplitCSV(value)
	if len(values) == 0 {
		return nil, nil
	}

	allowed := map[string]struct{}{}
	for _, include := range appTagIncludeList() {
		allowed[include] = struct{}{}
	}
	for _, include := range values {
		if _, ok := allowed[include]; !ok {
			return nil, fmt.Errorf("--include must be one of: %s", strings.Join(appTagIncludeList(), ", "))
		}
	}

	return values, nil
}

func normalizeTerritoryFields(value string) ([]string, error) {
	fields := shared.SplitCSV(value)
	if len(fields) == 0 {
		return nil, nil
	}

	allowed := map[string]struct{}{}
	for _, field := range territoryFieldsList() {
		allowed[field] = struct{}{}
	}
	for _, field := range fields {
		if _, ok := allowed[field]; !ok {
			return nil, fmt.Errorf("--territory-fields must be one of: %s", strings.Join(territoryFieldsList(), ", "))
		}
	}

	return fields, nil
}

func appTagFieldsList() []string {
	return []string{"name", "visibleInAppStore", "territories"}
}

func appTagIncludeList() []string {
	return []string{"territories"}
}

func territoryFieldsList() []string {
	return []string{"currency"}
}

func findAppTagByID(ctx context.Context, client *asc.Client, appID, tagID string, opts ...asc.AppTagsOption) (*asc.AppTagResponse, error) {
	baseOpts := append([]asc.AppTagsOption{asc.Limit[asc.AppTagsOption](200)}, opts...)
	resp, err := client.GetAppTags(ctx, appID, baseOpts...)
	if err != nil {
		return nil, err
	}

	var match *asc.AppTagResponse
	errFound := errors.New("app tag found")
	err = asc.PaginateEach(ctx, resp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetAppTags(ctx, appID, asc.NextURL[asc.AppTagsOption](nextURL))
	}, func(page asc.PaginatedResponse) error {
		tags, ok := page.(*asc.AppTagsResponse)
		if !ok {
			return fmt.Errorf("unexpected response type %T", page)
		}
		for _, item := range tags.Data {
			if item.ID == tagID {
				match = &asc.AppTagResponse{Data: item}
				return errFound
			}
		}
		return nil
	})
	if errors.Is(err, errFound) {
		return match, nil
	}
	if err != nil {
		return nil, err
	}

	return nil, fmt.Errorf("tag %q not found", tagID)
}
