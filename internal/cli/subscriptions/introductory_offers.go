package subscriptions

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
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
	fs := d.NewFlagSet("introductory-offers", flag.ExitOnError)

	return &ffcli.Command{
		Name:       "introductory-offers",
		ShortUsage: "asc subscriptions introductory-offers <subcommand> [flags]",
		ShortHelp:  "Manage subscription introductory offers.",
		LongHelp: `Manage subscription introductory offers.

Examples:
  asc subscriptions offers introductory list --subscription-id "SUB_ID"
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory import --subscription-id "SUB_ID" --input "./offers.csv" --offer-duration ONE_WEEK --offer-mode FREE_TRIAL --number-of-periods 1 --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			newSubscriptionsIntroductoryOffersListCommand(d),
			newSubscriptionsIntroductoryOffersGetCommand(d),
			newSubscriptionsIntroductoryOffersCreateCommand(d),
			newSubscriptionsIntroductoryOffersImportCommand(d),
			newSubscriptionsIntroductoryOffersUpdateCommand(d),
			newSubscriptionsIntroductoryOffersDeleteCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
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
				return d.UsageError(err.Error())
			}
			selectedIncludes, err := normalizeOptionalSelection(fs, "include", *include, subscriptionIntroductoryOfferIncludeList())
			if err != nil {
				return d.UsageError(err.Error())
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

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers list: %w", err)
			}

			if strings.TrimSpace(*next) == "" {
				id, err = resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, id)
				if err != nil {
					return err
				}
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
					return fmt.Errorf("subscriptions introductory-offers list: failed to fetch: %w", err)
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
				return fmt.Errorf("subscriptions introductory-offers list: failed to fetch: %w", err)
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

			subID, err = resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, subID)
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

	return nil, fmt.Errorf("introductory offer %q not found for subscription %q: %w", offerID, subscriptionID, asc.ErrNotFound)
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
	territory := fs.String("territory", "", "Territory for the offer (accepts alpha-2, alpha-3, or exact English country name; required unless --all-territories)")
	allTerritories := fs.Bool("all-territories", false, "Create introductory offers for all current subscription availability territories")
	pricePoint := shared.BindResourceIDFlag(fs, "price-point", "subscriptionPricePoints", "Subscription price point ID")
	targetPlanType := d.BindTargetSubscriptionPlanTypeFlag(fs)
	dryRun := fs.Bool("dry-run", false, "Print a summary without creating offers; single-territory mode makes no network requests")
	continueOnError := fs.Bool("continue-on-error", true, "Continue creating offers after a territory fails")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: `asc subscriptions offers introductory create --subscription-id "SUB_ID" (--territory "USA" | --all-territories) [flags]`,
		ShortHelp:  "Create an introductory offer.",
		LongHelp: `Create an introductory offer.

Examples:
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --all-territories --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1 --target-subscription-plan-type MONTHLY
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --all-territories --dry-run --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1
  asc subscriptions offers introductory create --subscription-id "SUB_ID" --territory "USA" --dry-run --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1

With --all-territories and --target-subscription-plan-type, an existing offer
for the other plan type does not count as already existing.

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
				return flag.ErrHelp
			}

			mode, err := normalizeSubscriptionOfferMode(*offerMode)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return flag.ErrHelp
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

			territoryProvided := false
			fs.Visit(func(parsed *flag.Flag) {
				if parsed.Name == "territory" {
					territoryProvided = true
				}
			})
			territoryID := strings.TrimSpace(*territory)
			if territoryProvided && territoryID == "" {
				return subscriptionIntroductoryOfferSelectorUsageError(d,
					shared.UsageErrorInvalidValue,
					"invalid value for --territory: cannot be empty",
				)
			}
			if territoryProvided == *allTerritories {
				kind := shared.UsageErrorMissingRequired
				if territoryProvided {
					kind = shared.UsageErrorInvalidValue
				}
				return subscriptionIntroductoryOfferSelectorUsageError(d,
					kind,
					"exactly one of --territory or --all-territories is required",
				)
			}

			useAllTerritories := *allTerritories
			if useAllTerritories && strings.TrimSpace(*pricePoint) != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --price-point cannot be used with --all-territories")
				return flag.ErrHelp
			}
			if territoryProvided {
				territoryID, err = ascterritory.Normalize(territoryID)
				if err != nil {
					return subscriptionIntroductoryOfferSelectorUsageError(d, shared.UsageErrorInvalidValue, err.Error())
				}
			}

			if err := d.RequireAppForStableSelector(d.ResolveAppID(*appID), id, "--subscription-id"); err != nil {
				return err
			}

			if *dryRun && !useAllTerritories {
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

			if useAllTerritories {
				return createSubscriptionIntroductoryOffersForAllTerritories(
					operationCtx,
					d,
					client,
					id,
					attrs,
					*dryRun,
					*continueOnError,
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
				return withIntroductoryOfferExistsHint(operationCtx, d, client, id, territoryID, planType, fmt.Errorf("subscriptions introductory-offers create: failed to create: %w", err))
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

func subscriptionIntroductoryOfferSelectorUsageError(d *shared.Deps, kind shared.UsageErrorKind, message string) error {
	fmt.Fprintf(d.IO.ErrOut, "Error: %s\n%s", strings.TrimSpace(message), subscriptionIntroductoryOfferCreateSelectorGuidance)
	return shared.WithJSONRecoveryHint(shared.NewReportedUsageError(kind, message),
		"Choose exactly one of --territory TERRITORY or --all-territories. Use a supported storefront for --territory. Preview the selected scope with --dry-run.")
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

func createSubscriptionIntroductoryOffersForAllTerritories(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	subscriptionID string,
	attrs asc.SubscriptionIntroductoryOfferCreateAttributes,
	dryRun bool,
	continueOnError bool,
	output string,
	pretty bool,
) error {
	availabilityID, territories, err := fetchIntroductoryOfferAvailabilityTerritories(ctx, d, client, subscriptionID)
	if err != nil {
		return fmt.Errorf("subscriptions introductory-offers create: %w", err)
	}

	existing, err := fetchIntroductoryOfferTerritories(ctx, d, client, subscriptionID, attrs.TargetSubscriptionPlanType)
	if err != nil {
		return fmt.Errorf("subscriptions introductory-offers create: %w", err)
	}

	summary := &asc.SubscriptionIntroductoryOfferCreateSummary{
		SubscriptionID:  subscriptionID,
		AvailabilityID:  availabilityID,
		AllTerritories:  true,
		DryRun:          dryRun,
		ContinueOnError: continueOnError,
		Total:           len(territories),
	}

	// The first failure supplies the exit code and outcome, unless a read-only
	// refusal occurred, which keeps its own exit code.
	var operationErr, refused, firstFailure error
	rateLimited := 0
	for _, territoryID := range territories {
		if _, ok := existing[territoryID]; ok {
			appendSubscriptionIntroductoryOfferCreateBulkSkip(summary, territoryID, "introductory offer already exists for territory")
			continue
		}

		if ctxErr := ctx.Err(); ctxErr != nil {
			appendSubscriptionIntroductoryOfferCreateBulkFailure(summary, territoryID, ctxErr)
			operationErr = ctxErr
			break
		}

		if dryRun {
			summary.Created++
			continue
		}

		createCtx, createCancel := d.Timeout(ctx)
		_, err := client.CreateSubscriptionIntroductoryOffer(createCtx, subscriptionID, attrs, territoryID, "")
		createCancel()
		if err != nil {
			appendSubscriptionIntroductoryOfferCreateBulkFailure(summary, territoryID, err)
			refused = shared.KeepReadOnlyRefusal(refused, err)
			if firstFailure == nil {
				firstFailure = err
			}
			if isSubscriptionIntroductoryOfferRateLimited(err) {
				rateLimited++
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				operationErr = ctxErr
				break
			}
			if !continueOnError {
				break
			}
			continue
		}

		summary.Created++
	}

	if err := d.PrintOutput(summary, output, pretty); err != nil {
		return err
	}
	if operationErr != nil {
		return shared.NewReportedError(fmt.Errorf("subscriptions introductory-offers create: operation stopped: %w", operationErr))
	}
	if summary.Failed > 0 {
		cause := refused
		if cause == nil {
			cause = firstFailure
		}
		err := fmt.Errorf("subscriptions introductory-offers create: %d territor%s failed", summary.Failed, pluralizeIntroductoryOfferCreateTerritories(summary.Failed))
		if rateLimited > 0 {
			hinted := &shared.HintedError{
				Err:  err,
				Hint: fmt.Sprintf("App Store Connect rate-limited %d territor%s; rerun the same command later. Territories that already have an introductory offer are skipped.", rateLimited, pluralizeIntroductoryOfferCreateTerritories(rateLimited)),
			}
			return shared.WithJSONRecoveryHint(shared.NewReportedError(shared.NewErrorWithCause(hinted, cause)),
				"Inspect the territory results. After rate limiting clears, repeat the same all-territories command to continue; existing offers are skipped for the selected plan.")
		}
		return shared.NewReportedError(shared.NewErrorWithCause(err, cause))
	}
	return nil
}

// isSubscriptionIntroductoryOfferRateLimited reports whether App Store Connect
// refused a create with HTTP 429, after the client's own retries ran out.
func isSubscriptionIntroductoryOfferRateLimited(err error) bool {
	var statusErr interface{ HTTPStatusCode() int }
	return errors.As(err, &statusErr) && statusErr.HTTPStatusCode() == http.StatusTooManyRequests
}

func contextWithSubscriptionIntroductoryOfferCreateTimeout(ctx context.Context, d *shared.Deps) (context.Context, context.CancelFunc) {
	return d.ResolvedTimeout(ctx, subscriptionIntroductoryOfferCreateTimeout)
}

func fetchIntroductoryOfferAvailabilityTerritories(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string) (string, []string, error) {
	availabilityCtx, availabilityCancel := d.Timeout(ctx)
	availability, err := client.GetSubscriptionAvailabilityForSubscription(availabilityCtx, subscriptionID)
	availabilityCancel()
	if err != nil {
		return "", nil, fmt.Errorf("failed to fetch subscription availability: %w", err)
	}

	availabilityID := strings.TrimSpace(availability.Data.ID)
	if availabilityID == "" {
		return "", nil, fmt.Errorf("subscription availability readback returned empty id")
	}

	territoriesCtx, territoriesCancel := d.Timeout(ctx)
	firstPage, err := client.GetSubscriptionAvailabilityAvailableTerritories(territoriesCtx, availabilityID, asc.Limit[asc.SubscriptionAvailabilityTerritoriesOption](200))
	territoriesCancel()
	if err != nil {
		return "", nil, fmt.Errorf("failed to fetch subscription availability territories: %w", err)
	}

	allPages, err := asc.PaginateAll(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		pageCtx, pageCancel := d.Timeout(ctx)
		defer pageCancel()
		return client.GetSubscriptionAvailabilityAvailableTerritories(pageCtx, availabilityID, asc.NextURL[asc.SubscriptionAvailabilityTerritoriesOption](nextURL))
	})
	if err != nil {
		return "", nil, fmt.Errorf("paginate subscription availability territories: %w", err)
	}

	typed, ok := allPages.(*asc.TerritoriesResponse)
	if !ok {
		return "", nil, fmt.Errorf("unexpected subscription availability territories response type %T", allPages)
	}

	territories := make([]string, 0, len(typed.Data))
	seen := make(map[string]struct{}, len(typed.Data))
	for _, territory := range typed.Data {
		id := strings.ToUpper(strings.TrimSpace(territory.ID))
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		territories = append(territories, id)
	}
	return availabilityID, territories, nil
}

// withIntroductoryOfferExistsHint names the existing offer and the commands
// that inspect or replace it when a 409 on a single-territory create meets a
// territory that already has an introductory offer. The read is best effort;
// when it fails or finds no offer there, createErr is returned unchanged.
func withIntroductoryOfferExistsHint(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID, territoryID string, planType asc.SubscriptionPlanType, createErr error) error {
	if !errors.Is(createErr, asc.ErrConflict) {
		return createErr
	}
	existing, err := fetchIntroductoryOfferTerritories(ctx, d, client, subscriptionID, planType)
	if err != nil {
		return createErr
	}
	offerID, ok := existing[territoryID]
	if !ok {
		return createErr
	}
	hint := fmt.Sprintf("Subscription %s already has introductory offer %s in %s. See it with `asc subscriptions offers introductory view --subscription-id %s --id %s`; to replace it, delete it with `asc subscriptions offers introductory delete --id %s --confirm` and rerun.",
		subscriptionID, offerID, territoryID, subscriptionID, offerID, offerID)
	recovery := "The territory already has an introductory offer. Find it with asc subscriptions offers introductory list --subscription-id SUB_ID; to replace it, delete it with asc subscriptions offers introductory delete --id OFFER_ID --confirm and rerun."
	return shared.WithJSONRecoveryHint(&shared.HintedError{
		Err:  shared.WithDiagnostic(createErr, shared.DiagnosticResourceConflict, "--territory"),
		Hint: hint,
	}, recovery)
}

// fetchIntroductoryOfferTerritories returns the territories that already have an
// offer, each with one of its offer IDs. With a target plan type, offers known
// to target the other plan don't count.
func fetchIntroductoryOfferTerritories(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string, targetPlanType asc.SubscriptionPlanType) (map[string]string, error) {
	offersCtx, offersCancel := d.Timeout(ctx)
	firstPage, err := client.GetSubscriptionIntroductoryOffers(offersCtx, subscriptionID, asc.Limit[asc.SubscriptionIntroductoryOffersOption](200))
	offersCancel()
	if err != nil {
		return nil, fmt.Errorf("failed to fetch existing introductory offers: %w", err)
	}

	allPages, err := asc.PaginateAll(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		pageCtx, pageCancel := d.Timeout(ctx)
		defer pageCancel()
		return client.GetSubscriptionIntroductoryOffers(pageCtx, subscriptionID, asc.NextURL[asc.SubscriptionIntroductoryOffersOption](nextURL))
	})
	if err != nil {
		return nil, fmt.Errorf("paginate existing introductory offers: %w", err)
	}

	typed, ok := allPages.(*asc.SubscriptionIntroductoryOffersResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected introductory offers response type %T", allPages)
	}

	existing := make(map[string]string, len(typed.Data))
	for _, offer := range typed.Data {
		existingPlanType := offer.Attributes.TargetSubscriptionPlanType
		if targetPlanType != "" && existingPlanType != "" && existingPlanType != targetPlanType {
			continue
		}
		territoryID := introductoryOfferTerritoryID(offer)
		if territoryID == "" {
			continue
		}
		if _, ok := existing[territoryID]; !ok {
			existing[territoryID] = offer.ID
		}
	}
	return existing, nil
}

func introductoryOfferTerritoryID(offer asc.Resource[asc.SubscriptionIntroductoryOfferAttributes]) string {
	if len(offer.Relationships) != 0 {
		var relationships struct {
			Territory *struct {
				Data struct {
					ID string `json:"id"`
				} `json:"data"`
			} `json:"territory"`
		}
		if err := json.Unmarshal(offer.Relationships, &relationships); err == nil && relationships.Territory != nil {
			if territoryID := strings.ToUpper(strings.TrimSpace(relationships.Territory.Data.ID)); territoryID != "" {
				return territoryID
			}
		}
	}
	return introductoryOfferTerritoryIDFromEncodedID(offer.ID)
}

func introductoryOfferTerritoryIDFromEncodedID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}

	decoded, err := base64.RawURLEncoding.DecodeString(id)
	if err != nil {
		decoded, err = base64.StdEncoding.DecodeString(id)
		if err != nil {
			return ""
		}
	}

	// ASC currently omits territory relationships from introductory offer lists,
	// but the opaque offer ID contains the App Store territory code under "i".
	var payload struct {
		Territory string `json:"i"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return ""
	}

	territoryID, err := ascterritory.Normalize(payload.Territory)
	if err != nil {
		return strings.ToUpper(strings.TrimSpace(payload.Territory))
	}
	return territoryID
}

func appendSubscriptionIntroductoryOfferCreateBulkSkip(summary *asc.SubscriptionIntroductoryOfferCreateSummary, territoryID, reason string) {
	if summary == nil {
		return
	}
	summary.Skipped++
	summary.Skips = append(summary.Skips, asc.SubscriptionIntroductoryOfferCreateSummarySkip{
		Territory: territoryID,
		Reason:    reason,
	})
}

func appendSubscriptionIntroductoryOfferCreateBulkFailure(summary *asc.SubscriptionIntroductoryOfferCreateSummary, territoryID string, err error) {
	if summary == nil || err == nil {
		return
	}
	summary.Failed++
	summary.Failures = append(summary.Failures, asc.SubscriptionIntroductoryOfferCreateSummaryFailure{
		Territory: territoryID,
		Error:     err.Error(),
	})
}

func pluralizeIntroductoryOfferCreateTerritories(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

// newSubscriptionsIntroductoryOffersUpdateCommand returns the introductory offers update subcommand.
func newSubscriptionsIntroductoryOffersUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("introductory-offers update", flag.ExitOnError)

	offerID := shared.BindResourceIDFlag(fs, "id", "subscriptionIntroductoryOffers", "Introductory offer ID")
	endDate := fs.String("end-date", "", "End date (YYYY-MM-DD)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc subscriptions introductory-offers update [flags]",
		ShortHelp:  "Update an introductory offer.",
		LongHelp: `Update an introductory offer.

Examples:
  asc subscriptions introductory-offers update --id "OFFER_ID" --end-date "2026-02-01"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*offerID)
			if id == "" {
				return d.RequiredFlag("--id")
			}
			if strings.TrimSpace(*endDate) == "" {
				return d.UpdateFlagRequired(fs, endDate)
			}

			normalizedEndDate, err := shared.NormalizeDate(*endDate, "--end-date")
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return flag.ErrHelp
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.SubscriptionIntroductoryOfferUpdateAttributes{
				EndDate: &normalizedEndDate,
			}

			resp, err := client.UpdateSubscriptionIntroductoryOffer(requestCtx, id, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsIntroductoryOffersDeleteCommand returns the introductory offers delete subcommand.
func newSubscriptionsIntroductoryOffersDeleteCommand(d *shared.Deps) *ffcli.Command {
	command := shared.BuildConfirmDeleteCommand(shared.ConfirmDeleteCommandConfig{
		Deps:        d,
		FlagSetName: "introductory-offers delete",
		Name:        "delete",
		ShortUsage:  "asc subscriptions introductory-offers delete --id \"OFFER_ID\" --confirm",
		ShortHelp:   "Delete an introductory offer.",
		LongHelp: `Delete an introductory offer.

Examples:
  asc subscriptions introductory-offers delete --id "OFFER_ID" --confirm`,
		IDFlag:             "id",
		IDUsage:            "Introductory offer ID",
		IDType:             "subscriptionIntroductoryOffers",
		RequiredDiagnostic: true,
		Delete: func(ctx context.Context, client *asc.Client, id string) error {
			return client.DeleteSubscriptionIntroductoryOffer(ctx, id)
		},
		Result: func(id string) any {
			return &asc.AssetDeleteResult{ID: id, Deleted: true}
		},
	})
	shared.BindFlagAlias(command.FlagSet, "offer-id", "id")
	return command
}
