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

var subscriptionGroupVersionStates = []string{
	"PREPARE_FOR_SUBMISSION", "READY_FOR_REVIEW", "WAITING_FOR_REVIEW", "IN_REVIEW",
	"ACCEPTED", "APPROVED", "REPLACED_WITH_NEW_VERSION", "REJECTED", "DEVELOPER_REJECTED",
}

var (
	subscriptionGroupVersionIncludes           = []string{"subscriptionGroup", "localizations"}
	subscriptionGroupVersionFields             = []string{"version", "state", "subscriptionGroup", "localizations"}
	subscriptionGroupVersionGroupFields        = []string{"referenceName", "subscriptions", "subscriptionGroupLocalizations", "versions"}
	subscriptionGroupVersionLocalizationFields = []string{"name", "customAppName", "locale", "version"}
)

// newSubscriptionsGroupsVersionsCommand returns the subscription group versions command group.
func newSubscriptionsGroupsVersionsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "groups versions",
		Name:        "versions",
		ShortUsage:  "asc subscriptions groups versions <subcommand> [flags]",
		ShortHelp:   "Manage subscription group review versions.",
		LongHelp: `Manage subscription group review versions.

Examples:
  asc subscriptions groups versions list --group-id "GROUP_ID"
  asc subscriptions groups versions create --group-id "GROUP_ID"
  asc subscriptions groups versions view --version-id "VERSION_ID"`,
	},
		newSubscriptionsGroupsVersionsCreateCommand(d),
		newSubscriptionsGroupsVersionsListCommand(d),
		newSubscriptionsGroupsVersionsViewCommand(d),
		newSubscriptionsGroupsVersionLocalizationsCommand(d),
		newSubscriptionsGroupsVersionLinksCommand(d),
	)
}

const subscriptionGroupOwnerAppUsage = "App that must own the subscription group (app ID, bundle ID, or exact name)"

// newSubscriptionsGroupsVersionsCreateCommand creates a discrete version for a group.
func newSubscriptionsGroupsVersionsCreateCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildCreateCommand(shared.WriteCommandConfig{
		FlagSetName: "groups versions create",
		Name:        "create",
		ShortUsage:  `asc subscriptions groups versions create --group-id "GROUP_ID"`,
		ShortHelp:   "Create a subscription group version.",
		LongHelp:    "Create a subscription group version.\n\nExamples:\n  asc subscriptions groups versions create --group-id \"GROUP_ID\"",
		IDFlag:      "group-id",
		IDUsage:     "Subscription group ID",
		IDType:      "subscriptionGroups",
		AppUsage:    subscriptionGroupOwnerAppUsage,
		ResolveInApp: func(ctx context.Context, client *asc.Client, app, id string) (string, error) {
			_, err := requireSubscriptionSetupGroupInApp(ctx, d, client, app, id)
			return id, err
		},
		Deps: d,
		Send: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.CreateSubscriptionGroupVersion(ctx, id)
		},
	})
}

func normalizeSubscriptionGroupVersionStates(value string) ([]string, error) {
	values := shared.SplitCSVUpper(value)
	if len(values) == 0 {
		return nil, nil
	}
	allowed := make(map[string]struct{}, len(subscriptionGroupVersionStates))
	for _, state := range subscriptionGroupVersionStates {
		allowed[state] = struct{}{}
	}
	for _, value := range values {
		if _, ok := allowed[value]; !ok {
			return nil, fmt.Errorf("--state must be one of: %s", strings.Join(subscriptionGroupVersionStates, ", "))
		}
	}
	return values, nil
}

func subscriptionGroupVersionOptions(stateValue, includeValue, fieldsValue, groupFieldsValue, localizationFieldsValue string, limit, localizationsLimit int, next string) ([]asc.SubscriptionGroupVersionsOption, error) {
	if localizationsLimit != 0 && (localizationsLimit < 1 || localizationsLimit > 50) {
		return nil, fmt.Errorf("--localizations-limit must be between 1 and 50")
	}
	states, err := normalizeSubscriptionGroupVersionStates(stateValue)
	if err != nil {
		return nil, err
	}
	include, err := shared.NormalizeSelection(includeValue, subscriptionGroupVersionIncludes, "--include")
	if err != nil {
		return nil, err
	}
	fields, err := shared.NormalizeSelection(fieldsValue, subscriptionGroupVersionFields, "--fields")
	if err != nil {
		return nil, err
	}
	groupFields, err := shared.NormalizeSelection(groupFieldsValue, subscriptionGroupVersionGroupFields, "--group-fields")
	if err != nil {
		return nil, err
	}
	localizationFields, err := shared.NormalizeSelection(localizationFieldsValue, subscriptionGroupVersionLocalizationFields, "--localization-fields")
	if err != nil {
		return nil, err
	}
	return []asc.SubscriptionGroupVersionsOption{
		asc.WithSubscriptionGroupVersionsStates(states),
		asc.WithSubscriptionGroupVersionsInclude(include),
		asc.WithSubscriptionGroupVersionsFields(fields),
		asc.WithSubscriptionGroupVersionsGroupFields(groupFields),
		asc.WithSubscriptionGroupVersionsLocalizationFields(localizationFields),
		asc.Limit[asc.SubscriptionGroupVersionsOption](limit),
		asc.WithSubscriptionGroupVersionsLocalizationsLimit(localizationsLimit),
		asc.WithSubscriptionGroupVersionsNextURL(next),
	}, nil
}

func bindSubscriptionGroupVersionFlags(fs *flag.FlagSet) (state, include, fields, groupFields, localizationFields *string, limit, localizationsLimit *int, next *string, paginate *bool) {
	state = fs.String("state", "", "Filter by state (comma-separated)")
	include = fs.String("include", "", "Include relationships: subscriptionGroup,localizations")
	fields = fs.String("fields", "", "Version fields: version,state,subscriptionGroup,localizations")
	groupFields = fs.String("group-fields", "", "Included group fields (comma-separated)")
	localizationFields = fs.String("localization-fields", "", "Included localization fields (comma-separated)")
	limit = fs.Int("limit", 0, shared.LimitFlagUsage(200))
	localizationsLimit = fs.Int("localizations-limit", 0, "Maximum included localizations (1-50)")
	next = fs.String("next", "", shared.NextFlagUsage)
	paginate = fs.Bool("paginate", false, shared.PaginateFlagUsage)
	return
}

// newSubscriptionsGroupsVersionsListCommand lists versions for a group.
func newSubscriptionsGroupsVersionsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("groups versions list", flag.ExitOnError)
	groupID := shared.BindResourceIDFlag(fs, "group-id", "subscriptionGroups", "Subscription group ID")
	app := shared.BindResourceIDFlag(fs, "app", "apps", subscriptionGroupOwnerAppUsage)
	state, include, fields, groupFields, localizationFields, limit, localizationsLimit, next, paginate := bindSubscriptionGroupVersionFlags(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "list", ShortUsage: `asc subscriptions groups versions list --group-id "GROUP_ID" [flags]`, ShortHelp: "List versions for a subscription group.",
		LongHelp: "List versions for a subscription group.\n\nExamples:\n  asc subscriptions groups versions list --group-id \"GROUP_ID\" --state PREPARE_FOR_SUBMISSION --paginate", FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions groups versions list", 200, "app", "state", "include", "fields", "group-fields", "localization-fields", "limit", "localizations-limit"); err != nil {
				return err
			}
			id := strings.TrimSpace(*groupID)
			if id == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--group-id")
			}
			firstPageLimit := *limit
			if *paginate && firstPageLimit == 0 {
				firstPageLimit = 200
			}
			opts, err := subscriptionGroupVersionOptions(*state, *include, *fields, *groupFields, *localizationFields, firstPageLimit, *localizationsLimit, *next)
			if err != nil {
				return d.UsageErr(fmt.Errorf("subscriptions groups versions list: %w", err))
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions groups versions list: %w", err)
			}
			if appValue := strings.TrimSpace(*app); appValue != "" {
				if _, err := requireSubscriptionSetupGroupInApp(ctx, d, client, appValue, id); err != nil {
					return fmt.Errorf("subscriptions groups versions list: %w", err)
				}
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := client.GetSubscriptionGroupVersions(requestCtx, id, opts...)
			if err != nil {
				return fmt.Errorf("subscriptions groups versions list: failed to fetch: %w", err)
			}
			if *paginate {
				aggregated, err := asc.PaginateAll(requestCtx, resp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetSubscriptionGroupVersions(ctx, id, asc.WithSubscriptionGroupVersionsNextURL(nextURL))
				})
				if err != nil {
					return fmt.Errorf("subscriptions groups versions list: %w", err)
				}
				return d.PrintOutput(aggregated, *output.Output, *output.Pretty)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsGroupsVersionsViewCommand retrieves a group version.
func newSubscriptionsGroupsVersionsViewCommand(d *shared.Deps) *ffcli.Command {
	var opts []asc.SubscriptionGroupVersionsOption

	return buildVersionViewCommand(shared.IDGetCommandConfig{
		FlagSetName: "groups versions view",
		Name:        "view",
		ShortUsage:  `asc subscriptions groups versions view --version-id "VERSION_ID" [flags]`,
		ShortHelp:   "View a subscription group version.",
		LongHelp:    "View a subscription group version.\n\nExamples:\n  asc subscriptions groups versions view --version-id \"VERSION_ID\" --include localizations",
		IDFlag:      "version-id",
		IDUsage:     "Subscription group version ID",
		IDType:      "subscriptionGroupVersions",
		Deps:        d,
		Flags: func(fs *flag.FlagSet) func() error {
			shared.BindFlagAlias(fs, "id", "version-id")
			include := fs.String("include", "", "Include relationships: subscriptionGroup,localizations")
			fields := fs.String("fields", "", "Version fields: version,state,subscriptionGroup,localizations")
			groupFields := fs.String("group-fields", "", "Included group fields (comma-separated)")
			localizationFields := fs.String("localization-fields", "", "Included localization fields (comma-separated)")
			localizationsLimit := fs.Int("localizations-limit", 0, "Maximum included localizations (1-50)")
			return func() (err error) {
				opts, err = subscriptionGroupVersionOptions("", *include, *fields, *groupFields, *localizationFields, 0, *localizationsLimit, "")
				if err != nil {
					return d.UsageErr(fmt.Errorf("subscriptions groups versions view: %w", err))
				}
				return nil
			}
		},
		NotFoundHint: "List the group's versions with asc subscriptions groups versions list --group-id GROUP_ID --paginate --output json and use a data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetSubscriptionGroupVersion(ctx, id, opts...)
		},
	})
}

// newSubscriptionsGroupsVersionLinksCommand groups raw relationship linkage reads.
func newSubscriptionsGroupsVersionLinksCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "groups versions links",
		Name:        "links",
		ShortUsage:  "asc subscriptions groups versions links <subcommand> [flags]",
		ShortHelp:   "View raw subscription group version linkages.",
		LongHelp:    "View raw subscription group version linkages.",
	},
		subscriptionsGroupsVersionLinkagesCommand(d, "versions", true),
		subscriptionsGroupsVersionLinkagesCommand(d, "localizations", false),
	)
}

func subscriptionsGroupsVersionLinkagesCommand(d *shared.Deps, name string, groupOwned bool) *ffcli.Command {
	fs := d.NewFlagSet("groups versions links "+name, flag.ExitOnError)
	var ownerID *string
	requiredFlag := "--version-id"
	if groupOwned {
		ownerID = shared.BindResourceIDFlag(fs, "group-id", "subscriptionGroups", "Subscription group ID")
		requiredFlag = "--group-id"
	} else {
		ownerID = shared.BindResourceIDFlag(fs, "version-id", "subscriptionGroupVersions", "Subscription group version ID")
	}
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: name, ShortUsage: "asc subscriptions groups versions links " + name + " [flags]", ShortHelp: "View " + name + " relationship linkages.", LongHelp: "View " + name + " relationship linkages.",
		FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions groups versions links "+name, 200, "limit"); err != nil {
				return err
			}
			id := strings.TrimSpace(*ownerID)
			if id == "" && strings.TrimSpace(*next) == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: %s is required\n", requiredFlag)
				return shared.MissingRequiredUsageError(requiredFlag)
			}
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions groups versions links %s: %w", name, err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			firstPageLimit := *limit
			if *paginate && firstPageLimit == 0 {
				firstPageLimit = 200
			}
			fetch := func(ctx context.Context, nextURL string) (*asc.LinkagesResponse, error) {
				opts := []asc.LinkagesOption{asc.Limit[asc.LinkagesOption](firstPageLimit), asc.NextURL[asc.LinkagesOption](nextURL)}
				if groupOwned {
					return client.GetSubscriptionGroupVersionsRelationships(ctx, id, opts...)
				}
				return client.GetSubscriptionGroupVersionLocalizationsRelationships(ctx, id, opts...)
			}
			resp, err := fetch(requestCtx, *next)
			if err != nil {
				return fmt.Errorf("subscriptions groups versions links %s: failed to fetch: %w", name, err)
			}
			if *paginate {
				aggregated, err := asc.PaginateAll(requestCtx, resp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return fetch(ctx, nextURL)
				})
				if err != nil {
					return fmt.Errorf("subscriptions groups versions links %s: %w", name, err)
				}
				return d.PrintOutput(aggregated, *output.Output, *output.Pretty)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
