package subscriptions

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newSubscriptionsGroupsVersionLocalizationsCommand manages version-scoped v2 localizations.
func newSubscriptionsGroupsVersionLocalizationsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "groups versions localizations",
		Name:        "localizations",
		ShortUsage:  "asc subscriptions groups versions localizations <subcommand> [flags]",
		ShortHelp:   "Manage version-scoped subscription group localizations.",
		LongHelp: `Manage version-scoped subscription group localizations.

These commands use the v2 localization API. The group-scoped
asc subscriptions groups localizations commands were removed in 5.0.0; use
these version-scoped commands instead.`,
	},
		newSubscriptionsGroupsVersionLocalizationsListCommand(d),
		newSubscriptionsGroupsVersionLocalizationsCreateCommand(d),
		newSubscriptionsGroupsVersionLocalizationsViewCommand(d),
		newSubscriptionsGroupsVersionLocalizationsUpdateCommand(d),
		newSubscriptionsGroupsVersionLocalizationsDeleteCommand(d),
		newSubscriptionsGroupsVersionLocalizationsImportCommand(d),
	)
}

func subscriptionGroupVersionLocalizationOptions(includeValue, fieldsValue, versionFieldsValue string, limit int, next string) ([]asc.SubscriptionGroupVersionLocalizationsOption, error) {
	include, err := shared.NormalizeSelection(includeValue, []string{"version"}, "--include")
	if err != nil {
		return nil, err
	}
	fields, err := shared.NormalizeSelection(fieldsValue, subscriptionGroupVersionLocalizationFields, "--fields")
	if err != nil {
		return nil, err
	}
	versionFields, err := shared.NormalizeSelection(versionFieldsValue, subscriptionGroupVersionFields, "--version-fields")
	if err != nil {
		return nil, err
	}
	return []asc.SubscriptionGroupVersionLocalizationsOption{
		asc.WithSubscriptionGroupVersionLocalizationsInclude(include),
		asc.WithSubscriptionGroupVersionLocalizationsFields(fields),
		asc.WithSubscriptionGroupVersionLocalizationsVersionFields(versionFields),
		asc.Limit[asc.SubscriptionGroupVersionLocalizationsOption](limit),
		asc.WithSubscriptionGroupVersionLocalizationsNextURL(next),
	}, nil
}

// newSubscriptionsGroupsVersionLocalizationsListCommand lists localizations owned by a version.
func newSubscriptionsGroupsVersionLocalizationsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("groups versions localizations list", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "subscriptionGroupVersions", "Subscription group version ID")
	groupID := shared.BindResourceIDFlag(fs, "group-id", "subscriptionGroups", "Subscription group ID; lists its newest version's localizations")
	include := fs.String("include", "", "Include relationship: version")
	fields := fs.String("fields", "", "Localization fields: name,customAppName,locale,version")
	versionFields := fs.String("version-fields", "", "Included version fields (comma-separated)")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "list", ShortUsage: `asc subscriptions groups versions localizations list [flags]`, ShortHelp: "List localizations for a subscription group version.",
		LongHelp: `List localizations for a subscription group version.

Pass --group-id to list the localizations of the group's newest version: the
draft being edited when there is one, else the live version.

Examples:
  asc subscriptions groups versions localizations list --version-id "VERSION_ID" --paginate
  asc subscriptions groups versions localizations list --group-id "GROUP_ID"`, FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions groups versions localizations list", 200, "group-id", "include", "fields", "version-fields", "limit"); err != nil {
				return err
			}
			id := strings.TrimSpace(*versionID)
			group := strings.TrimSpace(*groupID)
			if id != "" && group != "" {
				return d.UsageError("--version-id and --group-id are mutually exclusive")
			}
			if id == "" && group == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--version-id")
			}
			firstPageLimit := *limit
			if *paginate && firstPageLimit == 0 {
				firstPageLimit = 200
			}
			opts, err := subscriptionGroupVersionLocalizationOptions(*include, *fields, *versionFields, firstPageLimit, *next)
			if err != nil {
				return d.UsageError("subscriptions groups versions localizations list: " + err.Error())
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions groups versions localizations list: %w", err)
			}
			if group != "" {
				id, err = resolveNewestSubscriptionGroupVersionID(ctx, d, client, group)
				if err != nil {
					return fmt.Errorf("subscriptions groups versions localizations list: %w", err)
				}
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.GetSubscriptionGroupVersionLocalizations(requestCtx, id, opts...)
			if err != nil {
				return fmt.Errorf("subscriptions groups versions localizations list: failed to fetch: %w", err)
			}
			if *paginate {
				aggregated, err := asc.PaginateAll(requestCtx, resp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetSubscriptionGroupVersionLocalizations(ctx, id, asc.WithSubscriptionGroupVersionLocalizationsNextURL(nextURL))
				})
				if err != nil {
					return fmt.Errorf("subscriptions groups versions localizations list: %w", err)
				}
				return d.PrintOutput(aggregated, *output.Output, *output.Pretty)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsGroupsVersionLocalizationsCreateCommand creates a v2 localization.
func newSubscriptionsGroupsVersionLocalizationsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("groups versions localizations create", flag.ExitOnError)
	versionID := shared.BindResourceIDFlag(fs, "version-id", "subscriptionGroupVersions", "Subscription group version ID")
	groupID := shared.BindResourceIDFlag(fs, "group-id", "subscriptionGroups", "Subscription group ID; creates on its newest version")
	name := fs.String("name", "", "Localized name")
	locale := fs.String("locale", "", "Locale (for example, en-US)")
	customAppName := fs.String("custom-app-name", "", "Custom app name")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "create", ShortUsage: `asc subscriptions groups versions localizations create [flags]`, ShortHelp: "Create a localization for a subscription group version.",
		LongHelp: `Create a localization for a subscription group version.

Pass --group-id to target the group's newest version.

Examples:
  asc subscriptions groups versions localizations create --version-id "VERSION_ID" --name "Premium" --locale "en-US"
  asc subscriptions groups versions localizations create --group-id "GROUP_ID" --name "Premium" --locale "en-US"`, FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			vid := strings.TrimSpace(*versionID)
			group := strings.TrimSpace(*groupID)
			if vid != "" && group != "" {
				return d.UsageError("--version-id and --group-id are mutually exclusive")
			}
			if vid == "" && group == "" {
				return d.RequiredFlag("--version-id")
			}
			nameValue := strings.TrimSpace(*name)
			if nameValue == "" {
				return d.RequiredFlag("--name")
			}
			localeValue := strings.TrimSpace(*locale)
			if localeValue == "" {
				return d.RequiredFlag("--locale")
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions groups versions localizations create: %w", err)
			}
			if group != "" {
				vid, err = resolveNewestSubscriptionGroupVersionID(ctx, d, client, group)
				if err != nil {
					return fmt.Errorf("subscriptions groups versions localizations create: %w", err)
				}
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			attrs := asc.SubscriptionGroupLocalizationV2CreateAttributes{Name: nameValue, Locale: localeValue}
			if customNameValue := strings.TrimSpace(*customAppName); customNameValue != "" {
				attrs.CustomAppName = &asc.NullableString{Value: &customNameValue}
			}
			resp, err := client.CreateSubscriptionGroupLocalizationV2(requestCtx, vid, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions groups versions localizations create: failed to create: %w", err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsGroupsVersionLocalizationsViewCommand retrieves a v2 localization.
func newSubscriptionsGroupsVersionLocalizationsViewCommand(d *shared.Deps) *ffcli.Command {
	var opts []asc.SubscriptionGroupVersionLocalizationsOption

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		FlagSetName:        "groups versions localizations view",
		Name:               "view",
		ShortUsage:         `asc subscriptions groups versions localizations view --id "LOCALIZATION_ID"`,
		ShortHelp:          "View a version-scoped subscription group localization.",
		LongHelp:           "View a version-scoped subscription group localization.",
		IDFlag:             "id",
		IDUsage:            "Subscription group localization ID",
		IDType:             "subscriptionGroupLocalizations",
		RequiredDiagnostic: true,
		Deps:               d,
		Flags: func(fs *flag.FlagSet) func() error {
			include := fs.String("include", "", "Include relationship: version")
			fields := fs.String("fields", "", "Localization fields: name,customAppName,locale,version")
			versionFields := fs.String("version-fields", "", "Included version fields (comma-separated)")
			return func() (err error) {
				opts, err = subscriptionGroupVersionLocalizationOptions(*include, *fields, *versionFields, 0, "")
				if err != nil {
					return d.UsageError("subscriptions groups versions localizations view: " + err.Error())
				}
				return nil
			}
		},
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetSubscriptionGroupLocalizationV2(ctx, id, opts...)
		},
	})
}

func subscriptionGroupFlagSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

// newSubscriptionsGroupsVersionLocalizationsUpdateCommand updates nullable v2 attributes.
func newSubscriptionsGroupsVersionLocalizationsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("groups versions localizations update", flag.ExitOnError)
	id := shared.BindResourceIDFlag(fs, "id", "subscriptionGroupLocalizations", "Subscription group localization ID")
	name := fs.String("name", "", "Localized name")
	customAppName := fs.String("custom-app-name", "", "Custom app name")
	clearName := fs.Bool("clear-name", false, "Set the localized name to null")
	clearCustomAppName := fs.Bool("clear-custom-app-name", false, "Set the custom app name to null")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "update", ShortUsage: `asc subscriptions groups versions localizations update --id "LOCALIZATION_ID" [flags]`, ShortHelp: "Update a version-scoped subscription group localization.",
		LongHelp: "Update a version-scoped subscription group localization.\n\nExamples:\n  asc subscriptions groups versions localizations update --id \"LOCALIZATION_ID\" --name \"Premium Plus\"\n  asc subscriptions groups versions localizations update --id \"LOCALIZATION_ID\" --clear-custom-app-name", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			value := strings.TrimSpace(*id)
			if value == "" {
				return d.RequiredFlag("--id")
			}
			nameSet := subscriptionGroupFlagSet(fs, "name")
			customNameSet := subscriptionGroupFlagSet(fs, "custom-app-name")
			if nameSet && *clearName {
				fmt.Fprintln(d.IO.ErrOut, "Error: --name cannot be used with --clear-name")
				return shared.WithDiagnostic(shared.InvalidValueUsageError("--name"), shared.DiagnosticConflictingInput, "--name")
			}
			if customNameSet && *clearCustomAppName {
				fmt.Fprintln(d.IO.ErrOut, "Error: --custom-app-name cannot be used with --clear-custom-app-name")
				return shared.WithDiagnostic(shared.InvalidValueUsageError("--custom-app-name"), shared.DiagnosticConflictingInput, "--custom-app-name")
			}
			if !nameSet && !customNameSet && !*clearName && !*clearCustomAppName {
				return d.UpdateFlagRequired(fs, name, customAppName, clearName, clearCustomAppName)
			}
			attrs := asc.SubscriptionGroupLocalizationV2UpdateAttributes{}
			if nameSet {
				nameValue := strings.TrimSpace(*name)
				attrs.Name = &asc.NullableString{Value: &nameValue}
			} else if *clearName {
				attrs.Name = &asc.NullableString{Value: nil}
			}
			if customNameSet {
				customValue := strings.TrimSpace(*customAppName)
				attrs.CustomAppName = &asc.NullableString{Value: &customValue}
			} else if *clearCustomAppName {
				attrs.CustomAppName = &asc.NullableString{Value: nil}
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions groups versions localizations update: %w", err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.UpdateSubscriptionGroupLocalizationV2(requestCtx, value, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions groups versions localizations update: failed to update: %w", err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsGroupsVersionLocalizationsDeleteCommand deletes a v2 localization.
func newSubscriptionsGroupsVersionLocalizationsDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		FlagSetName:        "groups versions localizations delete",
		Name:               "delete",
		ShortUsage:         `asc subscriptions groups versions localizations delete --id "LOCALIZATION_ID" --confirm`,
		ShortHelp:          "Delete a version-scoped subscription group localization.",
		LongHelp:           "Delete a version-scoped subscription group localization.",
		IDFlag:             "id",
		IDUsage:            "Subscription group localization ID",
		IDType:             "subscriptionGroupLocalizations",
		RequiredDiagnostic: true,
		Deps:               d,
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteSubscriptionGroupLocalizationV2(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
}

func resolveNewestSubscriptionGroupVersionID(ctx context.Context, d *shared.Deps, client *asc.Client, groupID string) (string, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()
	resp, err := client.GetSubscriptionGroupVersions(requestCtx, groupID, asc.Limit[asc.SubscriptionGroupVersionsOption](200))
	if err != nil {
		return "", fmt.Errorf("failed to fetch versions: %w", err)
	}
	aggregated, err := asc.PaginateAll(requestCtx, resp, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetSubscriptionGroupVersions(pageCtx, groupID, asc.WithSubscriptionGroupVersionsNextURL(nextURL))
	})
	if err != nil {
		return "", fmt.Errorf("failed to fetch versions: %w", err)
	}
	newestID, newest := "", -1
	for _, version := range aggregated.(*asc.SubscriptionGroupVersionsResponse).Data {
		if id := strings.TrimSpace(version.ID); id != "" && version.Attributes.Version > newest {
			newestID, newest = id, version.Attributes.Version
		}
	}
	if newestID == "" {
		return "", shared.WithDiagnostic(fmt.Errorf("subscription group %s has no versions; create one with: asc subscriptions groups versions create --group-id %q", groupID, groupID), shared.DiagnosticResourceNotFound, "--group-id")
	}
	return newestID, nil
}
