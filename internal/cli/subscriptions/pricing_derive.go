package subscriptions

import (
	"context"
	"flag"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newSubscriptionsPricingDeriveCommand returns the derive subcommand.
func newSubscriptionsPricingDeriveCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("subscriptions pricing derive", flag.ExitOnError)

	sourceSubscriptionID := shared.BindResourceIDFlag(fs, "source-subscription-id", "subscriptions", "Source subscription ID, product ID, or exact current name (required)")
	targetSubscriptionID := shared.BindResourceIDFlag(fs, "target-subscription-id", "subscriptions", "Target subscription ID, product ID, or exact current name (required)")
	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env; required when either subscription selector is a product ID or name)")
	multiplier := fs.String("multiplier", "", "Positive decimal multiplied by each source territory price (required)")
	rounding := fs.String("round", string(shared.PriceRoundingNearest), "Price-point resolution: exact, nearest, up, or down")
	territory := fs.String("territory", "", "Limit derivation to one territory ID, 2-letter code, or name")
	startDate := fs.String("start-date", "", "Start date (YYYY-MM-DD) for scheduled target price changes")
	preserved := fs.Bool("preserved", false, "Preserve current target prices for existing subscribers")
	autoStartDate := fs.Bool("auto-start-date", true, "Automatically schedule approved/live target subscriptions for tomorrow, or the earliest later date App Store Connect accepts, when --start-date is omitted")
	dryRun := fs.Bool("dry-run", false, "Show derived target prices without applying them")
	confirm := fs.Bool("confirm", false, "Confirm applying derived target prices (required unless --dry-run)")
	workers := fs.Int("workers", defaultEqualizeWorkers, "Number of concurrent planning workers and price mutations")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "derive",
		ShortUsage: "asc subscriptions pricing derive [flags]",
		ShortHelp:  "Derive one subscription's territory prices from another.",
		LongHelp: `Derive one subscription's standard territory prices from another.

For every territory with a current source price, multiplies that local price by
--multiplier and resolves the result against the target subscription's Apple
price-point ladder. Apple price ladders are uneven, so the selected target and
achieved multiple are reported for every territory.

Rounding modes:
  exact    Require the calculated price to exist.
  nearest  Choose the closest price; exact ties choose the lower price.
  up       Choose the lowest price greater than or equal to the calculation.
  down     Choose the highest price less than or equal to the calculation.

The source and target must be distinct, already-priced subscriptions. This
command derives standard UPFRONT prices; Monthly with 12-Month Commitment plan
pricing is managed separately under subscriptions pricing monthly-commitment.
Use --territory to limit a preview or apply to one normalized territory.

Examples:
  asc subscriptions pricing derive --source-subscription-id "MONTHLY_ID" --target-subscription-id "YEARLY_ID" --multiplier "10" --dry-run
  asc subscriptions pricing derive --source-subscription-id "MONTHLY_ID" --target-subscription-id "YEARLY_ID" --multiplier "10" --round exact --dry-run
  asc subscriptions pricing derive --source-subscription-id "MONTHLY_ID" --target-subscription-id "YEARLY_ID" --multiplier "10" --territory "SWE" --dry-run
  asc subscriptions pricing derive --source-subscription-id "MONTHLY_ID" --target-subscription-id "YEARLY_ID" --multiplier "10" --round nearest --confirm
  asc subscriptions pricing derive --source-subscription-id "MONTHLY_ID" --target-subscription-id "YEARLY_ID" --multiplier "9.6" --start-date "YYYY-MM-DD" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			sourceID := strings.TrimSpace(*sourceSubscriptionID)
			if sourceID == "" {
				return d.RequiredFlag("--source-subscription-id")
			}
			targetID := strings.TrimSpace(*targetSubscriptionID)
			if targetID == "" {
				return d.RequiredFlag("--target-subscription-id")
			}
			if sourceID == targetID {
				return d.InvalidUsageError("source and target subscriptions must be different")
			}

			multiplierValue, err := parseSubscriptionPriceDeriveMultiplier(d, *multiplier)
			if err != nil {
				return err
			}
			roundMode, err := d.ParsePriceRounding(*rounding)
			if err != nil {
				return err
			}
			territoryID := ""
			if shared.FlagProvided(fs, "territory") && strings.TrimSpace(*territory) == "" {
				return d.InvalidUsageError("invalid --territory: cannot be empty")
			}
			if strings.TrimSpace(*territory) != "" {
				territoryID, err = ascterritory.Normalize(*territory)
				if err != nil {
					return d.InvalidUsageError(fmt.Sprintf("invalid --territory: %v", err))
				}
			}
			if *workers < 1 || *workers > 32 {
				return d.InvalidUsageError("--workers must be between 1 and 32")
			}
			if *dryRun && *confirm {
				return d.InvalidUsageError("--dry-run cannot be combined with --confirm")
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}
			explicitStartDate, effectiveAt, err := normalizeEqualizeStartDate(d, *startDate)
			if err != nil {
				return err
			}
			resolvedAppID := d.ResolveAppID(*appID)
			if err := d.RequireAppForStableSelector(resolvedAppID, sourceID, "--source-subscription-id"); err != nil {
				return err
			}
			if err := d.RequireAppForStableSelector(resolvedAppID, targetID, "--target-subscription-id"); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions pricing derive: %w", err)
			}
			sourceID, err = resolveSubscriptionPriceDeriveLookupID(ctx, d, client, *appID, sourceID, "--source-subscription-id")
			if err != nil {
				return err
			}
			targetID, err = resolveSubscriptionPriceDeriveLookupID(ctx, d, client, *appID, targetID, "--target-subscription-id")
			if err != nil {
				return err
			}
			if sourceID == targetID {
				return d.InvalidUsageError("source and target subscriptions must be different")
			}

			resolvedStartDate := explicitStartDate
			targetState := ""
			autoScheduled := false
			if resolvedStartDate == "" && *autoStartDate {
				var scheduleErr error
				resolvedStartDate, targetState, autoScheduled, effectiveAt, scheduleErr = autoScheduleEqualizeStartDate(ctx, d, client, targetID)
				if scheduleErr != nil {
					return fmt.Errorf("subscriptions pricing derive: %w", scheduleErr)
				}
				if autoScheduled {
					fmt.Fprintf(d.IO.ErrOut, "Target subscription state is %s; scheduling price changes for %s\n", targetState, resolvedStartDate)
				}
			}

			fmt.Fprintln(d.IO.ErrOut, "Fetching current source and target subscription prices...")
			sourcePrices, err := fetchResolvedSubscriptionPrices(
				ctx, d, client, sourceID, 200, "", subscriptionPricingToday(d), asc.SubscriptionPlanTypeUpfront, territoryID,
			)
			if err != nil {
				return fmt.Errorf("subscriptions pricing derive: fetch source prices: %w", err)
			}
			if len(sourcePrices.Prices) == 0 {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("subscriptions pricing derive: source subscription has no current UPFRONT territory prices")), shared.DiagnosticStateNotReady, "")
			}
			targetPrices, err := fetchResolvedSubscriptionPrices(
				ctx, d, client, targetID, 200, "", effectiveAt, asc.SubscriptionPlanTypeUpfront, territoryID,
			)
			if err != nil {
				return fmt.Errorf("subscriptions pricing derive: fetch target prices: %w", err)
			}
			targetHasPricing := len(targetPrices.Prices) > 0
			if !targetHasPricing && territoryID != "" {
				globalTargetPrices, preflightErr := fetchResolvedSubscriptionPrices(
					ctx, d, client, targetID, 200, "", effectiveAt, asc.SubscriptionPlanTypeUpfront, "",
				)
				if preflightErr != nil {
					return fmt.Errorf("subscriptions pricing derive: fetch target pricing preflight: %w", preflightErr)
				}
				targetHasPricing = len(globalTargetPrices.Prices) > 0
			}
			if !targetHasPricing {
				return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("subscriptions pricing derive: target subscription has no current UPFRONT prices; initialize its pricing before deriving changes")), shared.DiagnosticStateNotReady, "")
			}

			fmt.Fprintf(d.IO.ErrOut, "Resolving target price points for %d territor%s...\n", len(sourcePrices.Prices), pluralizeEqualizeTerritories(len(sourcePrices.Prices)))
			rows, planErr := buildSubscriptionPriceDerivePlan(
				ctx,
				d,
				client,
				targetID,
				sourcePrices,
				targetPrices,
				func(string) (*big.Rat, bool) { return multiplierValue, true },
				roundMode,
				*workers,
			)
			result := &asc.SubscriptionPricingDeriveResult{
				SourceSubscriptionID: sourceID,
				TargetSubscriptionID: targetID,
				Multiplier:           shared.FormatExactPriceDecimal(multiplierValue),
				Rounding:             string(roundMode),
				StartDate:            resolvedStartDate,
				AutoScheduled:        autoScheduled,
				Preserved:            *preserved,
				TargetState:          targetState,
				DryRun:               *dryRun,
				Rows:                 rows,
				Verification: asc.SubscriptionPricingDeriveVerification{
					Status: "skipped",
				},
			}
			result.Summary = shared.SummarizePriceLadderRows(rows)

			if result.Summary.Unresolved > 0 {
				if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
					return err
				}
				summaryErr := fmt.Errorf(
					"subscriptions pricing derive: %d territor%s could not be resolved; no changes were applied",
					result.Summary.Unresolved,
					pluralizeEqualizeTerritories(result.Summary.Unresolved),
				)
				if planErr != nil {
					return shared.NewReportedError(shared.NewBatchWriteError(summaryErr.Error(), planErr))
				}
				return shared.NewReportedError(shared.WithDiagnostic(shared.NewValidationError(summaryErr), shared.DiagnosticInvalidInput, "--round"))
			}
			if *dryRun {
				return d.PrintOutput(result, *output.Output, *output.Pretty)
			}

			attrs := asc.SubscriptionPriceCreateAttributes{
				StartDate: result.StartDate,
				PlanType:  asc.SubscriptionPlanTypeUpfront,
			}
			if *preserved {
				attrs.Preserved = preserved
			}
			var verificationErr error
			result.Summary, result.Verification, result.StartDate, verificationErr = applyAndVerifySubscriptionPriceDeriveRows(
				ctx,
				d, client, targetID, result.Rows, *workers, attrs, effectiveAt, autoScheduled, territoryID, "derived territory price", "derived target prices",
			)
			if err := d.PrintOutput(result, *output.Output, *output.Pretty); err != nil {
				return err
			}
			if verificationErr != nil || result.Summary.Failed > 0 {
				if verificationErr == nil {
					verificationErr = fmt.Errorf("%d territory update(s) failed", result.Summary.Failed)
				}
				return shared.NewReportedError(fmt.Errorf("subscriptions pricing derive: %w", verificationErr))
			}
			return nil
		},
	}
}

func resolveSubscriptionPriceDeriveLookupID(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	appValue string,
	selector string,
	flagName string,
) (string, error) {
	lookupCtx, cancel := d.Timeout(ctx)
	defer cancel()

	appSelector := d.ResolveAppSelector(appValue)
	if err := d.RequireAppForStableSelector(appSelector.Value, selector, flagName); err != nil {
		return "", err
	}
	resolved, err := shared.ResolveSubscriptionIDWithAppSelector(lookupCtx, client, appSelector, selector)
	if err != nil {
		return "", shared.WithSelectorFlag(err, flagName)
	}
	return resolved, nil
}

func applyAndVerifySubscriptionPriceDeriveRows(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	targetSubscriptionID string,
	rows []asc.SubscriptionPricingDeriveRow,
	workers int,
	attrs asc.SubscriptionPriceCreateAttributes,
	effectiveAt time.Time,
	autoScheduled bool,
	territory string,
	changeNoun string,
	verifyNoun string,
) (asc.SubscriptionPricingDeriveSummary, asc.SubscriptionPricingDeriveVerification, string, error) {
	planned := countSubscriptionPriceDeriveRows(rows, "planned")
	fmt.Fprintf(d.IO.ErrOut, "Setting %d %s%s (%d worker%s)...\n", planned, changeNoun, pluralizeSubscriptionPriceDeriveCount(planned), workers, pluralizeSubscriptionPriceDeriveCount(workers))
	startDate, effectiveAt, applyCause := applySubscriptionPriceDeriveRows(ctx, d, client, targetSubscriptionID, rows, workers, attrs, effectiveAt, autoScheduled)
	appliedCount := countSubscriptionPriceDeriveRows(rows, "applied")

	fmt.Fprintf(d.IO.ErrOut, "Verifying %s...\n", verifyNoun)
	verification, err := verifySubscriptionPriceDeriveRows(ctx, d, client, targetSubscriptionID, effectiveAt, territory, rows, applyCause)
	summary := shared.SummarizePriceLadderRows(rows)
	summary.Applied = appliedCount
	return summary, verification, startDate, err
}

func applySubscriptionPriceDeriveRows(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	targetSubscriptionID string,
	rows []asc.SubscriptionPricingDeriveRow,
	workers int,
	attrs asc.SubscriptionPriceCreateAttributes,
	effectiveAt time.Time,
	autoScheduled bool,
) (string, time.Time, error) {
	changes := make([]equalization, 0, len(rows))
	for _, row := range rows {
		if row.Status != "planned" {
			continue
		}
		changes = append(changes, equalization{
			Territory:    row.Territory,
			Price:        row.TargetPrice,
			PricePointID: row.TargetPricePointID,
		})
	}
	var failures []equalizeAttemptFailure
	if len(changes) > 0 {
		territories := make([]string, 0, len(changes))
		for _, change := range changes {
			territories = append(territories, change.Territory)
		}
		if err := requireSingleTierBulkPriceWrite(ctx, d, client, targetSubscriptionID, territories); err != nil {
			for _, change := range changes {
				failures = append(failures, equalizeAttemptFailure{Target: change, Err: err})
			}
		} else {
			remaining := changes
			if autoScheduled {
				var moved, replayProbe bool
				attrs, effectiveAt, failures, moved = probeAutoScheduledStartDate(ctx, d, client, targetSubscriptionID, changes[0], attrs, effectiveAt)
				remaining = changes[1:]
				if moved {
					replayProbe, remaining, failures = replanSubscriptionPriceDeriveRows(ctx, d, client, targetSubscriptionID, rows, changes[0].Territory, effectiveAt)
					if replayProbe {
						_, probeFailures := applyEqualizedPrices(ctx, d, client, targetSubscriptionID, changes[:1], 1, attrs, effectiveAt, true)
						failures = append(failures, probeFailures...)
					}
				}
			}
			_, remainingFailures := applyEqualizedPrices(ctx, d, client, targetSubscriptionID, remaining, workers, attrs, effectiveAt, false)
			failures = append(failures, remainingFailures...)
		}
	}
	failureByTerritory := make(map[string]error, len(failures))
	var firstErr, refused error
	for _, failure := range failures {
		if firstErr == nil && failure.Err != nil {
			firstErr = failure.Err
		}
		refused = shared.KeepReadOnlyRefusal(refused, failure.Err)
		failureByTerritory[strings.ToUpper(strings.TrimSpace(failure.Target.Territory))] = failure.Err
	}
	for index := range rows {
		row := &rows[index]
		if row.Status != "planned" {
			continue
		}
		if failure := failureByTerritory[row.Territory]; failure != nil {
			row.Status = "failed"
			row.Error = failure.Error()
			continue
		}
		row.Status = "applied"
	}
	if refused != nil {
		return attrs.StartDate, effectiveAt, refused
	}
	return attrs.StartDate, effectiveAt, firstErr
}

// replanSubscriptionPriceDeriveRows plans every unwritten row against the
// prices in effect on effectiveAt, the later date App Store Connect accepted,
// and guards the resulting batch, which excludes the probed territory, as at
// plan time. It reports whether the probed territory still needs its write.
func replanSubscriptionPriceDeriveRows(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	targetSubscriptionID string,
	rows []asc.SubscriptionPricingDeriveRow,
	probedTerritory string,
	effectiveAt time.Time,
) (bool, []equalization, []equalizeAttemptFailure) {
	resolved, err := fetchResolvedSubscriptionPrices(ctx, d, client, targetSubscriptionID, 200, "", effectiveAt, asc.SubscriptionPlanTypeUpfront, "")
	if err != nil {
		err = fmt.Errorf("recheck current price on %s: %w", effectiveAt.Format(equalizeDateLayout), err)
	}
	currentByTerritory := make(map[string]shared.ResolvedPriceRow)
	if err == nil {
		for _, price := range resolved.Prices {
			currentByTerritory[strings.ToUpper(strings.TrimSpace(price.Territory))] = price
		}
	}
	var changes []equalization
	replayProbe := false
	territories := make([]string, 0, len(rows))
	for index := range rows {
		row := &rows[index]
		if row.Status != "noop" && row.Status != "planned" {
			continue
		}
		if err == nil {
			current := currentByTerritory[row.Territory]
			row.CurrentTargetPrice = strings.TrimSpace(current.CustomerPrice)
			row.CurrentTargetPointID = strings.TrimSpace(current.PricePointID)
			shared.ClassifyPriceLadderRow(row)
		} else {
			row.Action, row.Status = "update", "planned"
		}
		if row.Territory == probedTerritory {
			replayProbe = row.Status == "planned"
		} else if row.Status == "planned" {
			changes = append(changes, equalization{Territory: row.Territory, Price: row.TargetPrice, PricePointID: row.TargetPricePointID})
			territories = append(territories, row.Territory)
		}
	}
	if err == nil && len(territories) > 0 {
		err = requireSingleTierBulkPriceWrite(ctx, d, client, targetSubscriptionID, territories)
	}
	if err == nil {
		return replayProbe, changes, nil
	}
	failures := make([]equalizeAttemptFailure, 0, len(changes))
	for _, change := range changes {
		failures = append(failures, equalizeAttemptFailure{Target: change, Err: err})
	}
	return replayProbe, nil, failures
}

func verifySubscriptionPriceDeriveRows(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	targetSubscriptionID string,
	effectiveAt time.Time,
	territory string,
	rows []asc.SubscriptionPricingDeriveRow,
	applyCause error,
) (asc.SubscriptionPricingDeriveVerification, error) {
	preexistingFailed := countSubscriptionPriceDeriveRows(rows, "failed")
	if countSubscriptionPriceDeriveRows(rows, "applied") == 0 {
		status := "completed"
		if preexistingFailed > 0 {
			status = "failed"
		}
		verification := asc.SubscriptionPricingDeriveVerification{
			Status: status,
			Failed: preexistingFailed,
		}
		if preexistingFailed > 0 {
			err := fmt.Errorf("%d territory update(s) failed before verification", preexistingFailed)
			if applyCause != nil {
				return verification, shared.NewBatchWriteError(err.Error(), applyCause)
			}
			return verification, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, "")
		}
		return verification, nil
	}

	resolved, err := fetchResolvedSubscriptionPrices(
		ctx,
		d,
		client,
		targetSubscriptionID,
		200,
		"",
		effectiveAt,
		asc.SubscriptionPlanTypeUpfront,
		territory,
	)
	if err != nil {
		for index := range rows {
			if rows[index].Status == "applied" {
				rows[index].Status = "failed"
				rows[index].Error = fmt.Sprintf("verification readback failed: %v", err)
			}
		}
		return asc.SubscriptionPricingDeriveVerification{
			Status: "failed",
			Failed: countSubscriptionPriceDeriveRows(rows, "failed"),
		}, fmt.Errorf("verification readback failed: %w", err)
	}
	currentByTerritory := make(map[string]string, len(resolved.Prices))
	for _, row := range resolved.Prices {
		territory := strings.ToUpper(strings.TrimSpace(row.Territory))
		if territory != "" {
			currentByTerritory[territory] = strings.TrimSpace(row.PricePointID)
		}
	}
	verified := 0
	failed := preexistingFailed
	for index := range rows {
		row := &rows[index]
		if row.Status != "applied" {
			continue
		}
		if currentByTerritory[row.Territory] == row.TargetPricePointID {
			row.Status = "verified"
			verified++
			continue
		}
		row.Status = "failed"
		actual := currentByTerritory[row.Territory]
		if actual == "" {
			actual = "<missing>"
		}
		row.Error = fmt.Sprintf("verification mismatch: expected target price point %s, got %s", row.TargetPricePointID, actual)
		failed++
	}
	status := "completed"
	if failed > 0 {
		status = "failed"
	}
	verification := asc.SubscriptionPricingDeriveVerification{
		Status:   status,
		Verified: verified,
		Failed:   failed,
	}
	if failed > 0 {
		err := fmt.Errorf("verification failed for %d territory update(s)", failed)
		if applyCause != nil {
			return verification, shared.NewBatchWriteError(err.Error(), applyCause)
		}
		return verification, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticStateNotReady, "")
	}
	return verification, nil
}

func countSubscriptionPriceDeriveRows(rows []asc.SubscriptionPricingDeriveRow, status string) int {
	count := 0
	for _, row := range rows {
		if row.Status == status {
			count++
		}
	}
	return count
}

func pluralizeSubscriptionPriceDeriveCount(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

func buildSubscriptionPriceDerivePlan(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	targetSubscriptionID string,
	sourcePrices *shared.ResolvedPricesResult,
	targetPrices *shared.ResolvedPricesResult,
	multiplierFor func(territory string) (*big.Rat, bool),
	rounding shared.PriceRounding,
	workers int,
) ([]asc.SubscriptionPricingDeriveRow, error) {
	if sourcePrices == nil {
		return nil, nil
	}
	territories := make([]string, 0, len(sourcePrices.Prices))
	seenTerritories := make(map[string]struct{}, len(sourcePrices.Prices))
	for _, source := range sourcePrices.Prices {
		territory := strings.ToUpper(strings.TrimSpace(source.Territory))
		if territory == "" {
			continue
		}
		if _, seen := seenTerritories[territory]; seen {
			continue
		}
		seenTerritories[territory] = struct{}{}
		territories = append(territories, territory)
	}
	candidatesByTerritory, candidatesErr := fetchSubscriptionPriceDeriveCandidatesByTerritory(
		ctx,
		d,
		client,
		targetSubscriptionID,
		territories,
	)
	targetByTerritory := make(map[string]shared.ResolvedPriceRow)
	if targetPrices != nil {
		for _, row := range targetPrices.Prices {
			territory := strings.ToUpper(strings.TrimSpace(row.Territory))
			if territory != "" {
				targetByTerritory[territory] = row
			}
		}
	}

	rows := make([]asc.SubscriptionPricingDeriveRow, len(sourcePrices.Prices))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				source := sourcePrices.Prices[index]
				territory := strings.ToUpper(strings.TrimSpace(source.Territory))
				var current *shared.ResolvedPriceRow
				if row, ok := targetByTerritory[territory]; ok {
					current = &row
				}
				multiplier, _ := multiplierFor(territory)
				rows[index] = shared.PlanPriceLadderRow(source, current, multiplier, candidatesByTerritory[territory], candidatesErr, rounding)
			}
		}()
	}
	for index := range sourcePrices.Prices {
		jobs <- index
	}
	close(jobs)
	wg.Wait()

	sort.Slice(rows, func(i, j int) bool {
		return rows[i].Territory < rows[j].Territory
	})
	return rows, candidatesErr
}

func fetchSubscriptionPriceDeriveCandidatesByTerritory(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	targetSubscriptionID string,
	territories []string,
) (map[string][]shared.PriceLadderCandidate, error) {
	normalizedTerritories := make([]string, 0, len(territories))
	wantedTerritories := make(map[string]struct{}, len(territories))
	for _, rawTerritory := range territories {
		territory := strings.ToUpper(strings.TrimSpace(rawTerritory))
		if territory == "" {
			continue
		}
		if _, seen := wantedTerritories[territory]; seen {
			continue
		}
		wantedTerritories[territory] = struct{}{}
		normalizedTerritories = append(normalizedTerritories, territory)
	}
	if len(normalizedTerritories) == 0 {
		return map[string][]shared.PriceLadderCandidate{}, nil
	}
	sort.Strings(normalizedTerritories)

	fetchPage := func(nextURL string) (*asc.SubscriptionPricePointsResponse, error) {
		if strings.TrimSpace(nextURL) == "" {
			return shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionPricePointsResponse, error) {
				return client.GetSubscriptionPricePoints(
					requestCtx,
					targetSubscriptionID,
					asc.WithSubscriptionPricePointsTerritories(normalizedTerritories),
					asc.WithSubscriptionPricePointsPlanTypes([]string{string(asc.SubscriptionPlanTypeUpfront)}),
					asc.WithSubscriptionPricePointsFields([]string{"customerPrice", "territory"}),
					asc.WithSubscriptionPricePointsInclude([]string{"territory"}),
					asc.WithSubscriptionPricePointsLimit(8000),
				)
			})
		}
		return shared.RetryReadWithFreshTimeoutWith(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionPricePointsResponse, error) {
			return client.GetSubscriptionPricePoints(
				requestCtx,
				targetSubscriptionID,
				asc.WithSubscriptionPricePointsNextURL(nextURL),
			)
		})
	}

	firstPage, err := fetchPage("")
	if err != nil {
		return nil, fmt.Errorf("resolve target price points: %w", err)
	}
	candidates := make(map[string][]shared.PriceLadderCandidate, len(normalizedTerritories))
	if err := asc.PaginateEach(
		ctx,
		firstPage,
		func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return fetchPage(nextURL)
		},
		func(page asc.PaginatedResponse) error {
			response, ok := page.(*asc.SubscriptionPricePointsResponse)
			if !ok {
				return fmt.Errorf("unexpected target price-points response type %T", page)
			}
			for _, pricePoint := range response.Data {
				territory := shared.PricePointTerritoryID(pricePoint.Relationships)
				if territory == "" {
					return fmt.Errorf("target price point %q is missing its territory relationship", pricePoint.ID)
				}
				if _, wanted := wantedTerritories[territory]; !wanted {
					return fmt.Errorf("target price point %q returned unexpected territory %s", pricePoint.ID, territory)
				}
				candidates[territory] = append(candidates[territory], shared.PriceLadderCandidate{
					PricePointID:  strings.TrimSpace(pricePoint.ID),
					CustomerPrice: strings.TrimSpace(pricePoint.Attributes.CustomerPrice),
				})
			}
			return nil
		},
	); err != nil {
		return nil, fmt.Errorf("resolve target price points: %w", err)
	}
	return candidates, nil
}

func parseSubscriptionPriceDeriveMultiplier(d *shared.Deps, value string) (*big.Rat, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, d.RequiredFlag("--multiplier")
	}
	if !shared.IsPriceDecimal(trimmed) {
		return nil, d.InvalidUsageError("--multiplier must be a positive decimal")
	}
	multiplier := new(big.Rat)
	if _, ok := multiplier.SetString(trimmed); !ok || multiplier.Sign() <= 0 {
		return nil, d.InvalidUsageError("--multiplier must be a positive decimal")
	}
	return multiplier, nil
}
