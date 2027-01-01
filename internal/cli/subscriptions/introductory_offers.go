package subscriptions

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const subscriptionIntroductoryOfferCreateTimeout = 5 * time.Minute

const subscriptionIntroductoryOfferCreateSelectorGuidance = `Try:
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --all-territories --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
For help:
  asc subscriptions offers introductory create --help
`

// newSubscriptionsIntroductoryOffersCommand returns the introductory offers command group.
func newSubscriptionsIntroductoryOffersCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "introductory-offers",
		ShortUsage: "asc subscriptions introductory-offers <subcommand> [flags]",
		ShortHelp:  "Manage subscription introductory offers.",
		LongHelp: `Manage subscription introductory offers.

Examples:
  asc subscriptions offers introductory summary --subscription-id "SUB_ID"
  asc subscriptions offers introductory list --subscription-id "SUB_ID"
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory import --subscription-id "SUB_ID" --input "./offers.csv" --offer-duration ONE_WEEK --offer-mode FREE_TRIAL --number-of-periods 1 --confirm`,
	},
		newSubscriptionsIntroductoryOffersListCommand(d),
		newSubscriptionsIntroductoryOffersSummaryCommand(d),
		newSubscriptionsIntroductoryOffersGetCommand(d),
		newSubscriptionsIntroductoryOffersCreateCommand(d),
		newSubscriptionsIntroductoryOffersImportCommand(d),
		newSubscriptionsIntroductoryOffersUpdateCommand(d),
		newSubscriptionsIntroductoryOffersDeleteCommand(d),
	)
}

// newSubscriptionsIntroductoryOffersListCommand returns the introductory offers list subcommand.
func newSubscriptionsIntroductoryOffersListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("introductory-offers list", flag.ExitOnError)

	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	territory := fs.String("territory", "", "Filter by territories (comma-separated; alpha-2, alpha-3, or English name, e.g. USA,GB)")
	include := fs.String("include", "", "Relationships to include (comma-separated): "+strings.Join(subscriptionIntroductoryOfferIncludeList(), ", "))
	subscriptionFields := fs.String("subscription-fields", "", "Included subscription fields (comma-separated)")
	pricePointFields := fs.String("price-point-fields", "", "Included subscription price point fields (comma-separated)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc subscriptions introductory-offers list [flags]",
		ShortHelp:  "List introductory offers for a subscription.",
		LongHelp: `List introductory offers for a subscription.

Apple stores one offer per territory. For one row per kind of offer, and the
territories without one, use asc subscriptions offers introductory summary.

Examples:
  asc subscriptions introductory-offers list --subscription-id "SUB_ID"
  asc subscriptions introductory-offers list --subscription-id "SUB_ID" --territory USA,GBR --include territory
  asc subscriptions introductory-offers list --subscription-id "SUB_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions introductory-offers list", 200, "limit", "territory", "include", "subscription-fields", "price-point-fields"); err != nil {
				return err
			}

			id := strings.TrimSpace(*subscriptionID)
			if id == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--subscription-id")
			}

			selectedTerritories, err := normalizeOptionalTerritoryFilter(fs, *territory)
			if err != nil {
				return d.UsageErr(err)
			}
			selectedIncludes, err := normalizeOptionalSelection(fs, "include", *include, subscriptionIntroductoryOfferIncludeList())
			if err != nil {
				return d.UsageErr(err)
			}
			selectedSubscriptionFields, err := normalizeSparseFieldsFlag(d, fs, *next, "subscription-fields", *subscriptionFields, subscriptionFieldsList())
			if err != nil {
				return err
			}
			selectedPricePointFields, err := normalizeSparseFieldsFlag(d, fs, *next, "price-point-fields", *pricePointFields, subscriptionPricePointFieldsList())
			if err != nil {
				return err
			}
			selectedIncludes = appendIncludeForFields(selectedIncludes, selectedSubscriptionFields, "subscription")
			selectedIncludes = appendIncludeForFields(selectedIncludes, selectedPricePointFields, "subscriptionPricePoint")
			if format := shared.NormalizeOutputFormat(*output.Output); (format == "table" || format == "markdown") && strings.TrimSpace(*next) == "" && !slices.Contains(selectedIncludes, "territory") {
				// The table has a Territory column.
				selectedIncludes = append(selectedIncludes, "territory")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers list: %w", err)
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
				return shared.WithNotFoundRecovery(err, "--subscription-id", subscriptionIDNotFoundHint)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.SubscriptionIntroductoryOffersOption{
				asc.Limit[asc.SubscriptionIntroductoryOffersOption](*limit),
				asc.NextURL[asc.SubscriptionIntroductoryOffersOption](*next),
				asc.WithSubscriptionIntroductoryOffersTerritories(selectedTerritories),
				asc.WithSubscriptionIntroductoryOffersSubscriptionFields(selectedSubscriptionFields),
				asc.WithSubscriptionIntroductoryOffersPricePointFields(selectedPricePointFields),
				asc.WithSubscriptionIntroductoryOffersInclude(selectedIncludes),
			}

			if *paginate {
				paginateOpts := opts
				if strings.TrimSpace(*next) == "" {
					paginateOpts = append(paginateOpts, asc.Limit[asc.SubscriptionIntroductoryOffersOption](200))
				}
				firstPage, err := client.GetSubscriptionIntroductoryOffers(requestCtx, id, paginateOpts...)
				if err != nil {
					return withIDRecovery(fmt.Errorf("subscriptions introductory-offers list: failed to fetch: %w", err))
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetSubscriptionIntroductoryOffers(ctx, id, asc.NextURL[asc.SubscriptionIntroductoryOffersOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("subscriptions introductory-offers list: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetSubscriptionIntroductoryOffers(requestCtx, id, opts...)
			if err != nil {
				return withIDRecovery(fmt.Errorf("subscriptions introductory-offers list: failed to fetch: %w", err))
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsIntroductoryOffersGetCommand returns the introductory offers get subcommand.
func newSubscriptionsIntroductoryOffersGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("introductory-offers view", flag.ExitOnError)

	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	offerID := shared.BindResourceIDFlag(fs, "id", "subscriptionIntroductoryOffers", "Introductory offer ID")
	shared.BindFlagAlias(fs, "offer-id", "id")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc subscriptions introductory-offers view --subscription-id \"SUB_ID\" --id \"OFFER_ID\"",
		ShortHelp:  "View an introductory offer by subscription and offer ID.",
		LongHelp: `View an introductory offer by subscription and offer ID.

The subscription selector accepts a subscription ID, product ID, or exact current name.
Product IDs and names require --app to resolve the subscription.

Examples:
  asc subscriptions introductory-offers view --subscription-id "SUB_ID" --id "OFFER_ID"
  asc subscriptions introductory-offers view --app "APP_ID" --subscription-id "com.example.monthly" --id "OFFER_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			subID := strings.TrimSpace(*subscriptionID)
			if subID == "" {
				return d.RequiredFlag("--subscription-id")
			}

			id := strings.TrimSpace(*offerID)
			if id == "" {
				return d.RequiredFlag("--id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers view: %w", err)
			}

			subID, err = resolveSubscriptionReadIDWithTimeout(ctx, d, client, *appID, subID)
			if err != nil {
				return err
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := findSubscriptionIntroductoryOffer(requestCtx, client, subID, id)
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers view: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func findSubscriptionIntroductoryOffer(ctx context.Context, client *asc.Client, subscriptionID, offerID string) (*asc.SubscriptionIntroductoryOfferResponse, error) {
	firstPage, err := client.GetSubscriptionIntroductoryOffers(ctx, subscriptionID, asc.Limit[asc.SubscriptionIntroductoryOffersOption](200))
	if err != nil {
		return nil, err
	}

	errOfferFound := errors.New("introductory offer found")
	var found *asc.SubscriptionIntroductoryOfferResponse
	err = asc.PaginateEach(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetSubscriptionIntroductoryOffers(ctx, subscriptionID, asc.NextURL[asc.SubscriptionIntroductoryOffersOption](nextURL))
	}, func(page asc.PaginatedResponse) error {
		resp, ok := page.(*asc.SubscriptionIntroductoryOffersResponse)
		if !ok {
			return fmt.Errorf("unexpected page type %T", page)
		}
		for _, offer := range resp.Data {
			if offer.ID == offerID {
				found = &asc.SubscriptionIntroductoryOfferResponse{Data: offer}
				return errOfferFound
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errOfferFound) {
		return nil, err
	}
	if found != nil {
		return found, nil
	}

	return nil, withIntroductoryOfferNotFoundRecovery(fmt.Errorf("introductory offer %q not found for subscription %q: %w", offerID, subscriptionID, asc.ErrNotFound))
}

// newSubscriptionsIntroductoryOffersCreateCommand returns the introductory offers create subcommand.
func newSubscriptionsIntroductoryOffersCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("introductory-offers create", flag.ExitOnError)

	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	offerDuration := fs.String("offer-duration", "", "Offer duration: "+strings.Join(subscriptionOfferDurationValues, ", "))
	offerMode := fs.String("offer-mode", "", "Offer mode: "+strings.Join(subscriptionOfferModeValues, ", "))
	numberOfPeriods := fs.Int("number-of-periods", 0, "Number of periods (required)")
	startDate := fs.String("start-date", "", "Start date (YYYY-MM-DD)")
	endDate := fs.String("end-date", "", "End date (YYYY-MM-DD)")
	territory := shared.OnceCSVFlag(fs, "territory", "", "Territory for the offer, or several comma-separated for FREE_TRIAL (accepts alpha-2, alpha-3, or exact English country name; required unless --all-territories)")
	allTerritories := fs.Bool("all-territories", false, "Create introductory offers for all current subscription availability territories")
	pricePoint := shared.BindResourceIDFlag(fs, "price-point", "subscriptionPricePoints", "Subscription price point ID (required for paid offer modes)")
	targetPlanType := d.BindTargetSubscriptionPlanTypeFlag(fs)
	dryRun := fs.Bool("dry-run", false, "Print a summary without creating offers; single-territory mode makes no network requests")
	continueOnError := fs.Bool("continue-on-error", true, "Continue creating offers after a territory fails")
	workers := fs.Int("workers", defaultEqualizeWorkers, fmt.Sprintf("Number of concurrent API requests for several territories (1-%d; runs sequentially with --continue-on-error=false)", asc.BulkMutatingRequestLimit))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: `asc subscriptions offers introductory create --subscription-id "SUB_ID" (--territory "USA" | --all-territories) [flags]`,
		ShortHelp:  "Create an introductory offer.",
		LongHelp: `Create an introductory offer.

Paid offer modes (PAY_AS_YOU_GO, PAY_UP_FRONT) require --price-point, so
--all-territories and a --territory list support only FREE_TRIAL. To create paid
offers in several territories, use the import command with a price_point_id in
each row.

Examples:
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA,CAN,Germany" --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --all-territories --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1 --target-subscription-plan-type MONTHLY
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --all-territories --dry-run --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --dry-run --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1

With several territories, those that already have an introductory offer
whose dates overlap the new offer are skipped; an offer that ends on or before
--start-date (or today) does not block the new one. When the new offer starts
in the future, an existing future offer also blocks it, because a territory
holds only one future introductory offer. With
--target-subscription-plan-type, an existing offer for the other plan type
does not count as already existing.

Timeouts:
  An explicit ASC_TIMEOUT caps the full create operation. Without an override, the operation uses a 5m fallback while individual requests retain the standard request timeout.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*subscriptionID)
			if id == "" {
				return d.RequiredFlag("--subscription-id")
			}

			duration, err := normalizeSubscriptionOfferDuration(*offerDuration)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.HelpErrorFor(err)
			}

			mode, err := normalizeSubscriptionOfferMode(*offerMode)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.HelpErrorFor(err)
			}

			if *numberOfPeriods <= 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --number-of-periods is required")
				return requiredPositiveIntegerUsageError(fs, "number-of-periods")
			}

			planType, err := targetPlanType()
			if err != nil {
				return err
			}

			var normalizedStartDate string
			if strings.TrimSpace(*startDate) != "" {
				normalizedStartDate, err = shared.NormalizeDate(*startDate, "--start-date")
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return flag.ErrHelp
				}
			}

			var normalizedEndDate string
			if strings.TrimSpace(*endDate) != "" {
				normalizedEndDate, err = shared.NormalizeDate(*endDate, "--end-date")
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return flag.ErrHelp
				}
			}
			if err := shared.ValidateEndNotBeforeStart("--start-date", normalizedStartDate, "--end-date", normalizedEndDate); err != nil {
				return d.UsageErr(err)
			}
			if err := requireFutureIntroductoryOfferEndDate(d, normalizedEndDate); err != nil {
				return err
			}

			territoryProvided := shared.FlagProvided(fs, "territory")
			territoryID := strings.TrimSpace(*territory)
			if territoryProvided && territoryID == "" {
				return subscriptionIntroductoryOfferSelectorUsageError(d,
					shared.UsageErrorInvalidValue,
					"invalid value for --territory: cannot be empty",
				)
			}
			if territoryProvided && *allTerritories {
				return shared.WithDiagnostic(subscriptionIntroductoryOfferSelectorUsageError(d,
					shared.UsageErrorInvalidValue,
					"exactly one of --territory or --all-territories is required",
				), shared.DiagnosticConflictingInput, "--all-territories")
			}
			if !territoryProvided && !*allTerritories {
				return subscriptionIntroductoryOfferSelectorUsageError(d,
					shared.UsageErrorMissingRequired,
					"exactly one of --territory or --all-territories is required",
				)
			}

			selectedTerritories, err := introductoryOfferCreateSelection(territoryID)
			if err != nil {
				return shared.WithDiagnostic(
					subscriptionIntroductoryOfferSelectorUsageError(d, shared.UsageErrorInvalidValue, shared.TerritoryFlagError("--territory", err).Error()),
					shared.DiagnosticInvalidInput, "--territory",
				)
			}
			if len(selectedTerritories) > 1 && (mode != asc.SubscriptionOfferModeFreeTrial || shared.FlagProvided(fs, "price-point")) {
				return shared.WithDiagnostic(
					d.UsageError("--territory takes several territories only for --offer-mode FREE_TRIAL without --price-point, because a price point belongs to one territory; use asc subscriptions offers introductory import with a price_point_id in each row"),
					shared.DiagnosticConflictingInput, "--territory",
				)
			}

			useAllTerritories := *allTerritories
			bulk := useAllTerritories || len(selectedTerritories) > 1
			if useAllTerritories && strings.TrimSpace(*pricePoint) != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --price-point cannot be used with --all-territories")
				return flag.ErrHelp
			}
			if mode != asc.SubscriptionOfferModeFreeTrial {
				if useAllTerritories {
					return shared.WithDiagnostic(
						d.UsageError("--all-territories supports only --offer-mode FREE_TRIAL, because a paid offer needs a price point in each territory; use asc subscriptions offers introductory import with a price_point_id in each row"),
						shared.DiagnosticConflictingInput, "--all-territories",
					)
				}
				if strings.TrimSpace(*pricePoint) == "" {
					return d.RequiredFlagError("--price-point", "--price-point is required when --offer-mode is "+string(mode))
				}
			}
			if len(selectedTerritories) == 1 {
				territoryID = selectedTerritories[0]
			}

			if !bulk && shared.FlagProvided(fs, "workers") {
				return shared.WithDiagnostic(d.UsageError("--workers requires --all-territories or several --territory values"), shared.DiagnosticConflictingInput, "--workers")
			}
			if err := validateBulkWorkers(d, fs, *workers, *continueOnError); err != nil {
				return err
			}

			if err := d.RequireAppForStableSelector(d.ResolveAppID(*appID), id, "--subscription-id"); err != nil {
				return err
			}

			if *dryRun && !bulk {
				if err := ctx.Err(); err != nil {
					return err
				}
				return summarizeSubscriptionIntroductoryOfferCreateDryRun(d,
					id,
					territoryID,
					*continueOnError,
					*output.Output,
					*output.Pretty,
				)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers create: %w", err)
			}

			operationCtx, operationCancel := contextWithSubscriptionIntroductoryOfferCreateTimeout(ctx, d)
			defer operationCancel()

			if bulk {
				operationCtx = shared.WithRateLimitWaits(operationCtx, d)
			}
			id, err = resolveSubscriptionLookupIDWithTimeout(operationCtx, d, client, *appID, id)
			if err != nil {
				return err
			}

			attrs := asc.SubscriptionIntroductoryOfferCreateAttributes{
				Duration:                   duration,
				OfferMode:                  mode,
				NumberOfPeriods:            *numberOfPeriods,
				TargetSubscriptionPlanType: planType,
			}
			if normalizedStartDate != "" {
				attrs.StartDate = normalizedStartDate
			}
			if normalizedEndDate != "" {
				attrs.EndDate = normalizedEndDate
			}

			if bulk {
				return createSubscriptionIntroductoryOffersInTerritories(
					operationCtx,
					d,
					client,
					d.TypedFlagValue(fs.Lookup("app")),
					id,
					selectedTerritories,
					attrs,
					*dryRun,
					*continueOnError,
					*workers,
					*output.Output,
					*output.Pretty,
				)
			}

			requestCtx, cancel := d.Timeout(operationCtx)
			defer cancel()

			resp, err := client.CreateSubscriptionIntroductoryOffer(
				requestCtx,
				id,
				attrs,
				territoryID,
				strings.TrimSpace(*pricePoint),
			)
			if err != nil {
				return withIntroductoryOfferExistsHint(operationCtx, d, client, id, territoryID, attrs, fmt.Errorf("subscriptions introductory-offers create: failed to create: %w", err))
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// introductoryOfferCreateSelection returns the distinct territories of
// --territory. A single name may itself contain a comma.
func introductoryOfferCreateSelection(value string) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	single, singleErr := ascterritory.Normalize(value)
	if singleErr == nil {
		return []string{single}, nil
	}
	if !strings.Contains(value, ",") {
		return nil, singleErr
	}
	territories, err := shared.NormalizeASCTerritoryCSV(value)
	if err != nil {
		return nil, err
	}
	if len(territories) == 0 {
		return nil, singleErr
	}
	selected := make([]string, 0, len(territories))
	for _, territory := range territories {
		if !slices.Contains(selected, territory) {
			selected = append(selected, territory)
		}
	}
	return selected, nil
}

func subscriptionIntroductoryOfferSelectorUsageError(d *shared.Deps, kind shared.UsageErrorKind, message string) error {
	fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s", strings.TrimSpace(message), subscriptionIntroductoryOfferCreateSelectorGuidance)
	return shared.WithJSONRecoveryHint(shared.NewReportedUsageError(kind, message),
		"Choose exactly one of --territory TERRITORY[,TERRITORY] or --all-territories. Use a supported storefront for --territory. Preview the selected scope with --dry-run.")
}

// summarizeSubscriptionIntroductoryOfferCreateDryRun reports what a single-territory
// create would do, using the same summary shape as the all-territories path so both
// dry runs read alike. It performs no requests: the territory is already resolved
// locally, and the availability lookup the bulk path needs to enumerate territories
// would be wasted work here.
func summarizeSubscriptionIntroductoryOfferCreateDryRun(d *shared.Deps,
	subscriptionID string,
	territoryID string,
	continueOnError bool,
	output string,
	pretty bool,
) error {
	summary := &asc.SubscriptionIntroductoryOfferCreateSummary{
		SubscriptionID:  subscriptionID,
		Territory:       territoryID,
		AllTerritories:  false,
		DryRun:          true,
		ContinueOnError: continueOnError,
		Total:           1,
		Created:         1,
	}

	return d.PrintOutput(summary, output, pretty)
}

func contextWithSubscriptionIntroductoryOfferCreateTimeout(ctx context.Context, d *shared.Deps) (context.Context, context.CancelFunc) {
	return d.ResolvedTimeout(ctx, subscriptionIntroductoryOfferCreateTimeout)
}

// withIntroductoryOfferExistsHint names the existing offer and the commands
// that inspect or replace it when a 409 on a single-territory create meets a
// territory that already has an introductory offer. The read is best effort;
// when it fails or finds no overlapping offer there, createErr is returned unchanged.
func withIntroductoryOfferExistsHint(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID, territoryID string, attrs asc.SubscriptionIntroductoryOfferCreateAttributes, createErr error) error {
	if !errors.Is(createErr, asc.ErrConflict) {
		return createErr
	}
	existing, err := fetchOverlappingIntroductoryOfferTerritories(ctx, d, client, subscriptionID, attrs)
	if err != nil {
		return createErr
	}
	ids := existing[territoryID]
	if len(ids) == 0 {
		return createErr
	}
	createErr = shared.WithDiagnostic(createErr, shared.DiagnosticResourceConflict, "--territory")
	if len(ids) != 1 || ids[0] == "" {
		const recovery = "Check the offers for this territory with asc subscriptions offers introductory list --subscription-id %s --territory %s --paginate."
		return shared.WithRecoveryHints(createErr, fmt.Sprintf(recovery, subscriptionID, territoryID), shared.JSONHint(fmt.Sprintf(recovery, "SUB_ID", "TERRITORY")))
	}
	offerID := ids[0]
	hint := fmt.Sprintf("Subscription %s already has introductory offer %s in %s. See it with `asc subscriptions offers introductory view --subscription-id %s --id %s`; to replace it, delete it with `asc subscriptions offers introductory delete --id %s --confirm` and rerun.",
		subscriptionID, offerID, territoryID, subscriptionID, offerID, offerID)
	const recovery = "The territory already has an introductory offer. Find it with asc subscriptions offers introductory list --subscription-id SUB_ID; to replace it, delete it with asc subscriptions offers introductory delete --id OFFER_ID --confirm and rerun."
	return shared.WithRecoveryHints(createErr, hint, recovery)
}

// requireFutureIntroductoryOfferEndDate refuses an end date that App Store
// Connect always rejects: today, in US Pacific time, or earlier.
func requireFutureIntroductoryOfferEndDate(d *shared.Deps, endDate string) error {
	today := shared.PricingDate(d.Now()).Format(equalizeDateLayout)
	if endDate == "" || endDate > today {
		return nil
	}
	return shared.WithDiagnostic(d.InvalidUsageErrorf("--end-date must be after today (%s in US Pacific time)", today), shared.DiagnosticInvalidInput, "--end-date")
}

const introductoryOfferNotFoundHint = "Introductory offer IDs belong to the parent subscription. List valid offer IDs with asc subscriptions offers introductory list --subscription-id SUB_ID --paginate --output json and pass data[].id to --id."

func withIntroductoryOfferNotFoundRecovery(err error) error {
	return shared.WithNotFoundRecovery(err, "--id", introductoryOfferNotFoundHint)
}

// newSubscriptionsIntroductoryOffersUpdateCommand returns the introductory offers update subcommand.
func newSubscriptionsIntroductoryOffersUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("introductory-offers update", flag.ExitOnError)

	offerID := shared.BindResourceIDFlag(fs, "id", "subscriptionIntroductoryOffers", "Introductory offer ID")
	shared.BindFlagAlias(fs, "offer-id", "id")
	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name (bulk mode)")
	appID := addSubscriptionLookupAppFlag(fs)
	allTerritories := fs.Bool("all-territories", false, "Update introductory offers across all territories for the subscription (requires --subscription-id)")
	territory := shared.OnceCSVFlag(fs, "territory", "", "Territories to update (comma-separated; alpha-2, alpha-3, or English name; requires --subscription-id)")
	endDate := fs.String("end-date", "", "End date (YYYY-MM-DD)")
	dryRun := fs.Bool("dry-run", false, "Preview bulk updates without modifying offers (requires --subscription-id)")
	confirm := fs.Bool("confirm", false, "Confirm bulk updates (required with --subscription-id unless --dry-run)")
	continueOnError := fs.Bool("continue-on-error", true, "Continue updating offers after an offer fails")
	workers := fs.Int("workers", defaultEqualizeWorkers, fmt.Sprintf("Number of concurrent API requests for bulk updates (1-%d; runs sequentially with --continue-on-error=false)", asc.BulkMutatingRequestLimit))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc subscriptions introductory-offers update [flags]",
		ShortHelp:  "Update an introductory offer.",
		LongHelp: `Update an introductory offer or bulk-update offers for a subscription.

A bulk update skips offers whose end date has passed and lists them as skipped.

Examples:
  asc subscriptions introductory-offers update --id "OFFER_ID" --end-date "YYYY-MM-DD"
  asc subscriptions introductory-offers update --subscription-id "SUB_ID" --all-territories --end-date "YYYY-MM-DD" --confirm
  asc subscriptions introductory-offers update --subscription-id "SUB_ID" --territory USA,GBR --end-date "YYYY-MM-DD" --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*offerID)
			subID := strings.TrimSpace(*subscriptionID)
			if id != "" && subID != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("--id and --subscription-id are mutually exclusive"), shared.DiagnosticConflictingInput, "--id")
			}
			if id == "" && subID == "" {
				return shared.WithDiagnostic(d.MissingUsageError("--id or --subscription-id is required"), shared.DiagnosticRequiredInputMissing, "")
			}
			if id != "" {
				if err := validateIntroductoryOfferSingleModeFlags(d, fs, true); err != nil {
					return err
				}
			}
			if strings.TrimSpace(*endDate) == "" {
				return d.UpdateFlagRequired(fs, endDate)
			}

			normalizedEndDate, err := shared.NormalizeDate(*endDate, "--end-date")
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return flag.ErrHelp
			}

			if err := requireFutureIntroductoryOfferEndDate(d, normalizedEndDate); err != nil {
				return err
			}

			attrs := asc.SubscriptionIntroductoryOfferUpdateAttributes{
				EndDate: &normalizedEndDate,
			}

			if id != "" {
				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("subscriptions introductory-offers update: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				resp, err := client.UpdateSubscriptionIntroductoryOffer(requestCtx, id, attrs)
				if err != nil {
					return fmt.Errorf("subscriptions introductory-offers update: failed to update: %w", withIntroductoryOfferNotFoundRecovery(err))
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			if err := validateBulkWorkers(d, fs, *workers, *continueOnError); err != nil {
				return err
			}
			selectedTerritories, err := validateIntroductoryOfferBulkTerritorySelector(d, fs, *territory, *allTerritories)
			if err != nil {
				return err
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}
			if err := d.RequireAppForStableSelector(d.ResolveAppID(*appID), subID, "--subscription-id"); err != nil {
				return err
			}

			return executeBulkIntroductoryOfferUpdate(ctx, d, introductoryOfferBulkUpdateOptions{
				subscriptionID:      subID,
				appID:               *appID,
				selectedTerritories: selectedTerritories,
				allTerritories:      *allTerritories,
				endDate:             normalizedEndDate,
				dryRun:              *dryRun,
				continueOnError:     *continueOnError,
				workers:             *workers,
				output:              *output.Output,
				pretty:              *output.Pretty,
			}, attrs)
		},
	}
}

// newSubscriptionsIntroductoryOffersDeleteCommand returns the introductory offers delete subcommand.
func newSubscriptionsIntroductoryOffersDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("introductory-offers delete", flag.ExitOnError)

	offerID := shared.BindResourceIDFlag(fs, "id", "subscriptionIntroductoryOffers", "Introductory offer ID")
	shared.BindFlagAlias(fs, "offer-id", "id")
	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name (bulk mode)")
	appID := addSubscriptionLookupAppFlag(fs)
	allTerritories := fs.Bool("all-territories", false, "Delete introductory offers across all territories for the subscription (requires --subscription-id)")
	territory := shared.OnceCSVFlag(fs, "territory", "", "Territories to delete (comma-separated; alpha-2, alpha-3, or English name; requires --subscription-id)")
	dryRun := fs.Bool("dry-run", false, "Preview bulk deletions without deleting offers (requires --subscription-id)")
	confirm := fs.Bool("confirm", false, "Confirm deletion (required unless --dry-run in bulk mode)")
	continueOnError := fs.Bool("continue-on-error", true, "Continue deleting offers after an offer fails")
	workers := fs.Int("workers", defaultEqualizeWorkers, fmt.Sprintf("Number of concurrent API requests for bulk deletions (1-%d; runs sequentially with --continue-on-error=false)", asc.BulkMutatingRequestLimit))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc subscriptions introductory-offers delete [flags]",
		ShortHelp:  "Delete an introductory offer.",
		LongHelp: `Delete an introductory offer or bulk-delete offers for a subscription.

Examples:
  asc subscriptions introductory-offers delete --id "OFFER_ID" --confirm
  asc subscriptions introductory-offers delete --subscription-id "SUB_ID" --all-territories --confirm
  asc subscriptions introductory-offers delete --subscription-id "SUB_ID" --territory USA,GBR --dry-run`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*offerID)
			subID := strings.TrimSpace(*subscriptionID)
			if id != "" && subID != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("--id and --subscription-id are mutually exclusive"), shared.DiagnosticConflictingInput, "--id")
			}
			if id == "" && subID == "" {
				return shared.WithDiagnostic(d.MissingUsageError("--id or --subscription-id is required"), shared.DiagnosticRequiredInputMissing, "")
			}

			if id != "" {
				if err := validateIntroductoryOfferSingleModeFlags(d, fs, false); err != nil {
					return err
				}
				if err := d.RequireConfirm(*confirm); err != nil {
					return err
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("subscriptions introductory-offers delete: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				if err := client.DeleteSubscriptionIntroductoryOffer(requestCtx, id); err != nil {
					return fmt.Errorf("subscriptions introductory-offers delete: failed to delete: %w", withIntroductoryOfferNotFoundRecovery(err))
				}

				return d.PrintOutput(&asc.AssetDeleteResult{ID: id, Deleted: true}, *output.Output, *output.Pretty)
			}

			if err := validateBulkWorkers(d, fs, *workers, *continueOnError); err != nil {
				return err
			}
			selectedTerritories, err := validateIntroductoryOfferBulkTerritorySelector(d, fs, *territory, *allTerritories)
			if err != nil {
				return err
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}
			if err := d.RequireAppForStableSelector(d.ResolveAppID(*appID), subID, "--subscription-id"); err != nil {
				return err
			}

			return executeBulkIntroductoryOfferDelete(ctx, d, introductoryOfferBulkDeleteOptions{
				subscriptionID:      subID,
				appID:               *appID,
				selectedTerritories: selectedTerritories,
				allTerritories:      *allTerritories,
				dryRun:              *dryRun,
				continueOnError:     *continueOnError,
				workers:             *workers,
				output:              *output.Output,
				pretty:              *output.Pretty,
			})
		},
	}
}
