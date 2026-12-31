package subscriptions

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type subscriptionPriceBulkDeleteOutcome struct {
	attempted bool
	err       error
}

var subscriptionPriceDeleteBulkOnlyFlags = map[string]struct{}{
	"subscription-id":   {},
	"app":               {},
	"territory":         {},
	"all-territories":   {},
	"start-date":        {},
	"plan-type":         {},
	"dry-run":           {},
	"workers":           {},
	"continue-on-error": {},
}

func newSubscriptionsPricesDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("prices delete", flag.ExitOnError)

	priceID := shared.BindResourceIDFlag(fs, "price-id", "subscriptionPrices", "Subscription price ID")
	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name (bulk mode)")
	appID := addSubscriptionLookupAppFlag(fs)
	territory := shared.OnceCSVFlag(fs, "territory", "", "Comma-separated territory codes or names to delete scheduled prices for (bulk mode)")
	allTerritories := fs.Bool("all-territories", false, "Delete scheduled prices across all territories (bulk mode)")
	startDate := fs.String("start-date", "", "Only delete scheduled prices with this start date (YYYY-MM-DD, bulk mode)")
	planType := fs.String("plan-type", "", "Filter scheduled prices by plan type (UPFRONT, MONTHLY, bulk mode)")
	dryRun := fs.Bool("dry-run", false, "Preview scheduled prices that would be deleted without deleting them (bulk mode)")
	confirm := fs.Bool("confirm", false, "Confirm deletion (required unless --dry-run in bulk mode)")
	continueOnError := fs.Bool("continue-on-error", true, "Continue deleting remaining scheduled prices when a request fails (bulk mode)")
	workers := fs.Int("workers", defaultEqualizeWorkers, fmt.Sprintf("Number of concurrent delete requests in bulk mode (1-%d; runs sequentially with --continue-on-error=false)", asc.BulkMutatingRequestLimit))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc subscriptions prices delete [flags]",
		ShortHelp:  "Delete a subscription price or bulk-delete scheduled prices.",
		LongHelp: `Delete a single subscription price by ID or bulk-delete scheduled subscription
prices for a subscription across selected or all territories.

In bulk mode (--subscription-id), only scheduled prices are targeted; active or
current prices are never deleted.

Examples:
  asc subscriptions prices delete --price-id "PRICE_ID" --confirm
  asc subscriptions prices delete --subscription-id "SUB_ID" --all-territories --dry-run
  asc subscriptions prices delete --subscription-id "SUB_ID" --all-territories --confirm
  asc subscriptions prices delete --subscription-id "SUB_ID" --territory "USA,GBR" --start-date "2027-01-15" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedPriceID := strings.TrimSpace(*priceID)
			trimmedSubID := strings.TrimSpace(*subscriptionID)

			if trimmedPriceID == "" && trimmedSubID == "" {
				return shared.WithDiagnostic(
					d.MissingUsageError("--price-id or --subscription-id is required"),
					shared.DiagnosticRequiredInputMissing,
					"",
				)
			}

			if trimmedPriceID != "" {
				var conflictFlag string
				fs.Visit(func(f *flag.Flag) {
					if conflictFlag != "" {
						return
					}
					if _, bulkOnly := subscriptionPriceDeleteBulkOnlyFlags[f.Name]; bulkOnly {
						conflictFlag = f.Name
					}
				})
				if conflictFlag != "" {
					return shared.WithDiagnostic(
						d.InvalidUsageErrorf("--%s cannot be combined with --price-id", conflictFlag),
						shared.DiagnosticConflictingInput,
						"--"+conflictFlag,
					)
				}
				if err := d.RequireConfirm(*confirm); err != nil {
					return err
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("subscriptions prices delete: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				if err := client.DeleteSubscriptionPrice(requestCtx, trimmedPriceID); err != nil {
					return fmt.Errorf("subscriptions prices delete: failed to delete: %w", err)
				}

				return d.PrintOutput(&asc.DeleteResult{ID: trimmedPriceID, Deleted: true}, *output.Output, *output.Pretty)
			}

			if shared.FlagProvided(fs, "price-id") {
				return shared.WithDiagnostic(
					d.InvalidUsageError("--price-id cannot be combined with --subscription-id"),
					shared.DiagnosticConflictingInput,
					"--price-id",
				)
			}

			if err := validateBulkWorkers(d, fs, *workers, *continueOnError); err != nil {
				return err
			}

			today := subscriptionPricingToday(d)
			normalizedStartDate := ""
			if shared.FlagProvided(fs, "start-date") {
				normalized, err := shared.NormalizeDate(*startDate, "--start-date")
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--start-date")
				}
				parsed, err := time.Parse(subscriptionPricingDateLayout, normalized)
				if err != nil {
					return shared.WithDiagnostic(d.InvalidUsageError("--start-date must be in YYYY-MM-DD format"), shared.DiagnosticInvalidInput, "--start-date")
				}
				if !parsed.After(today) {
					return shared.WithDiagnostic(d.InvalidUsageError("--start-date must be a future date"), shared.DiagnosticInvalidInput, "--start-date")
				}
				normalizedStartDate = normalized
			}

			normalizedPlanType, err := parseSubscriptionPricePlanType(d, fs, *planType)
			if err != nil {
				return shared.WithDiagnostic(err, shared.DiagnosticInvalidInput, "--plan-type")
			}

			territoryProvided := shared.FlagProvided(fs, "territory")
			trimmedTerritory := strings.TrimSpace(*territory)
			if *allTerritories && territoryProvided {
				return shared.WithDiagnostic(
					d.InvalidUsageError("--territory and --all-territories are mutually exclusive"),
					shared.DiagnosticConflictingInput,
					"--territory",
				)
			}
			if !*allTerritories && !territoryProvided {
				return shared.WithDiagnostic(
					d.MissingUsageError("--territory or --all-territories is required with --subscription-id"),
					shared.DiagnosticRequiredInputMissing,
					"",
				)
			}

			var territories []string
			if !*allTerritories {
				var err error
				territories, err = parseBulkDeleteTerritories(trimmedTerritory)
				if err != nil {
					return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--territory")
				}
			}

			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions prices delete: %w", err)
			}

			ctx = shared.WithRateLimitWaits(ctx, d)
			resolvedSubID, err := resolveSubscriptionLookupIDWithTimeout(ctx, d, client, *appID, trimmedSubID)
			if err != nil {
				return err
			}

			prices, err := fetchSubscriptionPricesForBulkDelete(ctx, d, client, resolvedSubID, normalizedPlanType)
			if err != nil {
				return fmt.Errorf("subscriptions prices delete: %w", err)
			}

			targets, err := filterSubscriptionPriceBulkDeleteTargets(
				prices,
				subscriptionPricingToday(d),
				normalizedStartDate,
				normalizedPlanType,
				*allTerritories,
				territories,
			)
			if err != nil {
				return err
			}

			summary := &asc.SubscriptionPriceBulkDeleteSummary{
				SubscriptionID:  resolvedSubID,
				AllTerritories:  *allTerritories,
				Territories:     territories,
				StartDate:       normalizedStartDate,
				PlanType:        string(normalizedPlanType),
				DryRun:          *dryRun,
				ContinueOnError: *continueOnError,
				Total:           len(targets),
				Prices:          targets,
			}

			if *dryRun || len(targets) == 0 {
				return d.PrintOutput(summary, *output.Output, *output.Pretty)
			}

			return executeSubscriptionPriceBulkDeletes(
				ctx,
				d,
				client,
				summary,
				targets,
				*workers,
				*continueOnError,
				*output.Output,
				*output.Pretty,
			)
		},
	}
}

func parseBulkDeleteTerritories(raw string) ([]string, error) {
	normalized, err := shared.NormalizeASCTerritoryCSV(raw)
	if err != nil {
		return nil, shared.TerritoryFlagError("--territory", err)
	}
	seen := make(map[string]struct{}, len(normalized))
	result := make([]string, 0, len(normalized))
	for _, territoryID := range normalized {
		if _, dup := seen[territoryID]; dup {
			continue
		}
		seen[territoryID] = struct{}{}
		result = append(result, territoryID)
	}
	if len(result) == 0 {
		return nil, errors.New("--territory must specify at least one territory")
	}
	return result, nil
}

func fetchSubscriptionPricesForBulkDelete(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	subscriptionID string,
	planFilter asc.SubscriptionPlanType,
) ([]asc.Resource[asc.SubscriptionPriceAttributes], error) {
	ctx = asc.WithNoRedirectReads(ctx)
	// Without --plan-type, ask for both plans rather than rely on Apple's
	// unfiltered default.
	if planFilter == "" {
		planFilter = asc.SubscriptionPlanTypeMonthly + "," + asc.SubscriptionPlanTypeUpfront
	}
	query := url.Values{
		"fields[subscriptionPrices]": []string{"startDate,preserved,planType,territory"},
		"filter[planType]":           []string{string(planFilter)},
		"include":                    []string{"territory"},
		"limit":                      []string{"200"},
	}
	pinnedQuery := url.Values{"filter[planType]": query["filter[planType]"]}

	firstOpts := []asc.SubscriptionPricesOption{
		asc.Limit[asc.SubscriptionPricesOption](200),
		asc.WithSubscriptionPricesInclude([]string{"territory"}),
		asc.WithSubscriptionPricesFields([]string{"startDate", "preserved", "planType", "territory"}),
		asc.WithSubscriptionPricesPlanType(planFilter),
	}

	fetchPage := func(nextURL string) (*asc.SubscriptionPricesResponse, error) {
		if nextURL != "" {
			canonical, err := client.ValidateNoRedirectReadContinuationQuery(
				ctx,
				nextURL,
				"/v1/subscriptions/"+url.PathEscape(subscriptionID)+"/prices",
				pinnedQuery,
			)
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
			return client.GetSubscriptionPrices(requestCtx, subscriptionID, firstOpts...)
		})
	}

	firstPage, err := fetchPage("")
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return nil, fmt.Errorf("missing price collection for subscription %s", subscriptionID)
	}

	var all []asc.Resource[asc.SubscriptionPriceAttributes]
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
		all = append(all, prices.Data...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

func filterSubscriptionPriceBulkDeleteTargets(
	prices []asc.Resource[asc.SubscriptionPriceAttributes],
	today time.Time,
	normalizedStartDate string,
	normalizedPlanType asc.SubscriptionPlanType,
	allTerritories bool,
	territories []string,
) ([]asc.SubscriptionPriceBulkDeleteTarget, error) {
	var requested map[string]struct{}
	var matched map[string]bool
	if !allTerritories {
		requested = make(map[string]struct{}, len(territories))
		matched = make(map[string]bool, len(territories))
		for _, t := range territories {
			requested[t] = struct{}{}
		}
	}

	targets := make([]asc.SubscriptionPriceBulkDeleteTarget, 0, len(prices))
	for _, price := range prices {
		rawStart := strings.TrimSpace(price.Attributes.StartDate)
		if rawStart == "" {
			continue
		}
		startAt, err := time.Parse(subscriptionPricingDateLayout, rawStart)
		if err != nil {
			continue
		}
		if !startAt.After(today) {
			continue
		}
		if normalizedStartDate != "" && rawStart != normalizedStartDate {
			continue
		}
		effectivePlanType := price.Attributes.PlanType
		if effectivePlanType == "" {
			effectivePlanType = asc.SubscriptionPlanTypeUpfront
		}
		if normalizedPlanType != "" && effectivePlanType != normalizedPlanType {
			continue
		}

		territoryID := strings.ToUpper(strings.TrimSpace(extractSubscriptionPriceRelationshipID(price, "territory")))
		if !allTerritories {
			if _, ok := requested[territoryID]; !ok {
				continue
			}
			matched[territoryID] = true
		}

		targets = append(targets, asc.SubscriptionPriceBulkDeleteTarget{
			Territory: territoryID,
			PriceID:   strings.TrimSpace(price.ID),
			StartDate: rawStart,
			PlanType:  string(effectivePlanType),
		})
	}

	if !allTerritories {
		var unmatched []string
		for _, t := range territories {
			if !matched[t] {
				unmatched = append(unmatched, t)
			}
		}
		if len(unmatched) > 0 {
			return nil, shared.WithDiagnostic(
				shared.NewValidationError(fmt.Errorf("subscriptions prices delete: no matching scheduled prices found for territories: %s", strings.Join(unmatched, ", "))),
				shared.DiagnosticResourceNotFound,
				"--territory",
			)
		}
	}

	return targets, nil
}

var errSubscriptionPriceInEffect = errors.New("not deleted because the price is no longer scheduled")

// checkSubscriptionPriceStillScheduled stops a delete whose price took effect
// while the command waited.
func checkSubscriptionPriceStillScheduled(d *shared.Deps, target asc.SubscriptionPriceBulkDeleteTarget) error {
	startAt, err := time.Parse(subscriptionPricingDateLayout, target.StartDate)
	if err != nil || startAt.After(subscriptionPricingToday(d)) {
		return err
	}
	return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("%w: it took effect on %s", errSubscriptionPriceInEffect, target.StartDate)), shared.DiagnosticStateNotReady, "")
}

func executeSubscriptionPriceBulkDeletes(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	summary *asc.SubscriptionPriceBulkDeleteSummary,
	targets []asc.SubscriptionPriceBulkDeleteTarget,
	workers int,
	continueOnError bool,
	outputFormat string,
	pretty bool,
) error {
	effectiveWorkers := workers
	if !continueOnError {
		effectiveWorkers = 1
	}
	if effectiveWorkers > len(targets) {
		effectiveWorkers = len(targets)
	}

	operationCtx, operationCancel := context.WithCancel(ctx)
	defer operationCancel()
	bulkCtx := asc.WithBulkMutatingRequestLimit(operationCtx)

	outcomes := make([]subscriptionPriceBulkDeleteOutcome, len(targets))
	jobs := make(chan int)

	var wg sync.WaitGroup
	for range effectiveWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if operationCtx.Err() != nil {
					return
				}
				_, err := shared.WaitOutRateLimit(bulkCtx, func() (struct{}, error) {
					return asc.RetryGuardedMutation(bulkCtx, func(attemptCtx context.Context, _ bool) (struct{}, error) {
						if err := checkSubscriptionPriceStillScheduled(d, targets[idx]); err != nil {
							return struct{}{}, err
						}
						deleteCtx, deleteCancel := d.Timeout(attemptCtx)
						defer deleteCancel()
						return struct{}{}, client.DeleteSubscriptionPrice(deleteCtx, targets[idx].PriceID)
					})
				})
				outcomes[idx] = subscriptionPriceBulkDeleteOutcome{
					attempted: true,
					err:       err,
				}
				if err != nil && !continueOnError {
					operationCancel()
					return
				}
			}
		}()
	}

enqueueLoop:
	for idx := range targets {
		select {
		case <-operationCtx.Done():
			break enqueueLoop
		case jobs <- idx:
		}
	}
	close(jobs)
	wg.Wait()

	var refused error
	var firstFailure error
	var rateLimitCause error
	rateLimited := 0
	unknown := false
	var remaining []string
	for idx, outcome := range outcomes {
		gone := outcome.attempted && (outcome.err == nil || asc.IsNotFound(outcome.err)) || checkSubscriptionPriceStillScheduled(d, targets[idx]) != nil
		if !gone && targets[idx].Territory != "" && !slices.Contains(remaining, targets[idx].Territory) {
			remaining = append(remaining, targets[idx].Territory)
		}
		if !outcome.attempted {
			continue
		}
		if outcome.err != nil {
			target := targets[idx]
			summary.Failed++
			summary.Failures = append(summary.Failures, asc.SubscriptionPriceBulkDeleteFailure{
				Territory: target.Territory,
				PriceID:   target.PriceID,
				StartDate: target.StartDate,
				PlanType:  target.PlanType,
				Error:     outcome.err.Error(),
			})
			refused = shared.KeepReadOnlyRefusal(refused, outcome.err)
			unknown = unknown || bulkDeleteOutcomeUnknown(outcome.err)
			if firstFailure == nil {
				firstFailure = outcome.err
			}
			if isSubscriptionPriceBulkDeleteRateLimited(outcome.err) {
				rateLimited++
				if rateLimitCause == nil {
					rateLimitCause = outcome.err
				}
			}
			continue
		}
		summary.Deleted++
	}

	operationErr := ctx.Err()
	summary.RemainingTerritories = remaining

	if err := d.PrintOutput(summary, outputFormat, pretty); err != nil {
		return err
	}

	if operationErr != nil {
		err := fmt.Errorf("subscriptions prices delete: operation stopped: %w", operationErr)
		if refused != nil {
			return shared.NewReportedError(shared.NewErrorWithCause(err, refused))
		}
		return shared.NewReportedError(err)
	}

	if summary.Failed > 0 {
		cause := refused
		if cause == nil && rateLimited > 0 {
			cause = rateLimitCause
		}
		if cause == nil {
			cause = firstFailure
		}
		err := fmt.Errorf("subscriptions prices delete: %d scheduled price(s) failed to delete", summary.Failed)
		retry, jsonRetry := bulkDeleteRetry(!summary.AllTerritories, remaining, rateLimited > 0, unknown, "`asc subscriptions pricing prices delete --subscription-id SUB_ID --all-territories --dry-run` and the same --start-date and --plan-type, if any")
		hint := ""
		switch {
		case rateLimited > 0:
			hint = fmt.Sprintf("App Store Connect rate-limited %d request(s); %s", rateLimited, retry)
		case refused == nil && !summary.AllTerritories && len(remaining) > 0:
			hint = "Check the reported failures; " + retry
		}
		if hint != "" {
			hinted := &shared.HintedError{Err: err, Hint: hint}
			return shared.WithJSONRecoveryHint(shared.NewReportedError(shared.NewErrorWithCause(hinted, cause)), jsonRetry)
		}
		return shared.NewReportedError(shared.NewErrorWithCause(err, cause))
	}

	return nil
}

// bulkDeleteRetry tells how to finish a bulk delete that failed in part.
// Repeating a --territory list would fail on the territories already done,
// because a listed territory without a match is an error. With an unknown
// outcome that can be any remaining territory, so listing what is left comes first.
func bulkDeleteRetry(byTerritory bool, remaining []string, rateLimited, unknown bool, listWith string) (string, shared.JSONHint) {
	if !byTerritory {
		return "rerun the same command later.", "Inspect the results. After rate limiting clears, repeat the same bulk command to delete what remains."
	}
	when := ""
	if rateLimited {
		when = " later"
	}
	territories := strings.Join(remaining, ",")
	if unknown {
		return fmt.Sprintf("a delete without a clear answer may have been applied, so list what is left with %s, then rerun the command%s with --territory set to those of %s that are still listed.", listWith, when, territories),
			"Inspect the failures in the results. A delete without a clear answer may have been applied, so list what is left first. Then, once any rate limit has cleared, repeat the bulk command with --territory set to only the unfinished territories that are still listed."
	}
	return fmt.Sprintf("rerun the command%s with --territory %q, the territories that are not finished.", when, territories),
		"Inspect the failures in the results. Once any rate limit has cleared, repeat the bulk command with --territory set to only the territories that are not finished."
}

// bulkDeleteOutcomeUnknown reports whether a failed delete may still have been
// applied. Only a 4xx answer other than a timeout proves that it was not.
func bulkDeleteOutcomeUnknown(err error) bool {
	if errors.Is(err, errSubscriptionPriceInEffect) {
		return false
	}
	var statusErr interface{ HTTPStatusCode() int }
	if !errors.As(err, &statusErr) {
		return true
	}
	status := statusErr.HTTPStatusCode()
	return status < http.StatusBadRequest || status >= http.StatusInternalServerError || status == http.StatusRequestTimeout
}

func isSubscriptionPriceBulkDeleteRateLimited(err error) bool {
	var statusErr interface{ HTTPStatusCode() int }
	return errors.As(err, &statusErr) && statusErr.HTTPStatusCode() == http.StatusTooManyRequests
}
