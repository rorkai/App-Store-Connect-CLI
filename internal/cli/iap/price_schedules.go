package iap

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newIAPPriceSchedulesCommand returns the canonical pricing schedules command group.
func newIAPPriceSchedulesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "schedules",
		ShortUsage: "asc iap pricing schedules <subcommand> [flags]",
		ShortHelp:  "Manage in-app purchase price schedules.",
		LongHelp: `Manage in-app purchase price schedules.

Examples:
  asc iap pricing schedules view --iap-id "IAP_ID"
  asc iap pricing schedules create --iap-id "IAP_ID" --base-territory "USA" --prices "PRICE_POINT_ID:YYYY-MM-DD"
  asc iap pricing schedules manual-prices --schedule-id "SCHEDULE_ID"`,
	},
		newIAPPriceSchedulesGetCommand(d),
		newIAPPriceSchedulesBaseTerritoryCommand(d),
		newIAPPriceSchedulesCreateCommand(d),
		newIAPPriceSchedulesManualPricesCommand(d),
		newIAPPriceSchedulesAutomaticPricesCommand(d),
	)
}

// newIAPPriceSchedulesGetCommand returns the price schedules get subcommand.
func newIAPPriceSchedulesGetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("schedules view", flag.ExitOnError)

	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")
	appID := addIAPLookupAppFlag(fs)
	scheduleID := shared.BindResourceIDFlag(fs, "schedule-id", "inAppPurchasePriceSchedules", "Price schedule ID")
	include := fs.String("include", "", "Include relationships: baseTerritory,manualPrices,automaticPrices")
	scheduleFields := fs.String("schedule-fields", "", "fields[inAppPurchasePriceSchedules] (comma-separated: "+strings.Join(iapPriceScheduleFields, ",")+")")
	territoryFields := fs.String("territory-fields", "", "fields[territories] (comma-separated: "+strings.Join(iapTerritoryFields, ",")+")")
	priceFields := fs.String("price-fields", "", "fields[inAppPurchasePrices] (comma-separated: "+strings.Join(iapPriceFields, ",")+")")
	manualPricesLimit := fs.Int("manual-prices-limit", 0, "limit[manualPrices] when included (1-50)")
	automaticPricesLimit := fs.Int("automatic-prices-limit", 0, "limit[automaticPrices] when included (1-50)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc iap pricing schedules view --iap-id \"IAP_ID\"",
		ShortHelp:  "View in-app purchase price schedule.",
		LongHelp: `View in-app purchase price schedule.

Examples:
  asc iap pricing schedules view --iap-id "IAP_ID"
  asc iap pricing schedules view --schedule-id "SCHEDULE_ID"
  asc iap pricing schedules view --iap-id "IAP_ID" --include "baseTerritory,manualPrices,automaticPrices" --price-fields "startDate,endDate,manual,inAppPurchasePricePoint,territory" --territory-fields "currency" --manual-prices-limit 50 --automatic-prices-limit 50`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			iapValue := strings.TrimSpace(*iapID)
			scheduleValue := strings.TrimSpace(*scheduleID)
			if iapValue == "" && scheduleValue == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --iap-id or --schedule-id is required")
				return shared.MissingRequiredUsageError("")
			}
			if iapValue != "" && scheduleValue != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --iap-id and --schedule-id are mutually exclusive")
				return flag.ErrHelp
			}
			if *manualPricesLimit != 0 && (*manualPricesLimit < 1 || *manualPricesLimit > 50) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --manual-prices-limit must be between 1 and 50")
				return flag.ErrHelp
			}
			if *automaticPricesLimit != 0 && (*automaticPricesLimit < 1 || *automaticPricesLimit > 50) {
				fmt.Fprintln(d.IO.ErrOut, "Error: --automatic-prices-limit must be between 1 and 50")
				return flag.ErrHelp
			}

			includeValues, err := normalizeIAPPriceScheduleInclude(*include)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return flag.ErrHelp
			}
			scheduleFieldValues, territoryFieldValues, priceFieldValues, err := normalizeIAPPriceScheduleFieldFlags(*scheduleFields, *territoryFields, *priceFields)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
				return flag.ErrHelp
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap pricing schedules view: %w", err)
			}

			opts := make([]asc.IAPPriceScheduleOption, 0, 6)
			if len(includeValues) > 0 {
				opts = append(opts, asc.WithIAPPriceScheduleInclude(includeValues))
			}
			if len(scheduleFieldValues) > 0 {
				opts = append(opts, asc.WithIAPPriceScheduleFields(scheduleFieldValues))
			}
			if len(territoryFieldValues) > 0 {
				opts = append(opts, asc.WithIAPPriceScheduleTerritoryFields(territoryFieldValues))
			}
			if len(priceFieldValues) > 0 {
				opts = append(opts, asc.WithIAPPriceSchedulePriceFields(priceFieldValues))
			}
			if *manualPricesLimit > 0 {
				opts = append(opts, asc.WithIAPPriceScheduleManualPricesLimit(*manualPricesLimit))
			}
			if *automaticPricesLimit > 0 {
				opts = append(opts, asc.WithIAPPriceScheduleAutomaticPricesLimit(*automaticPricesLimit))
			}

			if scheduleValue != "" {
				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				resp, err := client.GetInAppPurchasePriceScheduleByID(requestCtx, scheduleValue, opts...)
				if err != nil {
					return shared.WithNotFoundRecovery(fmt.Errorf("iap pricing schedules view: failed to fetch: %w", err), "--schedule-id", "Find the in-app purchase's price schedule ID with asc iap pricing schedules view --iap-id IAP_ID --output json and use its data.id.")
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			suggestedApp := d.ResolveAppSelector(*appID).SuggestedWriteApp(iapValue)
			iapValue, err = resolveIAPReadIDWithTimeout(ctx, d, client, *appID, iapValue)
			if err != nil {
				return err
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetInAppPurchasePriceSchedule(requestCtx, iapValue, opts...)
			if asc.IsMissingResourceOfType(err, "inAppPurchasePriceSchedules") {
				return shared.WithDiagnostic(shared.WithRecoveryTemplate(
					fmt.Errorf("iap pricing schedules view: in-app purchase %q has no price schedule yet: %w", iapValue, err),
					"Set its first price with asc iap pricing schedules create --app APP_ID --iap-id IAP_ID --base-territory USA --price PRICE.",
					"--app APP_ID ", iapAppArg(suggestedApp),
					"IAP_ID", asc.SanitizeTerminalText(iapValue),
				), shared.DiagnosticResourceNotFound, "--iap-id")
			}
			if err != nil {
				return shared.WithNotFoundRecovery(fmt.Errorf("iap pricing schedules view: failed to fetch: %w", err), "--iap-id", iapIDNotFoundHint)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

var (
	iapPriceScheduleFields = []string{"baseTerritory", "manualPrices", "automaticPrices"}
	iapTerritoryFields     = []string{"currency"}
	iapPriceFields         = []string{"startDate", "endDate", "manual", "inAppPurchasePricePoint", "territory"}
)

func normalizeIAPPriceScheduleFieldFlags(scheduleFields, territoryFields, priceFields string) ([]string, []string, []string, error) {
	scheduleValues, err := shared.NormalizeSelection(scheduleFields, iapPriceScheduleFields, "--schedule-fields")
	if err != nil {
		return nil, nil, nil, err
	}
	territoryValues, err := shared.NormalizeSelection(territoryFields, iapTerritoryFields, "--territory-fields")
	if err != nil {
		return nil, nil, nil, err
	}
	priceValues, err := shared.NormalizeSelection(priceFields, iapPriceFields, "--price-fields")
	if err != nil {
		return nil, nil, nil, err
	}
	return scheduleValues, territoryValues, priceValues, nil
}

func normalizeIAPPriceScheduleInclude(value string) ([]string, error) {
	parts := shared.SplitCSV(value)
	if len(parts) == 0 {
		return nil, nil
	}

	allowed := map[string]struct{}{
		"baseTerritory":   {},
		"manualPrices":    {},
		"automaticPrices": {},
	}

	unique := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		if _, ok := allowed[part]; !ok {
			return nil, fmt.Errorf("--include must be one of: baseTerritory, manualPrices, automaticPrices")
		}
		if _, ok := seen[part]; ok {
			continue
		}
		seen[part] = struct{}{}
		unique = append(unique, part)
	}
	return unique, nil
}

// newIAPPriceSchedulesBaseTerritoryCommand returns the price schedules base territory subcommand.
func newIAPPriceSchedulesBaseTerritoryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("schedules base-territory", flag.ExitOnError)

	scheduleID := shared.BindResourceIDFlag(fs, "schedule-id", "inAppPurchasePriceSchedules", "Price schedule ID")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "base-territory",
		ShortUsage: "asc iap pricing schedules base-territory --schedule-id \"SCHEDULE_ID\"",
		ShortHelp:  "Get base territory for a price schedule.",
		LongHelp: `Get base territory for a price schedule.

Examples:
  asc iap pricing schedules base-territory --schedule-id "SCHEDULE_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*scheduleID)
			if id == "" {
				return d.RequiredFlag("--schedule-id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap pricing schedules base-territory: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetInAppPurchasePriceScheduleBaseTerritory(requestCtx, id)
			if err != nil {
				return fmt.Errorf("iap pricing schedules base-territory: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newIAPPriceSchedulesCreateCommand returns the price schedules create subcommand.
func newIAPPriceSchedulesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("schedules create", flag.ExitOnError)

	iapID := shared.BindResourceIDFlag(fs, "iap-id", "inAppPurchases", "In-app purchase ID, product ID, or exact current name")
	appID := fs.String("app", "", iapLookupAppUsage)
	baseTerritory := fs.String("base-territory", "", "Base territory: alpha-2, alpha-3, or English country name (e.g., US, USA, United States)")
	prices := shared.OnceCSVFlag(fs, "prices", "", "Manual prices: PRICE_POINT_ID[:START_DATE[:END_DATE]] entries")
	shared.ReplacingListFlags(fs, "prices")
	tier := fs.Int("tier", 0, "Pricing tier number (use instead of --prices for single-price schedule)")
	price := fs.String("price", "", "Customer price (use instead of --prices for single-price schedule)")
	startDate := fs.String("start-date", "", "Start date when using --tier or --price (YYYY-MM-DD)")
	refresh := fs.Bool("refresh", false, "Force refresh of tier cache")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc iap pricing schedules create --iap-id \"IAP_ID\" --base-territory \"USA\" --price \"4.99\"",
		ShortHelp:  "Create an in-app purchase price schedule.",
		LongHelp: `Create an in-app purchase price schedule.

This replaces the in-app purchase's whole price schedule: App Store Connect
drops existing scheduled prices and manual prices in other territories, which
fall back to automatic equalization. See them first with:

  asc iap pricing schedules view --iap-id "IAP_ID" --include manualPrices --manual-prices-limit 50 --price-fields "startDate,endDate,inAppPurchasePricePoint,territory" --output json

Omit --start-date for immediate pricing. When setting --start-date on a
single-price schedule, use today's date in US Pacific time (UTC dates after
midnight are rejected as in the future).

Examples:
  asc iap pricing schedules create --iap-id "IAP_ID" --base-territory "USA" --price "4.99"
  asc iap pricing schedules create --iap-id "IAP_ID" --base-territory "USA" --tier 5
  asc iap pricing schedules create --iap-id "IAP_ID" --base-territory "USA" --prices "PRICE_POINT_ID"

To set purchasing-power-parity prices in every priced territory from one base
price, use asc iap pricing ppp: review the plan with --dry-run, then rerun the
same command with --confirm to apply it.`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			iapValue := strings.TrimSpace(*iapID)
			if iapValue == "" {
				return d.RequiredFlag("--iap-id")
			}
			baseTerritoryValue := strings.TrimSpace(*baseTerritory)
			if baseTerritoryValue == "" {
				return d.RequiredFlag("--base-territory")
			}
			baseTerritoryValue, err := ascterritory.Normalize(baseTerritoryValue)
			if err != nil {
				return d.UsageErr(shared.TerritoryFlagError("--base-territory", err))
			}

			tierValue := *tier
			priceValue := strings.TrimSpace(*price)
			pricesValue := strings.TrimSpace(*prices)

			if shared.FlagProvided(fs, "tier") && tierValue <= 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --tier must be a positive integer")
				return flag.ErrHelp
			}
			hasTierOrPrice := tierValue > 0 || priceValue != ""
			if hasTierOrPrice && pricesValue != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --prices and --tier/--price are mutually exclusive")
				return flag.ErrHelp
			}
			if tierValue > 0 && priceValue != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --tier and --price are mutually exclusive")
				return flag.ErrHelp
			}
			if err := shared.ValidateFinitePriceFlag("--price", priceValue); err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return flag.ErrHelp
			}
			if !hasTierOrPrice {
				if pricesValue != "" && strings.TrimSpace(*startDate) != "" {
					return shared.WithDiagnostic(
						d.InvalidUsageError("--start-date applies only to --tier or --price; with --prices, put the date in each entry: PRICE_POINT_ID:YYYY-MM-DD"),
						shared.DiagnosticConflictingInput,
						"--start-date",
					)
				}
				parsedPrices, err := parsePriceSchedulePrices(pricesValue)
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return flag.ErrHelp
				}
				if len(parsedPrices) == 0 {
					fmt.Fprintln(d.IO.ErrOut, "Error: --prices (or --tier/--price) is required")
					return shared.MissingRequiredUsageError("")
				}
			}

			resolvedStartDate := strings.TrimSpace(*startDate)
			if hasTierOrPrice && resolvedStartDate != "" {
				normalizedStartDate, err := normalizeIAPDate(resolvedStartDate, "--start-date")
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return flag.ErrHelp
				}
				resolvedStartDate = normalizedStartDate
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap pricing schedules create: %w", err)
			}

			iapValue, err = resolveIAPLookupIDWithTimeout(ctx, d, client, *appID, iapValue)
			if err != nil {
				return err
			}

			var priceEntries []asc.InAppPurchasePriceSchedulePrice

			if hasTierOrPrice {
				tierCtx, tierCancel := d.Timeout(ctx)
				var resolvedID string
				if tierValue > 0 {
					var tiers []shared.TierEntry
					tiers, err = d.ResolveIAPTiers(tierCtx, client, iapValue, baseTerritoryValue, *refresh)
					if err != nil {
						err = fmt.Errorf("resolve tiers: %w", err)
					} else {
						resolvedID, err = shared.ResolvePricePointByTier(tiers, tierValue)
					}
				} else {
					resolvedID, err = d.ResolveIAPPricePointByPrice(tierCtx, client, iapValue, baseTerritoryValue, priceValue, *refresh)
				}
				tierCancel()
				if err != nil {
					return fmt.Errorf("iap pricing schedules create: %w", err)
				}

				priceEntries = []asc.InAppPurchasePriceSchedulePrice{
					{PricePointID: resolvedID, StartDate: resolvedStartDate},
				}
			} else {
				var err error
				priceEntries, err = parsePriceSchedulePrices(pricesValue)
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return flag.ErrHelp
				}
			}

			dropped := droppedIAPPrices(ctx, d, client, iapValue, baseTerritoryValue, priceEntries)

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.CreateInAppPurchasePriceSchedule(requestCtx, iapValue, asc.InAppPurchasePriceScheduleCreateAttributes{
				BaseTerritoryID: baseTerritoryValue,
				Prices:          priceEntries,
			})
			if unknown := shared.UnknownPriceScheduleOutcome(ctx, err); unknown != nil {
				return fmt.Errorf("iap pricing schedules create: %w", unknown)
			}
			if err != nil {
				if !hasTierOrPrice {
					return fmt.Errorf("iap pricing schedules create: failed to create: %w", err)
				}
				return shared.ExplainPriceScheduleStartDateConflict(err, "iap pricing schedules create: failed to create", resolvedStartDate)
			}
			if dropped != "" {
				fmt.Fprintf(d.IO.ErrOut, "Note: the new price schedule %s that the old one had. See what is set now with asc iap pricing schedules view --iap-id %s --include manualPrices --manual-prices-limit 50 --output json\n", dropped, shared.ShellQuoteFlagValueOr(iapValue, "IAP_ID"))
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newIAPPriceSchedulesManualPricesCommand returns the price schedules manual prices subcommand.
func newIAPPriceSchedulesManualPricesCommand(d *shared.Deps) *ffcli.Command {
	return newIAPPriceSchedulesPricesCommand(d, "manual", (*asc.Client).GetInAppPurchasePriceScheduleManualPrices)
}

// newIAPPriceSchedulesAutomaticPricesCommand returns the price schedules automatic prices subcommand.
func newIAPPriceSchedulesAutomaticPricesCommand(d *shared.Deps) *ffcli.Command {
	return newIAPPriceSchedulesPricesCommand(d, "automatic", (*asc.Client).GetInAppPurchasePriceScheduleAutomaticPrices)
}

func newIAPPriceSchedulesPricesCommand(d *shared.Deps, kind string, fetch func(*asc.Client, context.Context, string, ...asc.IAPPriceSchedulePricesOption) (*asc.InAppPurchasePricesResponse, error)) *ffcli.Command {
	name := kind + "-prices"
	fs := d.NewFlagSet("schedules "+name, flag.ExitOnError)

	scheduleID := shared.BindResourceIDFlag(fs, "schedule-id", "inAppPurchasePriceSchedules", "Price schedule ID")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	resolved := fs.Bool("resolved", false, "Return the current effective price per territory")
	output := d.BindOutputFlags(fs)

	cmdPath := "iap pricing schedules " + name
	return &ffcli.Command{
		Name:       name,
		ShortUsage: "asc " + cmdPath + " --schedule-id \"SCHEDULE_ID\"",
		ShortHelp:  "List " + kind + " prices for an in-app purchase price schedule.",
		LongHelp: fmt.Sprintf(`List %[2]s prices for an in-app purchase price schedule.

Examples:
  asc %[1]s --schedule-id "SCHEDULE_ID"
  asc %[1]s --schedule-id "SCHEDULE_ID" --paginate
  asc %[1]s --schedule-id "SCHEDULE_ID" --resolved`, cmdPath, kind),
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, cmdPath, 200); err != nil {
				return err
			}
			if *resolved && strings.TrimSpace(*next) != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --resolved cannot be combined with --next")
				return flag.ErrHelp
			}

			id := strings.TrimSpace(*scheduleID)
			if id == "" && strings.TrimSpace(*next) == "" {
				return d.RequiredFlag("--schedule-id")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", cmdPath, err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if *resolved {
				resp, err := fetchResolvedIAPSchedulePrices(requestCtx, client, id, kind, *limit, *next, d.Now(), false)
				if err != nil {
					return fmt.Errorf("%s: failed to resolve: %w", cmdPath, err)
				}
				return d.PrintResolvedPrices(resp, *output.Output, *output.Pretty)
			}

			opts := []asc.IAPPriceSchedulePricesOption{
				asc.Limit[asc.IAPPriceSchedulePricesOption](*limit),
				asc.NextURL[asc.IAPPriceSchedulePricesOption](*next),
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.IAPPriceSchedulePricesOption](200))
				firstPage, err := fetch(client, requestCtx, id, paginateOpts...)
				if err != nil {
					return fmt.Errorf("%s: failed to fetch: %w", cmdPath, err)
				}

				resp, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return fetch(client, ctx, id, asc.NextURL[asc.IAPPriceSchedulePricesOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("%s: %w", cmdPath, err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			resp, err := fetch(client, requestCtx, id, opts...)
			if err != nil {
				return fmt.Errorf("%s: failed to fetch: %w", cmdPath, err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
