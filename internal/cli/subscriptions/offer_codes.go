package subscriptions

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/offercodes"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newSubscriptionsOfferCodesCommand returns the offer codes command group.
func newSubscriptionsOfferCodesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "offer-codes",
		ShortUsage: "asc subscriptions offer-codes <subcommand> [flags]",
		ShortHelp:  "Manage subscription offer codes.",
		LongHelp: `Manage subscription offer codes.

Examples:
  asc subscriptions offers offer-codes list --subscription-id "SUB_ID"
  asc subscriptions offers offer-codes list --subscription-id "SUB_ID" --output table
  asc subscriptions offers offer-codes create --subscription-id "SUB_ID" --name "SPRING" --offer-eligibility STACK_WITH_INTRO_OFFERS --customer-eligibilities NEW --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1 --prices "US"
  asc subscriptions offers offer-codes create --subscription-id "SUB_ID" --name "SPRING" --offer-eligibility STACK_WITH_INTRO_OFFERS --customer-eligibilities NEW --offer-duration ONE_MONTH --offer-mode PAY_AS_YOU_GO --number-of-periods 1 --prices "US:PRICE_POINT_ID"
  asc subscriptions offers offer-codes generate --offer-code-id "OFFER_CODE_ID" --quantity 500 --expiration-date "YYYY-MM-DD"
  asc subscriptions offers offer-codes one-time-codes list --offer-code-id "OFFER_CODE_ID"
  asc subscriptions offers offer-codes values --batch-id "ONE_TIME_USE_CODE_ID" --redeem-url --app "APP_ID"
  asc subscriptions offers offer-codes values --batch-id "ONE_TIME_USE_CODE_ID" --output "./offer-codes.csv" --format csv`,
	},
		newSubscriptionsOfferCodesListCommand(d),
		newSubscriptionsOfferCodesGetCommand(d),
		newSubscriptionsOfferCodesCreateCommand(d),
		newSubscriptionsOfferCodesUpdateCommand(d),
		newSubscriptionsOfferCodesCustomCodesCommand(d),
		newSubscriptionsOfferCodesOneTimeCodesCommand(d),
		newSubscriptionsOfferCodesGenerateCommand(d),
		newSubscriptionsOfferCodesValuesCommand(d),
		newSubscriptionsOfferCodesPricesCommand(d),
	)
}

// newSubscriptionsOfferCodesListCommand returns the offer codes list subcommand.
func newSubscriptionsOfferCodesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("offer-codes list", flag.ExitOnError)

	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	subscriptionFields := fs.String("subscription-fields", "", "Included subscription fields (comma-separated)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc subscriptions offer-codes list [flags]",
		ShortHelp:  "List offer codes for a subscription.",
		LongHelp: `List offer codes for a subscription.

Examples:
  asc subscriptions offers offer-codes list --subscription-id "SUB_ID"
  asc subscriptions offers offer-codes list --subscription-id "SUB_ID" --output table
  asc subscriptions offers offer-codes list --subscription-id "SUB_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "subscriptions offer-codes list", 200, "limit", "subscription-fields"); err != nil {
				return err
			}

			id := strings.TrimSpace(*subscriptionID)
			if id == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--subscription-id")
			}

			selectedSubscriptionFields, err := normalizeSparseFieldsFlag(d, fs, *next, "subscription-fields", *subscriptionFields, subscriptionFieldsList())
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions offer-codes list: %w", err)
			}

			if strings.TrimSpace(*next) == "" {
				id, err = resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, id)
				if err != nil {
					return err
				}
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.SubscriptionOfferCodesOption{
				asc.Limit[asc.SubscriptionOfferCodesOption](*limit),
				asc.NextURL[asc.SubscriptionOfferCodesOption](*next),
				asc.WithSubscriptionOfferCodesSubscriptionFields(selectedSubscriptionFields),
				asc.WithSubscriptionOfferCodesInclude(includeRelationshipForFields(selectedSubscriptionFields, "subscription")),
			}

			if *paginate {
				paginateOpts := opts
				if strings.TrimSpace(*next) == "" {
					paginateOpts = append([]asc.SubscriptionOfferCodesOption{asc.Limit[asc.SubscriptionOfferCodesOption](200)}, paginateOpts...)
				}
				firstPage, err := client.GetSubscriptionOfferCodes(requestCtx, id, paginateOpts...)
				if err != nil {
					return fmt.Errorf("subscriptions offer-codes list: failed to fetch: %w", err)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetSubscriptionOfferCodes(ctx, id, asc.NextURL[asc.SubscriptionOfferCodesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("subscriptions offer-codes list: %w", err)
				}

				return printSubscriptionOfferCodesListOutput(d, resp, *output.Output, *output.Pretty)
			}

			resp, err := client.GetSubscriptionOfferCodes(requestCtx, id, opts...)
			if err != nil {
				return fmt.Errorf("subscriptions offer-codes list: failed to fetch: %w", err)
			}

			return printSubscriptionOfferCodesListOutput(d, resp, *output.Output, *output.Pretty)
		},
	}
}

func printSubscriptionOfferCodesListOutput(d *shared.Deps, data any, format string, pretty bool) error {
	resp, ok := data.(*asc.SubscriptionOfferCodesResponse)
	if !ok {
		return d.PrintOutput(data, format, pretty)
	}
	return d.PrintOutputWithRenderers(
		resp,
		format,
		pretty,
		func() error {
			if err := asc.PrintTableTo(d.IO.Out, resp); err != nil {
				return err
			}
			printSubscriptionOfferCodesFollowUps(d, resp)
			return nil
		},
		func() error {
			return asc.PrintMarkdownTo(d.IO.Out, resp)
		},
	)
}

func printSubscriptionOfferCodesFollowUps(d *shared.Deps, resp *asc.SubscriptionOfferCodesResponse) {
	if resp == nil || len(resp.Data) == 0 {
		return
	}
	id := strings.TrimSpace(resp.Data[0].ID)
	if id == "" {
		return
	}
	fmt.Fprintln(d.IO.Out)
	fmt.Fprintln(d.IO.Out, "Follow-up commands:")
	fmt.Fprintf(d.IO.Out, "  asc subscriptions offers offer-codes one-time-codes list --offer-code-id %q\n", id)
	fmt.Fprintln(d.IO.Out, `  asc subscriptions offers offer-codes values --batch-id "ONE_TIME_USE_CODE_ID" --output "./offer-codes.csv" --format csv`)
}

// newSubscriptionsOfferCodesGetCommand returns the offer codes get subcommand.
func newSubscriptionsOfferCodesGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("offer-codes view", flag.ExitOnError)

	offerCodeID := shared.BindResourceIDFlag(fs, "offer-code-id", "subscriptionOfferCodes", "Offer code ID")
	subscriptionFields := fs.String("subscription-fields", "", "Included subscription fields (comma-separated)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc subscriptions offer-codes view --offer-code-id \"OFFER_CODE_ID\"",
		ShortHelp:  "View an offer code by ID.",
		LongHelp: `View an offer code by ID.

Examples:
  asc subscriptions offer-codes view --offer-code-id "OFFER_CODE_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			selectedSubscriptionFields, err := normalizeSparseFieldsFlag(d, fs, "", "subscription-fields", *subscriptionFields, subscriptionFieldsList())
			if err != nil {
				return err
			}
			id := strings.TrimSpace(*offerCodeID)
			if id == "" {
				return d.RequiredFlag("--offer-code-id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions offer-codes view: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetSubscriptionOfferCode(
				requestCtx, id,
				asc.WithSubscriptionOfferCodeSubscriptionFields(selectedSubscriptionFields),
				asc.WithSubscriptionOfferCodeInclude(includeRelationshipForFields(selectedSubscriptionFields, "subscription")),
			)
			if err != nil {
				return shared.WithNotFoundRecovery(fmt.Errorf("subscriptions offer-codes view: failed to fetch: %w", err), "--offer-code-id", "List the subscription's offer codes with asc subscriptions offers offer-codes list --subscription-id SUB_ID --paginate --output json and use a data[].id.")
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsOfferCodesCreateCommand returns the offer codes create subcommand.
func newSubscriptionsOfferCodesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("offer-codes create", flag.ExitOnError)

	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	name := fs.String("name", "", "Offer code name")
	offerEligibility := fs.String("offer-eligibility", "", "Offer eligibility: "+strings.Join(subscriptionOfferEligibilityValues, ", "))
	customerEligibilities := shared.OnceCSVFlag(fs, "customer-eligibilities", "", "Comma-separated customer eligibilities (required): "+strings.Join(subscriptionCustomerEligibilityValues, ", "))
	offerDuration := fs.String("offer-duration", "", "Offer duration: "+strings.Join(subscriptionOfferDurationValues, ", "))
	offerMode := fs.String("offer-mode", "", "Offer mode: "+strings.Join(subscriptionOfferModeValues, ", "))
	numberOfPeriods := fs.Int("number-of-periods", 0, "Number of periods (required)")
	prices := shared.OnceCSVFlag(fs, "prices", "", "Offer code prices (required unless --all-territories): TERRITORY entries for FREE_TRIAL or TERRITORY:PRICE_POINT_ID entries for paid modes; territory accepts alpha-2, alpha-3, or exact English country name")
	allTerritories := fs.Bool("all-territories", false, "Offer the code in every territory where the subscription is sold; paid modes also need --price and --price-territory")
	price := fs.String("price", "", "Offer price in --price-territory; other territories get Apple's equal price (requires --all-territories)")
	priceTerritory := fs.String("price-territory", "", "Territory of --price (accepts alpha-2, alpha-3, or exact English country name)")
	dryRun := fs.Bool("dry-run", false, "Print the territories and prices without creating the offer code")
	var autoRenewEnabled shared.OptionalBool
	fs.Var(&autoRenewEnabled, "auto-renew-enabled", "Enable auto-renew: true or false")
	targetPlanType := d.BindTargetSubscriptionPlanTypeFlag(fs)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc subscriptions offer-codes create [flags]",
		ShortHelp:  "Create an offer code.",
		LongHelp: `Create an offer code.

The offer covers only the territories in --prices. Use --all-territories for
every territory where the subscription is sold. A paid offer then takes --price
in --price-territory; the other territories get Apple's equal price point, which
is rounded per territory and not an exact share of each regular price. If Apple
lists no equal price for a sale territory, nothing is created.

Examples:
  asc subscriptions offer-codes create --subscription-id "SUB_ID" --name "SPRING" --offer-eligibility STACK_WITH_INTRO_OFFERS --customer-eligibilities NEW --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1 --all-territories
  asc subscriptions offer-codes create --subscription-id "SUB_ID" --name "SPRING" --offer-eligibility STACK_WITH_INTRO_OFFERS --customer-eligibilities NEW --offer-duration ONE_MONTH --offer-mode PAY_AS_YOU_GO --number-of-periods 1 --price "4.79" --price-territory "Italy" --all-territories --dry-run
  asc subscriptions offer-codes create --subscription-id "SUB_ID" --name "SPRING" --offer-eligibility STACK_WITH_INTRO_OFFERS --customer-eligibilities NEW --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1 --prices "US"
  asc subscriptions offer-codes create --subscription-id "SUB_ID" --name "SPRING" --offer-eligibility STACK_WITH_INTRO_OFFERS --customer-eligibilities NEW --offer-duration ONE_MONTH --offer-mode PAY_AS_YOU_GO --number-of-periods 1 --prices "US:PRICE_POINT_ID"
  asc subscriptions offer-codes create --subscription-id "SUB_ID" --name "SPRING" --offer-eligibility STACK_WITH_INTRO_OFFERS --customer-eligibilities NEW --offer-duration ONE_MONTH --offer-mode FREE_TRIAL --number-of-periods 1 --prices "US" --target-subscription-plan-type MONTHLY`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*subscriptionID)
			if id == "" {
				return d.RequiredFlag("--subscription-id")
			}

			nameValue := strings.TrimSpace(*name)
			if nameValue == "" {
				return d.RequiredFlag("--name")
			}

			eligibility, err := normalizeSubscriptionOfferEligibility(*offerEligibility, true)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.HelpErrorFor(err)
			}

			customerEligibilityValues, err := normalizeSubscriptionCustomerEligibilities(*customerEligibilities)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return shared.HelpErrorFor(err)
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

			offerPrice := strings.TrimSpace(*price)
			offerPriceTerritory := strings.TrimSpace(*priceTerritory)
			var priceEntries []asc.SubscriptionOfferCodePrice
			if *allTerritories {
				if shared.FlagProvided(fs, "prices") {
					return shared.WithDiagnostic(d.UsageError("--prices and --all-territories are mutually exclusive"), shared.DiagnosticConflictingInput, "--all-territories")
				}
				if mode == asc.SubscriptionOfferModeFreeTrial {
					for _, name := range []string{"price", "price-territory"} {
						if shared.FlagProvided(fs, name) {
							return shared.WithDiagnostic(d.UsageError("--"+name+" cannot be used with --offer-mode FREE_TRIAL"), shared.DiagnosticConflictingInput, "--"+name)
						}
					}
				} else {
					if offerPrice == "" {
						return d.RequiredFlagError("--price", "--price is required with --all-territories when --offer-mode is "+string(mode))
					}
					if err := shared.ValidateFinitePriceFlag("--price", offerPrice); err != nil {
						return d.UsageErr(err)
					}
					if offerPriceTerritory == "" {
						return d.RequiredFlagError("--price-territory", "--price-territory is required with --price")
					}
					offerPriceTerritory, err = ascterritory.Normalize(offerPriceTerritory)
					if err != nil {
						return d.UsageErr(shared.TerritoryFlagError("--price-territory", err))
					}
				}
			} else {
				for _, name := range []string{"price", "price-territory"} {
					if shared.FlagProvided(fs, name) {
						return d.MissingUsageError("--" + name + " requires --all-territories; for single territories pass TERRITORY:PRICE_POINT_ID in --prices")
					}
				}
				priceEntries, err = parseSubscriptionOfferCodePrices(*prices, mode)
				if err != nil {
					return d.UsageErr(err)
				}
				if len(priceEntries) == 0 {
					return d.RequiredFlagError("--prices", "--prices is required (or --all-territories)")
				}
			}

			planType, err := targetPlanType()
			if err != nil {
				return err
			}
			if *allTerritories && offerPrice != "" && planType == asc.SubscriptionPlanTypeMonthly {
				return shared.WithDiagnostic(d.UsageError("--price does not support --target-subscription-plan-type MONTHLY; pass TERRITORY:PRICE_POINT_ID entries in --prices"), shared.DiagnosticConflictingInput, "--target-subscription-plan-type")
			}

			if err := d.RequireAppForStableSelector(d.ResolveAppID(*appID), id, "--subscription-id"); err != nil {
				return err
			}
			plan := &asc.SubscriptionOfferCodeCreatePlan{SubscriptionID: id, Name: nameValue, OfferMode: string(mode), DryRun: true, AllTerritories: *allTerritories}
			if *dryRun && !*allTerritories {
				if err := ctx.Err(); err != nil {
					return err
				}
				for _, entry := range priceEntries {
					plan.Prices = append(plan.Prices, asc.SubscriptionOfferCodeCreatePrice{Territory: entry.TerritoryID, PricePointID: entry.PricePointID})
				}
				plan.Total = len(plan.Prices)
				return d.PrintOutput(plan, *output.Output, *output.Pretty)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions offer-codes create: %w", err)
			}
			if *allTerritories {
				ctx = shared.WithRateLimitWaits(ctx, d)
			}

			id, err = resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, id)
			if err != nil {
				return err
			}

			if *allTerritories {
				plan.SubscriptionID = id
				plan.Prices, plan.MissingTerritories, err = planOfferCodeForAllTerritories(
					ctx, d, client, d.TypedFlagValue(fs.Lookup("app")), id, planType, offerPrice, offerPriceTerritory)
				if err != nil {
					return err
				}
				plan.Total = len(plan.Prices)
				if *dryRun {
					return d.PrintOutput(plan, *output.Output, *output.Pretty)
				}
				if len(plan.MissingTerritories) > 0 {
					return missingOfferCodeTerritoriesError(plan.MissingTerritories)
				}
				for _, entry := range plan.Prices {
					priceEntries = append(priceEntries, asc.SubscriptionOfferCodePrice{TerritoryID: entry.Territory, PricePointID: entry.PricePointID})
				}
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.SubscriptionOfferCodeCreateAttributes{
				Name:                       nameValue,
				OfferEligibility:           eligibility,
				CustomerEligibilities:      customerEligibilityValues,
				Duration:                   duration,
				OfferMode:                  mode,
				NumberOfPeriods:            *numberOfPeriods,
				TargetSubscriptionPlanType: planType,
			}
			if autoRenewEnabled.IsSet() {
				value := autoRenewEnabled.Value()
				attrs.AutoRenewEnabled = &value
			}

			resp, err := client.CreateSubscriptionOfferCode(requestCtx, id, attrs, priceEntries)
			if err != nil {
				return fmt.Errorf("subscriptions offer-codes create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsOfferCodesUpdateCommand returns the offer codes update subcommand.
func newSubscriptionsOfferCodesUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("offer-codes update", flag.ExitOnError)

	offerCodeID := shared.BindResourceIDFlag(fs, "offer-code-id", "subscriptionOfferCodes", "Offer code ID")
	var active shared.OptionalBool
	fs.Var(&active, "active", "Enable or disable the offer code: true or false")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc subscriptions offer-codes update [flags]",
		ShortHelp:  "Update an offer code.",
		LongHelp: `Update an offer code.

Examples:
  asc subscriptions offer-codes update --offer-code-id "OFFER_CODE_ID" --active false`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*offerCodeID)
			if id == "" {
				return d.RequiredFlag("--offer-code-id")
			}
			if !active.IsSet() {
				return d.RequiredFlag("--active")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions offer-codes update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			value := active.Value()
			attrs := asc.SubscriptionOfferCodeUpdateAttributes{
				Active: &value,
			}

			resp, err := client.UpdateSubscriptionOfferCode(requestCtx, id, attrs)
			if err != nil {
				return fmt.Errorf("subscriptions offer-codes update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newSubscriptionsOfferCodesCustomCodesCommand returns the offer code custom codes subcommand.
func newSubscriptionsOfferCodesCustomCodesCommand(d *shared.Deps) *ffcli.Command {
	return shared.RewriteCommandTreePath(
		offercodes.NewOfferCodeCustomCodesCommand(d),
		"asc offer-codes custom-codes",
		"asc subscriptions offer-codes custom-codes",
	)
}

// newSubscriptionsOfferCodesOneTimeCodesCommand returns the offer code one-time use codes command group.
func newSubscriptionsOfferCodesOneTimeCodesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "offer-codes one-time-codes",
		Name:        "one-time-codes",
		ShortUsage:  "asc subscriptions offer-codes one-time-codes <subcommand> [flags]",
		ShortHelp:   "Manage one-time use code batches for an offer code.",
		LongHelp: `Manage one-time use code batches for an offer code.

Examples:
  asc subscriptions offer-codes one-time-codes list --offer-code-id "OFFER_CODE_ID"
  asc subscriptions offer-codes one-time-codes view --batch-id "ONE_TIME_USE_CODE_ID"
  asc subscriptions offer-codes one-time-codes update --batch-id "ONE_TIME_USE_CODE_ID" --active false --confirm`,
	},
		newSubscriptionsOfferCodesOneTimeCodesListCommand(d),
		newSubscriptionsOfferCodesOneTimeCodesGetCommand(d),
		newSubscriptionsOfferCodesOneTimeCodesUpdateCommand(d),
	)
}

// newSubscriptionsOfferCodesOneTimeCodesListCommand returns the offer code one-time use codes list subcommand.
func newSubscriptionsOfferCodesOneTimeCodesListCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes one-time-codes list",
		Name:        "list",
		ShortUsage:  "asc subscriptions offer-codes one-time-codes list --offer-code-id \"OFFER_CODE_ID\" [flags]",
		ShortHelp:   "List one-time use code batches for an offer code.",
		LongHelp: `List one-time use code batches for an offer code.

Examples:
  asc subscriptions offer-codes one-time-codes list --offer-code-id "OFFER_CODE_ID"
  asc subscriptions offer-codes one-time-codes list --offer-code-id "OFFER_CODE_ID" --paginate`,
		ParentFlag:           "offer-code-id",
		ParentUsage:          "Offer code ID",
		ParentType:           "subscriptionOfferCodes",
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetSubscriptionOfferCodeOneTimeUseCodes(ctx, id,
				asc.Limit[asc.SubscriptionOfferCodeOneTimeUseCodesOption](limit),
				asc.NextURL[asc.SubscriptionOfferCodeOneTimeUseCodesOption](next),
			)
		},
	})
}

// newSubscriptionsOfferCodesOneTimeCodesGetCommand returns the offer code one-time use codes get subcommand.
func newSubscriptionsOfferCodesOneTimeCodesGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes one-time-codes view",
		Name:        "view",
		ShortUsage:  "asc subscriptions offer-codes one-time-codes view --batch-id \"ONE_TIME_USE_CODE_ID\"",
		ShortHelp:   "View a one-time use code batch by ID.",
		LongHelp: `View a one-time use code batch by ID.

Examples:
  asc subscriptions offer-codes one-time-codes view --batch-id "ONE_TIME_USE_CODE_ID"`,
		IDFlag:       "batch-id",
		IDUsage:      "One-time use code batch ID",
		IDType:       "subscriptionOfferCodeOneTimeUseCodes",
		NotFoundHint: "List the offer code's batches with asc subscriptions offers offer-codes one-time-codes list --offer-code-id OFFER_CODE_ID --paginate --output json and use a data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetSubscriptionOfferCodeOneTimeUseCode(ctx, id)
		},
	})
}

// newSubscriptionsOfferCodesOneTimeCodesUpdateCommand returns the one-time use code batch update subcommand.
func newSubscriptionsOfferCodesOneTimeCodesUpdateCommand(d *shared.Deps) *ffcli.Command {
	return offercodes.NewActiveUpdateCommand(offercodes.ActiveUpdateCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes one-time-codes update",
		Name:        "update",
		ShortUsage:  "asc subscriptions offer-codes one-time-codes update --batch-id \"ONE_TIME_USE_CODE_ID\" --active false --confirm",
		ShortHelp:   "Turn off a one-time use code batch.",
		LongHelp: `Turn off a one-time use code batch.

Turning a batch off is permanent: Apple rejects --active true on an inactive
batch, so --active false requires --confirm.

Examples:
  asc subscriptions offer-codes one-time-codes update --batch-id "ONE_TIME_USE_CODE_ID" --active false --confirm`,
		IDFlag:      "batch-id",
		IDUsage:     "One-time use code batch ID (required)",
		IDType:      "subscriptionOfferCodeOneTimeUseCodes",
		ErrorPrefix: "subscriptions offer-codes one-time-codes update",
		ConfirmOff:  "a one-time use code batch",
		Update: func(ctx context.Context, client *asc.Client, id string, active *bool) (any, error) {
			return client.UpdateSubscriptionOfferCodeOneTimeUseCode(ctx, id, asc.SubscriptionOfferCodeOneTimeUseCodeUpdateAttributes{Active: active})
		},
	})
}

// newSubscriptionsOfferCodesPricesCommand returns the offer code prices subcommand.
func newSubscriptionsOfferCodesPricesCommand(d *shared.Deps) *ffcli.Command {
	var selectedPricePointFields, selectedTerritories []string
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes prices",
		Name:        "prices",
		ShortUsage:  "asc subscriptions offer-codes prices --offer-code-id \"OFFER_CODE_ID\" [flags]",
		ShortHelp:   "List prices for an offer code.",
		LongHelp: `List prices for an offer code.

Each price names its territory and price point; free offers have no price point.
The customer price and currency are in the included price points and territories.

Examples:
  asc subscriptions offer-codes prices --offer-code-id "OFFER_CODE_ID" --paginate
  asc subscriptions offer-codes prices --offer-code-id "OFFER_CODE_ID" --territory USA,GBR --output table`,
		ParentFlag:           "offer-code-id",
		ParentUsage:          "Offer code ID",
		ParentType:           "subscriptionOfferCodes",
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		NextConflicts:        []string{"limit", "price-point-fields", "territory"},
		Flags: func(fs *flag.FlagSet) func() error {
			territory := fs.String("territory", "", "Filter by territories (comma-separated; alpha-2, alpha-3, or English name, e.g. USA,GB)")
			pricePointFields := fs.String("price-point-fields", "", "Included subscription price point fields (comma-separated)")
			return func() error {
				var err error
				if selectedTerritories, err = normalizeOptionalTerritoryFilter(fs, *territory); err != nil {
					return d.UsageErr(err)
				}
				selectedPricePointFields, err = normalizeSparseFieldsFlag(d, fs, fs.Lookup("next").Value.String(), "price-point-fields", *pricePointFields, subscriptionPricePointFieldsList())
				return err
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			if strings.TrimSpace(next) != "" {
				return client.GetSubscriptionOfferCodePrices(ctx, id, asc.NextURL[asc.SubscriptionOfferCodePricesOption](next))
			}
			return client.GetSubscriptionOfferCodePrices(ctx, id,
				asc.Limit[asc.SubscriptionOfferCodePricesOption](limit),
				asc.WithSubscriptionOfferCodePricesPricePointFields(selectedPricePointFields),
				asc.WithSubscriptionOfferCodePricesTerritoryFilter(selectedTerritories),
				asc.WithSubscriptionOfferCodePricesInclude([]string{"territory", "subscriptionPricePoint"}),
			)
		},
	})
}

// newSubscriptionsOfferCodesGenerateCommand returns the nested generate shim under subscriptions.
func newSubscriptionsOfferCodesGenerateCommand(d *shared.Deps) *ffcli.Command {
	return shared.RewriteCommandTreePath(
		offercodes.NewOfferCodesGenerateCommand(d),
		"asc offer-codes",
		"asc subscriptions offer-codes",
	)
}

// newSubscriptionsOfferCodesValuesCommand returns the nested values shim under subscriptions.
func newSubscriptionsOfferCodesValuesCommand(d *shared.Deps) *ffcli.Command {
	return shared.RewriteCommandTreePath(
		offercodes.NewOfferCodesValuesCommand(d),
		"asc offer-codes",
		"asc subscriptions offer-codes",
	)
}
