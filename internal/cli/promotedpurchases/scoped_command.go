package promotedpurchases

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// ScopedPromotedPurchasesCommandConfig customizes a promoted-purchases command tree
// to a single product family while preserving the shared generic implementation.
type ScopedPromotedPurchasesCommandConfig struct {
	PathPrefix      string
	ProductType     promotedPurchaseProductType
	ProductSingular string
	ProductPlural   string
	RootShortHelp   string
	RootLongHelp    string
	OwnerIDFlag     string
	// OwnerIDType is the App Store Connect resource type the owner flag names
	// (for example "subscriptions"); when set, the flag also accepts that
	// resource's API self-link.
	OwnerIDType        string
	OwnerIDUsage       string
	OwnerIDPlaceholder string
	ResolveOwnerID     func(context.Context, *asc.Client, string) (string, error)
	FetchForOwner      func(context.Context, *asc.Client, string, ...asc.PromotedPurchaseGetOption) (*asc.PromotedPurchaseResponse, error)
	// Deps is what cmd was built on.
	Deps *shared.Deps
}

var promotedPurchaseIAPFields = []string{
	"name", "productId", "inAppPurchaseType", "state", "reviewNote", "familySharable",
	"contentHosting", "inAppPurchaseLocalizations", "pricePoints", "content",
	"appStoreReviewScreenshot", "promotedPurchase", "iapPriceSchedule",
	"inAppPurchaseAvailability", "images", "offerCodes", "versions",
}

var promotedPurchaseSubscriptionFields = []string{
	"name", "productId", "familySharable", "state", "subscriptionPeriod", "reviewNote",
	"groupLevel", "multiSeatStatus", "marketSettings", "subscriptionLocalizations",
	"appStoreReviewScreenshot", "group",
	"introductoryOffers", "promotionalOffers", "offerCodes", "prices", "pricePoints",
	"promotedPurchase", "subscriptionAvailability", "winBackOffers", "images",
	"planAvailabilities", "versions",
}

type promotedPurchaseScope struct {
	productType promotedPurchaseProductType
	productID   string
}

type promotedPurchaseRelationships struct {
	InAppPurchaseV2 *asc.Relationship `json:"inAppPurchaseV2"`
	Subscription    *asc.Relationship `json:"subscription"`
}

// ConfigureScopedPromotedPurchasesCommand constrains a promoted-purchases command
// tree to one product family and updates help text accordingly.
func ConfigureScopedPromotedPurchasesCommand(cmd *ffcli.Command, cfg ScopedPromotedPurchasesCommandConfig) {
	if cmd == nil {
		return
	}
	if strings.TrimSpace(cfg.RootShortHelp) != "" {
		cmd.ShortHelp = cfg.RootShortHelp
	}
	if strings.TrimSpace(cfg.RootLongHelp) != "" {
		cmd.LongHelp = cfg.RootLongHelp
	}

	if listCmd := findDirectSubcommand(cmd, "list"); listCmd != nil {
		configureScopedPromotedPurchasesListCommand(listCmd, cfg)
	}
	if viewCmd := findDirectSubcommand(cmd, "view"); viewCmd != nil {
		configureScopedPromotedPurchasesViewCommand(viewCmd, cfg)
	}
	if updateCmd := findDirectSubcommand(cmd, "update"); updateCmd != nil {
		configureScopedPromotedPurchasesUpdateCommand(updateCmd, cfg)
	}
	if deleteCmd := findDirectSubcommand(cmd, "delete"); deleteCmd != nil {
		configureScopedPromotedPurchasesDeleteCommand(deleteCmd, cfg)
	}
	if linkCmd := findDirectSubcommand(cmd, "link"); linkCmd != nil {
		configureScopedPromotedPurchasesLinkCommand(linkCmd, cfg)
	}
}

func configureScopedPromotedPurchasesListCommand(cmd *ffcli.Command, cfg ScopedPromotedPurchasesCommandConfig) {
	if cmd == nil || cmd.FlagSet == nil {
		return
	}
	d := cfg.Deps
	bindStringFlagIfMissing(cmd.FlagSet, "iap-fields", promotedPurchaseFieldsUsage("iap-fields"))
	bindStringFlagIfMissing(cmd.FlagSet, "subscription-fields", promotedPurchaseFieldsUsage("subscription-fields"))

	cmd.ShortUsage = fmt.Sprintf("%s list (--app APP_ID | --next URL) [flags]", cfg.PathPrefix)
	cmd.ShortHelp = fmt.Sprintf("List promoted purchases for %s in an app.", cfg.ProductPlural)
	cmd.LongHelp = fmt.Sprintf(`List promoted purchases for %s in an app.

Examples:
  %s list --app "APP_ID"
  %s list --app "APP_ID" --limit 10
  %s list --app "APP_ID" --iap-fields versions --subscription-fields versions
  %s list --app "APP_ID" --paginate`, cfg.ProductPlural, cfg.PathPrefix, cfg.PathPrefix, cfg.PathPrefix, cfg.PathPrefix)

	cmd.Exec = func(ctx context.Context, args []string) error {
		limit := intFlagValue(cmd.FlagSet, "limit")
		next := stringFlagValue(cmd.FlagSet, "next")
		iapFieldsValue := stringFlagValue(cmd.FlagSet, "iap-fields")
		subscriptionFieldsValue := stringFlagValue(cmd.FlagSet, "subscription-fields")
		paginate := boolFlagValue(cmd.FlagSet, "paginate")
		output := stringFlagValue(cmd.FlagSet, "output")
		pretty := boolFlagValue(cmd.FlagSet, "pretty")
		appID := d.ResolveAppID(stringFlagValue(cmd.FlagSet, "app"))
		errorPrefix := promotedPurchasesCommandErrorPrefix(cfg, "list")

		if err := d.ValidatePaginationFlags(ctx, cmd.FlagSet, errorPrefix, 200, "iap-fields", "subscription-fields"); err != nil {
			return err
		}

		if appID == "" && strings.TrimSpace(next) == "" {
			fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
			return shared.MissingRequiredUsageError("--app")
		}

		if err := validateExplicitPromotedPurchaseFields(cmd.FlagSet); err != nil {
			return d.UsageErr(fmt.Errorf("%s: %w", errorPrefix, err))
		}
		iapFields, err := shared.NormalizeSelection(iapFieldsValue, promotedPurchaseIAPFields, "--iap-fields")
		if err != nil {
			return d.UsageErr(fmt.Errorf("%s: %w", errorPrefix, err))
		}
		subscriptionFields, err := shared.NormalizeSelection(subscriptionFieldsValue, promotedPurchaseSubscriptionFields, "--subscription-fields")
		if err != nil {
			return d.UsageErr(fmt.Errorf("%s: %w", errorPrefix, err))
		}

		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}

		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()

		opts := []asc.PromotedPurchasesOption{
			asc.Limit[asc.PromotedPurchasesOption](limit),
			asc.NextURL[asc.PromotedPurchasesOption](next),
			asc.WithPromotedPurchasesIAPFields(iapFields),
			asc.WithPromotedPurchasesSubscriptionFields(subscriptionFields),
		}

		if paginate {
			paginateOpts := append(opts, asc.Limit[asc.PromotedPurchasesOption](200))
			firstPage, err := client.GetAppPromotedPurchases(requestCtx, appID, paginateOpts...)
			if err != nil {
				return fmt.Errorf("%s: failed to fetch: %w", errorPrefix, err)
			}

			paginated, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
				return client.GetAppPromotedPurchases(ctx, appID, asc.NextURL[asc.PromotedPurchasesOption](nextURL))
			})
			if err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}

			resp, ok := paginated.(*asc.PromotedPurchasesResponse)
			if !ok {
				return fmt.Errorf("%s: unexpected response type %T", errorPrefix, paginated)
			}
			if err := filterPromotedPurchasesByProductType(requestCtx, d, client, resp, cfg.ProductType); err != nil {
				return fmt.Errorf("%s: %w", errorPrefix, err)
			}
			return d.PrintOutput(resp, output, pretty)
		}

		resp, err := client.GetAppPromotedPurchases(requestCtx, appID, opts...)
		if err != nil {
			return fmt.Errorf("%s: failed to fetch: %w", errorPrefix, err)
		}
		if err := filterPromotedPurchasesByProductType(requestCtx, d, client, resp, cfg.ProductType); err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}

		return d.PrintOutput(resp, output, pretty)
	}
}

func configureScopedPromotedPurchasesViewCommand(cmd *ffcli.Command, cfg ScopedPromotedPurchasesCommandConfig) {
	if cmd == nil || cmd.FlagSet == nil {
		return
	}
	d := cfg.Deps
	bindStringFlagIfMissing(cmd.FlagSet, "iap-fields", promotedPurchaseFieldsUsage("iap-fields"))
	bindStringFlagIfMissing(cmd.FlagSet, "subscription-fields", promotedPurchaseFieldsUsage("subscription-fields"))
	ownerIDFlag := strings.TrimSpace(cfg.OwnerIDFlag)
	ownerIDPlaceholder := strings.TrimSpace(cfg.OwnerIDPlaceholder)
	if ownerIDPlaceholder == "" {
		ownerIDPlaceholder = "PRODUCT_ID"
	}
	if ownerIDFlag != "" {
		bindOwnerIDFlagIfMissing(cmd.FlagSet, ownerIDFlag, cfg.OwnerIDType, cfg.OwnerIDUsage)
	}

	if ownerIDFlag == "" {
		cmd.ShortUsage = fmt.Sprintf("%s view --promoted-purchase-id PROMO_ID", cfg.PathPrefix)
	} else {
		cmd.ShortUsage = fmt.Sprintf("%s view (--promoted-purchase-id PROMO_ID | --%s %s) [flags]", cfg.PathPrefix, ownerIDFlag, ownerIDPlaceholder)
	}
	cmd.ShortHelp = fmt.Sprintf("View a promoted purchase for %s by ID.", cfg.ProductSingular)
	cmd.LongHelp = fmt.Sprintf(`View a promoted purchase for %s by ID.

Examples:
  %s view --promoted-purchase-id "PROMO_ID"
  %s view --promoted-purchase-id "PROMO_ID" --iap-fields versions --subscription-fields versions`, cfg.ProductSingular, cfg.PathPrefix, cfg.PathPrefix)
	if ownerIDFlag != "" {
		cmd.LongHelp += fmt.Sprintf("\n  %s view --%s \"%s\" --iap-fields versions --subscription-fields versions", cfg.PathPrefix, ownerIDFlag, ownerIDPlaceholder)
	}

	cmd.Exec = func(ctx context.Context, args []string) error {
		promotedPurchaseID := strings.TrimSpace(stringFlagValue(cmd.FlagSet, "promoted-purchase-id"))
		ownerID := strings.TrimSpace(stringFlagValue(cmd.FlagSet, ownerIDFlag))
		errorPrefix := promotedPurchasesCommandErrorPrefix(cfg, "view")

		if promotedPurchaseID == "" && ownerID == "" {
			if ownerIDFlag == "" {
				return d.RequiredFlag("--promoted-purchase-id")
			} else {
				fmt.Fprintf(d.IO.ErrOut, "Error: --promoted-purchase-id or --%s is required\n", ownerIDFlag)
			}
			return shared.MissingRequiredUsageError("")
		}
		if promotedPurchaseID != "" && ownerID != "" {
			return d.InvalidUsageErrorf("%s: --promoted-purchase-id and --%s are mutually exclusive", errorPrefix, ownerIDFlag)
		}
		if err := validateExplicitPromotedPurchaseFields(cmd.FlagSet); err != nil {
			return d.UsageErr(fmt.Errorf("%s: %w", errorPrefix, err))
		}
		iapFields, err := shared.NormalizeSelection(stringFlagValue(cmd.FlagSet, "iap-fields"), promotedPurchaseIAPFields, "--iap-fields")
		if err != nil {
			return d.UsageErr(fmt.Errorf("%s: %w", errorPrefix, err))
		}
		subscriptionFields, err := shared.NormalizeSelection(stringFlagValue(cmd.FlagSet, "subscription-fields"), promotedPurchaseSubscriptionFields, "--subscription-fields")
		if err != nil {
			return d.UsageErr(fmt.Errorf("%s: %w", errorPrefix, err))
		}

		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}

		getOpts := []asc.PromotedPurchaseGetOption{
			asc.WithPromotedPurchaseIAPFields(iapFields),
			asc.WithPromotedPurchaseSubscriptionFields(subscriptionFields),
		}

		if ownerID != "" {
			if cfg.FetchForOwner == nil {
				return fmt.Errorf("%s: --%s is not supported", errorPrefix, ownerIDFlag)
			}
			if cfg.ResolveOwnerID != nil {
				ownerID, err = cfg.ResolveOwnerID(ctx, client, ownerID)
				if err != nil {
					return err
				}
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()
			resp, err := cfg.FetchForOwner(requestCtx, client, ownerID, getOpts...)
			if err != nil {
				return fmt.Errorf("%s: failed to fetch: %w", errorPrefix, err)
			}
			if strings.TrimSpace(resp.Data.ID) == "" {
				fmt.Fprintf(d.IO.ErrOut, "--%s %s has no promoted purchase yet; create one with: %s create --app APP_ID --product-id %s --visible-for-all-users true\n",
					ownerIDFlag, asc.SanitizeTerminalText(ownerID), cfg.PathPrefix, asc.SanitizeTerminalText(ownerID))
				var hint shared.JSONHint = "This in-app purchase has no promoted purchase yet. Create one with asc iap promoted-purchases create --app APP_ID --product-id IAP_ID --visible-for-all-users true."
				if cfg.ProductType == "SUBSCRIPTION" {
					hint = "This subscription has no promoted purchase yet. Create one with asc subscriptions promoted-purchases create --app APP_ID --product-id SUB_ID --visible-for-all-users true."
				}
				return shared.NewNotConfiguredReportedError(fmt.Errorf("%s: %s %q has no promoted purchase", errorPrefix, ownerIDFlag, ownerID), hint)
			}
			output := stringFlagValue(cmd.FlagSet, "output")
			pretty := boolFlagValue(cmd.FlagSet, "pretty")
			return d.PrintOutput(resp, output, pretty)
		}

		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		if err := validatePromotedPurchaseScope(requestCtx, client, promotedPurchaseID, cfg, "view"); err != nil {
			return err
		}

		resp, err := client.GetPromotedPurchase(requestCtx, promotedPurchaseID, getOpts...)
		if err != nil {
			return fmt.Errorf("%s: failed to fetch: %w", errorPrefix, err)
		}

		output := stringFlagValue(cmd.FlagSet, "output")
		pretty := boolFlagValue(cmd.FlagSet, "pretty")
		return d.PrintOutput(resp, output, pretty)
	}
}

func promotedPurchaseFieldsUsage(flagName string) string {
	switch flagName {
	case "iap-fields":
		return "fields[inAppPurchases] for included in-app purchases (comma-separated)"
	case "subscription-fields":
		return "fields[subscriptions] for included subscriptions (comma-separated)"
	default:
		return "Sparse fields for included products (comma-separated)"
	}
}

func bindStringFlagIfMissing(fs *flag.FlagSet, name, usage string) {
	if fs == nil || strings.TrimSpace(name) == "" || fs.Lookup(name) != nil {
		return
	}
	fs.String(name, "", usage)
}

func bindOwnerIDFlagIfMissing(fs *flag.FlagSet, name, resourceType, usage string) {
	if fs == nil || strings.TrimSpace(name) == "" || fs.Lookup(name) != nil {
		return
	}
	if strings.TrimSpace(resourceType) == "" {
		fs.String(name, "", usage)
		return
	}
	shared.BindResourceIDFlag(fs, name, strings.TrimSpace(resourceType), usage)
}

func validateExplicitPromotedPurchaseFields(fs *flag.FlagSet) error {
	for _, name := range []string{"iap-fields", "subscription-fields"} {
		if shared.FlagProvided(fs, name) && strings.TrimSpace(stringFlagValue(fs, name)) == "" {
			return fmt.Errorf("--%s must not be empty", name)
		}
	}
	return nil
}

func configureScopedPromotedPurchasesUpdateCommand(cmd *ffcli.Command, cfg ScopedPromotedPurchasesCommandConfig) {
	if cmd == nil || cmd.FlagSet == nil {
		return
	}
	d := cfg.Deps

	cmd.ShortUsage = fmt.Sprintf("%s update --promoted-purchase-id PROMO_ID [--visible-for-all-users true|false] [--enabled true|false]", cfg.PathPrefix)
	cmd.ShortHelp = fmt.Sprintf("Update a promoted purchase for %s.", cfg.ProductSingular)
	cmd.LongHelp = fmt.Sprintf(`Update a promoted purchase for %s.

Examples:
  %s update --promoted-purchase-id "PROMO_ID" --visible-for-all-users false
  %s update --promoted-purchase-id "PROMO_ID" --enabled true`, cfg.ProductSingular, cfg.PathPrefix, cfg.PathPrefix)

	cmd.Exec = func(ctx context.Context, args []string) error {
		promotedPurchaseID := strings.TrimSpace(stringFlagValue(cmd.FlagSet, "promoted-purchase-id"))
		visibleForAllUsers, visibleForAllUsersSet := optionalBoolFlagValue(cmd.FlagSet, "visible-for-all-users")
		enabled, enabledSet := optionalBoolFlagValue(cmd.FlagSet, "enabled")
		errorPrefix := promotedPurchasesCommandErrorPrefix(cfg, "update")

		if promotedPurchaseID == "" {
			return d.RequiredFlag("--promoted-purchase-id")
		}
		if !visibleForAllUsersSet && !enabledSet {
			return d.UpdateFlagRequired(cmd.FlagSet, cmd.FlagSet.Lookup("visible-for-all-users").Value, cmd.FlagSet.Lookup("enabled").Value)
		}

		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}

		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()

		if err := validatePromotedPurchaseScope(requestCtx, client, promotedPurchaseID, cfg, "update"); err != nil {
			return err
		}

		attrs := asc.PromotedPurchaseUpdateAttributes{}
		if visibleForAllUsersSet {
			attrs.VisibleForAllUsers = &visibleForAllUsers
		}
		if enabledSet {
			attrs.Enabled = &enabled
		}

		resp, err := client.UpdatePromotedPurchase(requestCtx, promotedPurchaseID, attrs)
		if err != nil {
			return fmt.Errorf("%s: failed to update: %w", errorPrefix, err)
		}

		output := stringFlagValue(cmd.FlagSet, "output")
		pretty := boolFlagValue(cmd.FlagSet, "pretty")
		return d.PrintOutput(resp, output, pretty)
	}
}

func configureScopedPromotedPurchasesDeleteCommand(cmd *ffcli.Command, cfg ScopedPromotedPurchasesCommandConfig) {
	if cmd == nil || cmd.FlagSet == nil {
		return
	}
	d := cfg.Deps

	cmd.ShortUsage = fmt.Sprintf("%s delete --promoted-purchase-id PROMO_ID --confirm", cfg.PathPrefix)
	cmd.ShortHelp = fmt.Sprintf("Delete a promoted purchase for %s.", cfg.ProductSingular)
	cmd.LongHelp = fmt.Sprintf(`Delete a promoted purchase for %s by ID.

Examples:
  %s delete --promoted-purchase-id "PROMO_ID" --confirm`, cfg.ProductSingular, cfg.PathPrefix)

	cmd.Exec = func(ctx context.Context, args []string) error {
		confirm := boolFlagValue(cmd.FlagSet, "confirm")
		promotedPurchaseID := strings.TrimSpace(stringFlagValue(cmd.FlagSet, "promoted-purchase-id"))
		errorPrefix := promotedPurchasesCommandErrorPrefix(cfg, "delete")

		if promotedPurchaseID == "" {
			return d.RequiredFlag("--promoted-purchase-id")
		}
		if err := d.RequireConfirm(confirm); err != nil {
			return err
		}

		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}

		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()

		if err := validatePromotedPurchaseScope(requestCtx, client, promotedPurchaseID, cfg, "delete"); err != nil {
			return err
		}

		if err := client.DeletePromotedPurchase(requestCtx, promotedPurchaseID); err != nil {
			return fmt.Errorf("%s: failed to delete: %w", errorPrefix, err)
		}

		result := &asc.DeleteResult{
			ID:      promotedPurchaseID,
			Deleted: true,
		}

		output := stringFlagValue(cmd.FlagSet, "output")
		pretty := boolFlagValue(cmd.FlagSet, "pretty")
		return d.PrintOutput(result, output, pretty)
	}
}

func configureScopedPromotedPurchasesLinkCommand(cmd *ffcli.Command, cfg ScopedPromotedPurchasesCommandConfig) {
	if cmd == nil || cmd.FlagSet == nil {
		return
	}
	d := cfg.Deps

	cmd.ShortUsage = fmt.Sprintf("%s link --app APP_ID (--promoted-purchase-id PROMO_ID[,PROMO_ID...] | --clear --confirm)", cfg.PathPrefix)
	cmd.ShortHelp = fmt.Sprintf("Link or clear promoted purchases for %s while preserving %s.", cfg.ProductPlural, otherProductPlural(cfg.ProductType))
	cmd.LongHelp = fmt.Sprintf(`Link or clear promoted purchases for %s on an app.

--promoted-purchase-id is the complete new list for %s and replaces the current
one, so include the ID of every promoted purchase you want to keep. Run
%s list --app "APP_ID" --paginate to see it first. Existing promoted purchases
for %s are preserved.

Examples:
  %s link --app "APP_ID" --promoted-purchase-id "PROMO_ID"
  %s link --app "APP_ID" --promoted-purchase-id "PROMO_1,PROMO_2"
  %s link --app "APP_ID" --clear --confirm`, cfg.ProductPlural, cfg.ProductPlural, cfg.PathPrefix, otherProductPlural(cfg.ProductType), cfg.PathPrefix, cfg.PathPrefix, cfg.PathPrefix)

	cmd.Exec = func(ctx context.Context, args []string) error {
		appID := d.ResolveAppID(stringFlagValue(cmd.FlagSet, "app"))
		promotedIDs := stringFlagValue(cmd.FlagSet, "promoted-purchase-id")
		clear := boolFlagValue(cmd.FlagSet, "clear")
		confirm := boolFlagValue(cmd.FlagSet, "confirm")
		output := stringFlagValue(cmd.FlagSet, "output")
		pretty := boolFlagValue(cmd.FlagSet, "pretty")
		errorPrefix := promotedPurchasesCommandErrorPrefix(cfg, "link")

		if appID == "" {
			fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
			return shared.MissingRequiredUsageError("--app")
		}

		var scopedIDs []string
		if clear {
			if strings.TrimSpace(promotedIDs) != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --clear cannot be used with --promoted-purchase-id")
				return flag.ErrHelp
			}
			if !confirm {
				fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required with --clear")
				return shared.MissingRequiredUsageError("--confirm")
			}
		} else {
			scopedIDs = shared.SplitCSV(promotedIDs)
			if len(scopedIDs) == 0 {
				return d.RequiredFlag("--promoted-purchase-id")
			}
		}

		client, err := d.Client()
		if err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}

		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()

		preservedIDs, err := collectPreservedPromotedPurchaseIDs(requestCtx, d, client, appID, cfg.ProductType)
		if err != nil {
			return fmt.Errorf("%s: %w", errorPrefix, err)
		}

		for _, id := range scopedIDs {
			if err := validatePromotedPurchaseScope(requestCtx, client, id, cfg, "link"); err != nil {
				return err
			}
		}

		finalIDs := preservedIDs
		if !clear {
			finalIDs = mergePromotedPurchaseIDs(preservedIDs, scopedIDs)
		}

		if err := client.SetAppPromotedPurchases(requestCtx, appID, finalIDs); err != nil {
			return fmt.Errorf("%s: failed to link: %w", errorPrefix, err)
		}

		action := "linked"
		if clear {
			action = "cleared"
		}
		result := &asc.AppPromotedPurchasesLinkResult{
			AppID:               appID,
			PromotedPurchaseIDs: finalIDs,
			Action:              action,
		}

		return d.PrintOutput(result, output, pretty)
	}
}

func filterPromotedPurchasesByProductType(ctx context.Context, d *shared.Deps, client *asc.Client, resp *asc.PromotedPurchasesResponse, productType promotedPurchaseProductType) error {
	if resp == nil {
		return nil
	}

	filtered := resp.Data[:0]
	retainedProducts := make(map[string]struct{}, len(resp.Data))
	for _, item := range resp.Data {
		scope, err := promotedPurchaseScopeForResource(ctx, d, client, item)
		if err != nil {
			return err
		}
		if scope.productType == productType {
			filtered = append(filtered, item)
			retainedProducts[promotedPurchaseProductResourceKey(scope)] = struct{}{}
		}
	}
	resp.Data = filtered

	included, err := filterPromotedPurchaseIncluded(resp.Included, retainedProducts)
	if err != nil {
		return err
	}
	resp.Included = included
	return nil
}

func promotedPurchaseProductResourceKey(scope promotedPurchaseScope) string {
	resourceType := asc.ResourceTypeInAppPurchases
	if scope.productType == promotedPurchaseProductTypeSubscription {
		resourceType = asc.ResourceTypeSubscriptions
	}
	return string(resourceType) + "\x00" + scope.productID
}

func filterPromotedPurchaseIncluded(included json.RawMessage, retainedProducts map[string]struct{}) (json.RawMessage, error) {
	if len(included) == 0 || string(included) == "null" {
		return included, nil
	}

	var resources []json.RawMessage
	if err := json.Unmarshal(included, &resources); err != nil {
		return nil, fmt.Errorf("parse promoted purchase included resources: %w", err)
	}

	filtered := make([]json.RawMessage, 0, len(resources))
	for _, resource := range resources {
		var identifier struct {
			Type asc.ResourceType `json:"type"`
			ID   string           `json:"id"`
		}
		if err := json.Unmarshal(resource, &identifier); err != nil {
			return nil, fmt.Errorf("parse promoted purchase included resource: %w", err)
		}
		if strings.TrimSpace(string(identifier.Type)) == "" || strings.TrimSpace(identifier.ID) == "" {
			return nil, fmt.Errorf("parse promoted purchase included resource: missing type or id")
		}
		if _, ok := retainedProducts[string(identifier.Type)+"\x00"+identifier.ID]; ok {
			filtered = append(filtered, resource)
		}
	}

	encoded, err := json.Marshal(filtered)
	if err != nil {
		return nil, fmt.Errorf("encode promoted purchase included resources: %w", err)
	}
	return encoded, nil
}

func collectPreservedPromotedPurchaseIDs(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, scopedType promotedPurchaseProductType) ([]string, error) {
	firstPage, err := client.GetAppPromotedPurchases(ctx, appID, asc.Limit[asc.PromotedPurchasesOption](200))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch current promoted purchases: %w", err)
	}

	paginated, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetAppPromotedPurchases(ctx, appID, asc.NextURL[asc.PromotedPurchasesOption](nextURL))
	})
	if err != nil {
		return nil, fmt.Errorf("paginate current promoted purchases: %w", err)
	}

	resp, ok := paginated.(*asc.PromotedPurchasesResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", paginated)
	}

	preserved := make([]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		scope, err := promotedPurchaseScopeForResource(ctx, d, client, item)
		if err != nil {
			return nil, err
		}
		if scope.productType != scopedType {
			preserved = append(preserved, strings.TrimSpace(item.ID))
		}
	}

	return preserved, nil
}

func validatePromotedPurchaseScope(ctx context.Context, client *asc.Client, promotedPurchaseID string, cfg ScopedPromotedPurchasesCommandConfig, action string) error {
	promotedPurchaseID = strings.TrimSpace(promotedPurchaseID)
	if promotedPurchaseID == "" {
		return nil
	}

	scope, err := promotedPurchaseScopeByID(ctx, cfg.Deps, client, promotedPurchaseID)
	if err != nil {
		return fmt.Errorf("%s: %w", promotedPurchasesCommandErrorPrefix(cfg, action), err)
	}
	if scope.productType != cfg.ProductType {
		return shared.WithDiagnostic(
			shared.NewValidationError(fmt.Errorf("%s: promoted purchase %q belongs to %s %q, not %s", promotedPurchasesCommandErrorPrefix(cfg, action), promotedPurchaseID, promotedPurchaseLabel(scope.productType), scope.productID, cfg.ProductSingular)),
			shared.DiagnosticInvalidInput,
			"",
		)
	}
	return nil
}

func promotedPurchaseScopeForResource(ctx context.Context, d *shared.Deps, client *asc.Client, item asc.Resource[asc.PromotedPurchaseAttributes]) (promotedPurchaseScope, error) {
	if scope, ok, err := promotedPurchaseScopeFromRelationships(item.Relationships); ok || err != nil {
		return scope, err
	}
	return promotedPurchaseScopeByID(ctx, d, client, item.ID)
}

func promotedPurchaseScopeByID(ctx context.Context, d *shared.Deps, client *asc.Client, promotedPurchaseID string) (promotedPurchaseScope, error) {
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	resp, err := client.GetPromotedPurchase(requestCtx, strings.TrimSpace(promotedPurchaseID),
		asc.WithPromotedPurchaseInclude([]string{"inAppPurchaseV2", "subscription"}))
	if err != nil {
		return promotedPurchaseScope{}, fmt.Errorf("failed to fetch promoted purchase %q: %w", promotedPurchaseID, err)
	}
	scope, ok, err := promotedPurchaseScopeFromRelationships(resp.Data.Relationships)
	if err != nil {
		return promotedPurchaseScope{}, err
	}
	if !ok {
		return promotedPurchaseScope{}, fmt.Errorf("promoted purchase %q is missing product relationships", promotedPurchaseID)
	}
	return scope, nil
}

func promotedPurchaseScopeFromRelationships(raw json.RawMessage) (promotedPurchaseScope, bool, error) {
	if len(raw) == 0 {
		return promotedPurchaseScope{}, false, nil
	}

	var relationships promotedPurchaseRelationships
	if err := json.Unmarshal(raw, &relationships); err != nil {
		return promotedPurchaseScope{}, false, fmt.Errorf("parse promoted purchase relationships: %w", err)
	}

	if relationships.InAppPurchaseV2 != nil {
		id := strings.TrimSpace(relationships.InAppPurchaseV2.Data.ID)
		if id != "" {
			return promotedPurchaseScope{productType: promotedPurchaseProductTypeInAppPurchase, productID: id}, true, nil
		}
	}
	if relationships.Subscription != nil {
		id := strings.TrimSpace(relationships.Subscription.Data.ID)
		if id != "" {
			return promotedPurchaseScope{productType: promotedPurchaseProductTypeSubscription, productID: id}, true, nil
		}
	}

	return promotedPurchaseScope{}, false, nil
}

func mergePromotedPurchaseIDs(preservedIDs, scopedIDs []string) []string {
	seen := make(map[string]struct{}, len(preservedIDs)+len(scopedIDs))
	merged := make([]string, 0, len(preservedIDs)+len(scopedIDs))
	for _, id := range append(append([]string{}, preservedIDs...), scopedIDs...) {
		trimmed := strings.TrimSpace(id)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		merged = append(merged, trimmed)
	}
	return merged
}

func promotedPurchasesCommandErrorPrefix(cfg ScopedPromotedPurchasesCommandConfig, subcommand string) string {
	prefix := strings.TrimSpace(strings.TrimPrefix(cfg.PathPrefix, "asc "))
	if prefix == "" {
		return subcommand
	}
	if strings.TrimSpace(subcommand) == "" {
		return prefix
	}
	return prefix + " " + subcommand
}

func promotedPurchaseLabel(productType promotedPurchaseProductType) string {
	switch productType {
	case promotedPurchaseProductTypeInAppPurchase:
		return "in-app purchase"
	case promotedPurchaseProductTypeSubscription:
		return "subscription"
	default:
		return "unknown product"
	}
}

func otherProductPlural(productType promotedPurchaseProductType) string {
	switch productType {
	case promotedPurchaseProductTypeInAppPurchase:
		return "subscriptions"
	case promotedPurchaseProductTypeSubscription:
		return "in-app purchases"
	default:
		return "other products"
	}
}

func stringFlagValue(fs *flag.FlagSet, name string) string {
	if fs == nil {
		return ""
	}
	if f := fs.Lookup(name); f != nil {
		return strings.TrimSpace(f.Value.String())
	}
	return ""
}

func intFlagValue(fs *flag.FlagSet, name string) int {
	value := stringFlagValue(fs, name)
	if value == "" {
		return 0
	}
	parsed, _ := strconv.Atoi(value)
	return parsed
}

func boolFlagValue(fs *flag.FlagSet, name string) bool {
	value := stringFlagValue(fs, name)
	if value == "" {
		return false
	}
	parsed, _ := strconv.ParseBool(value)
	return parsed
}

func optionalBoolFlagValue(fs *flag.FlagSet, name string) (bool, bool) {
	if fs == nil {
		return false, false
	}
	f := fs.Lookup(name)
	if f == nil {
		return false, false
	}
	if value, ok := f.Value.(*shared.OptionalBool); ok {
		return value.Value(), value.IsSet()
	}
	raw := strings.TrimSpace(f.Value.String())
	if raw == "" {
		return false, false
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false
	}
	return parsed, true
}
