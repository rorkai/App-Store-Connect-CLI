package subscriptions

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

// NewSubscriptionsCommand returns the subscriptions command group built on d.
func NewSubscriptionsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "subscriptions",
		ShortUsage: "asc subscriptions <subcommand> [flags]",
		ShortHelp:  "Manage subscription groups and subscriptions.",
		LongHelp: `Manage subscription groups and subscriptions.

asc subscriptions setup creates a subscription with its group, localizations,
price, availability, and review screenshot in one step. One by one, for a new
group:
  1. asc subscriptions groups create --app "APP_ID" --reference-name "Premium"
  2. asc subscriptions groups versions create --group-id "GROUP_ID"
  3. asc subscriptions groups versions localizations create --version-id "GROUP_VERSION_ID" --locale "en-US" --name "Premium"
  4. asc subscriptions create --group-id "GROUP_ID" --reference-name "Monthly" --product-id "com.example.sub.monthly" --subscription-period ONE_MONTH
  5. asc subscriptions versions create --subscription-id "SUB_ID"
  6. asc subscriptions versions localizations create --version-id "SUBSCRIPTION_VERSION_ID" --locale "en-US" --name "Monthly" --description "All features"
  7. asc subscriptions pricing availability edit --subscription-id "SUB_ID" --all-territories
  8. asc subscriptions pricing equalize --subscription-id "SUB_ID" --base-price "4.99" --dry-run (then --confirm)
  9. optional: asc subscriptions offers introductory create
  10. asc subscriptions review screenshots create --subscription-id "SUB_ID" --file "./review.png"
  11. asc validate subscriptions --app "APP_ID"
When a version already exists, use the one that versions list shows instead of
creating it. Then submit. Until the app has an approved subscription, a
subscription goes to review with a new app version. This also adds the version
of a group that is not approved; check the preview, then pass --confirm:
  asc review submit --app "APP_ID" --version "1.2.3" --build-id "BUILD_ID" --subscription-id "SUB_ID" --dry-run
After that, a review submission without an app version works too. Add the
subscription version, and the version of a group that was never approved as
subscriptionGroupVersions, then submit:
  asc review items add --submission "SUBMISSION_ID" --item-type subscriptionVersions --item-id "SUBSCRIPTION_VERSION_ID"
  asc review submissions-submit --id "SUBMISSION_ID" --confirm

Examples:
  asc subscriptions groups list --app "APP_ID"
  asc subscriptions list --group-id "GROUP_ID"
  asc subscriptions create --group-id "GROUP_ID" --reference-name "Monthly" --product-id "com.example.sub.monthly"
  asc subscriptions setup --app "APP_ID" --group-reference-name "Pro" --reference-name "Pro Monthly" --product-id "com.example.pro.monthly" --subscription-period ONE_MONTH --price "3.99" --price-territory "United States" --territories "US,Canada"
  asc subscriptions pricing summary --app "APP_ID"
  asc subscriptions pricing prices set --subscription-id "SUB_ID" --price "4.99" --territory "France"
  asc subscriptions pricing availability edit --subscription-id "SUB_ID" --territories "US,Canada"
  asc subscriptions offers offer-codes generate --offer-code-id "OFFER_CODE_ID" --quantity 10 --expiration-date "YYYY-MM-DD" --environment SANDBOX
  asc subscriptions offers win-back list --subscription-id "SUB_ID"
  asc subscriptions retention-messages list --app "APP_ID"
  asc subscriptions review screenshots create --subscription-id "SUB_ID" --file "./review.png"
  asc subscriptions promoted-purchases create --app "APP_ID" --product-id "SUB_ID" --visible-for-all-users true`,
	},
		newSubscriptionsGroupsCommand(d),
		newSubscriptionsListCommand(d),
		newSubscriptionsCreateCommand(d),
		newSubscriptionsSetupCommand(d),
		newSubscriptionsGetCommand(d),
		newSubscriptionsUpdateCommand(d),
		newSubscriptionsDeleteCommand(d),
		newSubscriptionsPricingCommand(d),
		newSubscriptionsOffersCommand(d),
		newSubscriptionsReviewCommand(d),
		newSubscriptionsPromotedPurchasesCommand(d),
		newSubscriptionsVersionsCommand(d),
		newSubscriptionsGracePeriodsCommand(d),
		newSubscriptionsRetentionMessagesCommand(d),
	)
}

// newSubscriptionsGroupsCommand returns the subscriptions groups command group.
func newSubscriptionsGroupsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "groups",
		ShortUsage: "asc subscriptions groups <subcommand> [flags]",
		ShortHelp:  "Manage subscription groups.",
		LongHelp: `Manage subscription groups.

Examples:
  asc subscriptions groups list --app "APP_ID"
  asc subscriptions groups create --app "APP_ID" --reference-name "Premium"
  asc subscriptions groups view --id "GROUP_ID"
  asc subscriptions groups delete --id "GROUP_ID" --confirm`,
	},
		newSubscriptionsGroupsListCommand(d),
		newSubscriptionsGroupsCreateCommand(d),
		newSubscriptionsGroupsGetCommand(d),
		newSubscriptionsGroupsUpdateCommand(d),
		newSubscriptionsGroupsDeleteCommand(d),
		newSubscriptionsGroupsVersionsCommand(d),
	)
}

// newSubscriptionsGroupsListCommand returns the groups list subcommand.
func newSubscriptionsGroupsListCommand(d *shared.Deps) *ffcli.Command {
	var (
		versionsLimit                                                                                        *int
		includes, groupFields, includedVersionFields, includedSubscriptionFields, includedLocalizationFields []string
	)

	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		FlagSetName: "groups list",
		Name:        "list",
		ShortUsage:  "asc subscriptions groups list [flags]",
		ShortHelp:   "List subscription groups for an app.",
		LongHelp: `List subscription groups for an app.

Examples:
  asc subscriptions groups list --app "APP_ID"
  asc subscriptions groups list --app "APP_ID" --paginate
  asc subscriptions groups list --app "APP_ID" --subscription-fields name,productId,state`,
		ParentFlag:           "app",
		ParentUsage:          "App Store Connect app ID (or ASC_APP_ID env)",
		ParentType:           "apps",
		ResolveApp:           true,
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		NextConflicts:        []string{"limit", "include", "fields", "version-fields", "subscription-fields", "localization-fields", "versions-limit"},
		Deps:                 d,
		Flags: func(fs *flag.FlagSet) func() error {
			include := fs.String("include", "", "Include relationships: subscriptions,subscriptionGroupLocalizations,versions")
			fields := fs.String("fields", "", "Group fields: referenceName,subscriptions,subscriptionGroupLocalizations,versions")
			versionFields := fs.String("version-fields", "", "Included version fields (comma-separated)")
			subscriptionFields := fs.String("subscription-fields", "", "Included subscription fields (comma-separated)")
			localizationFields := fs.String("localization-fields", "", "Included localization fields (comma-separated)")
			versionsLimit = fs.Int("versions-limit", 0, "Maximum included versions (1-50)")
			return func() error {
				if *versionsLimit != 0 && (*versionsLimit < 1 || *versionsLimit > 50) {
					return d.InvalidUsageError("subscriptions groups list: --versions-limit must be between 1 and 50")
				}
				var err error
				includes, err = shared.NormalizeSelection(*include, []string{"subscriptions", "subscriptionGroupLocalizations", "versions"}, "--include")
				if err != nil {
					return d.UsageErr(fmt.Errorf("subscriptions groups list: %w", err))
				}
				groupFields, err = shared.NormalizeSelection(*fields, subscriptionGroupVersionGroupFields, "--fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("subscriptions groups list: %w", err))
				}
				includedVersionFields, err = shared.NormalizeSelection(*versionFields, subscriptionGroupVersionFields, "--version-fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("subscriptions groups list: %w", err))
				}
				includedSubscriptionFields, err = normalizeSelectionFlag(d, fs, *subscriptionFields, "--subscription-fields", subscriptionFieldsList())
				if err != nil {
					return err
				}
				includedLocalizationFields, err = normalizeSelectionFlag(d, fs, *localizationFields, "--localization-fields", subscriptionGroupLocalizationFieldsList())
				return err
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, appID string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionGroups(ctx, appID,
				asc.Limit[asc.SubscriptionGroupsOption](limit),
				asc.NextURL[asc.SubscriptionGroupsOption](next),
				asc.WithSubscriptionGroupsInclude(includes),
				asc.WithSubscriptionGroupsFields(groupFields),
				asc.WithSubscriptionGroupsVersionFields(includedVersionFields),
				asc.WithSubscriptionGroupsSubscriptionFields(includedSubscriptionFields),
				asc.WithSubscriptionGroupsLocalizationFields(includedLocalizationFields),
				asc.WithSubscriptionGroupsVersionsLimit(*versionsLimit),
			)
		},
	})
}

// newSubscriptionsGroupsCreateCommand returns the groups create subcommand.
func newSubscriptionsGroupsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("groups create", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	referenceName := fs.String("reference-name", "", "Reference name")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc subscriptions groups create [flags]",
		ShortHelp:  "Create a subscription group.",
		LongHelp: `Create a subscription group.

The group also needs a localized name before review. Create a group version and
its localization next:
  asc subscriptions groups versions create --group-id "GROUP_ID"
  asc subscriptions groups versions localizations create --version-id "VERSION_ID" --locale "en-US" --name "Premium"

To create the group, its localized name, and a subscription in one step, use
asc subscriptions setup.

Examples:
  asc subscriptions groups create --app "APP_ID" --reference-name "Premium"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			name := strings.TrimSpace(*referenceName)
			if name == "" {
				return d.RequiredFlag("--reference-name")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions groups create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.SubscriptionGroupCreateAttributes{
				ReferenceName: name,
			}

			resp, err := client.CreateSubscriptionGroup(requestCtx, resolvedAppID, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions groups create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func bindSubscriptionGroupIDAliases(fs *flag.FlagSet) {
	shared.BindFlagAlias(fs, "group-id", "id")
	shared.BindFlagAlias(fs, "group", "id")
	shared.BindFlagAlias(fs, "subscription-group", "id")
	shared.BindFlagAlias(fs, "subscription-group-id", "id")
}

// newSubscriptionsGroupsGetCommand returns the groups get subcommand.
func newSubscriptionsGroupsGetCommand(d *shared.Deps) *ffcli.Command {
	var opts []asc.SubscriptionGroupsOption

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		FlagSetName: "groups view",
		Name:        "view",
		ShortUsage:  "asc subscriptions groups view --id \"GROUP_ID\"",
		ShortHelp:   "View a subscription group by ID.",
		LongHelp: `View a subscription group by ID.

Examples:
  asc subscriptions groups view --id "GROUP_ID"
  asc subscriptions groups view --id "GROUP_ID" --localization-fields name,locale,state`,
		IDFlag:  "id",
		IDUsage: "Subscription group ID",
		IDType:  "subscriptionGroups",
		Deps:    d,
		Flags: func(fs *flag.FlagSet) func() error {
			bindSubscriptionGroupIDAliases(fs)
			include := fs.String("include", "", "Include relationships: subscriptions,subscriptionGroupLocalizations,versions")
			fields := fs.String("fields", "", "Group fields: referenceName,subscriptions,subscriptionGroupLocalizations,versions")
			versionFields := fs.String("version-fields", "", "Included version fields (comma-separated)")
			subscriptionFields := fs.String("subscription-fields", "", "Included subscription fields (comma-separated)")
			localizationFields := fs.String("localization-fields", "", "Included localization fields (comma-separated)")
			versionsLimit := fs.Int("versions-limit", 0, "Maximum included versions (1-50)")
			return func() error {
				if *versionsLimit != 0 && (*versionsLimit < 1 || *versionsLimit > 50) {
					return d.InvalidUsageError("subscriptions groups view: --versions-limit must be between 1 and 50")
				}
				includes, err := shared.NormalizeSelection(*include, []string{"subscriptions", "subscriptionGroupLocalizations", "versions"}, "--include")
				if err != nil {
					return d.UsageErr(fmt.Errorf("subscriptions groups view: %w", err))
				}
				groupFields, err := shared.NormalizeSelection(*fields, subscriptionGroupVersionGroupFields, "--fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("subscriptions groups view: %w", err))
				}
				includedVersionFields, err := shared.NormalizeSelection(*versionFields, subscriptionGroupVersionFields, "--version-fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("subscriptions groups view: %w", err))
				}
				includedSubscriptionFields, err := normalizeSelectionFlag(d, fs, *subscriptionFields, "--subscription-fields", subscriptionFieldsList())
				if err != nil {
					return err
				}
				includedLocalizationFields, err := normalizeSelectionFlag(d, fs, *localizationFields, "--localization-fields", subscriptionGroupLocalizationFieldsList())
				if err != nil {
					return err
				}
				opts = []asc.SubscriptionGroupsOption{
					asc.WithSubscriptionGroupsInclude(includes),
					asc.WithSubscriptionGroupsFields(groupFields),
					asc.WithSubscriptionGroupsVersionFields(includedVersionFields),
					asc.WithSubscriptionGroupsSubscriptionFields(includedSubscriptionFields),
					asc.WithSubscriptionGroupsLocalizationFields(includedLocalizationFields),
					asc.WithSubscriptionGroupsVersionsLimit(*versionsLimit),
				}
				return nil
			}
		},
		NotFoundHint: "--id takes a subscription group ID. List them with asc subscriptions groups list --app APP_ID --paginate --output json and use a data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetSubscriptionGroup(ctx, id, opts...)
		},
	})
}

// newSubscriptionsGroupsUpdateCommand returns the groups update subcommand.
func newSubscriptionsGroupsUpdateCommand(d *shared.Deps) *ffcli.Command {
	var attrs asc.SubscriptionGroupUpdateAttributes
	cmd := shared.BuildUpdateCommand(shared.WriteCommandConfig{
		Deps:        d,
		FlagSetName: "groups update",
		Name:        "update",
		ShortUsage:  "asc subscriptions groups update [flags]",
		ShortHelp:   "Update a subscription group.",
		LongHelp: `Update a subscription group.

Examples:
  asc subscriptions groups update --id "GROUP_ID" --reference-name "Premium"`,
		IDUsage: "Subscription group ID",
		IDType:  "subscriptionGroups",
		Fields: []shared.AttributeFlag{
			shared.OptionalStringFlag(&attrs.ReferenceName, "reference-name", "Reference name"),
		},
		Send: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.UpdateSubscriptionGroup(ctx, id, attrs)
		},
	})
	bindSubscriptionGroupIDAliases(cmd.FlagSet)
	return cmd
}

// newSubscriptionsGroupsDeleteCommand returns the groups delete subcommand.
func newSubscriptionsGroupsDeleteCommand(d *shared.Deps) *ffcli.Command {
	cmd := shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "groups delete",
		Name:        "delete",
		ShortUsage:  "asc subscriptions groups delete --id \"GROUP_ID\" --confirm",
		ShortHelp:   "Delete a subscription group.",
		LongHelp: `Delete a subscription group.

Examples:
  asc subscriptions groups delete --id "GROUP_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "Subscription group ID",
		IDType:  "subscriptionGroups",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteSubscriptionGroup(ctx, id)
		},
		Result: func(id string) any {
			return &asc.DeleteResult{ID: id, Deleted: true}
		},
	})
	bindSubscriptionGroupIDAliases(cmd.FlagSet)
	return cmd
}

// newSubscriptionsListCommand returns the subscriptions list subcommand.
func newSubscriptionsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	groupID := shared.BindResourceIDFlag(fs, "group-id", "subscriptionGroups", "Subscription group ID")
	shared.BindFlagAlias(fs, "group", "group-id")
	shared.BindFlagAlias(fs, "subscription-group", "group-id")
	shared.BindFlagAlias(fs, "subscription-group-id", "group-id")
	appID := shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID (or ASC_APP_ID env); lists subscriptions across all groups")
	fields := fs.String("fields", "", "Subscription fields (requires --group-id): "+strings.Join(subscriptionFieldsList(), ", "))
	versionFields := fs.String("version-fields", "", "Sparse fields for included subscriptionVersions")
	relatedFields := bindSubscriptionRelatedFieldFlags(fs)
	include := fs.String("include", "", "Include relationships (comma-separated, requires --group-id): "+strings.Join(subscriptionIncludeList(), ", "))
	versionsLimit := fs.Int("versions-limit", 0, "Maximum included versions (1-50)")
	shared.BindFlagAlias(fs, "version-limit", "versions-limit")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc subscriptions list (--group-id \"GROUP_ID\" | --app \"APP_ID\") [flags]",
		ShortHelp:  "List subscriptions in a group or app.",
		LongHelp: `List subscriptions in a group or across all groups in an app.

Use --app to read all groups. To select fields, include related resources,
or limit included versions, use --group-id instead.

Examples:
  asc subscriptions list --group-id "GROUP_ID"
  asc subscriptions list --group-id "GROUP_ID" --include versions --versions-limit 10
  asc subscriptions list --group-id "GROUP_ID" --include subscriptionLocalizations,appStoreReviewScreenshot
  asc subscriptions list --group-id "GROUP_ID" --fields name --localization-fields name,locale
  asc subscriptions list --group-id "GROUP_ID" --paginate
  asc subscriptions list --app "APP_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			groupFlags := append([]string{"fields", "version-fields", "include", "versions-limit"}, subscriptionRelatedFieldFlagNames()...)
			conflicts := append([]string{"app"}, groupFlags...)
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions list", 200, conflicts...); err != nil {
				return err
			}

			id := strings.TrimSpace(*groupID)
			appFlag := strings.TrimSpace(*appID)
			nextURL := strings.TrimSpace(*next)
			resolvedAppID := ""
			if appFlag != "" || (id == "" && nextURL == "") {
				resolvedAppID = d.ResolveAppID(*appID)
			}
			if id == "" && resolvedAppID == "" && nextURL == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --group-id or --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("")
			}
			if err := validateRelationshipLimit(d, "--versions-limit", *versionsLimit); err != nil {
				return err
			}
			if id != "" {
				resolvedAppID = ""
			}
			fieldValues, err := normalizeSelectionFlag(d, fs, *fields, "--fields", subscriptionFieldsList())
			if err != nil {
				return err
			}
			versionFieldValues, err := normalizeSelectionFlag(d, fs, *versionFields, "--version-fields", subscriptionVersionFieldsList())
			if err != nil {
				return err
			}
			relatedFieldValues, err := subscriptionRelatedFieldValues(d, fs, relatedFields)
			if err != nil {
				return err
			}
			includeValues, err := normalizeSelectionFlag(d, fs, *include, "--include", subscriptionIncludeList())
			if err != nil {
				return err
			}
			if resolvedAppID != "" {
				var selected []string
				for _, name := range groupFlags {
					if f := fs.Lookup(name); f.Value.String() != f.DefValue {
						selected = append(selected, "--"+name)
					}
				}
				if len(selected) > 0 {
					hint := "Selections with " + strings.Join(selected, ", ") + " require --group-id instead of --app. Find groups with asc subscriptions groups list --app APP_ID --paginate."
					return shared.WithJSONRecoveryHint(d.UsageError(hint), shared.JSONHint(hint))
				}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if resolvedAppID != "" {
				resp, err := listSubscriptionsForApp(requestCtx, client, resolvedAppID, *limit, true)
				if err != nil {
					return fmt.Errorf("subscriptions list: %w", err)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			if appFlag != "" {
				if _, err := requireSubscriptionSetupGroupInApp(requestCtx, d, client, appFlag, id); err != nil {
					return fmt.Errorf("subscriptions list: %w", err)
				}
			}

			withGroupIDRecovery := func(err error) error {
				if nextURL != "" {
					return err
				}
				return shared.WithNotFoundRecovery(withMissingAvailabilityHint(err), "--group-id", subscriptionGroupIDHint)
			}

			opts := []asc.SubscriptionsOption{
				asc.Limit[asc.SubscriptionsOption](*limit),
				asc.NextURL[asc.SubscriptionsOption](nextURL),
				asc.WithSubscriptionsFields(fieldValues),
				asc.WithSubscriptionsVersionFields(versionFieldValues),
				asc.WithSubscriptionsRelatedFields(relatedFieldValues),
				asc.WithSubscriptionsInclude(includeValues),
				asc.WithSubscriptionsVersionLimit(*versionsLimit),
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.SubscriptionsOption](200))
				firstPage, err := client.GetSubscriptions(requestCtx, id, paginateOpts...)
				if err != nil {
					return withGroupIDRecovery(fmt.Errorf("subscriptions list: failed to fetch: %w", err))
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetSubscriptions(ctx, id, asc.NextURL[asc.SubscriptionsOption](nextURL))
				})
				if err != nil {
					return withMissingAvailabilityHint(fmt.Errorf("subscriptions list: %w", err))
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetSubscriptions(requestCtx, id, opts...)
			if err != nil {
				return withGroupIDRecovery(fmt.Errorf("subscriptions list: failed to fetch: %w", err))
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func listSubscriptionsForApp(ctx context.Context, client *asc.Client, appID string, limit int, paginate bool) (*asc.SubscriptionsResponse, error) {
	pageLimit := limit
	if pageLimit == 0 {
		pageLimit = 200
	}
	groupsResp, err := client.GetSubscriptionGroups(ctx, appID, asc.Limit[asc.SubscriptionGroupsOption](pageLimit))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch groups: %w", err)
	}

	if paginate {
		paginatedGroups, err := asc.PaginateAll(ctx, groupsResp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionGroups(ctx, appID, asc.NextURL[asc.SubscriptionGroupsOption](nextURL))
		})
		if err != nil {
			return nil, fmt.Errorf("paginate groups: %w", err)
		}
		var ok bool
		groupsResp, ok = paginatedGroups.(*asc.SubscriptionGroupsResponse)
		if !ok {
			return nil, fmt.Errorf("unexpected groups response type %T", paginatedGroups)
		}
	}

	const subscriptionsListGroupConcurrency = 8

	groups := groupsResp.Data
	result := &asc.SubscriptionsResponse{Data: []asc.Resource[asc.SubscriptionAttributes]{}}
	if len(groups) == 0 {
		return result, nil
	}

	fetchGroup := func(groupCtx context.Context, groupID string) ([]asc.Resource[asc.SubscriptionAttributes], error) {
		subsResp, err := client.GetSubscriptions(groupCtx, groupID, asc.Limit[asc.SubscriptionsOption](pageLimit))
		if err != nil {
			return nil, fmt.Errorf("failed to fetch subscriptions for group %s: %w", groupID, err)
		}
		if paginate {
			paginatedSubs, err := asc.PaginateAll(groupCtx, subsResp, func(pageCtx context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return client.GetSubscriptions(pageCtx, groupID, asc.NextURL[asc.SubscriptionsOption](nextURL))
			})
			if err != nil {
				return nil, fmt.Errorf("paginate subscriptions for group %s: %w", groupID, err)
			}
			var ok bool
			subsResp, ok = paginatedSubs.(*asc.SubscriptionsResponse)
			if !ok {
				return nil, fmt.Errorf("unexpected subscriptions response type %T", paginatedSubs)
			}
		}
		return subsResp.Data, nil
	}

	if len(groups) == 1 {
		data, err := fetchGroup(ctx, groups[0].ID)
		if err != nil {
			return nil, err
		}
		result.Data = append(result.Data, data...)
		return result, nil
	}

	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	perGroup := make([][]asc.Resource[asc.SubscriptionAttributes], len(groups))
	errs := make([]error, len(groups))
	workers := min(len(groups), subscriptionsListGroupConcurrency)
	var nextIndex atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				if workCtx.Err() != nil {
					return
				}
				index := int(nextIndex.Add(1) - 1)
				if index >= len(groups) {
					return
				}
				data, err := fetchGroup(workCtx, groups[index].ID)
				if err != nil {
					errs[index] = err
					cancel()
					return
				}
				perGroup[index] = data
			}
		}()
	}
	wg.Wait()

	var firstErr error
	var canceledErr error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if !errors.Is(err, context.Canceled) {
			if firstErr == nil {
				firstErr = err
			}
		} else if canceledErr == nil {
			canceledErr = err
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	if canceledErr != nil {
		return nil, canceledErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, data := range perGroup {
		result.Data = append(result.Data, data...)
	}
	return result, nil
}

// newSubscriptionsCreateCommand returns the subscriptions create subcommand.
func newSubscriptionsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	groupID := shared.BindResourceIDFlag(fs, "group-id", "subscriptionGroups", "Subscription group ID")
	referenceName := fs.String("reference-name", "", "Reference name")
	productID := fs.String("product-id", "", "Product ID (e.g., com.example.sub)")
	reviewNote := fs.String("review-note", "", "Review note for App Review")
	subscriptionPeriod := fs.String("subscription-period", "", "Subscription period: "+strings.Join(subscriptionPeriodValues, ", "))
	var groupLevel optionalInt
	fs.Var(&groupLevel, "group-level", "Subscription ordering level (positive integer)")
	familySharable := fs.Bool("family-sharable", false, "Enable Family Sharing (cannot be undone)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc subscriptions create --group-id \"GROUP_ID\" --reference-name \"NAME\" --product-id \"PRODUCT_ID\" [flags]",
		ShortHelp:  "Create a subscription.",
		LongHelp: `Create a subscription.

Examples:
  asc subscriptions create --group-id "GROUP_ID" --reference-name "Monthly" --product-id "com.example.sub.monthly"
  asc subscriptions create --group-id "GROUP_ID" --reference-name "Monthly" --product-id "com.example.sub.monthly" --subscription-period ONE_MONTH
  asc subscriptions create --group-id "GROUP_ID" --reference-name "Family" --product-id "com.example.sub.family" --family-sharable
  asc subscriptions create --group-id "GROUP_ID" --reference-name "Yearly" --product-id "com.example.sub.yearly" --group-level 1 --review-note "Same paywall structure, design may differ"

To create it with its group, localizations, price, availability, and review
screenshot in one step, use asc subscriptions setup.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			group := strings.TrimSpace(*groupID)
			if group == "" {
				return d.RequiredFlag("--group-id")
			}

			name := strings.TrimSpace(*referenceName)
			if name == "" {
				return d.RequiredFlag("--reference-name")
			}

			product := strings.TrimSpace(*productID)
			if product == "" {
				return d.RequiredFlag("--product-id")
			}

			note := strings.TrimSpace(*reviewNote)
			if err := validateSubscriptionReviewFlags(d, fs, note, groupLevel); err != nil {
				return err
			}

			period, err := normalizeSubscriptionPeriod(*subscriptionPeriod, false)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.HelpErrorFor(err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.SubscriptionCreateAttributes{
				Name:       name,
				ProductID:  product,
				ReviewNote: note,
			}
			if period != "" {
				attrs.SubscriptionPeriod = string(period)
			}
			if groupLevel.IsSet() {
				level := groupLevel.Value()
				attrs.GroupLevel = &level
			}
			if *familySharable {
				val := true
				attrs.FamilySharable = &val
			}

			resp, err := client.CreateSubscription(requestCtx, group, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions create: failed to create: %w", err)
			}
			if strings.EqualFold(strings.TrimSpace(resp.Data.Attributes.State), "MISSING_METADATA") {
				fmt.Fprintln(d.IO.ErrOut, "Note: the subscription is MISSING_METADATA. To see what it still needs: asc validate subscriptions --app APP_ID")
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsGetCommand returns the subscriptions view subcommand.
func newSubscriptionsGetCommand(d *shared.Deps) *ffcli.Command {
	var (
		opts           []asc.SubscriptionOption
		appID          *string
		productIDGiven func() bool
	)

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "view",
		ShortUsage: "asc subscriptions view --id \"SUB_ID\"",
		ShortHelp:  "View a subscription by ID, product ID, or exact name.",
		LongHelp: `View a subscription by ID, product ID, or exact name.

A product ID or name needs --app (or ASC_APP_ID).

Examples:
  asc subscriptions view --id "SUB_ID"
  asc subscriptions view --id "com.example.monthly" --app "APP_ID"
  asc subscriptions view --id "SUB_ID" --include versions --versions-limit 10
  asc subscriptions view --id "SUB_ID" --include subscriptionLocalizations,appStoreReviewScreenshot
  asc subscriptions view --id "SUB_ID" --fields name --price-fields startDate,planType`,
		IDFlag:  "id",
		IDUsage: "Subscription ID, product ID, or exact current name",
		IDType:  "subscriptions",
		Deps:    d,
		Flags: func(fs *flag.FlagSet) func() error {
			shared.BindFlagAlias(fs, "subscription-id", "id")
			productIDGiven = shared.BindProductIDFlag(fs, "id")
			appID = fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env; required when --id uses a product ID or name)")
			fields := fs.String("fields", "", "Subscription fields: "+strings.Join(subscriptionFieldsList(), ", "))
			versionFields := fs.String("version-fields", "", "Sparse fields for included subscriptionVersions")
			relatedFields := bindSubscriptionRelatedFieldFlags(fs)
			include := fs.String("include", "", "Include relationships (comma-separated): "+strings.Join(subscriptionIncludeList(), ", "))
			versionsLimit := fs.Int("versions-limit", 0, "Maximum included versions (1-50)")
			shared.BindFlagAlias(fs, "version-limit", "versions-limit")
			return func() error {
				if err := validateRelationshipLimit(d, "--versions-limit", *versionsLimit); err != nil {
					return err
				}
				fieldValues, err := normalizeSelectionFlag(d, fs, *fields, "--fields", subscriptionFieldsList())
				if err != nil {
					return err
				}
				versionFieldValues, err := normalizeSelectionFlag(d, fs, *versionFields, "--version-fields", subscriptionVersionFieldsList())
				if err != nil {
					return err
				}
				relatedFieldValues, err := subscriptionRelatedFieldValues(d, fs, relatedFields)
				if err != nil {
					return err
				}
				includeValues, err := normalizeSelectionFlag(d, fs, *include, "--include", subscriptionIncludeList())
				if err != nil {
					return err
				}
				if productIDGiven() {
					if err := d.RequireAppForProductID(fs, "id", d.ResolveAppSelector(*appID).Value); err != nil {
						return err
					}
				} else if err := d.RequireAppForStableSelector(d.ResolveAppSelector(*appID).Value, fs.Lookup("id").Value.String(), "--id"); err != nil {
					return err
				}
				opts = []asc.SubscriptionOption{
					asc.WithSubscriptionFields(fieldValues),
					asc.WithSubscriptionIncludedVersionFields(versionFieldValues),
					asc.WithSubscriptionRelatedFields(relatedFieldValues),
					asc.WithSubscriptionInclude(includeValues),
					asc.WithSubscriptionVersionLimit(*versionsLimit),
				}
				return nil
			}
		},
		NotFoundHint: "--id takes the subscription's ID, product ID or exact name. Find it with asc subscriptions list --app APP_ID --paginate --output json and use its data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			appSelector := d.ResolveAppSelector(*appID)
			if productIDGiven() {
				resolved, err := shared.ResolveSubscriptionProductIDWithAppSelector(ctx, client, appSelector, id)
				if err != nil {
					return nil, err
				}
				id = resolved
			} else if shared.SelectorNeedsLookup(id) || appSelector.Source == shared.AppSelectorFromFlag {
				resolved, err := shared.ResolveSubscriptionIDWithAppSelector(ctx, client, appSelector, id)
				if err != nil {
					return nil, err
				}
				id = resolved
			}
			resp, err := client.GetSubscription(ctx, id, opts...)
			if err != nil {
				return nil, withMissingAvailabilityHint(err)
			}
			return resp, nil
		},
	})
}

// newSubscriptionsUpdateCommand returns the subscriptions update subcommand.
func newSubscriptionsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("update", flag.ExitOnError)

	subID := shared.BindResourceIDFlag(fs, "id", "subscriptions", "Subscription ID")
	shared.BindFlagAlias(fs, "subscription-id", "id")
	referenceName := fs.String("reference-name", "", "Reference name")
	reviewNote := fs.String("review-note", "", "Review note for App Review")
	subscriptionPeriod := fs.String("subscription-period", "", "Subscription period: "+strings.Join(subscriptionPeriodValues, ", "))
	var groupLevel optionalInt
	fs.Var(&groupLevel, "group-level", "Subscription ordering level (positive integer)")
	familySharable := fs.Bool("family-sharable", false, "Enable Family Sharing (cannot be undone)")
	marketSettings := shared.OnceCSVFlag(fs, "market-settings", "", "Markets (comma-separated): APP_STORE, APPLE_SCHOOL, APPLE_BUSINESS")
	shared.ReplacingListFlags(fs, "market-settings")
	multiSeatStatus := fs.String("multi-seat-status", "", "Multi-seat status: ENABLED, DISABLED (read the current value with asc subscriptions view --id SUB_ID --fields multiSeatStatus)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc subscriptions update [flags]",
		ShortHelp:  "Update a subscription.",
		LongHelp: `Update a subscription.

Examples:
  asc subscriptions update --id "SUB_ID" --reference-name "New Name"
  asc subscriptions update --id "SUB_ID" --review-note "Same paywall structure, design may differ"
  asc subscriptions update --id "SUB_ID" --subscription-period ONE_YEAR
  asc subscriptions update --id "SUB_ID" --group-level 3
  asc subscriptions update --id "SUB_ID" --family-sharable
  asc subscriptions update --id "SUB_ID" --market-settings APP_STORE,APPLE_BUSINESS`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*subID)
			if id == "" {
				return d.RequiredFlag("--id")
			}

			name := strings.TrimSpace(*referenceName)
			note := strings.TrimSpace(*reviewNote)
			visited := map[string]bool{}
			fs.Visit(func(f *flag.Flag) {
				visited[f.Name] = true
			})
			if err := validateSubscriptionReviewFlags(d, fs, note, groupLevel); err != nil {
				return err
			}
			markets, err := normalizeSelectionFlag(d, fs, strings.ToUpper(*marketSettings), "--market-settings", []string{"APP_STORE", "APPLE_SCHOOL", "APPLE_BUSINESS"})
			if err != nil {
				return err
			}
			seatStatus := strings.ToUpper(strings.TrimSpace(*multiSeatStatus))
			if visited["multi-seat-status"] {
				if seatStatus == "" {
					return d.InvalidUsageError("--multi-seat-status must not be empty")
				}
				if seatStatus != "ENABLED" && seatStatus != "DISABLED" {
					return d.InvalidUsageError("--multi-seat-status must be one of: ENABLED, DISABLED")
				}
			}
			period, err := normalizeSubscriptionPeriod(*subscriptionPeriod, false)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.HelpErrorFor(err)
			}

			if name == "" && note == "" && period == "" && !*familySharable && !groupLevel.IsSet() && len(markets) == 0 && seatStatus == "" {
				return d.UpdateFlagRequired(fs, referenceName, reviewNote, subscriptionPeriod, &groupLevel, familySharable, marketSettings, multiSeatStatus)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.SubscriptionUpdateAttributes{}
			if len(markets) > 0 {
				attrs.MarketSettings = &markets
			}
			if seatStatus != "" {
				attrs.MultiSeatStatus = &seatStatus
			}
			if name != "" {
				attrs.Name = &name
			}
			if note != "" {
				attrs.ReviewNote = &note
			}
			if period != "" {
				periodValue := string(period)
				attrs.SubscriptionPeriod = &periodValue
			}
			if *familySharable {
				val := true
				attrs.FamilySharable = &val
			}
			if groupLevel.IsSet() {
				level := groupLevel.Value()
				attrs.GroupLevel = &level
			}

			resp, err := client.UpdateSubscription(requestCtx, id, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func validateSubscriptionReviewFlags(d *shared.Deps, fs *flag.FlagSet, reviewNote string, groupLevel optionalInt) error {
	reviewNoteSet := shared.FlagProvided(fs, "review-note")
	if reviewNoteSet && reviewNote == "" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --review-note cannot be empty")
		return flag.ErrHelp
	}
	if message := validation.ProductReviewNoteOverLimit("--review-note", reviewNote); message != "" {
		return d.InvalidUsageError(message)
	}
	if groupLevel.IsSet() && groupLevel.Value() <= 0 {
		fmt.Fprintln(d.IO.ErrOut, "Error: --group-level must be a positive integer")
		return flag.ErrHelp
	}
	return nil
}

type optionalInt struct {
	set   bool
	value int
}

func (i *optionalInt) Set(value string) error {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("must be an integer")
	}
	i.value = parsed
	i.set = true
	return nil
}

func (i *optionalInt) String() string {
	if !i.set {
		return ""
	}
	return strconv.Itoa(i.value)
}

func (i optionalInt) IsSet() bool {
	return i.set
}

func (i optionalInt) Value() int {
	return i.value
}

// newSubscriptionsDeleteCommand returns the subscriptions delete subcommand.
func newSubscriptionsDeleteCommand(d *shared.Deps) *ffcli.Command {
	cmd := shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:       d,
		Name:       "delete",
		ShortUsage: "asc subscriptions delete --id \"SUB_ID\" --confirm",
		ShortHelp:  "Delete a subscription.",
		LongHelp: `Delete a subscription.

Examples:
  asc subscriptions delete --id "SUB_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "Subscription ID",
		IDType:  "subscriptions",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return shared.WithDeleteRefusalHint(client.DeleteSubscription(ctx, id),
				"Look at its state and versions with asc subscriptions view --id SUB_ID and asc subscriptions versions list --subscription-id SUB_ID. To stop selling an approved subscription instead, see asc web subscriptions availability remove-from-sale --help.")
		},
		Result: func(id string) any {
			return &asc.DeleteResult{ID: id, Deleted: true}
		},
	})
	shared.BindFlagAlias(cmd.FlagSet, "subscription-id", "id")
	return cmd
}

var subscriptionPriceListIncludes = []string{"territory", "subscriptionPricePoint", "additionalPriceTiers"}

type subscriptionPriceListIncludeError struct{ error }

func (e subscriptionPriceListIncludeError) Unwrap() error { return e.error }

type subscriptionPriceListResolvedConflict struct {
	error
	flagName string
}

func (e subscriptionPriceListResolvedConflict) Unwrap() error { return e.error }

const subscriptionGroupIDHint = "--group-id takes a subscription group ID. List them with asc subscriptions groups list --app APP_ID --paginate --output json and use data[].id, or list every subscription for the app with asc subscriptions list --app APP_ID."

const subscriptionPriceListIDHint = "--subscription-id (or --id) takes the subscription's ID, product ID or exact name. Find it with asc subscriptions list --app APP_ID --paginate --output json and use its data[].id. If the value is a price point ID, filter by it instead: asc subscriptions pricing prices list --subscription-id SUB_ID --price-point-id PRICE_POINT_ID."

const subscriptionPriceListPricePointIDHint = "pass it with --price-point-id: asc subscriptions pricing prices list --subscription-id SUB_ID --price-point-id PRICE_POINT_ID"

// isSubscriptionPricePointID reports whether value is a base64-encoded JSON
// object, the shape of App Store Connect subscription price point IDs.
func isSubscriptionPricePointID(value string) bool {
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		decoded, err := encoding.DecodeString(value)
		if err != nil {
			continue
		}
		var object map[string]json.RawMessage
		return json.Unmarshal(decoded, &object) == nil && object != nil
	}
	return false
}

// PriceListRecoveryHint returns recovery guidance for a subscription price-list validation error.
func PriceListRecoveryHint(err error) string {
	if conflict, ok := errors.AsType[subscriptionPriceListResolvedConflict](err); ok {
		return fmt.Sprintf("Keep --resolved for effective prices (which already return each territory's current price, proceeds, and currency) and omit %s. To use %s on individual price records, omit --resolved.", conflict.flagName, conflict.flagName)
	}
	if _, ok := errors.AsType[subscriptionPriceListIncludeError](err); ok {
		return "Pass a comma-separated --include list using " + strings.Join(subscriptionPriceListIncludes, ", ") + ", or omit --include."
	}
	return ""
}

func priceListResolvedConflictError(d *shared.Deps, flagName string) error {
	conflict := subscriptionPriceListResolvedConflict{
		error:    d.InvalidUsageErrorf("--resolved cannot be combined with %s", flagName),
		flagName: flagName,
	}
	d.PrintHint(PriceListRecoveryHint(conflict))
	return shared.WithDiagnostic(conflict, shared.DiagnosticConflictingInput, flagName)
}

func priceListSelectionUsageError(d *shared.Deps, name string, allowed []string, err error) error {
	flagName := "--" + name
	return shared.WithDiagnostic(
		shared.WithJSONRecoveryHint(
			d.UsageErr(err),
			shared.JSONHint(fmt.Sprintf("Pass a comma-separated %s list from: %s.", flagName, strings.Join(allowed, ", "))),
		),
		shared.DiagnosticInvalidInput,
		flagName,
	)
}

// newSubscriptionsPricesListCommand returns the subscriptions prices list subcommand.
func newSubscriptionsPricesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("prices list", flag.ExitOnError)

	subID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	shared.BindFlagAlias(fs, "id", "subscription-id")
	appID := addSubscriptionLookupAppFlag(fs)
	planType := fs.String("plan-type", "", "Filter by plan type: MONTHLY or UPFRONT")
	territory := fs.String("territory", "", "Filter by territories (comma-separated; accepts alpha-2, alpha-3, or exact English country name; e.g., US, USA, United States)")
	shared.BindFlagAlias(fs, "territories", "territory")
	pricePointIDs := fs.String("price-point-id", "", "Filter by subscription price point IDs (comma-separated)")
	fields := fs.String("fields", "", "Subscription price fields (comma-separated: "+strings.Join(subscriptionPriceFieldsList(), ", ")+")")
	territoryFields := fs.String("territory-fields", "", "Included territory fields (comma-separated): currency")
	pricePointFields := fs.String("price-point-fields", "", "Included subscription price point fields (comma-separated: "+strings.Join(subscriptionPricePointFieldsList(), ", ")+")")
	priceTierFields := fs.String("price-tier-fields", "", "Included subscription price tier fields (comma-separated): minQuantity, subscriptionPricePoint")
	additionalTiersLimit := fs.Int("additional-price-tiers-limit", 0, "Maximum included additional price tiers (1-50)")
	include := fs.String("include", "", "Relationships to include (comma-separated): "+strings.Join(subscriptionPriceListIncludes, ", "))
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	recordFlags := []string{"price-point-id", "fields", "territory-fields", "price-point-fields", "price-tier-fields", "additional-price-tiers-limit", "include"}
	resolved := fs.Bool("resolved", false, "Current price, proceeds, and currency per territory. Omit --next, --"+strings.Join(recordFlags, ", --"))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc subscriptions prices list --subscription-id \"SUB_ID\" [flags]",
		ShortHelp:  "List prices for a subscription.",
		LongHelp: `List prices for a subscription.

Use --plan-type to filter by MONTHLY or UPFRONT billing plan prices.
Use --territory to filter by one or more comma-separated territories. With
--resolved, each territory's current price includes proceeds and currency.

For individual records, omit --resolved. Filter by ID with --price-point-id.
Select fields with --fields, --price-point-fields, --price-tier-fields, or
--territory-fields. Related resources are included automatically when needed.

Examples:
  asc subscriptions prices list --subscription-id "SUB_ID"
  asc subscriptions prices list --subscription-id "SUB_ID" --paginate
  asc subscriptions prices list --subscription-id "SUB_ID" --resolved
  asc subscriptions prices list --subscription-id "SUB_ID" --resolved --territory USA,GBR
  asc subscriptions prices list --subscription-id "SUB_ID" --plan-type MONTHLY
  asc subscriptions prices list --subscription-id "SUB_ID" --price-point-id "PRICE_POINT_ID" --include subscriptionPricePoint --price-point-fields customerPrice`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions prices list", 200, recordFlags...); err != nil {
				return err
			}
			if *resolved && strings.TrimSpace(*next) != "" {
				return priceListResolvedConflictError(d, "--next")
			}
			if *resolved {
				for _, name := range recordFlags {
					if shared.FlagProvided(fs, name) {
						return priceListResolvedConflictError(d, "--"+name)
					}
				}
			}

			id := strings.TrimSpace(*subID)
			if id == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--subscription-id")
			}
			if isSubscriptionPricePointID(id) {
				return shared.WithJSONRecoveryHint(d.InvalidInputError("invalid value for --subscription-id: the value looks like a subscription price point ID; "+subscriptionPriceListPricePointIDHint), "If the --subscription-id value is a subscription price point ID, "+subscriptionPriceListPricePointIDHint+".")
			}

			var planTypeFilter asc.SubscriptionPlanType
			planTypeProvided := shared.FlagProvided(fs, "plan-type")
			if planTypeProvided {
				if strings.TrimSpace(*planType) == "" {
					return shared.WithDiagnostic(
						shared.WithJSONRecoveryHint(d.InvalidUsageError("invalid value for --plan-type: cannot be empty"), "Pass MONTHLY or UPFRONT for --plan-type."),
						shared.DiagnosticInvalidInput,
						"--plan-type",
					)
				}
				normalized, err := normalizeSubscriptionPlanType(*planType)
				if err != nil {
					return shared.WithDiagnostic(
						shared.WithJSONRecoveryHint(d.UsageErr(err), "Pass MONTHLY or UPFRONT for --plan-type."),
						shared.DiagnosticInvalidInput,
						"--plan-type",
					)
				}
				planTypeFilter = normalized
			}

			selectedTerritories, err := normalizeOptionalTerritoryFilter(fs, *territory)
			if err != nil {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(d.UsageErr(err), "Pass comma-separated territories for --territory as alpha-2 or alpha-3 codes or exact English country names, such as US, USA, or United States."),
					shared.DiagnosticInvalidInput,
					"--territory",
				)
			}
			territoryFilter := strings.Join(selectedTerritories, ",")

			selectedPricePointIDs, err := normalizeOptionalCSVFilter(fs, "price-point-id", *pricePointIDs, false)
			if err != nil {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(d.UsageErr(err), "Pass non-empty comma-separated price point IDs for --price-point-id."),
					shared.DiagnosticInvalidInput,
					"--price-point-id",
				)
			}
			priceFieldsAllowed := subscriptionPriceFieldsList()
			selectedPriceFields, err := normalizeOptionalSelection(fs, "fields", *fields, priceFieldsAllowed)
			if err != nil {
				return priceListSelectionUsageError(d, "fields", priceFieldsAllowed, err)
			}
			territoryFieldsAllowed := []string{"currency"}
			selectedTerritoryFields, err := normalizeOptionalSelection(fs, "territory-fields", *territoryFields, territoryFieldsAllowed)
			if err != nil {
				return priceListSelectionUsageError(d, "territory-fields", territoryFieldsAllowed, err)
			}
			pricePointFieldsAllowed := subscriptionPricePointFieldsList()
			selectedPricePointFields, err := normalizeOptionalSelection(fs, "price-point-fields", *pricePointFields, pricePointFieldsAllowed)
			if err != nil {
				return priceListSelectionUsageError(d, "price-point-fields", pricePointFieldsAllowed, err)
			}
			priceTierFieldsAllowed := []string{"minQuantity", "subscriptionPricePoint"}
			selectedTierFields, err := normalizeOptionalSelection(fs, "price-tier-fields", *priceTierFields, priceTierFieldsAllowed)
			if err != nil {
				return priceListSelectionUsageError(d, "price-tier-fields", priceTierFieldsAllowed, err)
			}
			if shared.FlagProvided(fs, "additional-price-tiers-limit") && (*additionalTiersLimit < 1 || *additionalTiersLimit > 50) {
				return shared.WithDiagnostic(
					shared.WithJSONRecoveryHint(d.InvalidUsageError("--additional-price-tiers-limit must be between 1 and 50"), "Pass an integer between 1 and 50 for --additional-price-tiers-limit."),
					shared.DiagnosticInvalidInput,
					"--additional-price-tiers-limit",
				)
			}
			selectedIncludes, err := normalizeOptionalSelection(fs, "include", *include, subscriptionPriceListIncludes)
			if err != nil {
				return shared.WithDiagnostic(subscriptionPriceListIncludeError{d.UsageErr(err)}, shared.DiagnosticInvalidInput, "--include")
			}
			if slices.Contains(selectedPriceFields, "territory") || len(selectedTerritoryFields) != 0 {
				selectedIncludes = appendIncludeForFields(selectedIncludes, []string{"territory"}, "territory")
			}
			if slices.Contains(selectedPriceFields, "subscriptionPricePoint") || len(selectedPricePointFields) != 0 {
				selectedIncludes = appendIncludeForFields(selectedIncludes, []string{"subscriptionPricePoint"}, "subscriptionPricePoint")
			}
			if slices.Contains(selectedPriceFields, "additionalPriceTiers") || len(selectedTierFields) > 0 || *additionalTiersLimit > 0 {
				selectedIncludes = appendIncludeForFields(selectedIncludes, []string{"additionalPriceTiers"}, "additionalPriceTiers")
			}
			if len(selectedPriceFields) > 0 {
				for _, relationship := range selectedIncludes {
					if !slices.Contains(selectedPriceFields, relationship) {
						selectedPriceFields = append(selectedPriceFields, relationship)
					}
				}
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions prices list: %w", err)
			}

			if strings.TrimSpace(*next) == "" {
				id, err = resolveSubscriptionReadIDWithTimeout(ctx, d, client, *appID, id)
				if err != nil {
					return err
				}
			}

			withIDRecovery := func(err error) error {
				if strings.TrimSpace(*next) != "" {
					return err
				}
				return shared.WithNotFoundRecovery(err, "--subscription-id", subscriptionPriceListIDHint)
			}

			if *resolved {
				resp, err := fetchResolvedSubscriptionPrices(ctx, d, client, id, *limit, *next, subscriptionPricingToday(d), planTypeFilter, territoryFilter)
				if unreadable, ok := errors.AsType[*shared.UnreadablePricesError](err); ok {
					resp.Unreadable, err = unreadable.IDs, nil
				}
				if err != nil {
					return withIDRecovery(fmt.Errorf("subscriptions prices list: failed to resolve: %w", err))
				}
				if resp.Scheduled > 0 {
					fmt.Fprintf(d.IO.ErrOut, "Note: --resolved shows today's prices; %d scheduled price(s), the first from %s, are left out. To see them, pass --include subscriptionPricePoint --paginate instead of --resolved.\n", resp.Scheduled, resp.FirstScheduled)
				}
				return d.PrintResolvedPrices(resp, *output.Output, *output.Pretty)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			nextURL := strings.TrimSpace(*next)
			if nextURL != "" && (planTypeFilter != "" || territoryFilter != "") {
				nextURL, err = mergeSubscriptionPricesListFilters(nextURL, planTypeFilter, territoryFilter)
				if err != nil {
					return fmt.Errorf("subscriptions prices list: %w", err)
				}
			}
			opts := []asc.SubscriptionPricesOption{
				asc.Limit[asc.SubscriptionPricesOption](*limit),
				asc.NextURL[asc.SubscriptionPricesOption](nextURL),
				asc.WithSubscriptionPricesPricePointIDs(selectedPricePointIDs),
				asc.WithSubscriptionPricesFields(selectedPriceFields),
				asc.WithSubscriptionPricesTerritoryFields(selectedTerritoryFields),
				asc.WithSubscriptionPricesPricePointFields(selectedPricePointFields),
				asc.WithSubscriptionPricesInclude(selectedIncludes),
				asc.WithSubscriptionPricesTierFields(selectedTierFields),
				asc.WithSubscriptionPricesAdditionalTiersLimit(*additionalTiersLimit),
			}
			if planTypeFilter != "" && nextURL == "" {
				opts = append(opts, asc.WithSubscriptionPricesPlanType(planTypeFilter))
			}
			if territoryFilter != "" && nextURL == "" {
				opts = append(opts, asc.WithSubscriptionPricesTerritory(territoryFilter))
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.SubscriptionPricesOption](200))
				firstPage, err := client.GetSubscriptionPrices(requestCtx, id, paginateOpts...)
				if err != nil {
					return withIDRecovery(fmt.Errorf("subscriptions prices list: failed to fetch: %w", err))
				}

				additions := url.Values{}
				setSubscriptionPricesCSVQuery(additions, "fields[subscriptionPriceTiers]", selectedTierFields)
				if *additionalTiersLimit > 0 {
					additions.Set("limit[additionalPriceTiers]", strconv.Itoa(*additionalTiersLimit))
				}
				if nextURL != "" {
					parsed, _ := url.Parse(nextURL) // validated by ValidatePaginationFlags
					saved := parsed.Query()
					for _, key := range []string{
						"filter[planType]", "filter[territory]", "filter[subscriptionPricePoint]",
						"fields[subscriptionPrices]", "fields[territories]", "fields[subscriptionPricePoints]",
						"fields[subscriptionPriceTiers]", "include", "limit[additionalPriceTiers]",
					} {
						if saved.Has(key) {
							additions[key] = saved[key]
						}
					}
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					nextURL, err := mergeSubscriptionPricesListQuery(
						nextURL,
						planTypeFilter,
						territoryFilter,
						selectedPricePointIDs,
						selectedPriceFields,
						selectedTerritoryFields,
						selectedPricePointFields,
						selectedIncludes,
					)
					if err != nil {
						return nil, err
					}
					nextURL, err = mergeSubscriptionPricesNextQuery(nextURL, additions)
					if err != nil {
						return nil, err
					}
					return client.GetSubscriptionPrices(ctx, id, asc.NextURL[asc.SubscriptionPricesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("subscriptions prices list: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetSubscriptionPrices(requestCtx, id, opts...)
			if err != nil {
				return withIDRecovery(fmt.Errorf("subscriptions prices list: failed to fetch: %w", err))
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func mergeSubscriptionPricesListFilters(next string, planType asc.SubscriptionPlanType, territory string) (string, error) {
	return mergeSubscriptionPricesListQuery(next, planType, territory, nil, nil, nil, nil, nil)
}

func mergeSubscriptionPricesListQuery(
	next string,
	planType asc.SubscriptionPlanType,
	territory string,
	pricePointIDs, priceFields, territoryFields, pricePointFields, include []string,
) (string, error) {
	if planType == "" && strings.TrimSpace(territory) == "" {
		if len(pricePointIDs) == 0 && len(priceFields) == 0 && len(territoryFields) == 0 && len(pricePointFields) == 0 && len(include) == 0 {
			return next, nil
		}
	}

	additions := url.Values{}
	if planType != "" {
		additions.Set("filter[planType]", string(planType))
	}
	if strings.TrimSpace(territory) != "" {
		additions.Set("filter[territory]", strings.ToUpper(strings.TrimSpace(territory)))
	}
	setSubscriptionPricesCSVQuery(additions, "filter[subscriptionPricePoint]", pricePointIDs)
	setSubscriptionPricesCSVQuery(additions, "fields[subscriptionPrices]", priceFields)
	setSubscriptionPricesCSVQuery(additions, "fields[territories]", territoryFields)
	setSubscriptionPricesCSVQuery(additions, "fields[subscriptionPricePoints]", pricePointFields)
	setSubscriptionPricesCSVQuery(additions, "include", include)

	return mergeSubscriptionPricesNextQuery(next, additions)
}

func setSubscriptionPricesCSVQuery(values url.Values, key string, items []string) {
	items = shared.SplitCSV(strings.Join(items, ","))
	if len(items) == 0 {
		return
	}
	values.Set(key, strings.Join(items, ","))
}

func mergeSubscriptionPricesNextQuery(next string, additions url.Values) (string, error) {
	next = strings.TrimSpace(next)
	if next == "" {
		return "", nil
	}

	parsed, err := url.Parse(next)
	if err != nil {
		return "", err
	}
	if parsed.IsAbs() || parsed.Host != "" {
		return shared.MergeNextURLQuery(next, additions)
	}

	query := parsed.Query()
	for key, values := range additions {
		query.Del(key)
		for _, value := range values {
			value = strings.TrimSpace(value)
			if value != "" {
				query.Add(key, value)
			}
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

type subscriptionPriceRelationshipData struct {
	SubscriptionPricePoint *asc.Relationship `json:"subscriptionPricePoint"`
	Territory              *asc.Relationship `json:"territory"`
}

type subscriptionPriceCurrentEvidence struct {
	datedPricePointID               string
	hasDatedPricePoint              bool
	hasDistinctDatedPricePoint      bool
	undatedUnpreservedPricePointID  string
	hasUndatedUnpreservedPricePoint bool
	ambiguous                       bool
}

func (e *subscriptionPriceCurrentEvidence) observe(startDate string, preserved bool, pricePointID string) {
	if pricePointID == "" {
		return
	}
	if startDate == "" {
		if preserved {
			return
		}
		if e.hasUndatedUnpreservedPricePoint && e.undatedUnpreservedPricePointID != pricePointID {
			e.ambiguous = true
		}
		e.undatedUnpreservedPricePointID = pricePointID
		e.hasUndatedUnpreservedPricePoint = true
		if e.hasDatedPricePoint && (e.datedPricePointID != pricePointID || e.hasDistinctDatedPricePoint) {
			e.ambiguous = true
		}
		return
	}
	if e.hasUndatedUnpreservedPricePoint && e.undatedUnpreservedPricePointID != pricePointID {
		e.ambiguous = true
	}
	if e.hasDatedPricePoint && e.datedPricePointID != pricePointID {
		e.hasDistinctDatedPricePoint = true
		if e.hasUndatedUnpreservedPricePoint {
			e.ambiguous = true
		}
	}
	if !e.hasDatedPricePoint {
		e.datedPricePointID = pricePointID
		e.hasDatedPricePoint = true
	}
}

func findMatchingSubscriptionPrice(ctx context.Context, d *shared.Deps, client *asc.Client, subID, pricePointID, territoryID string, attrs asc.SubscriptionPriceCreateAttributes, tiers ...asc.ProposedSubscriptionPriceTier) (*asc.SubscriptionPriceResponse, error) {
	pricePointID = strings.TrimSpace(pricePointID)
	territoryID = strings.ToUpper(strings.TrimSpace(territoryID))

	opts := []asc.SubscriptionPricesOption{
		asc.Limit[asc.SubscriptionPricesOption](200),
		asc.WithSubscriptionPricesInclude([]string{"subscriptionPricePoint", "territory", "additionalPriceTiers"}),
	}
	if territoryID != "" {
		opts = append(opts, asc.WithSubscriptionPricesTerritory(territoryID))
	}
	if attrs.PlanType != "" {
		opts = append(opts, asc.WithSubscriptionPricesPlanType(attrs.PlanType))
	}

	var count priceCollectionCount
	var nextGuard asc.NextPageGuard
	guardedTerritories := map[string]bool{}
	immediate := strings.TrimSpace(attrs.StartDate) == ""
	today := subscriptionPricingToday(d)
	targetTerritory := territoryID
	targetPlan := attrs.PlanType
	if targetPlan == "" {
		targetPlan = asc.SubscriptionPlanTypeUpfront
	}
	currentPrices := map[string]asc.Resource[asc.SubscriptionPriceAttributes]{}
	ambiguousTerritories := map[string]bool{}
	currentEvidence := map[string]*subscriptionPriceCurrentEvidence{}
	var candidates []asc.Resource[asc.SubscriptionPriceAttributes]
	match := func(price asc.Resource[asc.SubscriptionPriceAttributes]) (*asc.SubscriptionPriceResponse, error) {
		target := attrs
		if immediate {
			target.StartDate = price.Attributes.StartDate
		}
		if !subscriptionPriceMatchesTarget(price, pricePointID, territoryID, target) {
			return nil, nil
		}
		if tiers != nil {
			matches, err := subscriptionPriceTiersMatch(ctx, d, client, price.ID, tiers)
			if err != nil || !matches {
				return nil, err
			}
		}
		return &asc.SubscriptionPriceResponse{Data: price}, nil
	}
	for {
		requestCtx, cancel := d.Timeout(ctx)
		resp, err := client.GetSubscriptionPrices(requestCtx, subID, opts...)
		cancel()
		if err != nil {
			return nil, err
		}

		if err := checkPriceCollectionPage(&count, resp, "price", asc.ResourceTypeSubscriptionPrices); err != nil {
			return nil, err
		}
		for _, price := range resp.Data {
			if tiers == nil && subscriptionPriceRequiresTierIntent(price) {
				guardedTerritories[verifiedSubscriptionPriceTerritory(price.Relationships)] = true
			}
			if immediate {
				priceTerritory := verifiedSubscriptionPriceTerritory(price.Relationships)
				if targetTerritory == "" && extractSubscriptionPricePointID(price) == pricePointID {
					targetTerritory = priceTerritory
				}
				plan := price.Attributes.PlanType
				if plan == "" {
					plan = asc.SubscriptionPlanTypeUpfront
				}
				if plan != targetPlan || (targetTerritory != "" && priceTerritory != "" && priceTerritory != targetTerritory) {
					continue
				}
				startDate := strings.TrimSpace(price.Attributes.StartDate)
				if startDate != "" {
					start, err := time.Parse(equalizeDateLayout, startDate)
					if err != nil {
						return nil, fmt.Errorf("invalid start date for subscription price %q: %w", price.ID, err)
					}
					if !shared.PriceActiveOn(&start, nil, today) {
						continue
					}
				}
				if priceTerritory == "" {
					if tiers == nil && subscriptionPriceRequiresTierIntent(price) {
						return nil, errSubscriptionPriceTierIntentRequired
					}
					return nil, fmt.Errorf("subscription price %q has an unverified territory", price.ID)
				}
				evidence := currentEvidence[priceTerritory]
				if evidence == nil {
					evidence = &subscriptionPriceCurrentEvidence{}
					currentEvidence[priceTerritory] = evidence
				}
				pricePoint := extractSubscriptionPricePointID(price)
				evidence.observe(startDate, price.Attributes.Preserved, pricePoint)
				if extractSubscriptionPricePointID(price) == pricePointID {
					candidates = append(candidates, price)
				}
				previous, exists := currentPrices[priceTerritory]
				previousStart := strings.TrimSpace(previous.Attributes.StartDate)
				if !exists || startDate > previousStart || (startDate == previousStart && previous.Attributes.Preserved && !price.Attributes.Preserved) {
					currentPrices[priceTerritory] = price
					delete(ambiguousTerritories, priceTerritory)
				} else if startDate == previousStart && price.Attributes.Preserved == previous.Attributes.Preserved &&
					(tiers != nil || extractSubscriptionPricePointID(price) != extractSubscriptionPricePointID(previous)) {
					ambiguousTerritories[priceTerritory] = true
				}
				continue
			}
			if result, err := match(price); err != nil || result != nil {
				return result, err
			}
		}

		next := strings.TrimSpace(resp.Links.Next)
		if next == "" {
			for priceTerritory, evidence := range currentEvidence {
				if evidence.ambiguous {
					ambiguousTerritories[priceTerritory] = true
				}
			}
			if len(ambiguousTerritories) > 0 && targetTerritory == "" {
				pointCtx, cancel := d.Timeout(ctx)
				point, err := client.GetSubscriptionPricePoint(pointCtx, url.PathEscape(pricePointID), asc.WithSubscriptionPricePointInclude([]string{"territory"}))
				cancel()
				if err != nil {
					return nil, fmt.Errorf("resolve territory for price point %q: %w", pricePointID, err)
				}
				targetTerritory = verifiedSubscriptionPriceTerritory(point.Data.Relationships)
				if point.Data.Type != asc.ResourceTypeSubscriptionPricePoints || point.Data.ID != pricePointID || targetTerritory == "" {
					return nil, fmt.Errorf("price point %q has an unverified territory", pricePointID)
				}
			}
			if ambiguousTerritories[targetTerritory] {
				const recovery = "Inspect the full schedule with asc subscriptions pricing prices list --subscription-id SUBSCRIPTION_ID --territory TERRITORY --paginate. Verify the price for new subscribers in App Store Connect before changing prices. Use --start-date only when you intend to schedule a future change."
				ambiguous := shared.NewValidationError(fmt.Errorf("subscription %s has ambiguous current prices for %s", subID, targetTerritory))
				return nil, shared.WithRecoveryHints(shared.WithDiagnostic(ambiguous, shared.DiagnosticStateNotReady, ""), recovery, recovery)
			}
			for _, price := range candidates {
				current := currentPrices[verifiedSubscriptionPriceTerritory(price.Relationships)]
				if strings.TrimSpace(price.Attributes.StartDate) != strings.TrimSpace(current.Attributes.StartDate) ||
					extractSubscriptionPricePointID(price) != extractSubscriptionPricePointID(current) {
					continue
				}
				if result, err := match(price); err != nil || result != nil {
					return result, err
				}
			}
			if len(guardedTerritories) > 0 {
				if territoryID != "" || guardedTerritories[""] {
					return nil, errSubscriptionPriceTierIntentRequired
				}
				pointCtx, cancel := d.Timeout(ctx)
				point, err := client.GetSubscriptionPricePoint(pointCtx, url.PathEscape(pricePointID), asc.WithSubscriptionPricePointInclude([]string{"territory"}))
				cancel()
				if err != nil {
					return nil, fmt.Errorf("resolve territory for price point %q: %w", pricePointID, err)
				}
				resolved := verifiedSubscriptionPriceTerritory(point.Data.Relationships)
				if point.Data.Type != asc.ResourceTypeSubscriptionPricePoints || point.Data.ID != pricePointID || resolved == "" || guardedTerritories[resolved] {
					return nil, errSubscriptionPriceTierIntentRequired
				}
			}
			return nil, nil
		}
		canonical, err := client.ValidateNoRedirectReadContinuationQuery(ctx, next, "/v1/subscriptions/"+url.PathEscape(subID)+"/prices", url.Values{
			"filter[planType]": {string(attrs.PlanType)}, "filter[territory]": {territoryID},
		})
		if err != nil {
			return nil, err
		}
		nextURL, err := mergeSubscriptionPricesListQuery(canonical, attrs.PlanType, territoryID, nil, nil, nil, nil, []string{"subscriptionPricePoint", "territory", "additionalPriceTiers"})
		if err != nil {
			return nil, err
		}
		if nextGuard.Repeats(nextURL) {
			return nil, asc.ErrRepeatedPaginationURL
		}
		opts = []asc.SubscriptionPricesOption{asc.NextURL[asc.SubscriptionPricesOption](nextURL)}
	}
}

func subscriptionPriceMatchesTarget(price asc.Resource[asc.SubscriptionPriceAttributes], pricePointID, territoryID string, attrs asc.SubscriptionPriceCreateAttributes) bool {
	if strings.TrimSpace(pricePointID) == "" {
		return false
	}

	var relationships subscriptionPriceRelationshipData
	if len(price.Relationships) > 0 {
		if err := json.Unmarshal(price.Relationships, &relationships); err != nil {
			return false
		}
	}
	if relationships.SubscriptionPricePoint == nil || relationships.SubscriptionPricePoint.Data.ID != pricePointID {
		return false
	}

	actualTerritory := ""
	if relationships.Territory != nil {
		actualTerritory = strings.ToUpper(strings.TrimSpace(relationships.Territory.Data.ID))
	}
	if territoryID != "" && territoryID != actualTerritory {
		return false
	}

	if strings.TrimSpace(price.Attributes.StartDate) != strings.TrimSpace(attrs.StartDate) {
		return false
	}
	targetPreserved := attrs.Preserved != nil && *attrs.Preserved
	if price.Attributes.Preserved != targetPreserved {
		return false
	}
	targetPlanType := attrs.PlanType
	if targetPlanType == "" {
		targetPlanType = asc.SubscriptionPlanTypeUpfront
	}
	actualPlanType := price.Attributes.PlanType
	if actualPlanType == "" {
		actualPlanType = asc.SubscriptionPlanTypeUpfront
	}
	if actualPlanType != targetPlanType {
		return false
	}

	return true
}

// newSubscriptionsPricesAddCommand returns the subscriptions prices add subcommand.
func newSubscriptionsPricesAddCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("prices add", flag.ExitOnError)

	subID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := fs.String("app", "", subscriptionLookupAppUsage)
	pricePointID := shared.BindResourceIDFlag(fs, "price-point", "subscriptionPricePoints", "Subscription price point ID")
	tier := fs.Int("tier", 0, "Pricing tier number (mutually exclusive with --price-point and --price)")
	price := fs.String("price", "", "Customer price to select price point (mutually exclusive with --price-point and --tier)")
	territory := fs.String("territory", "", "Territory input (accepts alpha-2, alpha-3, or exact English country name; e.g., US, USA, United States)")
	additionalTiers := fs.String("additional-price-tiers", "", "JSON file of additional tiers [{minQuantity, subscriptionPricePointId}]; [] selects a single-tier price")
	startDate := fs.String("start-date", "", "Start date (YYYY-MM-DD)")
	preserved := fs.Bool("preserved", false, "Preserve existing prices")
	planType := fs.String("plan-type", "", "Billing plan: MONTHLY or UPFRONT (default Apple's UPFRONT)")
	force := fs.Bool("force", false, "When the territory already has the selected price, re-save the equalized prices of every territory")
	refresh := fs.Bool("refresh", false, "Force refresh of tier cache")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "add",
		ShortUsage: "asc subscriptions prices add [flags]",
		ShortHelp:  "Set a subscription price.",
		LongHelp: `Set a subscription price.

Examples:
  asc subscriptions prices add --subscription-id "SUB_ID" --price "4.99" --territory "France"
  asc subscriptions prices add --subscription-id "SUB_ID" --price-point "PRICE_POINT_ID"
  asc subscriptions prices add --subscription-id "SUB_ID" --price-point "PRICE_POINT_ID" --territory "United States"
  asc subscriptions prices add --subscription-id "SUB_ID" --tier 5 --territory "US"
  asc subscriptions prices add --subscription-id "SUB_ID" --price "4.99" --territory "France" --force
  asc subscriptions prices add --subscription-id "SUB_ID" --price-point "PRICE_POINT_ID" --territory "Norway" --plan-type MONTHLY --start-date "YYYY-MM-DD"

To price many territories, use asc subscriptions pricing prices import with a
CSV file, asc subscriptions pricing equalize with one base price, or
asc subscriptions pricing derive with another subscription's prices.

By default, an identical existing price is returned without sending another
write. Use --force with --territory to rebuild and atomically re-save the full
equalized price matrix when repairing Apple's MISSING_METADATA state. This works
only when that territory already has the selected price; otherwise the command
sets the price of that one territory and says so on stderr.

Use --additional-price-tiers with a JSON array of {"minQuantity": 10,
"subscriptionPricePointId": "PRICE_POINT_ID"} objects. Supply up to four tiers
in ascending quantity order, starting at 2 or more seats. Tiers require UPFRONT
prices. Use [] to select a single-tier price. Changing an existing volume price
requires this file so its removal is explicit. This flag cannot combine with --force.

While a subscription has additional tiers, App Store Connect on the web may not
show or manage its prices, or un-preserve them. Removing every additional tier
brings that back. App Store customers can hold at most 100 seats, so only Apple
Business Manager and Apple School Manager purchases reach tiers above that.

--plan-type MONTHLY sets a Monthly with 12-Month Commitment price. It cannot be
combined with --force, USA, or Singapore, and it needs MONTHLY plan availability.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*subID)
			if id == "" {
				return d.RequiredFlag("--subscription-id")
			}

			pricePoint := strings.TrimSpace(*pricePointID)
			tierValue := *tier
			priceValue := strings.TrimSpace(*price)

			if shared.FlagProvided(fs, "tier") && tierValue <= 0 {
				return d.InvalidUsageError("--tier must be a positive integer")
			}
			if err := shared.ValidatePriceSelectionFlags(pricePoint, tierValue, priceValue); err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return flag.ErrHelp
			}
			if err := shared.ValidateFinitePriceFlag("--price", priceValue); err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return flag.ErrHelp
			}

			territoryID := strings.TrimSpace(*territory)
			if territoryID != "" {
				normalizedTerritory, normalizeErr := ascterritory.Normalize(territoryID)
				if normalizeErr != nil {
					return d.UsageErr(shared.TerritoryFlagError("--territory", normalizeErr))
				}
				territoryID = normalizedTerritory
			}
			if tierValue > 0 || priceValue != "" {
				if territoryID == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --territory is required when using --tier or --price")
					return shared.MissingRequiredUsageError("--territory")
				}
			}
			if *force && territoryID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --territory is required with --force")
				return shared.MissingRequiredUsageError("--territory")
			}
			planTypeValue, err := parseSubscriptionPricePlanType(d, fs, *planType)
			if err != nil {
				return err
			}
			if err := validatePlanTypeTerritory(planTypeValue, territoryID, "--territory"); err != nil {
				return d.UsageErr(err)
			}
			if *force && planTypeValue == asc.SubscriptionPlanTypeMonthly {
				return d.UsageError("--force only repairs UPFRONT prices")
			}
			trimmedStartDate := strings.TrimSpace(*startDate)
			if trimmedStartDate != "" {
				if _, err := time.Parse("2006-01-02", trimmedStartDate); err != nil {
					return shared.WithDiagnostic(d.InvalidUsageErrorf("--start-date must be in YYYY-MM-DD format"), shared.DiagnosticInvalidInput, "--start-date")
				}
			}

			var tiers []asc.ProposedSubscriptionPriceTier
			if shared.FlagProvided(fs, "additional-price-tiers") {
				if *force {
					return d.InvalidUsageError("--additional-price-tiers cannot be combined with --force")
				}
				if strings.TrimSpace(*additionalTiers) == "" {
					return d.InvalidUsageError("--additional-price-tiers must not be empty")
				}
				input, err := readSubscriptionPriceTiersInput(d, *additionalTiers)
				if err != nil {
					return d.UsageErr(err)
				}
				if input == nil || *input == nil {
					return d.UsageError("--additional-price-tiers must contain an array")
				}
				tiers = *input
				if len(tiers) > 0 && planTypeValue == asc.SubscriptionPlanTypeMonthly {
					return d.UsageError("--additional-price-tiers requires UPFRONT plan type")
				}
			}

			if *refresh && pricePoint != "" {
				fmt.Fprintln(d.IO.ErrOut, "Note: --refresh has no effect with --price-point; it reloads the prices that --tier and --price are looked up in.")
			}

			ctx = asc.WithNoRedirectReads(ctx)
			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions prices add: %w", err)
			}

			id, err = resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, id)
			if err != nil {
				return err
			}

			if tierValue > 0 || priceValue != "" {
				tierCtx, tierCancel := d.Timeout(ctx)
				tiers, err := d.ResolveSubscriptionTiers(tierCtx, client, id, territoryID, *refresh)
				tierCancel()
				if err != nil {
					return fmt.Errorf("subscriptions prices add: resolve tiers: %w", err)
				}

				if tierValue > 0 {
					pricePoint, err = shared.ResolvePricePointByTier(tiers, tierValue)
				} else {
					pricePoint, err = shared.ResolvePricePointByPrice(tiers, priceValue)
					if err != nil {
						err = &shared.HintedError{Err: err, Hint: subscriptionPriceListHint("", id, territoryID)}
					}
				}
				if err != nil {
					return fmt.Errorf("subscriptions prices add: %w", err)
				}
			}

			// Check if the subscription already has prices.
			// New subscriptions without prices require PATCH /v1/subscriptions/{id}
			// with inline price resources, while subscriptions that already have
			// prices use POST /v1/subscriptionPrices for price changes.
			hasExistingPrices, pricesErr := subscriptionHasExistingPrices(ctx, d, client, id)
			if pricesErr != nil {
				return fmt.Errorf("subscriptions prices add: failed to check existing prices: %w", pricesErr)
			}

			attrs := asc.SubscriptionPriceCreateAttributes{
				StartDate: strings.TrimSpace(*startDate),
				PlanType:  planTypeValue,
			}
			if *preserved || shared.FlagProvided(fs, "preserved") || (tiers != nil && len(tiers) == 0) {
				attrs.Preserved = preserved
			}

			if !hasExistingPrices {
				// Initial price: use PATCH with inline resources
				subResp, err := asc.RetryGuardedMutation(ctx, func(attemptCtx context.Context, replay bool) (*asc.SubscriptionResponse, error) {
					if replay {
						exists, err := subscriptionHasExistingPrices(attemptCtx, d, client, id)
						if err != nil {
							return nil, err
						}
						if exists {
							match, err := findMatchingSubscriptionPrice(attemptCtx, d, client, id, pricePoint, territoryID, attrs, tiers...)
							if err != nil {
								return nil, err
							}
							if match == nil {
								return nil, fmt.Errorf("subscription %s already has prices; cannot replay the initial price matrix", id)
							}
							requestCtx, cancel := d.Timeout(attemptCtx)
							defer cancel()
							return client.GetSubscription(requestCtx, id)
						}
					}
					requestCtx, cancel := d.Timeout(attemptCtx)
					defer cancel()
					return client.SetSubscriptionInitialPrice(requestCtx, id, pricePoint, territoryID, attrs, tiers...)
				})
				if err != nil {
					return wrapSubscriptionPriceWriteError("subscriptions prices add: failed to set initial price", attrs.StartDate, err)
				}
				noteSkippedPriceMatrix(d, *force, territoryID)
				return d.PrintOutput(subResp, *output.Output, *output.Pretty)
			}

			matchingPrice, err := findMatchingSubscriptionPrice(ctx, d, client, id, pricePoint, territoryID, attrs, tiers...)
			if errors.Is(err, errSubscriptionPriceTierIntentRequired) {
				return d.UsageErr(err)
			}
			if err != nil {
				return fmt.Errorf("subscriptions prices add: failed to check matching price: %w", err)
			}
			if matchingPrice != nil && !*force {
				return d.PrintOutput(matchingPrice, *output.Output, *output.Pretty)
			}
			if matchingPrice != nil && *force {
				checkRepair := func(checkCtx context.Context) error {
					hasTiers, err := subscriptionHasPriceTiers(checkCtx, d, client, id, nil)
					if err != nil {
						return fmt.Errorf("subscriptions prices add: check volume tiers before repair: %w", err)
					}
					if hasTiers {
						return d.UsageError("--force cannot rebuild a subscription with volume tiers; use --additional-price-tiers without --force")
					}
					return nil
				}
				if err := checkRepair(ctx); err != nil {
					return err
				}
				equalizations, equalizationsErr := fetchEqualizations(ctx, d, client, pricePoint, territoryID)
				if equalizationsErr != nil {
					return fmt.Errorf("subscriptions prices add: build repair matrix: %w", equalizationsErr)
				}
				matrixAttrs := attrs
				matrixAttrs.PlanType = matchingPrice.Data.Attributes.PlanType
				if matrixAttrs.PlanType == "" {
					matrixAttrs.PlanType = asc.SubscriptionPlanTypeUpfront
				}
				matrix, matrixErr := buildSubscriptionSetupPriceMatrix(pricePoint, territoryID, matrixAttrs, equalizations)
				if matrixErr != nil {
					return fmt.Errorf("subscriptions prices add: build repair matrix: %w", matrixErr)
				}
				resp, matrixErr := asc.RetryGuardedMutation(ctx, func(attemptCtx context.Context, replay bool) (*asc.SubscriptionResponse, error) {
					if replay {
						if err := checkRepair(attemptCtx); err != nil {
							return nil, err
						}
						match, err := findMatchingSubscriptionPrice(attemptCtx, d, client, id, pricePoint, territoryID, attrs)
						if err != nil {
							return nil, err
						}
						if match == nil {
							return nil, fmt.Errorf("subscription %s base price changed; cannot replay the repair matrix", id)
						}
					}
					requestCtx, cancel := d.Timeout(attemptCtx)
					defer cancel()
					return client.SetSubscriptionPriceMatrix(requestCtx, id, matrix)
				})
				if matrixErr != nil {
					return fmt.Errorf("subscriptions prices add: failed to re-save price matrix: %w", matrixErr)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			// Existing prices: use POST /v1/subscriptionPrices for a price change
			replayReadFailed := false
			resp, err := asc.RetryGuardedMutation(ctx, func(attemptCtx context.Context, replay bool) (*asc.SubscriptionPriceResponse, error) {
				if replay && tiers == nil && planTypeValue != asc.SubscriptionPlanTypeMonthly {
					match, err := findMatchingSubscriptionPrice(attemptCtx, d, client, id, pricePoint, territoryID, attrs)
					replayReadFailed = err != nil
					if err != nil || match != nil {
						return match, err
					}
				}
				requestCtx, cancel := d.Timeout(attemptCtx)
				defer cancel()
				return client.CreateSubscriptionPrice(requestCtx, id, pricePoint, territoryID, attrs, tiers...)
			})
			if errors.Is(err, errSubscriptionPriceTierIntentRequired) {
				return d.UsageErr(err)
			}
			if err != nil {
				if replayReadFailed {
					return fmt.Errorf("subscriptions prices add: could not verify current prices after a rejected write; read current prices before retrying: %w", err)
				}
				return wrapSubscriptionPriceWriteError("subscriptions prices add: failed to create", attrs.StartDate, err)
			}
			noteSkippedPriceMatrix(d, *force, territoryID)

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// noteSkippedPriceMatrix says that --force covered one territory because no
// existing price matched the selected one.
func noteSkippedPriceMatrix(d *shared.Deps, force bool, territoryID string) {
	if force {
		fmt.Fprintf(d.IO.ErrOut, "Note: only the price in %s is set. --force re-saves the prices of every territory only when %s already has this price, now or on the given --start-date, before the command runs.\n", territoryID, territoryID)
	}
}

func wrapSubscriptionPriceWriteError(operation, startDate string, err error) error {
	wrapped := fmt.Errorf("%s: %w", operation, err)
	if strings.TrimSpace(startDate) == "" && isApprovedInitialPriceConflict(err) {
		return &shared.HintedError{
			Err:  shared.WithDiagnostic(wrapped, shared.DiagnosticRequiredInputMissing, "--start-date"),
			Hint: "This subscription is already approved, so a new price needs a start date: rerun the same command with --start-date YYYY-MM-DD, a date after today in US Pacific time.",
		}
	}
	return wrapped
}

func isApprovedInitialPriceConflict(err error) bool {
	var apiErr *asc.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		return false
	}
	return strings.Contains(strings.ToLower(apiErr.Detail+" "+apiErr.Title+" "+err.Error()), "initial price")
}

// subscriptionPriceListHint names the command that lists a subscription's
// prices; appArg is empty or "--app APP_ID ".
func subscriptionPriceListHint(appArg, subscriptionID, territoryID string) string {
	return fmt.Sprintf("List available prices with `asc subscriptions pricing price-points list %s--subscription-id %q --territory %s --paginate`.", appArg, subscriptionID, territoryID)
}

// NewSubscriptionsAvailabilityCommand returns the subscriptions pricing availability command group.
func NewSubscriptionsAvailabilityCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewVisibleGroupCommand(d, shared.GroupHelp{
		Name:       "availability",
		ShortUsage: "asc subscriptions pricing availability <subcommand> [flags]",
		ShortHelp:  "Manage subscription availability (deprecated by Apple).",
		LongHelp: `Manage subscription availability.

Deprecated: the underlying Subscription availability resource is deprecated in
App Store Connect API 4.4 in favor of Subscription plan availability. These
commands keep working for now; for plan-based availability use
` + "`asc subscriptions pricing plan-availability`" + ` (show/available-territories/set) or
` + "`asc subscriptions pricing monthly-commitment`" + ` (enable/disable/list).

Examples:
  asc subscriptions pricing availability view --availability-id "AVAILABILITY_ID"
  asc subscriptions pricing availability edit --subscription-id "SUB_ID" --territories "US,Canada"
  asc subscriptions pricing availability available-territories --availability-id "AVAILABILITY_ID"`,
	},
		newSubscriptionsAvailabilityViewCommand(d),
		withSubscriptionIDRecovery(newSubscriptionsAvailabilityAvailableTerritoriesCommand(d)),
		newSubscriptionsAvailabilityEditCommand(d),
	)
}

// newSubscriptionsAvailabilityViewCommand returns the availability view subcommand.
func newSubscriptionsAvailabilityViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("availability view", flag.ExitOnError)
	include := fs.String("include", "", "Include related resources: availableTerritories")

	availabilityID := shared.BindResourceIDFlag(fs, "availability-id", "subscriptionAvailabilities", "Subscription availability ID")
	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc subscriptions pricing availability view (--availability-id AVAILABILITY_ID | --subscription-id SUB_ID) [flags]",
		ShortHelp:  "View subscription availability by ID or subscription.",
		LongHelp: `View subscription availability by ID or subscription.

Apple may include only part of the territory list. For every territory, run:
  asc subscriptions pricing availability available-territories --subscription-id "SUB_ID" --paginate

Examples:
  asc subscriptions pricing availability view --availability-id "AVAILABILITY_ID"
  asc subscriptions pricing availability view --subscription-id "SUB_ID" --include availableTerritories`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			availabilityValue := strings.TrimSpace(*availabilityID)
			subscriptionValue := strings.TrimSpace(*subscriptionID)
			if availabilityValue == "" && subscriptionValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --availability-id or --subscription-id is required")
				return shared.MissingRequiredUsageError("")
			}
			if availabilityValue != "" && subscriptionValue != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --availability-id and --subscription-id are mutually exclusive")
				return flag.ErrHelp
			}
			values, err := normalizeSelectionFlag(d, fs, *include, "--include", []string{"availableTerritories"})
			if err != nil {
				return err
			}
			option := asc.WithSubscriptionAvailabilityInclude(values)

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions pricing availability view: %w", err)
			}

			if availabilityValue != "" {
				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				resp, err := client.GetSubscriptionAvailability(requestCtx, availabilityValue, option)
				if err != nil {
					return shared.WithNotFoundRecovery(fmt.Errorf("subscriptions pricing availability view: failed to fetch: %w", err), "--availability-id", "Find the subscription's availability ID with asc subscriptions pricing availability view --subscription-id SUB_ID --output json and use its data.id.")
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			suggestedApp := cmp.Or(d.TypedFlagValue(fs.Lookup("app")), d.ResolveAppSelector(*appID).SuggestedWriteApp(subscriptionValue))
			subscriptionValue, err = resolveSubscriptionReadIDWithTimeout(ctx, d, client, *appID, subscriptionValue)
			if err != nil {
				return err
			}

			resp, err := readSubscriptionAvailability(ctx, d, client, "subscriptions pricing availability view", suggestedApp, subscriptionValue, option)
			if err != nil {
				return shared.WithNotFoundRecovery(err, "--subscription-id", subscriptionIDNotFoundHint)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// readSubscriptionAvailability reads a subscription's availability and turns
// Apple's missing-availability 404 into the not-configured error with the
// command that creates it.
func readSubscriptionAvailability(ctx context.Context, d *shared.Deps, client *asc.Client, commandName, typedApp, subscriptionID string, opts ...asc.SubscriptionAvailabilityOption) (*asc.SubscriptionAvailabilityResponse, error) {
	resp, err := shared.WaitOutRateLimit(ctx, func() (*asc.SubscriptionAvailabilityResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()

		return client.GetSubscriptionAvailabilityForSubscription(requestCtx, subscriptionID, opts...)
	})
	if err != nil {
		if asc.IsMissingResourceOfType(err, "subscriptionAvailabilities") {
			return nil, reportSubscriptionAvailabilityNotConfigured(d, commandName, typedApp, subscriptionID)
		}
		return nil, fmt.Errorf("%s: failed to fetch subscription availability: %w", commandName, err)
	}
	return resp, nil
}

func reportSubscriptionAvailabilityNotConfigured(d *shared.Deps, commandName, typedApp, subscriptionID string) error {
	safeID := asc.SanitizeTerminalText(subscriptionID)
	fmt.Fprintf(d.IO.ErrOut, "Subscription %s has no availability configured yet; create it with: asc subscriptions pricing availability edit %s--subscription-id %s --territories \"USA\"\n", safeID, subscriptionAppArg(typedApp), safeID)
	return shared.NewNotConfiguredReportedError(
		fmt.Errorf("%s: subscription %q has no availability configured", commandName, subscriptionID),
		"This subscription has no availability yet. Create it with asc subscriptions pricing availability edit --app APP_ID --subscription-id SUBSCRIPTION_ID --territories USA.",
	)
}

// newSubscriptionsAvailabilityAvailableTerritoriesCommand returns the available territories subcommand.
func newSubscriptionsAvailabilityAvailableTerritoriesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("availability available-territories", flag.ExitOnError)

	availabilityID := shared.BindResourceIDFlag(fs, "availability-id", "subscriptionAvailabilities", "Subscription availability ID")
	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "available-territories",
		ShortUsage: "asc subscriptions pricing availability available-territories [flags]",
		ShortHelp:  "List available territories for a subscription availability.",
		LongHelp: `List available territories by subscription availability or subscription.
Provide exactly one of --availability-id or --subscription-id for an initial request.
Use --next instead of either selector to continue from a previous response.

Examples:
  asc subscriptions pricing availability available-territories --availability-id "AVAILABILITY_ID"
  asc subscriptions pricing availability available-territories --subscription-id "SUB_ID"
  asc subscriptions pricing availability available-territories --availability-id "AVAILABILITY_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions pricing availability available-territories", 200, "limit", "app", "subscription-id", "availability-id"); err != nil {
				return err
			}

			availabilityValue := strings.TrimSpace(*availabilityID)
			subscriptionValue := strings.TrimSpace(*subscriptionID)
			nextURL := strings.TrimSpace(*next)
			expectedPath := ""
			if nextURL != "" {
				var err error
				nextURL, expectedPath, err = validateSubscriptionAvailabilityTerritoriesNextURL(nextURL)
				if err != nil {
					return d.UsageErr(fmt.Errorf("--next: %w", err))
				}
			}
			if availabilityValue == "" && subscriptionValue == "" && nextURL == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --availability-id or --subscription-id is required")
				return shared.MissingRequiredUsageError("")
			}
			if availabilityValue != "" && subscriptionValue != "" {
				return d.InvalidUsageError("--availability-id and --subscription-id are mutually exclusive")
			}
			if subscriptionValue == "" && shared.FlagProvided(fs, "app") {
				return d.UsageError("--app requires --subscription-id")
			}
			selectedApp := d.ResolveAppSelector(*appID)
			suggestedApp := cmp.Or(d.TypedFlagValue(fs.Lookup("app")), selectedApp.SuggestedWriteApp(subscriptionValue))
			appSelector := selectedApp.ForProductRead(subscriptionValue)
			if err := d.RequireAppForStableSelector(appSelector.Value, subscriptionValue, "--subscription-id"); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions pricing availability available-territories: %w", err)
			}
			requestContext := ctx
			if subscriptionValue != "" && selectedApp.Value != "" {
				requestContext = asc.WithNoRedirectReads(requestContext)
			}
			if subscriptionValue != "" && nextURL == "" {
				lookupCtx, lookupCancel := d.Timeout(requestContext)
				subscriptionValue, err = shared.ResolveSubscriptionIDWithAppSelector(lookupCtx, client, appSelector, subscriptionValue)
				lookupCancel()
				if err != nil {
					return err
				}

				availability, fetchErr := readSubscriptionAvailability(requestContext, d, client, "subscriptions pricing availability available-territories", suggestedApp, subscriptionValue)
				if fetchErr != nil {
					return fetchErr
				}
				if availability == nil || strings.TrimSpace(availability.Data.ID) == "" {
					return fmt.Errorf("subscriptions pricing availability available-territories: subscription availability response did not include an ID")
				}
				availabilityValue = strings.TrimSpace(availability.Data.ID)
			}
			if nextURL == "" {
				expectedPath = fmt.Sprintf("/v1/subscriptionAvailabilities/%s/availableTerritories", availabilityValue)
			}

			requestCtx, cancel := d.Timeout(requestContext)
			defer cancel()

			opts := []asc.SubscriptionAvailabilityTerritoriesOption{
				asc.Limit[asc.SubscriptionAvailabilityTerritoriesOption](*limit),
				asc.NextURL[asc.SubscriptionAvailabilityTerritoriesOption](nextURL),
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.SubscriptionAvailabilityTerritoriesOption](200))
				firstPage, err := client.GetSubscriptionAvailabilityAvailableTerritories(requestCtx, availabilityValue, paginateOpts...)
				if err != nil {
					return fmt.Errorf("subscriptions pricing availability available-territories: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					scopedNextURL, err := shared.ScopedPaginationURL(nextURL, expectedPath)
					if err != nil {
						return nil, err
					}
					return client.GetSubscriptionAvailabilityAvailableTerritories(ctx, availabilityValue, asc.NextURL[asc.SubscriptionAvailabilityTerritoriesOption](scopedNextURL))
				})
				if err != nil {
					return fmt.Errorf("subscriptions pricing availability available-territories: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetSubscriptionAvailabilityAvailableTerritories(requestCtx, availabilityValue, opts...)
			if err != nil {
				return fmt.Errorf("subscriptions pricing availability available-territories: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func validateSubscriptionAvailabilityTerritoriesNextURL(nextURL string) (string, string, error) {
	trimmed := strings.TrimSpace(nextURL)
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", "", fmt.Errorf("invalid pagination URL: %w", err)
	}

	const (
		prefix = "/v1/subscriptionAvailabilities/"
		suffix = "/availableTerritories"
	)
	if !strings.HasPrefix(parsed.Path, prefix) || !strings.HasSuffix(parsed.Path, suffix) {
		return "", "", fmt.Errorf("pagination URL must target a subscription availability territories collection")
	}
	availabilityID := strings.TrimSuffix(strings.TrimPrefix(parsed.Path, prefix), suffix)
	if availabilityID == "" || strings.Contains(availabilityID, "/") {
		return "", "", fmt.Errorf("pagination URL must target one subscription availability")
	}

	canonical, err := shared.ScopedPaginationURL(trimmed, parsed.Path)
	if err != nil {
		return "", "", err
	}
	return canonical, parsed.Path, nil
}

// newSubscriptionsAvailabilityEditCommand returns the availability edit subcommand.
func newSubscriptionsAvailabilityEditCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("availability edit", flag.ExitOnError)

	subID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	territories := shared.OnceCSVFlag(fs, "territories", "", "Territory inputs (comma-separated; accepts alpha-2, alpha-3, or exact English country names; required unless --all-territories)")
	shared.ReplacingListFlags(fs, "territories")
	lastBool := &lastVisitedBoolFlag{}
	allTerritories := &bindVisitedBoolFlag(fs, lastBool, "all-territories", "Make the subscription available in every territory in Apple's current territory catalog (mutually exclusive with --territories)").value
	excludeTerritories := shared.BindExcludeTerritoriesFlag(fs)
	availableInNewFlag := bindVisitedBoolFlag(fs, lastBool, "available-in-new-territories", "Include new territories automatically; without this flag, the subscription's current setting is kept")
	availableInNew := &availableInNewFlag.value
	billingMode := fs.String("billing-mode", string(subscriptionBillingModeUpfront), "Billing mode: upfront or monthly-commitment")
	confirmFlag := bindVisitedBoolFlag(fs, lastBool, "confirm", "Confirm monthly-commitment availability changes")
	confirm := &confirmFlag.value
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "edit",
		ShortUsage: "asc subscriptions pricing availability edit --subscription-id \"SUB_ID\" (--territories \"US,Canada\" | --all-territories) [flags]",
		ShortHelp:  "Edit subscription availability in territories.",
		LongHelp: `Edit subscription availability in territories.

Pass --subscription-id (App Store Connect sets availability by subscription rather than availability ID; for plan-level availability see "asc subscriptions pricing plan-availability set").

--all-territories selects every territory in Apple's current territory catalog
instead of a --territories list, and --exclude-territories leaves some of them
out. The selection is the complete new list, not an addition: the subscription
becomes unavailable in every territory that is not in it.

Without --available-in-new-territories, the command keeps the setting the
subscription has now, or leaves it off when the subscription has no availability
yet. Pass --available-in-new-territories=false to turn it off.

Examples:
  asc subscriptions pricing availability edit --subscription-id "SUB_ID" --territories "US,Canada"
  asc subscriptions pricing availability edit --subscription-id "SUB_ID" --all-territories --available-in-new-territories
  asc subscriptions pricing availability edit --subscription-id "SUB_ID" --all-territories --exclude-territories "CHN"
  asc subscriptions pricing availability edit --subscription-id "SUB_ID" --billing-mode monthly-commitment --territories "Norway,Germany" --confirm

Confirmation is required when --billing-mode monthly-commitment is selected.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RecoverBoolFlagTailArgs(fs, args, lastBool.value); err != nil {
				return err
			}

			id := strings.TrimSpace(*subID)
			if id == "" {
				return d.RequiredFlag("--subscription-id")
			}

			if (strings.TrimSpace(*territories) != "" || shared.FlagProvided(fs, "territories")) && *allTerritories {
				fmt.Fprintln(d.IO.ErrOut, "Error: --territories and --all-territories are mutually exclusive")
				return shared.WithDiagnostic(shared.InvalidValueUsageError("--all-territories"), shared.DiagnosticConflictingInput, "--all-territories")
			}
			excludedByCaller, err := excludeTerritories.Resolve(d, *allTerritories)
			if err != nil {
				return err
			}
			territoryIDs, err := shared.NormalizeASCTerritoryCSV(*territories)
			if err != nil {
				return d.UsageErr(shared.TerritoryFlagError("--territories", err))
			}
			if len(territoryIDs) == 0 && !*allTerritories {
				return d.RequiredFlagError("--territories", "--territories or --all-territories is required")
			}
			normalizedBillingMode, err := normalizeSubscriptionBillingMode(*billingMode)
			if err != nil {
				return d.UsageErr(err)
			}
			if normalizedBillingMode == subscriptionBillingModeMonthlyCommitment {
				if *availableInNew {
					return d.InvalidUsageError("--available-in-new-territories is not supported for MONTHLY plan availability")
				}
				var excluded []string
				territoryIDs, excluded = filterMonthlyCommitmentTerritories(territoryIDs)
				if len(territoryIDs) == 0 && !*allTerritories {
					return d.UsageError(noMonthlyCommitmentTerritories)
				}
				if !*confirm {
					return d.MissingUsageError("--confirm is required for monthly-commitment availability changes")
				}
				printMonthlyCommitmentTerritoryWarning(d, excluded)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions pricing availability edit: %w", err)
			}

			id, err = resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, id)
			if err != nil {
				return err
			}

			if *allTerritories {
				territoryIDs, _, err = fetchAllTerritoryIDs(ctx, d, client, excludedByCaller, normalizedBillingMode == subscriptionBillingModeMonthlyCommitment)
				if err != nil {
					return fmt.Errorf("subscriptions pricing availability edit: %w", err)
				}
			}

			if normalizedBillingMode == subscriptionBillingModeMonthlyCommitment {
				listCtx, listCancel := d.Timeout(ctx)
				existing, err := client.GetSubscriptionPlanAvailabilitiesForSubscription(listCtx, id)
				listCancel()
				if err != nil {
					return fmt.Errorf("subscriptions pricing availability edit: failed to fetch monthly-commitment plan availability: %w", err)
				}

				var resp *asc.SubscriptionPlanAvailabilityResponse
				if monthlyPlan, ok := findMonthlySubscriptionPlanAvailability(existing); ok {
					updateCtx, updateCancel := d.Timeout(ctx)
					resp, err = client.UpdateSubscriptionPlanAvailability(updateCtx, monthlyPlan.ID, territoryIDs, nil)
					updateCancel()
				} else {
					createCtx, createCancel := d.Timeout(ctx)
					resp, err = client.CreateSubscriptionPlanAvailability(createCtx, id, territoryIDs, asc.SubscriptionPlanAvailabilityAttributes{
						PlanType: asc.SubscriptionPlanTypeMonthly,
					})
					createCancel()
				}
				if err != nil {
					return fmt.Errorf("subscriptions pricing availability edit: failed to set monthly-commitment plan availability: %w", err)
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			if !availableInNewFlag.provided {
				readCtx, readCancel := d.Timeout(ctx)
				current, err := client.GetSubscriptionAvailabilityForSubscription(readCtx, id)
				readCancel()
				switch {
				case err == nil && !current.Data.Attributes.FutureTerritoriesKnown():
					return d.MissingUsageError("App Store Connect did not report whether the subscription is available in new territories; pass --available-in-new-territories or --available-in-new-territories=false")
				case err == nil:
					*availableInNew = current.Data.Attributes.AvailableInNewTerritories
				case asc.IsMissingResourceOfType(err, "subscriptionAvailabilities"):
					// The subscription exists and has no availability yet.
				case errors.Is(err, asc.ErrNotFound):
					exists, verifyErr := subscriptionExists(ctx, d, client, id)
					if verifyErr != nil {
						return fmt.Errorf("subscriptions pricing availability edit: %w", verifyErr)
					}
					if !exists {
						return shared.WithNotFoundRecovery(fmt.Errorf("subscriptions pricing availability edit: subscription %q was not found: %w", id, err), "--subscription-id", subscriptionIDNotFoundHint)
					}
				default:
					return fmt.Errorf("subscriptions pricing availability edit: failed to fetch current availability: %w", err)
				}
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.SubscriptionAvailabilityAttributes{
				AvailableInNewTerritories: *availableInNew,
			}

			resp, err := client.CreateSubscriptionAvailability(requestCtx, id, territoryIDs, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions pricing availability edit: failed to set: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
