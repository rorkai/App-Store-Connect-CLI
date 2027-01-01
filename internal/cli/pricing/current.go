package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type appCurrentPricingResult struct {
	AppID         string                     `json:"appId"`
	BaseTerritory string                     `json:"baseTerritory"`
	Territory     string                     `json:"territory,omitempty"`
	CustomerPrice string                     `json:"customerPrice,omitempty"`
	Proceeds      string                     `json:"proceeds,omitempty"`
	Currency      string                     `json:"currency,omitempty"`
	IsFree        bool                       `json:"isFree"`
	Territories   []appCurrentTerritoryPrice `json:"territories,omitempty"`
	// unread holds why prices that may belong in this result are missing.
	unread []error
}

// unreadableAppPrice is a price whose price point or territory is missing;
// entry holds what could be read.
type unreadableAppPrice struct {
	id    string
	entry appPriceEntry
}

type appCurrentTerritoryPrice struct {
	Territory     string `json:"territory"`
	CustomerPrice string `json:"customerPrice,omitempty"`
	Proceeds      string `json:"proceeds,omitempty"`
	Currency      string `json:"currency,omitempty"`
}

type appPricePointValue struct {
	CustomerPrice string
	Proceeds      string
}

type appPriceResourceMetadata struct {
	TerritoryID  string
	PricePointID string
	StartDate    string
	EndDate      string
}

// newPricingCurrentCommand returns the current pricing command.
func newPricingCurrentCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("pricing current", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	shared.BindFlagAlias(fs, "app-id", "app")
	allTerritories := fs.Bool("all-territories", false, "Show current prices for all territories")
	territory := fs.String("territory", "", "Comma-separated territory filter(s); accepts alpha-2, alpha-3, or exact English country names (e.g., US,USA,France)")
	allowMissing := fs.Bool("allow-missing", false, "Exit 0 with configured=false when the app has no current price")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "current",
		ShortUsage: `asc pricing current --app "APP_ID" [--all-territories] [--territory "US,France"]`,
		ShortHelp:  "Show the current app price.",
		LongHelp: `Show the current app price.

Examples:
  asc pricing current --app "123456789"
  asc pricing current --app "123456789" --territory "US,France"
  asc pricing current --app "123456789" --all-territories --output table
  asc pricing current --app "123456789" --allow-missing`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			if *allTerritories && strings.TrimSpace(*territory) != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --territory and --all-territories are mutually exclusive")
				return flag.ErrHelp
			}
			requestedTerritories, err := shared.NormalizeASCTerritoryCSV(*territory)
			if err != nil {
				return d.UsageErr(shared.TerritoryFlagError("--territory", err))
			}
			requestedTerritories = uniqueUpperList(requestedTerritories)
			if strings.TrimSpace(*territory) != "" && len(requestedTerritories) == 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --territory must include at least one territory code")
				return flag.ErrHelp
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("pricing current: %w", err)
			}

			scheduleResp, err := getAppPriceScheduleWithTimeout(ctx, d, client, resolvedAppID)
			if err != nil {
				if isAppPriceScheduleNotConfigured(err) {
					return reportAppPriceScheduleNotConfigured(d, resolvedAppID, *allowMissing, *output.Output, *output.Pretty)
				}
				return fmt.Errorf("pricing current: get app price schedule: %w", err)
			}

			scheduleID := strings.TrimSpace(scheduleResp.Data.ID)
			if scheduleID == "" {
				return fmt.Errorf("pricing current: app price schedule ID missing")
			}

			baseTerritoryResp, err := getAppPriceScheduleBaseTerritoryWithTimeout(ctx, d, client, scheduleID)
			if err != nil {
				if isAppPriceScheduleNotConfigured(err) {
					return reportAppPriceScheduleNotConfigured(d, resolvedAppID, *allowMissing, *output.Output, *output.Pretty)
				}
				return fmt.Errorf("pricing current: get base territory: %w", err)
			}

			baseTerritory := strings.ToUpper(strings.TrimSpace(baseTerritoryResp.Data.ID))
			if baseTerritory == "" {
				return fmt.Errorf("pricing current: base territory missing from response")
			}

			needAutomatic := *allTerritories
			if !needAutomatic {
				for _, territoryID := range requestedTerritories {
					if territoryID != baseTerritory {
						needAutomatic = true
						break
					}
				}
			}
			entries, unreadable, values, currencies, err := fetchAppCurrentSchedulePrices(ctx, d, client, scheduleID, needAutomatic)
			if err != nil {
				if isAppPriceScheduleNotConfigured(err) {
					return reportAppPriceScheduleNotConfigured(d, resolvedAppID, *allowMissing, *output.Output, *output.Pretty)
				}
				return fmt.Errorf("pricing current: %w", err)
			}

			if currency := strings.TrimSpace(baseTerritoryResp.Data.Attributes.Currency); currency != "" && currencies[baseTerritory] == "" {
				currencies[baseTerritory] = currency
			}

			entries = dedupeAppPriceEntries(entries)

			result, err := buildAppCurrentPricingResult(
				resolvedAppID,
				baseTerritory,
				entries,
				unreadable,
				values,
				currencies,
				requestedTerritories,
				*allTerritories,
				d.Now(),
			)
			if err != nil {
				var noBasePrice noCurrentBasePriceError
				if errors.As(err, &noBasePrice) {
					return reportNoCurrentBasePrice(d, resolvedAppID, noBasePrice, *allowMissing, *output.Output, *output.Pretty)
				}
				return fmt.Errorf("pricing current: %w", err)
			}

			for _, unread := range result.unread {
				fmt.Fprintf(d.IO.ErrOut, "Warning: %v\n", unread)
			}
			return printAppCurrentPricingResult(d, result, *output.Output, *output.Pretty)
		},
	}
}

func fetchAppCurrentSchedulePrices(ctx context.Context, d *shared.Deps, client *asc.Client, scheduleID string, needAutomatic bool) ([]appPriceEntry, []unreadableAppPrice, map[string]appPricePointValue, map[string]string, error) {
	type automaticResult struct {
		entries    []appPriceEntry
		unreadable []unreadableAppPrice
		values     map[string]appPricePointValue
		currencies map[string]string
		err        error
	}
	run := appPriceRequestRunner(d.Timeout)
	var automatic chan automaticResult
	if needAutomatic {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		automatic = make(chan automaticResult, 1)
		var wg sync.WaitGroup
		defer func() {
			// On a manual error, stop and join the independent automatic
			// chain before returning the manual error to the caller.
			cancel()
			wg.Wait()
		}()
		wg.Go(func() {
			entries, unreadable, values, currencies, err := fetchAppSchedulePriceEntries(ctx, run, func(callCtx context.Context, opts ...asc.AppPriceSchedulePricesOption) (*asc.AppPricesResponse, error) {
				return client.GetAppPriceScheduleAutomaticPrices(callCtx, scheduleID, opts...)
			})
			automatic <- automaticResult{entries: entries, unreadable: unreadable, values: values, currencies: currencies, err: err}
		})
	}
	entries, unreadable, values, currencies, err := fetchAppSchedulePriceEntries(ctx, run, func(callCtx context.Context, opts ...asc.AppPriceSchedulePricesOption) (*asc.AppPricesResponse, error) {
		return client.GetAppPriceScheduleManualPrices(callCtx, scheduleID, opts...)
	})
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("fetch manual prices: %w", err)
	}
	if needAutomatic {
		// Consume manual first to preserve error precedence, then merge in
		// the original order regardless of which chain finished first.
		result := <-automatic
		if result.err != nil {
			return nil, nil, nil, nil, fmt.Errorf("fetch automatic prices: %w", result.err)
		}
		entries = append(entries, result.entries...)
		unreadable = append(unreadable, result.unreadable...)
		maps.Copy(values, result.values)
		maps.Copy(currencies, result.currencies)
	}
	return entries, unreadable, values, currencies, nil
}

// isAppPriceScheduleNotConfigured reports whether err is Apple's 404 for an
// app whose price schedule was never created. Live, GET
// /v1/apps/{id}/appPriceSchedule still returns a synthetic schedule whose ID is
// the app ID, and the first schedule sub-resource read (base territory or
// prices) then fails with "There is no resource of type 'null' with id
// '{appId}'". The appPriceSchedules shape is accepted as well in case Apple
// starts rejecting the schedule read itself.
func isAppPriceScheduleNotConfigured(err error) bool {
	return asc.IsMissingResourceOfType(err, "appPriceSchedules") || isAppPriceScheduleNeverCreated(err)
}

// isAppPriceScheduleNeverCreated reports the 404 above for a schedule ID that
// asc pricing schedule view returned, unlike the 404 for an unknown ID.
func isAppPriceScheduleNeverCreated(err error) bool {
	return asc.IsMissingResourceOfType(err, "null")
}

// reportAppPriceScheduleNotConfigured prints the configured=false receipt on
// stdout and the remediation hint on stderr, then returns the expected-negative
// error so callers can distinguish "not configured yet" from a failed request.
// With allowMissing, the receipt is the whole answer.
func reportAppPriceScheduleNotConfigured(d *shared.Deps, appID string, allowMissing bool, format string, pretty bool) error {
	if err := d.PrintOutput(&asc.AppPriceScheduleNotConfiguredResult{AppID: appID, Configured: false}, format, pretty); err != nil {
		return fmt.Errorf("pricing current: %w", err)
	}
	if allowMissing {
		return nil
	}
	safeAppID := asc.SanitizeTerminalText(appID)
	fmt.Fprintf(d.IO.ErrOut, "App %s has no price schedule configured yet; create it with: %s\n", safeAppID, appPriceScheduleCreateHint(safeAppID, "USA"))
	return shared.NewNotConfiguredReportedError(
		fmt.Errorf("pricing current: app %q has no price schedule configured", appID),
		appPriceScheduleMissingHint,
	)
}

// appPriceScheduleMissingHint is the next step for an app whose price schedule
// was never created. Reading that schedule still succeeds, so checking it with
// asc pricing schedule view would not help.
const appPriceScheduleMissingHint shared.JSONHint = "This app has no price schedule yet. Create one with asc pricing schedule create --app APP_ID --base-territory USA and either --free or --price PRICE."

// currentPriceMissingTerritoryHint names the command that lists every
// territory with a current price.
const currentPriceMissingTerritoryHint shared.JSONHint = "Run asc pricing current --app APP_ID --all-territories to list the territories that have a current price today."

// appPriceScheduleNoCurrentBasePrice is the not-configured reason when the
// price schedule exists but has no price for its base territory today.
const appPriceScheduleNoCurrentBasePrice = "no_current_base_price"

// noCurrentBasePriceError reports that the base territory has no price on
// today's pricing date. NextStartDate is the earliest later base price start
// date, when one exists.
type noCurrentBasePriceError struct {
	BaseTerritory string
	NextStartDate string
}

func (e noCurrentBasePriceError) Error() string {
	return fmt.Sprintf("no current price found for base territory %s", e.BaseTerritory)
}

// reportNoCurrentBasePrice prints the same configured=false receipt and
// remediation as reportAppPriceScheduleNotConfigured for a schedule that
// exists but has no current base territory price, so the app cannot be
// submitted until a price is set.
func reportNoCurrentBasePrice(d *shared.Deps, appID string, missing noCurrentBasePriceError, allowMissing bool, format string, pretty bool) error {
	result := &asc.AppPriceScheduleNotConfiguredResult{
		AppID:         appID,
		Configured:    false,
		BaseTerritory: missing.BaseTerritory,
		Reason:        appPriceScheduleNoCurrentBasePrice,
		NextStartDate: missing.NextStartDate,
	}
	if err := d.PrintOutput(result, format, pretty); err != nil {
		return fmt.Errorf("pricing current: %w", err)
	}
	if allowMissing {
		return nil
	}
	safeAppID := asc.SanitizeTerminalText(appID)
	safeTerritory := asc.SanitizeTerminalText(missing.BaseTerritory)
	next := ""
	if missing.NextStartDate != "" {
		next = fmt.Sprintf(" (the next base price starts %s)", asc.SanitizeTerminalText(missing.NextStartDate))
	}
	fmt.Fprintf(d.IO.ErrOut, "App %s has no current price for base territory %s%s; set one with: %s\n", safeAppID, safeTerritory, next, appPriceScheduleCreateHint(safeAppID, safeTerritory))
	return shared.NewNotConfiguredReportedError(
		fmt.Errorf("pricing current: app %q has no current price for base territory %s", appID, missing.BaseTerritory),
		"This app has no current price in its base territory. Set one with asc pricing schedule create --app APP_ID --base-territory BASE_TERRITORY and either --free or --price PRICE, using baseTerritory from stdout.",
	)
}

// appPriceScheduleCreateHint is the remediation command for a missing app
// price. It omits --start-date, which defaults to today's US Pacific date.
func appPriceScheduleCreateHint(appID, baseTerritory string) string {
	return fmt.Sprintf("asc pricing schedule create --app %s --free --base-territory %q (for a paid app, use --price PRICE instead of --free)", appID, baseTerritory)
}

type appSchedulePricePageFetcher func(context.Context, ...asc.AppPriceSchedulePricesOption) (*asc.AppPricesResponse, error)

func fetchAppSchedulePriceEntries(
	ctx context.Context,
	run AppPriceRequestRunner,
	fetch appSchedulePricePageFetcher,
) ([]appPriceEntry, []unreadableAppPrice, map[string]appPricePointValue, map[string]string, error) {
	const limit = 200

	fetchPage := func(nextURL string) (*asc.AppPricesResponse, error) {
		opts := []asc.AppPriceSchedulePricesOption{
			asc.WithAppPriceSchedulePricesInclude([]string{"appPricePoint", "territory"}),
			asc.WithAppPriceSchedulePricesFields([]string{"manual", "startDate", "endDate", "appPricePoint", "territory"}),
			asc.WithAppPriceSchedulePricesPricePointFields([]string{"customerPrice", "proceeds", "territory"}),
			asc.WithAppPriceSchedulePricesTerritoryFields([]string{"currency"}),
			asc.Limit[asc.AppPriceSchedulePricesOption](limit),
		}
		if strings.TrimSpace(nextURL) != "" {
			mergedNextURL, err := shared.MergeNextURLQuery(nextURL, appSchedulePricesQuery(limit))
			if err != nil {
				return nil, err
			}
			opts = []asc.AppPriceSchedulePricesOption{asc.NextURL[asc.AppPriceSchedulePricesOption](mergedNextURL)}
		}

		var page *asc.AppPricesResponse
		err := run(ctx, func(callCtx context.Context) error {
			var fetchErr error
			page, fetchErr = fetch(callCtx, opts...)
			return fetchErr
		})
		return page, err
	}

	firstPage, err := fetchPage("")
	if err != nil {
		return nil, nil, nil, nil, err
	}

	entries := make([]appPriceEntry, 0, len(firstPage.Data))
	var unreadable []unreadableAppPrice
	values := make(map[string]appPricePointValue)
	currencies := make(map[string]string)

	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return fetchPage(nextURL)
		},
		func(page asc.PaginatedResponse) error {
			typed, ok := page.(*asc.AppPricesResponse)
			if !ok {
				return fmt.Errorf("unexpected app price response type %T", page)
			}

			pageEntries, pageUnreadable := parseAppPriceEntries(typed.Data)
			entries = append(entries, pageEntries...)
			unreadable = append(unreadable, pageUnreadable...)

			pageValues, pageCurrencies, err := parseIncludedAppPriceData(typed.Included)
			if err != nil {
				return err
			}
			maps.Copy(values, pageValues)
			maps.Copy(currencies, pageCurrencies)
			return nil
		},
	); err != nil {
		return nil, nil, nil, nil, err
	}

	return entries, unreadable, values, currencies, nil
}

func parseAppPriceEntries(resources []asc.Resource[asc.AppPriceV2Attributes]) ([]appPriceEntry, []unreadableAppPrice) {
	entries := make([]appPriceEntry, 0, len(resources))
	var unreadable []unreadableAppPrice
	for _, item := range resources {
		decodedMeta, decodedOK := decodeAppPriceResourceMetadata(item.ID)

		territoryID := strings.ToUpper(strings.TrimSpace(appPriceRelationshipID(item.Relationships, "territory")))
		if territoryID == "" {
			territoryID = decodedMeta.TerritoryID
		}

		pricePointID := strings.TrimSpace(appPriceRelationshipID(item.Relationships, "appPricePoint"))
		if pricePointID == "" {
			pricePointID = decodedMeta.PricePointID
		} else if strings.TrimSpace(decodedMeta.PricePointID) != "" {
			pricePointID = decodedMeta.PricePointID
		}

		startDate := strings.TrimSpace(item.Attributes.StartDate)
		endDate := strings.TrimSpace(item.Attributes.EndDate)
		if decodedOK {
			if startDate == "" {
				startDate = decodedMeta.StartDate
			}
			if endDate == "" {
				endDate = decodedMeta.EndDate
			}
		}

		entry := newAppPriceEntry(
			territoryID,
			pricePointID,
			startDate,
			endDate,
			item.Attributes.Manual,
		)
		if entry.TerritoryID == "" || entry.PricePointID == "" {
			unreadable = append(unreadable, unreadableAppPrice{id: item.ID, entry: entry})
			continue
		}
		entries = append(entries, entry)
	}
	return entries, unreadable
}

func parseIncludedAppPriceData(raw json.RawMessage) (map[string]appPricePointValue, map[string]string, error) {
	values := make(map[string]appPricePointValue)
	currencies := make(map[string]string)
	if len(raw) == 0 {
		return values, currencies, nil
	}

	var included []struct {
		Type       string          `json:"type"`
		ID         string          `json:"id"`
		Attributes json.RawMessage `json:"attributes"`
	}
	if err := json.Unmarshal(raw, &included); err != nil {
		return nil, nil, fmt.Errorf("parse included app pricing resources: %w", err)
	}

	for _, item := range included {
		switch item.Type {
		case string(asc.ResourceTypeAppPricePoints):
			var attrs struct {
				CustomerPrice string `json:"customerPrice"`
				Proceeds      string `json:"proceeds"`
			}
			if err := json.Unmarshal(item.Attributes, &attrs); err != nil {
				return nil, nil, fmt.Errorf("parse app price point attributes: %w", err)
			}

			value := appPricePointValue{
				CustomerPrice: strings.TrimSpace(attrs.CustomerPrice),
				Proceeds:      strings.TrimSpace(attrs.Proceeds),
			}
			values[item.ID] = value

			decodedTerritoryID, decodedPricePointID, ok := decodeAppPriceResourceID(item.ID)
			if ok && strings.TrimSpace(decodedTerritoryID) != "" && strings.TrimSpace(decodedPricePointID) != "" {
				values[appPricePointLookupKey(decodedTerritoryID, decodedPricePointID)] = value
			}

		case string(asc.ResourceTypeTerritories):
			var attrs struct {
				Currency string `json:"currency"`
			}
			if err := json.Unmarshal(item.Attributes, &attrs); err != nil {
				return nil, nil, fmt.Errorf("parse territory attributes: %w", err)
			}

			currency := strings.TrimSpace(attrs.Currency)
			if currency != "" {
				currencies[strings.ToUpper(strings.TrimSpace(item.ID))] = currency
			}
		}
	}

	return values, currencies, nil
}

// unreadableCurrentAppPrices returns the unreadable prices that apply on date
// in the territory, unless a readable price replaced them. With an empty
// territoryID it returns those of unknown territory.
func unreadableCurrentAppPrices(entries []appPriceEntry, unreadable []unreadableAppPrice, territoryID string, date time.Time) []string {
	current, found := findActiveAppPriceEntry(entries, territoryID, date)
	// Compare dates only: price point IDs do not order prices of the same day.
	current.PricePointID = ""
	var ids []string
	for _, price := range unreadable {
		if price.entry.TerritoryID != territoryID || !appPriceEntryActiveOn(price.entry, date) {
			continue
		}
		unread := price.entry
		unread.PricePointID = ""
		if !found || !appPriceEntryIsNewer(current, unread) {
			ids = append(ids, price.id)
		}
	}
	return ids
}

// resolveCurrentTerritoryPrice returns a *shared.UnreadablePricesError when the
// territory's current price was returned but could not be read.
func resolveCurrentTerritoryPrice(
	entries []appPriceEntry,
	unreadable []unreadableAppPrice,
	values map[string]appPricePointValue,
	currencies map[string]string,
	territoryID string,
	date time.Time,
) (appCurrentTerritoryPrice, bool, error) {
	currentEntry, found := findActiveAppPriceEntry(entries, territoryID, date)
	ids := unreadableCurrentAppPrices(entries, unreadable, territoryID, date)
	if !found {
		ids = append(ids, unreadableCurrentAppPrices(entries, unreadable, "", date)...)
	}
	if len(ids) > 0 {
		return appCurrentTerritoryPrice{}, false, fmt.Errorf("current price in %s: %w", territoryID, &shared.UnreadablePricesError{IDs: ids})
	}
	if !found {
		return appCurrentTerritoryPrice{}, false, nil
	}

	value, ok := values[appPricePointLookupKey(territoryID, currentEntry.PricePointID)]
	if !ok {
		value, ok = values[currentEntry.PricePointID]
	}
	if !ok {
		return appCurrentTerritoryPrice{}, false, fmt.Errorf("current price point %q missing for territory %s", currentEntry.PricePointID, territoryID)
	}
	if value.CustomerPrice == "" {
		return appCurrentTerritoryPrice{}, false, fmt.Errorf("current price point %q for territory %s has no customer price", currentEntry.PricePointID, territoryID)
	}

	currency := currencies[strings.ToUpper(strings.TrimSpace(territoryID))]
	if currency == "" {
		currency = territoryID
	}

	return appCurrentTerritoryPrice{
		Territory:     strings.ToUpper(strings.TrimSpace(territoryID)),
		CustomerPrice: value.CustomerPrice,
		Proceeds:      value.Proceeds,
		Currency:      currency,
	}, true, nil
}

func buildAppCurrentPricingResult(
	appID string,
	baseTerritory string,
	entries []appPriceEntry,
	unreadable []unreadableAppPrice,
	values map[string]appPricePointValue,
	currencies map[string]string,
	requestedTerritories []string,
	allTerritories bool,
	now time.Time,
) (*appCurrentPricingResult, error) {
	today := shared.PricingDate(now)
	baseCurrent, foundBase, err := resolveCurrentTerritoryPrice(entries, unreadable, values, currencies, baseTerritory, today)
	if err != nil {
		return nil, err
	}
	if !foundBase {
		return nil, noCurrentBasePriceError{
			BaseTerritory: baseTerritory,
			NextStartDate: nextAppPriceStartDate(entries, baseTerritory, today),
		}
	}

	targetTerritories := requestedTerritories
	if allTerritories {
		active := slices.Clone(entries)
		for _, price := range unreadable {
			active = append(active, price.entry)
		}
		targetTerritories = territoriesFromActiveEntries(active, today)
	}
	if len(targetTerritories) == 0 {
		targetTerritories = []string{baseTerritory}
	}

	currentPrices := make([]appCurrentTerritoryPrice, 0, len(targetTerritories))
	missingTerritories := make([]string, 0)
	var unread []error
	for _, territoryID := range targetTerritories {
		price, found, err := resolveCurrentTerritoryPrice(entries, unreadable, values, currencies, territoryID, today)
		if err != nil {
			if !allTerritories {
				return nil, err
			}
			unread = append(unread, err)
			continue
		}
		if !found {
			missingTerritories = append(missingTerritories, territoryID)
			continue
		}
		currentPrices = append(currentPrices, price)
	}

	if len(missingTerritories) > 0 {
		err := fmt.Errorf("no current price found for territories: %s", strings.Join(missingTerritories, ", "))
		hinted := shared.WithRecoveryTemplate(err, currentPriceMissingTerritoryHint, "APP_ID", asc.SanitizeTerminalText(appID))
		return nil, shared.WithDiagnostic(shared.NewValidationError(hinted), shared.DiagnosticStateNotReady, "--territory")
	}

	if ids := unreadableCurrentAppPrices(entries, unreadable, "", today); len(ids) > 0 {
		unread = append(unread, fmt.Errorf("%w; the prices shown may be incomplete", &shared.UnreadablePricesError{IDs: ids}))
	}

	sortCurrentTerritoryPrices(currentPrices, baseTerritory)

	result := &appCurrentPricingResult{
		AppID:         appID,
		BaseTerritory: baseTerritory,
		IsFree:        amountIsZero(baseCurrent.CustomerPrice),
		unread:        unread,
	}

	if len(currentPrices) == 1 && !allTerritories {
		price := currentPrices[0]
		if len(requestedTerritories) > 0 || price.Territory != baseTerritory {
			result.Territory = price.Territory
		}
		result.CustomerPrice = price.CustomerPrice
		result.Proceeds = price.Proceeds
		result.Currency = price.Currency
	} else {
		result.Territories = currentPrices
	}

	return result, nil
}

// findActiveAppPriceEntry returns the territory's price that applies on date,
// a pricing date from shared.PricingDate.
func findActiveAppPriceEntry(entries []appPriceEntry, territoryID string, date time.Time) (appPriceEntry, bool) {
	return shared.FindActiveSchedulePriceEntry(entries, territoryID, date)
}

// nextAppPriceStartDate returns the earliest start date after date among the
// territory's prices, or "" when none starts later.
func nextAppPriceStartDate(entries []appPriceEntry, territoryID string, date time.Time) string {
	territoryID = strings.ToUpper(strings.TrimSpace(territoryID))
	var next *time.Time
	for _, entry := range entries {
		if entry.TerritoryID != territoryID || entry.StartAt == nil || !entry.StartAt.After(date) {
			continue
		}
		if next == nil || entry.StartAt.Before(*next) {
			next = entry.StartAt
		}
	}
	if next == nil {
		return ""
	}
	return next.Format(appPriceDateLayout)
}

func decodeAppPriceResourceID(resourceID string) (string, string, bool) {
	decodedMeta, ok := decodeAppPriceResourceMetadata(resourceID)
	if decodedMeta.TerritoryID == "" || decodedMeta.PricePointID == "" {
		return "", "", false
	}
	return decodedMeta.TerritoryID, decodedMeta.PricePointID, ok
}

func decodeAppPriceResourceMetadata(resourceID string) (appPriceResourceMetadata, bool) {
	decoded, ok := shared.DecodePriceID(resourceID)
	if !ok {
		return appPriceResourceMetadata{}, false
	}
	return appPriceResourceMetadata{
		TerritoryID:  decoded.TerritoryID,
		PricePointID: decoded.PricePointID,
		StartDate:    shared.ScheduleDateFromUnixSeconds(decoded.StartDateSeconds),
		EndDate:      shared.ScheduleDateFromUnixSeconds(decoded.EndDateSeconds),
	}, true
}

func dedupeAppPriceEntries(entries []appPriceEntry) []appPriceEntry {
	return shared.DedupeSchedulePriceEntries(entries)
}

func uniqueUpperList(values []string) []string {
	if len(values) == 0 {
		return nil
	}

	seen := make(map[string]struct{}, len(values))
	unique := make([]string, 0, len(values))
	for _, item := range values {
		trimmed := strings.ToUpper(strings.TrimSpace(item))
		if trimmed == "" {
			continue
		}
		if _, exists := seen[trimmed]; exists {
			continue
		}
		seen[trimmed] = struct{}{}
		unique = append(unique, trimmed)
	}
	return unique
}

func territoriesFromActiveEntries(entries []appPriceEntry, date time.Time) []string {
	territories := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry.TerritoryID == "" {
			continue
		}
		if !appPriceEntryActiveOn(entry, date) {
			continue
		}
		if _, exists := seen[entry.TerritoryID]; exists {
			continue
		}
		seen[entry.TerritoryID] = struct{}{}
		territories = append(territories, entry.TerritoryID)
	}
	return territories
}

func sortCurrentTerritoryPrices(prices []appCurrentTerritoryPrice, baseTerritory string) {
	sort.Slice(prices, func(i, j int) bool {
		left := prices[i].Territory
		right := prices[j].Territory
		switch {
		case left == baseTerritory && right != baseTerritory:
			return true
		case left != baseTerritory && right == baseTerritory:
			return false
		default:
			return left < right
		}
	})
}

func appPricePointLookupKey(territoryID, pricePointID string) string {
	territoryID = strings.ToUpper(strings.TrimSpace(territoryID))
	pricePointID = strings.TrimSpace(pricePointID)
	if territoryID == "" || pricePointID == "" {
		return ""
	}
	return territoryID + "|" + pricePointID
}

func amountIsZero(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	parsed, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return false
	}
	return parsed == 0
}

func getAppPriceScheduleWithTimeout(ctx context.Context, d *shared.Deps, client *asc.Client, appID string) (*asc.AppPriceScheduleResponse, error) {
	callCtx, cancel := d.Timeout(ctx)
	defer cancel()
	return client.GetAppPriceSchedule(callCtx, appID)
}

func getAppPriceScheduleBaseTerritoryWithTimeout(ctx context.Context, d *shared.Deps, client *asc.Client, scheduleID string) (*asc.TerritoryResponse, error) {
	callCtx, cancel := d.Timeout(ctx)
	defer cancel()
	return client.GetAppPriceScheduleBaseTerritory(callCtx, scheduleID)
}

func printAppCurrentPricingResult(d *shared.Deps, result *appCurrentPricingResult, format string, pretty bool) error {
	return d.PrintOutputWithRenderers(
		result,
		format,
		pretty,
		func() error { return printAppCurrentPricingTable(d.IO.Out, result) },
		func() error { return printAppCurrentPricingMarkdown(d.IO.Out, result) },
	)
}

func printAppCurrentPricingTable(w io.Writer, result *appCurrentPricingResult) error {
	headers, rows := appCurrentPricingRows(result)
	asc.RenderTableTo(w, headers, rows)
	return nil
}

func printAppCurrentPricingMarkdown(w io.Writer, result *appCurrentPricingResult) error {
	headers, rows := appCurrentPricingRows(result)
	asc.RenderMarkdownTo(w, headers, rows)
	return nil
}

func appCurrentPricingRows(result *appCurrentPricingResult) ([]string, [][]string) {
	headers := []string{"Territory", "Price", "Proceeds", "Currency"}
	rows := make([][]string, 0)

	if len(result.Territories) > 0 {
		for _, territory := range result.Territories {
			rows = append(rows, []string{
				territory.Territory,
				territory.CustomerPrice,
				territory.Proceeds,
				territory.Currency,
			})
		}
		return headers, rows
	}

	territoryID := result.Territory
	if territoryID == "" {
		territoryID = result.BaseTerritory
	}
	rows = append(rows, []string{
		territoryID,
		result.CustomerPrice,
		result.Proceeds,
		result.Currency,
	})
	return headers, rows
}
