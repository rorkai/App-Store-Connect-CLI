package iap

import (
	"context"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

var iapListStates = []string{
	"MISSING_METADATA",
	"WAITING_FOR_UPLOAD",
	"PROCESSING_CONTENT",
	"READY_TO_SUBMIT",
	"WAITING_FOR_REVIEW",
	"IN_REVIEW",
	"DEVELOPER_ACTION_NEEDED",
	"PENDING_BINARY_APPROVAL",
	"APPROVED",
	"DEVELOPER_REMOVED_FROM_SALE",
	"REMOVED_FROM_SALE",
	"REJECTED",
}

var iapListIncludes = []string{"inAppPurchaseLocalizations", "content", "appStoreReviewScreenshot", "promotedPurchase", "iapPriceSchedule", "inAppPurchaseAvailability", "images", "offerCodes", "versions"}

// iapIncludedResources maps each --include value that has no dedicated
// sparse-field flag to the resource it returns.
var iapIncludedResources = map[string]string{
	"inAppPurchaseLocalizations": "inAppPurchaseLocalizations",
	"content":                    "inAppPurchaseContents",
	"appStoreReviewScreenshot":   "inAppPurchaseAppStoreReviewScreenshots",
	"promotedPurchase":           "promotedPurchases",
	"iapPriceSchedule":           "inAppPurchasePriceSchedules",
	"inAppPurchaseAvailability":  "inAppPurchaseAvailabilities",
	"images":                     "inAppPurchaseImages",
	"offerCodes":                 "inAppPurchaseOfferCodes",
}

var iapViewIncludes = []string{"inAppPurchaseLocalizations", "pricePoints", "content", "appStoreReviewScreenshot", "promotedPurchase", "iapPriceSchedule", "inAppPurchaseAvailability", "images", "offerCodes", "versions"}

var iapListSortValues = []string{"name", "-name", "inAppPurchaseType", "-inAppPurchaseType"}

// NewIAPCommand returns the in-app purchases command group.
func NewIAPCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "iap",
		ShortUsage: "asc iap <subcommand> [flags]",
		ShortHelp:  "Manage in-app purchases in App Store Connect.",
		LongHelp: `Manage in-app purchases in App Store Connect.

Examples:
  asc iap list --app "APP_ID"
  asc iap pricing summary --app "APP_ID"
  asc iap view --id "IAP_ID"
  asc iap create --app "APP_ID" --type CONSUMABLE --ref-name "Pro" --product-id "com.example.pro"
  asc iap import --app "APP_ID" --file "./iap.json" --confirm
  asc iap setup --app "APP_ID" --type NON_CONSUMABLE --reference-name "Pro Lifetime" --product-id "com.example.lifetime" --price "3.99" --base-territory "United States"
  asc iap update --id "IAP_ID" --ref-name "New Name"
  asc iap delete --id "IAP_ID" --confirm
  asc iap versions list --iap-id "IAP_ID"
  asc iap versions localizations list --version-id "IAP_VERSION_ID"
  asc iap versions images create --version-id "IAP_VERSION_ID" --file "./image.png"
  asc iap pricing availability set --iap-id "IAP_ID" --territories "US,Canada"
  asc iap offer-codes create --iap-id "IAP_ID" --name "SPRING" --prices "USA:PRICE_POINT_ID"
  asc iap promoted-purchases create --app "APP_ID" --product-id "IAP_ID" --visible-for-all-users true`,
	},
		newIAPListCommand(d),
		newIAPVersionsCommand(d),
		newIAPPricingCommand(d),
		newIAPGetCommand(d),
		newIAPCreateCommand(d),
		newIAPImportCommand(d),
		newIAPSetupCommand(d),
		newIAPUpdateCommand(d),
		newIAPDeleteCommand(d),
		newIAPReviewScreenshotsCommand(d),
		newIAPPromotedPurchasesCommand(d),
		newIAPContentCommand(d),
		newIAPOfferCodesCommand(d),
	)
}

// newIAPListCommand returns the iap list subcommand.
func newIAPListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("list", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	productID := fs.String("product-id", "", "Filter by product ID(s), comma-separated")
	name := fs.String("name", "", "Filter by name(s), comma-separated")
	state := fs.String("state", "", "Filter by state(s), comma-separated: "+strings.Join(iapListStates, ", "))
	iapType := fs.String("type", "", "Filter by type(s), comma-separated: "+strings.Join(asc.ValidIAPTypes, ", "))
	sort := fs.String("sort", "", "Sort by (comma-separated): "+strings.Join(iapListSortValues, ", "))
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	legacy := fs.Bool("legacy", false, "Use legacy v1 in-app purchases endpoint")
	include := fs.String("include", "", "Include relationships (comma-separated, v2 only): "+strings.Join(iapListIncludes, ", "))
	includedFields := shared.BindIncludedFieldFlags(fs, iapIncludedResources)
	includeVersions := fs.Bool("include-versions", false, "Include related in-app purchase versions (v2 only)")
	versionsLimit := fs.Int("versions-limit", 0, "Maximum included versions (1-50, v2 only)")
	fields := fs.String("fields", "", "fields[inAppPurchases] (comma-separated, v2 only)")
	versionFields := fs.String("version-fields", "", "fields[inAppPurchaseVersions] (comma-separated, v2 only)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc iap list [flags]",
		ShortHelp:  "List in-app purchases for an app.",
		LongHelp: `List in-app purchases for an app.

Examples:
  asc iap list --app "APP_ID"
  asc iap list --app "APP_ID" --product-id "com.example.pro"
  asc iap list --app "APP_ID" --state READY_TO_SUBMIT --type CONSUMABLE --sort name
  asc iap list --app "APP_ID" --limit 50
  asc iap list --app "APP_ID" --paginate
  asc iap list --app "APP_ID" --include-versions --versions-limit 10
  asc iap list --app "APP_ID" --include appStoreReviewScreenshot,inAppPurchaseLocalizations
  asc iap list --app "APP_ID" --fields name,versions
  asc iap list --app "APP_ID" --legacy`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "iap list", 200, "product-id", "name", "state", "type", "sort", "limit", "include", "include-versions", "versions-limit", "fields", "version-fields"); err != nil {
				return err
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" && strings.TrimSpace(*next) == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			if *versionsLimit != 0 && (*versionsLimit < 1 || *versionsLimit > 50) {
				return d.InvalidUsageError("iap list: --versions-limit must be between 1 and 50")
			}
			if *legacy && strings.TrimSpace(*fields) != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("iap list: --fields requires the v2 endpoint"), shared.DiagnosticConflictingInput, "--legacy")
			}
			if *legacy && shared.FlagProvided(fs, "include") {
				return shared.WithDiagnostic(d.InvalidUsageError("iap list: --include requires the v2 endpoint"), shared.DiagnosticConflictingInput, "--legacy")
			}
			if *legacy && (*includeVersions || *versionsLimit != 0 || strings.TrimSpace(*versionFields) != "") {
				return shared.WithDiagnostic(d.InvalidUsageError("iap list: --include-versions, --versions-limit, and --version-fields require the v2 endpoint"), shared.DiagnosticConflictingInput, "--legacy")
			}
			for _, name := range []string{"product-id", "name", "state", "type", "sort"} {
				if *legacy && shared.FlagProvided(fs, name) {
					return shared.WithDiagnostic(d.InvalidUsageErrorf("iap list: --%s requires the v2 endpoint", name), shared.DiagnosticConflictingInput, "--legacy")
				}
			}
			for _, selector := range []struct {
				name  string
				value string
			}{
				{"product-id", *productID},
				{"name", *name},
				{"state", *state},
				{"type", *iapType},
				{"sort", *sort},
			} {
				if shared.FlagProvided(fs, selector.name) && strings.TrimSpace(selector.value) == "" {
					return d.InvalidUsageErrorf("iap list: --%s must not be empty", selector.name)
				}
			}

			productIDValues, err := normalizeIAPListCSV(*productID, "--product-id")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap list: %w", err))
			}
			nameValues, err := normalizeIAPListCSV(*name, "--name")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap list: %w", err))
			}
			stateValues, err := normalizeIAPListEnum(*state, "--state", iapListStates)
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap list: %w", err))
			}
			typeValues, err := normalizeIAPListEnum(*iapType, "--type", asc.ValidIAPTypes)
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap list: %w", err))
			}
			sortValues, err := normalizeIAPListSort(*sort)
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap list: %w", err))
			}
			fieldValues, err := shared.NormalizeSelection(*fields, iapVersionIAPFields, "--fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap list: %w", err))
			}
			includeValues, err := shared.NormalizeSelection(*include, iapListIncludes, "--include")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap list: %w", err))
			}
			included, err := includedFields.ResolveWith(d, "iap list", *next, includeValues)
			if err != nil {
				return err
			}
			if *includeVersions {
				includeValues = append(includeValues, "versions")
			}
			versionFieldValues, err := shared.NormalizeSelection(*versionFields, iapVersionFields, "--version-fields")
			if err != nil {
				return d.UsageErr(fmt.Errorf("iap list: %w", err))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.IAPOption{
				asc.Limit[asc.IAPOption](*limit),
				asc.NextURL[asc.IAPOption](*next),
				asc.WithIAPProductIDs(productIDValues),
				asc.WithIAPNames(nameValues),
				asc.WithIAPStates(stateValues),
				asc.WithIAPTypes(typeValues),
				asc.WithIAPSort(sortValues),
				asc.WithIAPFields(fieldValues),
				asc.WithIAPNestedVersionsLimit(*versionsLimit),
				asc.WithIAPVersionFields(versionFieldValues),
				asc.WithIAPInclude(includeValues),
				asc.WithIncludedFields[asc.IAPOption](included),
			}

			if *paginate {
				paginateOpts := append([]asc.IAPOption{asc.Limit[asc.IAPOption](200)}, opts...)
				if *legacy {
					firstPage, err := client.GetInAppPurchases(requestCtx, resolvedAppID, paginateOpts...)
					if err != nil {
						return fmt.Errorf("iap list: failed to fetch: %w", err)
					}

					resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetInAppPurchases(ctx, resolvedAppID, asc.NextURL[asc.IAPOption](nextURL))
					})
					if err != nil {
						return fmt.Errorf("iap list: %w", err)
					}

					return d.PrintOutput(resp, *output.Output, *output.Pretty)
				}

				firstPage, err := client.GetInAppPurchasesV2(requestCtx, resolvedAppID, paginateOpts...)
				if err != nil {
					return withMissingAvailabilityHint(fmt.Errorf("iap list: failed to fetch: %w", err), *next)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetInAppPurchasesV2(ctx, resolvedAppID, asc.NextURL[asc.IAPOption](nextURL))
				})
				if err != nil {
					return withMissingAvailabilityHint(fmt.Errorf("iap list: %w", err), *next)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			if *legacy {
				resp, err := client.GetInAppPurchases(requestCtx, resolvedAppID, opts...)
				if err != nil {
					return fmt.Errorf("iap list: failed to fetch: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetInAppPurchasesV2(requestCtx, resolvedAppID, opts...)
			if err != nil {
				return withMissingAvailabilityHint(fmt.Errorf("iap list: failed to fetch: %w", err), *next)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newIAPGetCommand returns the iap view subcommand.
func newIAPGetCommand(d *shared.Deps) *ffcli.Command {
	var (
		legacy         *bool
		appID          *string
		productIDGiven func() bool
		opts           []asc.IAPGetOption
	)

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "view",
		ShortUsage: "asc iap view --id \"IAP_ID\"",
		ShortHelp:  "View an in-app purchase by ID, product ID, or exact name.",
		LongHelp: `View an in-app purchase by ID, product ID, or exact name.

A product ID or name needs --app (or ASC_APP_ID).

Examples:
  asc iap view --id "IAP_ID"
  asc iap view --id "com.example.pro" --app "APP_ID"
  asc iap view --id "IAP_ID" --include-versions --versions-limit 10
  asc iap view --id "IAP_ID" --include appStoreReviewScreenshot,inAppPurchaseLocalizations
  asc iap view --id "IAP_ID" --fields name,versions
  asc iap view --id "IAP_ID" --legacy`,
		IDFlag:  "id",
		IDUsage: "In-app purchase ID, product ID, or exact current name",
		IDType:  "inAppPurchases",
		Deps:    d,
		Flags: func(fs *flag.FlagSet) func() error {
			shared.BindFlagAlias(fs, "iap-id", "id")
			productIDGiven = shared.BindProductIDFlag(fs, "id")
			appID = fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env; required when --id uses a product ID or name)")
			legacy = fs.Bool("legacy", false, "Use legacy v1 in-app purchase endpoint")
			include := fs.String("include", "", "Include relationships (comma-separated, v2 only): "+strings.Join(iapViewIncludes, ", "))
			includedResources := maps.Clone(iapIncludedResources)
			includedResources["pricePoints"] = "inAppPurchasePricePoints"
			includedFields := shared.BindIncludedFieldFlags(fs, includedResources)
			includeVersions := fs.Bool("include-versions", false, "Include related in-app purchase versions (v2 only)")
			versionsLimit := fs.Int("versions-limit", 0, "Maximum included versions (1-50, v2 only)")
			fields := fs.String("fields", "", "fields[inAppPurchases] (comma-separated, v2 only)")
			versionFields := fs.String("version-fields", "", "fields[inAppPurchaseVersions] (comma-separated, v2 only)")
			return func() error {
				if *versionsLimit != 0 && (*versionsLimit < 1 || *versionsLimit > 50) {
					return d.InvalidUsageError("iap view: --versions-limit must be between 1 and 50")
				}
				if *legacy && strings.TrimSpace(*fields) != "" {
					return shared.WithDiagnostic(d.InvalidUsageError("iap view: --fields requires the v2 endpoint"), shared.DiagnosticConflictingInput, "--legacy")
				}
				if *legacy && shared.FlagProvided(fs, "include") {
					return shared.WithDiagnostic(d.InvalidUsageError("iap view: --include requires the v2 endpoint"), shared.DiagnosticConflictingInput, "--legacy")
				}
				if *legacy && (*includeVersions || *versionsLimit != 0 || strings.TrimSpace(*versionFields) != "") {
					return shared.WithDiagnostic(d.InvalidUsageError("iap view: --include-versions, --versions-limit, and --version-fields require the v2 endpoint"), shared.DiagnosticConflictingInput, "--legacy")
				}
				fieldValues, err := shared.NormalizeSelection(*fields, iapVersionIAPFields, "--fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("iap view: %w", err))
				}
				includeValues, err := shared.NormalizeSelection(*include, iapViewIncludes, "--include")
				if err != nil {
					return d.UsageErr(fmt.Errorf("iap view: %w", err))
				}
				included, err := includedFields.ResolveWith(d, "iap view", "", includeValues)
				if err != nil {
					return err
				}
				if *includeVersions {
					includeValues = append(includeValues, "versions")
				}
				versionFieldValues, err := shared.NormalizeSelection(*versionFields, iapVersionFields, "--version-fields")
				if err != nil {
					return d.UsageErr(fmt.Errorf("iap view: %w", err))
				}
				if productIDGiven() {
					if err := d.RequireAppForProductID(fs, "id", d.ResolveAppSelector(*appID).Value); err != nil {
						return err
					}
				} else if err := d.RequireAppForStableSelector(d.ResolveAppSelector(*appID).Value, fs.Lookup("id").Value.String(), "--id"); err != nil {
					return err
				}
				opts = []asc.IAPGetOption{
					asc.WithIAPGetFields(fieldValues),
					asc.WithIAPGetNestedVersionsLimit(*versionsLimit),
					asc.WithIAPGetVersionFields(versionFieldValues),
					asc.WithIAPGetInclude(includeValues),
					asc.WithIncludedFields[asc.IAPGetOption](included),
				}
				return nil
			}
		},
		NotFoundHint: "--id takes the in-app purchase's ID, product ID or exact name. Find it with asc iap list --app APP_ID --paginate --output json and use its data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			appSelector := d.ResolveAppSelector(*appID)
			if productIDGiven() {
				resolved, err := shared.ResolveIAPProductIDWithAppSelector(ctx, client, appSelector, id)
				if err != nil {
					return nil, err
				}
				id = resolved
			} else if shared.SelectorNeedsLookup(id) || appSelector.Source == shared.AppSelectorFromFlag {
				resolved, err := shared.ResolveIAPIDWithAppSelector(ctx, client, appSelector, id)
				if err != nil {
					return nil, err
				}
				id = resolved
			}
			if *legacy {
				return client.GetInAppPurchase(ctx, id)
			}
			resp, err := client.GetInAppPurchaseV2(ctx, id, opts...)
			if err != nil {
				return nil, withMissingAvailabilityHint(err, "")
			}
			return resp, nil
		},
	})
}

// newIAPCreateCommand returns the iap create subcommand.
func newIAPCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	iapType := fs.String("type", "", "IAP type: CONSUMABLE, NON_CONSUMABLE, NON_RENEWING_SUBSCRIPTION")
	refName := fs.String("ref-name", "", "Reference name")
	productID := fs.String("product-id", "", "Product ID (e.g., com.example.product)")
	familySharable := fs.Bool("family-sharable", false, "Enable Family Sharing (cannot be undone)")
	reviewNote := fs.String("review-note", "", "Review note for App Review")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc iap create [flags]",
		ShortHelp:  "Create a new in-app purchase.",
		LongHelp: `Create a new in-app purchase.

Examples:
  asc iap create --app "APP_ID" --type CONSUMABLE --ref-name "Pro" --product-id "com.example.pro"
  asc iap create --app "APP_ID" --type NON_CONSUMABLE --ref-name "Lifetime" --product-id "com.example.lifetime" --family-sharable
  asc iap create --app "APP_ID" --type CONSUMABLE --ref-name "Pro" --product-id "com.example.pro" --review-note "Purchase from Settings > Upgrade"

To create it with its localization, price, availability, and review screenshot
in one step, use asc iap setup.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			normalizedType, err := normalizeIAPType(*iapType)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.HelpErrorFor(err)
			}

			name := strings.TrimSpace(*refName)
			if name == "" {
				return d.RequiredFlag("--ref-name")
			}

			product := strings.TrimSpace(*productID)
			if product == "" {
				return d.RequiredFlag("--product-id")
			}

			note := strings.TrimSpace(*reviewNote)
			if shared.FlagProvided(fs, "review-note") && note == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --review-note cannot be empty")
				return flag.ErrHelp
			}
			if message := validation.ProductReviewNoteOverLimit("--review-note", note); message != "" {
				return d.InvalidUsageError(message)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.InAppPurchaseV2CreateAttributes{
				Name:              name,
				ProductID:         product,
				InAppPurchaseType: normalizedType,
				ReviewNote:        note,
			}
			if *familySharable {
				attrs.FamilySharable = true
			}

			resp, err := client.CreateInAppPurchaseV2(requestCtx, resolvedAppID, attrs)
			if err != nil {
				return fmt.Errorf("iap create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newIAPUpdateCommand returns the iap update subcommand.
func newIAPUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("update", flag.ExitOnError)

	iapID := shared.BindResourceIDFlag(fs, "id", "inAppPurchases", "In-app purchase ID")
	shared.BindFlagAlias(fs, "iap-id", "id")
	refName := fs.String("ref-name", "", "Reference name")
	familySharable := fs.Bool("family-sharable", false, "Enable Family Sharing (cannot be undone)")
	reviewNote := fs.String("review-note", "", "Review note for App Review")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc iap update [flags]",
		ShortHelp:  "Update an in-app purchase.",
		LongHelp: `Update an in-app purchase.

Examples:
  asc iap update --id "IAP_ID" --ref-name "New Name"
  asc iap update --id "IAP_ID" --family-sharable
  asc iap update --id "IAP_ID" --review-note "Purchase from Settings > Upgrade"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*iapID)
			if id == "" {
				return d.RequiredFlag("--id")
			}

			name := strings.TrimSpace(*refName)
			note := strings.TrimSpace(*reviewNote)
			if shared.FlagProvided(fs, "review-note") && note == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --review-note cannot be empty")
				return flag.ErrHelp
			}
			if message := validation.ProductReviewNoteOverLimit("--review-note", note); message != "" {
				return d.InvalidUsageError(message)
			}
			if name == "" && note == "" && !*familySharable {
				return d.UpdateFlagRequired(fs, refName, familySharable, reviewNote)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.InAppPurchaseV2UpdateAttributes{}
			if name != "" {
				attrs.Name = &name
			}
			if note != "" {
				attrs.ReviewNote = &note
			}
			if *familySharable {
				val := true
				attrs.FamilySharable = &val
			}

			resp, err := client.UpdateInAppPurchaseV2(requestCtx, id, attrs)
			if err != nil {
				return fmt.Errorf("iap update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newIAPDeleteCommand returns the iap delete subcommand.
func newIAPDeleteCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:       d,
		Name:       "delete",
		ShortUsage: "asc iap delete --id \"IAP_ID\" --confirm",
		ShortHelp:  "Delete an in-app purchase.",
		LongHelp: `Delete an in-app purchase.

Examples:
  asc iap delete --id "IAP_ID" --confirm`,
		IDFlag:  "id",
		IDUsage: "In-app purchase ID",
		IDType:  "inAppPurchases",
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return shared.WithDeleteRefusalHint(client.DeleteInAppPurchaseV2(ctx, id),
				"Look at its state and versions with asc iap view --id IAP_ID and asc iap versions list --iap-id IAP_ID. To stop selling an approved in-app purchase instead, remove it from sale in App Store Connect.")
		},
		Result: func(id string) any {
			return &asc.DeleteResult{ID: id, Deleted: true}
		},
	})
}

func normalizeIAPType(value string) (string, error) {
	normalized := strings.TrimSpace(strings.ToUpper(value))
	if normalized == "" {
		return "", &shared.MissingFlagError{Flag: "--type"}
	}
	if slices.Contains(asc.ValidIAPTypes, normalized) {
		return normalized, nil
	}
	return "", fmt.Errorf("--type must be one of: %s", strings.Join(asc.ValidIAPTypes, ", "))
}

func normalizeIAPListCSV(value, flagName string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}

	parts := strings.Split(value, ",")
	values := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, fmt.Errorf("%s must not contain empty values", flagName)
		}
		if _, ok := seen[part]; ok {
			continue
		}
		seen[part] = struct{}{}
		values = append(values, part)
	}
	return values, nil
}

func normalizeIAPListEnum(value, flagName string, allowed []string) ([]string, error) {
	values, err := normalizeIAPListCSV(value, flagName)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(values))
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.ToUpper(value)
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		if !slices.Contains(allowed, value) {
			return nil, fmt.Errorf("%s must be one of: %s", flagName, strings.Join(allowed, ", "))
		}
		normalized = append(normalized, value)
	}
	return normalized, nil
}

func normalizeIAPListSort(value string) ([]string, error) {
	values, err := normalizeIAPListCSV(value, "--sort")
	if err != nil {
		return nil, err
	}
	for _, value := range values {
		if !slices.Contains(iapListSortValues, value) {
			return nil, fmt.Errorf("--sort must be one of: %s", strings.Join(iapListSortValues, ", "))
		}
	}
	return values, nil
}
