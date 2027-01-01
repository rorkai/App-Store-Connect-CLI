package subscriptions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

type subscriptionPriceImportSummary struct {
	SubscriptionID       string                                `json:"subscriptionId"`
	InputFile            string                                `json:"inputFile"`
	DryRun               bool                                  `json:"dryRun"`
	ContinueOnError      bool                                  `json:"continueOnError"`
	DefaultStart         string                                `json:"defaultStartDate,omitempty"`
	DefaultPreserve      bool                                  `json:"defaultPreserved"`
	DefaultPlanType      string                                `json:"defaultPlanType,omitempty"`
	Total                int                                   `json:"total"`
	Created              int                                   `json:"created"`
	Skipped              int                                   `json:"skipped,omitempty"`
	Reconciled           int                                   `json:"reconciled,omitempty"`
	Failed               int                                   `json:"failed"`
	Failures             []subscriptionPriceImportSummaryError `json:"failures,omitempty"`
	FailureArtifact      string                                `json:"failureArtifactPath,omitempty"`
	FailureArtifactError string                                `json:"failureArtifactError,omitempty"`
	Results              []subscriptionPriceImportResultItem   `json:"results,omitempty"`
	failureCauses        []error
	refused              error
}

type subscriptionPriceImportSummaryError struct {
	Row       int    `json:"row"`
	Territory string `json:"territory,omitempty"`
	Price     string `json:"price,omitempty"`
	Error     string `json:"error"`
}

type subscriptionPriceImportResultItem struct {
	Row                  int    `json:"row"`
	Territory            string `json:"territory,omitempty"`
	Price                string `json:"price,omitempty"`
	PricePointID         string `json:"pricePointId,omitempty"`
	StartDate            string `json:"startDate,omitempty"`
	PreserveCurrentPrice bool   `json:"preserveCurrentPrice"`
	PreserveCurrentSet   bool   `json:"preserveCurrentPriceSet"`
	PlanType             string `json:"planType"`
	Status               string `json:"status"`
	Error                string `json:"error,omitempty"`
}

type subscriptionPriceImportFailureArtifact struct {
	SchemaVersion  int                                 `json:"schemaVersion"`
	Command        string                              `json:"command"`
	SubscriptionID string                              `json:"subscriptionId"`
	InputFile      string                              `json:"inputFile"`
	Failed         int                                 `json:"failed"`
	GeneratedAt    string                              `json:"generatedAt"`
	Results        []subscriptionPriceImportResultItem `json:"results"`
}

type subscriptionPriceImportState struct {
	territoryID          string
	pricePointID         string
	startDate            string
	preserveCurrentPrice bool
	planType             asc.SubscriptionPlanType
}

type subscriptionPriceImportStateIndex struct {
	mu     sync.RWMutex
	now    time.Time
	states []subscriptionPriceImportState
}

type subscriptionPriceImportRowOutcome struct {
	row    subscriptionPriceImportResolvedRow
	status reconciledMutationStatus
	err    error
	done   bool
}

type subscriptionPriceImportWriteKey struct {
	territoryID string
	planType    asc.SubscriptionPlanType
}

// newSubscriptionsPricesImportCommand returns the subscriptions prices import subcommand.
func newSubscriptionsPricesImportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("prices import", flag.ExitOnError)

	subID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	inputPath := fs.String("input", "", "Input CSV file path (required)")
	startDate := fs.String("start-date", "", "Default start date (YYYY-MM-DD) for rows without start_date")
	preserved := fs.Bool("preserved", false, "Set preserveCurrentPrice=true for rows without preserved columns")
	planType := fs.String("plan-type", "", "Default billing plan (MONTHLY or UPFRONT) for rows without plan_type; UPFRONT when omitted")
	autoStartDate := fs.Bool("auto-start-date", true, "Automatically schedule approved/live subscriptions for tomorrow, or the earliest later date App Store Connect accepts, when --start-date and row start_date are omitted")
	dryRun := fs.Bool("dry-run", false, "Validate and resolve price points without creating subscription prices")
	confirm := fs.Bool("confirm", false, "Confirm creating subscription prices (required unless --dry-run)")
	continueOnError := fs.Bool("continue-on-error", true, "Continue processing rows after failures (default true)")
	workers := fs.Int("workers", defaultEqualizeWorkers, fmt.Sprintf("Number of concurrent API requests (1-%d; runs sequentially with --continue-on-error=false)", asc.BulkMutatingRequestLimit))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "import",
		ShortUsage: "asc subscriptions prices import --subscription-id \"SUB_ID\" --input \"./prices.csv\" [flags]",
		ShortHelp:  "Import subscription prices from a CSV file.",
		LongHelp: `Import subscription prices from a CSV file.

CSV is UTF-8 with a required header row.

Required columns:
  territory, price

Optional columns:
  currency_code, start_date, preserved, preserve_current_price, price_point_id, plan_type

When supplied, currency_code must match Apple's currency for the territory,
including rows with price_point_id. Prices are not converted between currencies.
A price_point_id must be the subscription's price point for the row's territory
and price; a row where they differ fails and is not written.

plan_type is MONTHLY or UPFRONT. Rows without it use --plan-type, then UPFRONT.
MONTHLY rows need MONTHLY plan availability and cannot target USA or Singapore.

Header aliases:
  Countries or Regions -> territory
  countries_or_regions -> territory
  Currency Code -> currency_code

Examples:
  asc subscriptions prices import --subscription-id "SUB_ID" --input "./prices.csv" --dry-run
  asc subscriptions prices import --subscription-id "SUB_ID" --input "./prices.csv" --confirm
  asc subscriptions prices import --subscription-id "SUB_ID" --input "./prices.csv" --start-date "2026-03-01" --confirm
  asc subscriptions prices import --subscription-id "SUB_ID" --input "./prices.csv" --preserved --confirm
  asc subscriptions prices import --subscription-id "SUB_ID" --input "./prices.csv" --plan-type MONTHLY --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*subID)
			if id == "" {
				return d.RequiredFlag("--subscription-id")
			}

			inputValue := strings.TrimSpace(*inputPath)
			if inputValue == "" {
				return d.RequiredFlag("--input")
			}

			defaultStartDate := ""
			if strings.TrimSpace(*startDate) != "" {
				normalized, err := shared.NormalizeDate(*startDate, "--start-date")
				if err != nil {
					return d.UsageErr(err)
				}
				defaultStartDate = normalized
			}
			defaultPlanType, err := parseSubscriptionPricePlanType(d, fs, *planType)
			if err != nil {
				return err
			}

			numWorkers := *workers
			if err := validateBulkWorkers(d, fs, numWorkers, *continueOnError); err != nil {
				return err
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}

			rows, err := readSubscriptionPricesImportCSV(d, inputValue)
			if err != nil {
				return fmt.Errorf("subscriptions prices import: %w", err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions prices import: %w", err)
			}
			ctx = shared.WithRateLimitWaits(ctx, d)

			summary := &subscriptionPriceImportSummary{
				SubscriptionID:  id,
				InputFile:       filepath.Clean(inputValue),
				DryRun:          *dryRun,
				ContinueOnError: *continueOnError,
				DefaultStart:    defaultStartDate,
				DefaultPreserve: *preserved,
				DefaultPlanType: string(defaultPlanType),
				Total:           len(rows),
			}

			summary.SubscriptionID, err = shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (string, error) {
				return resolveSubscriptionLookupID(requestCtx, d, client, *appID, summary.SubscriptionID)
			})
			if err != nil {
				return err
			}

			lookupCache := &subscriptionPricePointLookupCache{
				byTerritory: make(map[string]map[string][]string),
			}
			loadCurrencies := sync.OnceValues(func() (map[string]string, error) {
				return fetchSubscriptionPriceImportCurrencies(ctx, d, client)
			})
			statePlanFilter := subscriptionPriceImportStatePlanFilter(rows, defaultPlanType)
			var stateIndex *subscriptionPriceImportStateIndex
			hadExistingPrices := false
			if !*dryRun {
				stateIndex, err = fetchSubscriptionPriceImportStateForPlans(ctx, d, client, summary.SubscriptionID, statePlanFilter)
				if err != nil {
					return fmt.Errorf("subscriptions prices import: fetch existing prices: %w", err)
				}
				hadExistingPrices = stateIndex.hasStates()
			}
			bulkWriteCtx := asc.WithBulkMutatingRequestLimit(ctx)

			validateRow := func(csvRow subscriptionPriceImportCSVRow) (subscriptionPriceImportResolvedRow, error) {
				resolvedRow, rowErr := resolveSubscriptionPriceImportRow(csvRow, defaultStartDate, *preserved, defaultPlanType)
				if rowErr != nil {
					return resolvedRow, shared.NewValidationError(rowErr)
				}
				if csvRow.currencyCode != "" {
					currencies, err := loadCurrencies()
					switch currency := currencies[resolvedRow.territoryID]; {
					case err != nil:
						return resolvedRow, fmt.Errorf("verify currency_code: %w", err)
					case currency == "":
						return resolvedRow, fmt.Errorf("cannot verify currency_code: App Store Connect returned no currency for territory %q", resolvedRow.territoryID)
					case csvRow.currencyCode != currency:
						return resolvedRow, shared.NewValidationError(fmt.Errorf("currency_code %q does not match territory %q currency %q", csvRow.currencyCode, resolvedRow.territoryID, currency))
					}
				}
				return resolvedRow, nil
			}

			resolveRow := func(csvRow subscriptionPriceImportCSVRow) (subscriptionPriceImportResolvedRow, error) {
				resolvedRow, rowErr := validateRow(csvRow)
				if rowErr != nil {
					return resolvedRow, rowErr
				}
				pricePointID, err := lookupCache.lookupPricePointID(ctx, d, client, summary.SubscriptionID, resolvedRow)
				if err != nil {
					return resolvedRow, err
				}
				resolvedRow.pricePointID = pricePointID
				return resolvedRow, nil
			}

			// Stopping at the first failure must not wait on reads for later rows.
			if *continueOnError {
				var lookupTerritories []string
				for _, csvRow := range rows {
					if row, rowErr := validateRow(csvRow); rowErr == nil && !slices.Contains(lookupTerritories, row.territoryID) {
						lookupTerritories = append(lookupTerritories, row.territoryID)
					}
				}
				lookupCache.prefetch(ctx, d, client, summary.SubscriptionID, lookupTerritories, numWorkers)
			}

			checkTiersForRow := func(resolvedRow subscriptionPriceImportResolvedRow) func(context.Context) error {
				return func(checkCtx context.Context) error {
					if resolvedRow.planType == asc.SubscriptionPlanTypeMonthly {
						return nil
					}
					return requireSingleTierBulkPriceWrite(checkCtx, d, client, summary.SubscriptionID, []string{resolvedRow.territoryID})
				}
			}

			createAttrsForRow := func(resolvedRow subscriptionPriceImportResolvedRow) asc.SubscriptionPriceCreateAttributes {
				attrs := asc.SubscriptionPriceCreateAttributes{
					StartDate: resolvedRow.startDate,
					PlanType:  resolvedRow.planType,
				}
				if resolvedRow.preserveSet {
					attrs.Preserved = &resolvedRow.preserveCurrentPrice
				}
				return attrs
			}

			// unresolved holds rows whose write may have been accepted, so an
			// identical later row is not sent again.
			var unresolved sync.Map
			writeIdentity := func(resolvedRow subscriptionPriceImportResolvedRow) [4]string {
				return [4]string{resolvedRow.territoryID, string(resolvedRow.planType), resolvedRow.pricePointID, resolvedRow.startDate}
			}
			isUnresolved := func(resolvedRow subscriptionPriceImportResolvedRow) bool {
				_, found := unresolved.Load(writeIdentity(resolvedRow))
				return found
			}
			checkBeforeRerun := func(resolvedRow subscriptionPriceImportResolvedRow) string {
				return fmt.Sprintf("check asc subscriptions pricing prices list --subscription-id %s --territory %s --plan-type %s --price-point-id %s --paginate, and leave the row out of the next import if the price is there with the right start date", summary.SubscriptionID, resolvedRow.territoryID, resolvedRow.planType, resolvedRow.pricePointID)
			}

			readBackRow := func(resolvedRow subscriptionPriceImportResolvedRow) func(context.Context) (bool, error) {
				return func(readbackCtx context.Context) (bool, error) {
					refreshed, err := fetchSubscriptionPriceImportStateForTerritory(readbackCtx, d, client, summary.SubscriptionID, statePlanFilter, resolvedRow.territoryID)
					if err != nil {
						return false, err
					}
					matched := refreshed.matches(resolvedRow)
					stateIndex.merge(refreshed)
					return matched, nil
				}
			}

			// settleRow writes a row. sentErr is the ambiguous failure of a write
			// already sent for it, or nil; readback then comes before any replay.
			settleRow := func(resolvedRow subscriptionPriceImportResolvedRow, sentErr error) (reconciledMutationStatus, error) {
				if stateIndex.matches(resolvedRow) {
					return reconciledMutationSkipped, nil
				}
				if isUnresolved(resolvedRow) {
					return "", fmt.Errorf("not sent: the outcome of an identical earlier row is unknown; %s", checkBeforeRerun(resolvedRow))
				}
				attrs := createAttrsForRow(resolvedRow)
				checkTiers := checkTiersForRow(resolvedRow)
				if hadExistingPrices && sentErr == nil {
					if err := checkTiers(ctx); err != nil {
						return "", err
					}
				}
				status, err := runReconciledPriceMutation(
					bulkWriteCtx,
					d,
					readBackRow(resolvedRow),
					checkTiers,
					func(mutationCtx context.Context) error {
						if err := sentErr; err != nil {
							sentErr = nil
							return err
						}
						_, err := client.CreateSubscriptionPrice(mutationCtx, summary.SubscriptionID, resolvedRow.pricePointID, resolvedRow.territoryID, attrs)
						return err
					},
				)
				if isUnknownMutationOutcome(err) {
					unresolved.Store(writeIdentity(resolvedRow), true)
					return "", fmt.Errorf("could not confirm whether App Store Connect created the price; %s: %w", checkBeforeRerun(resolvedRow), err)
				}
				if err != nil {
					return "", err
				}
				stateIndex.add(resolvedRow)
				return status, nil
			}

			writeRow := func(resolvedRow subscriptionPriceImportResolvedRow) (reconciledMutationStatus, error) {
				return settleRow(resolvedRow, nil)
			}

			recordPlanned := func(resolvedRow subscriptionPriceImportResolvedRow) {
				summary.Created++
				summary.Results = append(summary.Results, subscriptionPriceImportResultItem{
					Row:                  resolvedRow.row,
					Territory:            resolvedRow.territoryID,
					Price:                resolvedRow.price,
					PricePointID:         resolvedRow.pricePointID,
					StartDate:            resolvedRow.startDate,
					PreserveCurrentPrice: resolvedRow.preserveCurrentPrice,
					PreserveCurrentSet:   resolvedRow.preserveSet,
					PlanType:             string(resolvedRow.planType),
					Status:               "planned",
				})
			}

			recordSuccess := func(resolvedRow subscriptionPriceImportResolvedRow, status reconciledMutationStatus) {
				summary.Results = append(summary.Results, subscriptionPriceImportResultItem{
					Row:                  resolvedRow.row,
					Territory:            resolvedRow.territoryID,
					Price:                resolvedRow.price,
					PricePointID:         resolvedRow.pricePointID,
					StartDate:            resolvedRow.startDate,
					PreserveCurrentPrice: resolvedRow.preserveCurrentPrice,
					PreserveCurrentSet:   resolvedRow.preserveSet,
					PlanType:             string(resolvedRow.planType),
					Status:               string(status),
				})
				switch status {
				case reconciledMutationCreated:
					summary.Created++
				case reconciledMutationSkipped:
					summary.Skipped++
				case reconciledMutationReconciled:
					summary.Reconciled++
				}
			}

			autoDateChecked := false
			autoScheduled := false
			autoDate := ""
			var autoEffectiveAt time.Time

			ensureAutoStartDate := func() error {
				if autoDateChecked {
					return nil
				}
				autoDateChecked = true
				if !*autoStartDate || defaultStartDate != "" || !hadExistingPrices {
					return nil
				}
				var subscriptionState string
				var scheduleErr error
				autoDate, subscriptionState, autoScheduled, autoEffectiveAt, scheduleErr = autoScheduleEqualizeStartDate(ctx, d, client, summary.SubscriptionID)
				if scheduleErr != nil {
					return fmt.Errorf("subscriptions prices import: %w", scheduleErr)
				}
				if autoScheduled {
					fmt.Fprintf(d.IO.ErrOut, "Subscription state is %s; scheduling price changes for %s\n", subscriptionState, autoDate)
				}
				return nil
			}

			adoptEarliestDate := func(resolvedRow subscriptionPriceImportResolvedRow, earliest time.Time, sourceErr error) (subscriptionPriceImportResolvedRow, reconciledMutationStatus, error) {
				if earliest.After(autoEffectiveAt) {
					fmt.Fprintf(d.IO.ErrOut, "App Store Connect rejected %s as too soon; scheduling price changes for %s\n", autoDate, earliest.Format(equalizeDateLayout))
					autoDate = earliest.Format(equalizeDateLayout)
					autoEffectiveAt = earliest
					resolvedRow.startDate = autoDate
					status, rowErr := writeRow(resolvedRow)
					return resolvedRow, status, rowErr
				}
				return resolvedRow, "", sourceErr
			}

			writeAutoScheduledProbe := func(resolvedRow subscriptionPriceImportResolvedRow) (subscriptionPriceImportResolvedRow, reconciledMutationStatus, bool, error) {
				resolvedRow.startDate = autoDate
				if isUnresolved(resolvedRow) {
					_, err := settleRow(resolvedRow, nil)
					return resolvedRow, "", false, err
				}
				checkTiers := checkTiersForRow(resolvedRow)
				if hadExistingPrices {
					if err := checkTiers(ctx); err != nil {
						return resolvedRow, "", false, err
					}
				}
				attrs := createAttrsForRow(resolvedRow)
				matched, probeErr := writeSubscriptionPrice(
					bulkWriteCtx,
					d,
					false,
					readBackRow(resolvedRow),
					checkTiers,
					func(mutationCtx context.Context) error {
						_, err := client.CreateSubscriptionPrice(mutationCtx, summary.SubscriptionID, resolvedRow.pricePointID, resolvedRow.territoryID, attrs)
						return err
					},
				)
				if matched {
					return resolvedRow, reconciledMutationReconciled, true, nil
				}
				if probeErr == nil {
					stateIndex.add(resolvedRow)
					return resolvedRow, reconciledMutationCreated, true, nil
				}
				if earliest, ok := appleEarliestSubscriptionPriceStartDate(probeErr); ok {
					updatedRow, status, err := adoptEarliestDate(resolvedRow, earliest, probeErr)
					return updatedRow, status, true, err
				}
				if isRowSpecificProbeError(probeErr) || (!shared.IsTransientMutationError(ctx, probeErr) && !asc.IsUnreadableWriteResponse(probeErr)) {
					return resolvedRow, "", false, probeErr
				}
				status, retryErr := settleRow(resolvedRow, probeErr)
				if retryErr == nil {
					return resolvedRow, status, true, nil
				}
				if earliest, ok := appleEarliestSubscriptionPriceStartDate(retryErr); ok {
					updatedRow, status, err := adoptEarliestDate(resolvedRow, earliest, retryErr)
					return updatedRow, status, true, err
				}
				return resolvedRow, "", false, retryErr
			}

			if *dryRun {
				if !*continueOnError {
					for _, csvRow := range rows {
						resolvedRow, rowErr := resolveRow(csvRow)
						if rowErr != nil {
							appendSubscriptionPriceImportFailure(summary, resolvedRow, rowErr)
							break
						}
						recordPlanned(resolvedRow)
					}
				} else {
					outcomes := make([]subscriptionPriceImportRowOutcome, len(rows))
					shared.RunBounded(len(rows), numWorkers, func(i int) {
						resolvedRow, rowErr := resolveRow(rows[i])
						outcomes[i] = subscriptionPriceImportRowOutcome{
							row: resolvedRow,
							err: rowErr,
						}
					})
					for i := range outcomes {
						if outcomes[i].err != nil {
							appendSubscriptionPriceImportFailure(summary, outcomes[i].row, outcomes[i].err)
							continue
						}
						recordPlanned(outcomes[i].row)
					}
				}
			} else if !*continueOnError {
				autoProbed := false
				for _, csvRow := range rows {
					resolvedRow, rowErr := resolveRow(csvRow)
					if rowErr != nil {
						appendSubscriptionPriceImportFailure(summary, resolvedRow, rowErr)
						break
					}
					if stateIndex.matches(resolvedRow) {
						recordSuccess(resolvedRow, reconciledMutationSkipped)
						continue
					}
					var status reconciledMutationStatus
					if resolvedRow.startDate == "" {
						if err := ensureAutoStartDate(); err != nil {
							appendSubscriptionPriceImportFailure(summary, resolvedRow, err)
							break
						}
						if autoScheduled {
							if !autoProbed && !stateIndex.matches(withStartDate(resolvedRow, autoDate)) {
								var probed bool
								resolvedRow, status, probed, rowErr = writeAutoScheduledProbe(resolvedRow)
								autoProbed = probed
							} else {
								resolvedRow.startDate = autoDate
								status, rowErr = writeRow(resolvedRow)
							}
						} else {
							status, rowErr = writeRow(resolvedRow)
						}
					} else {
						status, rowErr = writeRow(resolvedRow)
					}
					if rowErr != nil {
						appendSubscriptionPriceImportFailure(summary, resolvedRow, rowErr)
						break
					}
					recordSuccess(resolvedRow, status)
				}
			} else {
				outcomes := make([]subscriptionPriceImportRowOutcome, len(rows))
				shared.RunBounded(len(rows), numWorkers, func(i int) {
					resolvedRow, rowErr := resolveRow(rows[i])
					outcomes[i] = subscriptionPriceImportRowOutcome{
						row: resolvedRow,
						err: rowErr,
					}
				})

				firstUnmatchedEmptyStart := -1
				for i := range outcomes {
					if outcomes[i].err != nil {
						outcomes[i].done = true
						continue
					}
					if stateIndex.matches(outcomes[i].row) {
						outcomes[i].status = reconciledMutationSkipped
						outcomes[i].done = true
						continue
					}
					if firstUnmatchedEmptyStart < 0 && outcomes[i].row.startDate == "" {
						firstUnmatchedEmptyStart = i
					}
				}

				if firstUnmatchedEmptyStart >= 0 {
					if err := ensureAutoStartDate(); err != nil {
						for i := firstUnmatchedEmptyStart; i < len(outcomes); i++ {
							if !outcomes[i].done && outcomes[i].row.startDate == "" {
								outcomes[i].err = err
								outcomes[i].done = true
							}
						}
					} else if autoScheduled {
						for i := firstUnmatchedEmptyStart; i < len(outcomes); i++ {
							if outcomes[i].done || outcomes[i].row.startDate != "" {
								continue
							}
							for j := 0; j < i; j++ {
								if outcomes[j].done ||
									outcomes[j].row.territoryID != outcomes[i].row.territoryID ||
									outcomes[j].row.planType != outcomes[i].row.planType {
									continue
								}
								status, rowErr := writeRow(outcomes[j].row)
								outcomes[j].status = status
								outcomes[j].err = rowErr
								outcomes[j].done = true
							}
							if stateIndex.matches(withStartDate(outcomes[i].row, autoDate)) {
								outcomes[i].row.startDate = autoDate
								outcomes[i].status = reconciledMutationSkipped
								outcomes[i].done = true
								continue
							}
							var probed bool
							outcomes[i].row, outcomes[i].status, probed, outcomes[i].err = writeAutoScheduledProbe(outcomes[i].row)
							outcomes[i].done = true
							if probed {
								break
							}
						}
						for i := range outcomes {
							if !outcomes[i].done && outcomes[i].row.startDate == "" {
								outcomes[i].row.startDate = autoDate
							}
						}
					}
				}

				groupIndex := make(map[subscriptionPriceImportWriteKey]int)
				var pendingGroups [][]int
				for i := range outcomes {
					if outcomes[i].done {
						continue
					}
					key := subscriptionPriceImportWriteKey{
						territoryID: outcomes[i].row.territoryID,
						planType:    outcomes[i].row.planType,
					}
					pos, ok := groupIndex[key]
					if !ok {
						pos = len(pendingGroups)
						groupIndex[key] = pos
						pendingGroups = append(pendingGroups, nil)
					}
					pendingGroups[pos] = append(pendingGroups[pos], i)
				}
				shared.RunBounded(len(pendingGroups), numWorkers, func(pos int) {
					for _, idx := range pendingGroups[pos] {
						status, rowErr := writeRow(outcomes[idx].row)
						outcomes[idx].status = status
						outcomes[idx].err = rowErr
						outcomes[idx].done = true
					}
				})

				for i := range outcomes {
					if outcomes[i].err != nil {
						appendSubscriptionPriceImportFailure(summary, outcomes[i].row, outcomes[i].err)
						continue
					}
					recordSuccess(outcomes[i].row, outcomes[i].status)
				}
			}

			if summary.Failed > 0 && !*dryRun {
				artifactPath, artifactErr := writeSubscriptionPriceImportFailureArtifact(d, summary)
				if artifactErr != nil {
					summary.FailureArtifactError = artifactErr.Error()
				} else {
					summary.FailureArtifact = artifactPath
				}
			}

			if err := d.PrintOutputWithRenderers(
				summary,
				*output.Output,
				*output.Pretty,
				func() error { return renderSubscriptionPriceImportSummaryTables(d, summary, false) },
				func() error { return renderSubscriptionPriceImportSummaryTables(d, summary, true) },
			); err != nil {
				return err
			}

			if summary.Failed > 0 {
				failure := shared.NewErrorWithCause(subscriptionPriceImportFailure(summary), summary.refused)
				if !*dryRun && !hadExistingPrices {
					failure = withFirstPriceHint(ctx, d, client, summary, failure)
				}
				return shared.NewReportedError(failure)
			}
			return nil
		},
	}
}

// withFirstPriceHint explains a server error for a subscription without any
// price: the import creates price changes, which App Store Connect accepts only
// after the first price is set.
func withFirstPriceHint(ctx context.Context, d *shared.Deps, client *asc.Client, summary *subscriptionPriceImportSummary, err error) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusInternalServerError || summary.Failed != len(summary.Results) {
		return err
	}
	if method, path := apiErr.RejectedRequest(); method != http.MethodPost || path != "/v1/subscriptionPrices" {
		return err
	}
	if priced, readErr := subscriptionHasExistingPrices(ctx, d, client, summary.SubscriptionID); readErr != nil || priced {
		return err
	}
	const hint = "This subscription has no price yet, and an import only changes existing prices. Set the first one with asc subscriptions pricing prices set --subscription-id SUBSCRIPTION_ID --territory TERRITORY --price PRICE, then run the import again."
	return shared.WithRecoveryHints(err, hint, hint)
}

func isUnknownMutationOutcome(err error) bool {
	_, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err)
	return unknown
}

// subscriptionPriceImportFailure keeps the first API failure as the cause so
// its HTTP status sets the exit code. When every row failed on its own values,
// the input file is what needs fixing.
func subscriptionPriceImportFailure(summary *subscriptionPriceImportSummary) error {
	err := fmt.Errorf("subscriptions prices import: %d row(s) failed", summary.Failed)
	if summary.FailureArtifactError != "" {
		err = errors.Join(err, fmt.Errorf("write failure artifact: %s", summary.FailureArtifactError))
	}
	var stateNotReady *shared.Diagnostic
	for _, cause := range summary.failureCauses {
		if !shared.IsValidationError(cause) {
			// The first failure sets the exit code, but the error still says
			// when any row may have been applied.
			if !isUnknownMutationOutcome(cause) && slices.ContainsFunc(summary.failureCauses, isUnknownMutationOutcome) {
				cause = &shared.MutationOutcomeUnknownError{Err: cause}
			}
			return shared.NewErrorWithCause(err, cause)
		}
		if stateNotReady == nil {
			if diag, ok := shared.DiagnosticFromError(cause); ok && diag.Code == shared.DiagnosticStateNotReady {
				diagCopy := diag
				stateNotReady = &diagCopy
			}
		}
	}
	if summary.FailureArtifactError != "" {
		return err
	}
	if stateNotReady != nil {
		return shared.WithDiagnostic(shared.NewValidationError(err), stateNotReady.Code, stateNotReady.Parameter)
	}
	return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--input")
}

func renderSubscriptionPriceImportSummaryTables(d *shared.Deps, summary *subscriptionPriceImportSummary, markdown bool) error {
	if summary == nil {
		return fmt.Errorf("summary is nil")
	}

	render := asc.RenderTableTo
	if markdown {
		render = asc.RenderMarkdownTo
	}

	render(d.IO.Out,
		[]string{"Subscription ID", "Input File", "Dry Run", "Total", "Created", "Skipped", "Reconciled", "Failed", "Failure Artifact", "Failure Artifact Error"},
		[][]string{{
			summary.SubscriptionID,
			summary.InputFile,
			fmt.Sprintf("%t", summary.DryRun),
			fmt.Sprintf("%d", summary.Total),
			fmt.Sprintf("%d", summary.Created),
			fmt.Sprintf("%d", summary.Skipped),
			fmt.Sprintf("%d", summary.Reconciled),
			fmt.Sprintf("%d", summary.Failed),
			summary.FailureArtifact,
			summary.FailureArtifactError,
		}},
	)

	if len(summary.Failures) > 0 {
		rows := make([][]string, 0, len(summary.Failures))
		for _, failure := range summary.Failures {
			rows = append(rows, []string{
				fmt.Sprintf("%d", failure.Row),
				failure.Territory,
				failure.Price,
				failure.Error,
			})
		}
		render(d.IO.Out, []string{"Row", "Territory", "Price", "Error"}, rows)
	}

	return nil
}

func appendSubscriptionPriceImportFailure(summary *subscriptionPriceImportSummary, row subscriptionPriceImportResolvedRow, err error) {
	if summary == nil || err == nil {
		return
	}
	summary.Failed++
	summary.failureCauses = append(summary.failureCauses, err)
	summary.refused = shared.KeepReadOnlyRefusal(summary.refused, err)
	message := err.Error()
	if nextStep := errfmt.ConflictNextStep("asc subscriptions pricing prices import", err); nextStep != "" {
		message = strings.TrimSuffix(message, ".") + ". " + nextStep
	}
	summary.Failures = append(summary.Failures, subscriptionPriceImportSummaryError{
		Row:       row.row,
		Territory: row.territoryID,
		Price:     row.price,
		Error:     message,
	})
	summary.Results = append(summary.Results, subscriptionPriceImportResultItem{
		Row:                  row.row,
		Territory:            row.territoryID,
		Price:                row.price,
		PricePointID:         row.pricePointID,
		StartDate:            row.startDate,
		PreserveCurrentPrice: row.preserveCurrentPrice,
		PreserveCurrentSet:   row.preserveSet,
		PlanType:             string(row.planType),
		Status:               "failed",
		Error:                message,
	})
}

func fetchSubscriptionPriceImportStateForPlans(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string, planFilter asc.SubscriptionPlanType) (*subscriptionPriceImportStateIndex, error) {
	return fetchSubscriptionPriceImportStateForTerritory(ctx, d, client, subscriptionID, planFilter, "")
}

// A row's readback reads only its territory, so prices that other workers
// create meanwhile cannot shift its pages and repeat a price across them.
func fetchSubscriptionPriceImportStateForTerritory(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string, planFilter asc.SubscriptionPlanType, territoryID string) (*subscriptionPriceImportStateIndex, error) {
	ctx = asc.WithNoRedirectReads(ctx)
	query := url.Values{
		"fields[subscriptionPrices]": []string{"startDate,preserved,planType,territory,subscriptionPricePoint"},
		"filter[planType]":           []string{string(planFilter)},
		"include":                    []string{"territory,subscriptionPricePoint"},
		"limit":                      []string{"200"},
	}
	required := url.Values{"filter[planType]": query["filter[planType]"]}
	if territoryID != "" {
		query.Set("filter[territory]", territoryID)
		required.Set("filter[territory]", territoryID)
	}
	fetchPage := func(nextURL string) (*asc.SubscriptionPricesResponse, error) {
		if nextURL != "" {
			canonical, err := client.ValidateNoRedirectReadContinuationQuery(ctx, nextURL, "/v1/subscriptions/"+url.PathEscape(subscriptionID)+"/prices", required)
			if err != nil {
				return nil, err
			}
			mergedNext, err := mergeSubscriptionPricesNextQuery(canonical, query)
			if err != nil {
				return nil, err
			}
			return shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionPricesResponse, error) {
				return client.GetSubscriptionPrices(requestCtx, subscriptionID, asc.NextURL[asc.SubscriptionPricesOption](mergedNext))
			})
		}
		return shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionPricesResponse, error) {
			return client.GetSubscriptionPrices(
				requestCtx,
				subscriptionID,
				asc.Limit[asc.SubscriptionPricesOption](200),
				asc.WithSubscriptionPricesPlanType(planFilter),
				asc.WithSubscriptionPricesFields([]string{"startDate", "preserved", "planType", "territory", "subscriptionPricePoint"}),
				asc.WithSubscriptionPricesInclude([]string{"territory", "subscriptionPricePoint"}),
				asc.WithSubscriptionPricesTerritory(territoryID),
			)
		})
	}

	firstPage, err := fetchPage("")
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return nil, fmt.Errorf("missing price collection for subscription %s", subscriptionID)
	}
	index := &subscriptionPriceImportStateIndex{}
	var unreadable []string
	var count priceCollectionCount
	err = asc.PaginateEach(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return fetchPage(nextURL)
	}, func(page asc.PaginatedResponse) error {
		prices, ok := page.(*asc.SubscriptionPricesResponse)
		if !ok {
			return fmt.Errorf("unexpected subscription prices response type %T", page)
		}
		if err := checkPriceCollectionPage(&count, prices, "price", asc.ResourceTypeSubscriptionPrices); err != nil {
			return err
		}
		for _, price := range prices.Data {
			territoryID := strings.ToUpper(extractSubscriptionPriceRelationshipID(price, "territory"))
			pricePointID := extractSubscriptionPriceRelationshipID(price, "subscriptionPricePoint")
			if territoryID == "" || pricePointID == "" {
				unreadable = append(unreadable, price.ID)
				continue
			}
			index.states = append(index.states, subscriptionPriceImportState{
				territoryID:          territoryID,
				pricePointID:         pricePointID,
				startDate:            strings.TrimSpace(price.Attributes.StartDate),
				preserveCurrentPrice: price.Attributes.Preserved,
				planType:             price.Attributes.PlanType,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(unreadable) > 0 {
		return nil, &shared.UnreadablePricesError{IDs: unreadable}
	}
	index.now = d.Now()
	return index, nil
}

func (index *subscriptionPriceImportStateIndex) hasStates() bool {
	if index == nil {
		return false
	}
	index.mu.RLock()
	defer index.mu.RUnlock()
	return len(index.states) > 0
}

func (index *subscriptionPriceImportStateIndex) merge(refreshed *subscriptionPriceImportStateIndex) {
	if index == nil || refreshed == nil {
		return
	}
	refreshed.mu.RLock()
	incoming := append([]subscriptionPriceImportState(nil), refreshed.states...)
	refreshedNow := refreshed.now
	refreshed.mu.RUnlock()

	index.mu.Lock()
	defer index.mu.Unlock()
	existing := make(map[subscriptionPriceImportState]struct{}, len(index.states))
	for _, state := range index.states {
		existing[state] = struct{}{}
	}
	for _, state := range incoming {
		if _, ok := existing[state]; ok {
			continue
		}
		existing[state] = struct{}{}
		index.states = append(index.states, state)
	}
	if refreshedNow.After(index.now) {
		index.now = refreshedNow
	}
}

// matches reports whether target already exists. An explicit start date is the
// caller's own date and must match exactly. An immediate target matches the
// territory's price that applies on today's US Pacific pricing date: the
// latest one that has started, because each price ends when the next starts.
func (index *subscriptionPriceImportStateIndex) matches(target subscriptionPriceImportResolvedRow) bool {
	if index == nil {
		return false
	}
	index.mu.RLock()
	defer index.mu.RUnlock()
	targetTerritory := strings.ToUpper(strings.TrimSpace(target.territoryID))
	targetStart := strings.TrimSpace(target.startDate)
	if targetStart != "" {
		for _, state := range index.states {
			if state.territoryID == targetTerritory &&
				state.planType == target.planType &&
				state.pricePointID == target.pricePointID &&
				state.startDate == targetStart {
				return true
			}
		}
		return false
	}

	today := shared.PricingDate(index.now)
	var selected *subscriptionPriceImportState
	selectedStart := time.Time{}
	for _, state := range index.states {
		if state.territoryID != targetTerritory ||
			state.planType != target.planType {
			continue
		}
		start := time.Time{}
		if state.startDate != "" {
			parsed, err := time.Parse(equalizeDateLayout, state.startDate)
			if err != nil || !shared.PriceActiveOn(&parsed, nil, today) {
				continue
			}
			start = parsed
		}
		if selected == nil || start.After(selectedStart) ||
			(start.Equal(selectedStart) && selected.preserveCurrentPrice && !state.preserveCurrentPrice) {
			candidate := state
			selected = &candidate
			selectedStart = start
		}
	}
	return selected != nil && selected.pricePointID == target.pricePointID
}

func (index *subscriptionPriceImportStateIndex) add(target subscriptionPriceImportResolvedRow) {
	if index == nil {
		return
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	startDate := strings.TrimSpace(target.startDate)
	if startDate == "" {
		startDate = shared.PricingDate(index.now).Format(equalizeDateLayout)
	}
	index.states = append(index.states, subscriptionPriceImportState{
		territoryID:          strings.ToUpper(strings.TrimSpace(target.territoryID)),
		pricePointID:         strings.TrimSpace(target.pricePointID),
		startDate:            startDate,
		preserveCurrentPrice: target.preserveCurrentPrice,
		planType:             target.planType,
	})
}

func withStartDate(row subscriptionPriceImportResolvedRow, startDate string) subscriptionPriceImportResolvedRow {
	row.startDate = startDate
	return row
}

// Apple allows one scheduled price per territory and rejects a second with a
// 409 whose detail names the territory.
func isRowSpecificProbeError(err error) bool {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok {
		return false
	}
	switch apiErr.StatusCode {
	case 400, 404, 409, 422:
		return true
	default:
		return false
	}
}

func writeSubscriptionPriceImportFailureArtifact(d *shared.Deps, summary *subscriptionPriceImportSummary) (string, error) {
	failures := make([]subscriptionPriceImportResultItem, 0, summary.Failed)
	for _, result := range summary.Results {
		if result.Status == "failed" {
			failures = append(failures, result)
		}
	}
	artifact := subscriptionPriceImportFailureArtifact{
		SchemaVersion:  1,
		Command:        "subscriptions pricing prices import",
		SubscriptionID: summary.SubscriptionID,
		InputFile:      summary.InputFile,
		Failed:         summary.Failed,
		GeneratedAt:    d.Now().UTC().Format(time.RFC3339),
		Results:        failures,
	}
	data, err := json.MarshalIndent(artifact, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(".asc", "reports", "subscription-prices-import", fmt.Sprintf("failures-%d.json", d.Now().UTC().UnixNano()))
	if _, err := d.WriteStreamToFile(path, bytes.NewReader(data)); err != nil {
		return "", err
	}
	return path, nil
}
