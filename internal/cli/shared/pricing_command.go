package shared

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
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// PricingSetCommandConfig configures pricing set commands.
type PricingSetCommandConfig struct {
	FlagSetName           string
	CommandName           string
	ShortUsage            string
	ShortHelp             string
	LongHelp              string
	ErrorPrefix           string
	StartDateHelp         string
	StartDateDefaultToday bool
	RequireBaseTerritory  bool
	ResolveBaseTerritory  bool
	// TemporaryPrice adds --end-date, --return-price-point, and --confirm.
	TemporaryPrice bool
	// ReadSchedule, when set, reads the schedule back after a create whose
	// answer was lost.
	ReadSchedule func(ctx context.Context, client *asc.Client, appID string) (*asc.AppPriceScheduleResponse, PPPScheduleSnapshot, error)
	// Deps supplies the streams.
	Deps *Deps
}

// NewPricingSetCommand builds a pricing set command with shared behavior.
func NewPricingSetCommand(config PricingSetCommandConfig) *ffcli.Command {
	d := config.Deps
	fs := d.NewFlagSet(config.FlagSetName, flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	pricePointID := BindResourceIDFlag(fs, "price-point", "appPricePoints", "App price point ID")
	tier := fs.Int("tier", 0, "Pricing tier number (1-based, mutually exclusive with --price-point, --price, and --free)")
	price := fs.String("price", "", "Customer price (e.g., 0.99, mutually exclusive with --price-point, --tier, and --free) to select price point")
	free := fs.Bool("free", false, "Set app price to Free ($0), mutually exclusive with --price-point, --tier, and --price")
	baseTerritory := fs.String("base-territory", "", "Base territory input (accepts alpha-2, alpha-3, or exact English country name; e.g., US, USA, United States)")
	startDate := fs.String("start-date", "", config.StartDateHelp)
	refresh := fs.Bool("refresh", false, "Force refresh of tier cache")
	endDate, returnPricePoint, confirm := new(string), new(string), new(bool)
	if config.TemporaryPrice {
		fs.StringVar(endDate, "end-date", "", "Date the price ends (YYYY-MM-DD, US Pacific time, exclusive); requires --return-price-point and --confirm")
		returnPricePoint = BindResourceIDFlag(fs, "return-price-point", "appPricePoints", "Base territory price point that applies from --end-date, and until --start-date when that is in the future")
		fs.BoolVar(confirm, "confirm", false, "Confirm replacing the whole price schedule (required with --end-date)")
	}
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       config.CommandName,
		ShortUsage: config.ShortUsage,
		ShortHelp:  config.ShortHelp,
		LongHelp:   config.LongHelp,
		FlagSet:    fs,
		UsageFunc:  DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return MissingRequiredUsageError("--app")
			}
			pricePointValue := strings.TrimSpace(*pricePointID)
			tierValue := *tier
			priceValue := strings.TrimSpace(*price)
			freeValue := *free

			tierProvided := false
			fs.Visit(func(f *flag.Flag) { tierProvided = tierProvided || f.Name == "tier" })
			if tierProvided && tierValue <= 0 {
				return WithDiagnostic(d.InvalidUsageError("--tier must be a positive integer"), DiagnosticInvalidInput, "--tier")
			}
			if err := ValidatePriceSelectionFlags(pricePointValue, tierValue, priceValue, freeValue); err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return reportedUsageErrHelp(err)
			}
			if err := ValidateFinitePriceFlag("--price", priceValue); err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return WithDiagnostic(flag.ErrHelp, DiagnosticInvalidInput, "--price")
			}

			baseTerritoryInput := strings.TrimSpace(*baseTerritory)
			if requiresExplicitBaseTerritory(config, baseTerritoryInput, tierValue, priceValue, freeValue) {
				return d.RequiredFlag("--base-territory")
			}
			baseTerritoryValue := baseTerritoryInput
			if baseTerritoryInput != "" {
				normalizedBaseTerritory, normalizeErr := ascterritory.Normalize(baseTerritoryInput)
				if normalizeErr != nil {
					return d.UsageErr(TerritoryFlagError("--base-territory", normalizeErr))
				}
				baseTerritoryValue = normalizedBaseTerritory
			}

			startDateValue := strings.TrimSpace(*startDate)
			startDateDefaulted := startDateValue == ""
			if startDateDefaulted && !config.StartDateDefaultToday {
				return d.RequiredFlag("--start-date")
			}

			var normalizedStartDate string
			if !startDateDefaulted {
				normalized, normalizeErr := normalizePricingStartDate(startDateValue)
				if normalizeErr != nil {
					return WithDiagnostic(
						d.UsageErr(normalizeErr),
						DiagnosticInvalidInput,
						"--start-date",
					)
				}
				normalizedStartDate = normalized
			}

			returnPricePointValue := strings.TrimSpace(*returnPricePoint)
			normalizedEndDate, err := validateTemporaryPriceFlags(d, fs, *endDate, returnPricePointValue, *confirm)
			if err != nil {
				return err
			}
			if normalizedEndDate != "" {
				firstDay := normalizedStartDate
				if startDateDefaulted {
					firstDay = pricingDefaultStartDate(d.Now())
				}
				if err := validatePricingEndDate(d, firstDay, normalizedEndDate); err != nil {
					return err
				}
			}

			client, err := getASCClient()
			if err != nil {
				return fmt.Errorf("%s: %w", config.ErrorPrefix, err)
			}

			requestCtx, cancel := contextWithTimeout(ctx)
			defer cancel()

			baseTerritoryID := baseTerritoryValue
			if config.ResolveBaseTerritory {
				baseTerritoryID, err = resolveBaseTerritoryID(requestCtx, client, resolvedAppID, baseTerritoryValue)
				if err != nil {
					return fmt.Errorf("%s: %w", config.ErrorPrefix, err)
				}
			}

			if freeValue || isFreePrice(priceValue) {
				resolvedID, err := ResolveFreeAppPricePoint(requestCtx, client, resolvedAppID, baseTerritoryID)
				if !freeValue && errors.Is(err, errNoFreePricePoint) {
					err = WithDiagnostic(NewValidationError(err), DiagnosticInvalidInput, "--price")
				}
				if err != nil {
					return fmt.Errorf("%s: %w", config.ErrorPrefix, err)
				}
				pricePointValue = resolvedID
			} else if tierValue > 0 || priceValue != "" {
				tiers, err := d.ResolveTiers(requestCtx, client, resolvedAppID, baseTerritoryID, *refresh)
				if err != nil {
					return fmt.Errorf("resolve tiers: %w", err)
				}

				var resolvedID string
				if tierValue > 0 {
					resolvedID, err = ResolvePricePointByTier(tiers, tierValue)
				} else {
					resolvedID, err = ResolvePricePointByPrice(tiers, priceValue)
				}
				if err != nil {
					return fmt.Errorf("%s: %w", config.ErrorPrefix, err)
				}
				pricePointValue = resolvedID
			}

			// Resolve the default after every preliminary lookup so a request
			// that crosses US Pacific midnight still sends today's date, never
			// a past one Apple would reject.
			if startDateDefaulted {
				normalizedStartDate = pricingDefaultStartDate(d.Now())
				fmt.Fprintf(
					d.IO.ErrOut,
					"Note: --start-date not set; using %s (today in US Pacific time, which App Store Connect uses). Apple requires today or later.\n",
					normalizedStartDate,
				)
			}

			attrs := asc.AppPriceScheduleCreateAttributes{
				PricePointID:    pricePointValue,
				StartDate:       normalizedStartDate,
				BaseTerritoryID: baseTerritoryID,
			}
			if normalizedEndDate != "" {
				if err := validatePricingEndDate(d, normalizedStartDate, normalizedEndDate); err != nil {
					return err
				}
				attrs.Prices = temporaryPriceTimeline(pricePointValue, returnPricePointValue, normalizedStartDate, normalizedEndDate, pricingDefaultStartDate(d.Now()))
				if len(attrs.Prices) == 3 {
					fmt.Fprintf(
						d.IO.ErrOut,
						"Note: --return-price-point also applies from today until %s, because --start-date is in the future.\n",
						normalizedStartDate,
					)
				}
			}

			resp, err := createAppPriceSchedule(requestCtx, config, client, resolvedAppID, attrs)
			if unknown := UnknownPriceScheduleOutcome(ctx, err); unknown != nil {
				return fmt.Errorf("%s: %w", config.ErrorPrefix, unknown)
			}
			if err != nil {
				return explainAppPriceScheduleConflict(err, appPriceScheduleConflictInput{
					ErrorPrefix:        config.ErrorPrefix,
					AppID:              resolvedAppID,
					PricePointID:       pricePointValue,
					PriceSelectionFlag: priceSelectionFlag(tierValue, priceValue, freeValue),
					BaseTerritoryID:    baseTerritoryID,
					StartDate:          normalizedStartDate,
					StartDateDefaulted: startDateDefaulted,
					TemporaryPrice:     normalizedEndDate != "",
				})
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// createAppPriceSchedule sends the schedule once. When the answer is lost, the
// schedule counts as saved only if a read shows exactly the prices sent.
func createAppPriceSchedule(ctx context.Context, config PricingSetCommandConfig, client *asc.Client, appID string, attrs asc.AppPriceScheduleCreateAttributes) (*asc.AppPriceScheduleResponse, error) {
	if config.ReadSchedule == nil {
		return client.CreateAppPriceSchedule(ctx, appID, attrs)
	}
	d := config.Deps
	prices := attrs.Prices
	if len(prices) == 0 {
		prices = []asc.AppPriceSchedulePrice{{PricePointID: attrs.PricePointID, StartDate: attrs.StartDate}}
	}
	manual := true
	wanted := PPPScheduleSnapshot{BaseTerritory: attrs.BaseTerritoryID}
	for _, price := range prices {
		wanted.Prices = append(wanted.Prices, ResolvedPriceRow{Territory: attrs.BaseTerritoryID, PricePointID: price.PricePointID, StartDate: price.StartDate, EndDate: price.EndDate, Manual: &manual})
	}
	// Prices are compared as of the pricing date of the request, so an interval
	// that ended meanwhile still counts.
	sentAt := d.Now()
	sent := func() time.Time { return sentAt }
	// The comparison leaves out intervals that had ended by then, so a schedule
	// with one of those cannot be confirmed.
	provable := !slices.ContainsFunc(wanted.Prices, func(row ResolvedPriceRow) bool {
		return row.EndDate != "" && row.EndDate <= PricingDate(sentAt).Format("2006-01-02")
	})
	resp, status, err := RunReconciledMultiRequestMutationWith(ctx, d,
		func(ctx context.Context) (*asc.AppPriceScheduleResponse, error) {
			return client.CreateAppPriceSchedule(ctx, appID, attrs)
		},
		func(ctx context.Context) (*asc.AppPriceScheduleResponse, bool, error) {
			saved, schedule, err := config.ReadSchedule(ctx, client, appID)
			return saved, err == nil && provable && samePPPManualPrices(wanted, schedule, strings.TrimSpace, sent), err
		}, false)
	if status == ReconciledMutationRecovered {
		fmt.Fprintln(d.IO.ErrOut, "Note: the answer to the request was lost, but App Store Connect shows the new price schedule.")
	}
	return resp, err
}

// priceSelectionFlag names the flag the operator used to choose the price.
// ValidatePriceSelectionFlags has already ensured exactly one is set.
func priceSelectionFlag(tier int, price string, free bool) string {
	switch {
	case free:
		return "--free"
	case tier > 0:
		return "--tier"
	case price != "":
		return "--price"
	default:
		return "--price-point"
	}
}

// pricingStartDateLayout is the date-only layout App Store Connect expects for
// appPrices startDate and endDate ("format": "date" in the OpenAPI snapshot).
const pricingStartDateLayout = "2006-01-02"

// pricingDefaultStartDate returns today's App Store Connect pricing date (the
// US Pacific date).
func pricingDefaultStartDate(now time.Time) string {
	return PricingDate(now).Format(pricingStartDateLayout)
}

func normalizePricingStartDate(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", &MissingFlagError{Flag: "--start-date"}
	}
	return parsePricingDate("--start-date", trimmed)
}

func parsePricingDate(flagName, value string) (string, error) {
	parsed, err := time.Parse(pricingStartDateLayout, value)
	if err != nil {
		return "", fmt.Errorf("%s must be in YYYY-MM-DD format", flagName)
	}
	return parsed.Format(pricingStartDateLayout), nil
}

// validateTemporaryPriceFlags returns the normalized end date, or "" for a
// price without one.
func validateTemporaryPriceFlags(d *Deps, fs *flag.FlagSet, endDate, returnPricePoint string, confirm bool) (string, error) {
	endDateSet := false
	fs.Visit(func(f *flag.Flag) {
		endDateSet = endDateSet || f.Name == "end-date"
	})
	if !endDateSet {
		if returnPricePoint != "" {
			return "", WithDiagnostic(d.UsageError("--return-price-point requires --end-date"), DiagnosticInvalidInput, "--return-price-point")
		}
		if !confirm && FlagProvided(fs, "confirm") {
			return "", WithDiagnostic(d.InvalidUsageError("--confirm must be true when specified, because this replaces the app's whole price schedule"), DiagnosticInvalidInput, "--confirm")
		}
		return "", nil
	}
	normalized, err := parsePricingDate("--end-date", strings.TrimSpace(endDate))
	if err != nil {
		return "", WithDiagnostic(d.UsageErr(err), DiagnosticInvalidInput, "--end-date")
	}
	if returnPricePoint == "" {
		fmt.Fprintln(d.IO.ErrOut, "Error: --end-date requires --return-price-point, the price that applies after the end date")
		return "", MissingRequiredUsageError("--return-price-point")
	}
	if !confirm {
		fmt.Fprintln(d.IO.ErrOut, "Error: --confirm is required with --end-date because this replaces the app's whole price schedule, dropping existing scheduled prices and manual prices in other territories")
		return "", MissingRequiredUsageError("--confirm")
	}
	return normalized, nil
}

func validatePricingEndDate(d *Deps, startDate, endDate string) error {
	if endDate > startDate {
		return nil
	}
	return WithDiagnostic(
		d.InvalidUsageError(fmt.Sprintf("--end-date must be after the start date %s", startDate)),
		DiagnosticInvalidInput,
		"--end-date",
	)
}

// temporaryPriceTimeline builds the base territory timeline around a temporary
// price. App Store Connect rejects a schedule that does not cover today, and
// ends one price on the date the next one starts, so the return price fills
// both sides of the temporary price. The first entry of a future price has no
// start date, as in Apple's POST /v1/appPriceSchedules example.
func temporaryPriceTimeline(pricePoint, returnPricePoint, startDate, endDate, today string) []asc.AppPriceSchedulePrice {
	timeline := make([]asc.AppPriceSchedulePrice, 0, 3)
	if startDate > today {
		timeline = append(timeline, asc.AppPriceSchedulePrice{PricePointID: returnPricePoint, EndDate: startDate})
	}
	return append(timeline,
		asc.AppPriceSchedulePrice{PricePointID: pricePoint, StartDate: startDate, EndDate: endDate},
		asc.AppPriceSchedulePrice{PricePointID: returnPricePoint, StartDate: endDate},
	)
}

func requiresExplicitBaseTerritory(config PricingSetCommandConfig, baseTerritory string, tier int, price string, free bool) bool {
	if strings.TrimSpace(baseTerritory) != "" {
		return false
	}
	if free && config.ResolveBaseTerritory && !config.RequireBaseTerritory {
		return false
	}
	return config.RequireBaseTerritory || tier > 0 || strings.TrimSpace(price) != "" || free
}

func resolveBaseTerritoryID(ctx context.Context, client *asc.Client, appID string, baseTerritory string) (string, error) {
	trimmed := strings.ToUpper(strings.TrimSpace(baseTerritory))
	if trimmed != "" {
		return trimmed, nil
	}

	schedule, err := client.GetAppPriceSchedule(ctx, appID)
	if err != nil {
		if asc.IsNotFound(err) {
			return "", fmt.Errorf("--base-territory is %w when app price schedule is missing", inputerror.ErrRequired)
		}
		return "", fmt.Errorf("get app price schedule: %w", err)
	}

	scheduleID := strings.TrimSpace(schedule.Data.ID)
	if scheduleID == "" {
		return "", fmt.Errorf("app price schedule ID missing")
	}

	territoryResp, err := client.GetAppPriceScheduleBaseTerritory(ctx, scheduleID)
	if err != nil {
		return "", fmt.Errorf("get base territory: %w", err)
	}

	territoryID := strings.ToUpper(strings.TrimSpace(territoryResp.Data.ID))
	if territoryID == "" {
		return "", fmt.Errorf("base territory ID missing from response")
	}

	return territoryID, nil
}
