package subscriptions

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ascterritory"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// errIntroductoryOfferEnded marks work to skip because its offer ended while
// the command waited for a rate limit.
var errIntroductoryOfferEnded = errors.New("the introductory offer ended")

type introductoryOfferWorkOutcome struct {
	skipped             bool
	succeeded           bool
	canceledBeforeStart bool
	err                 error
	ctxErr              error
}

type introductoryOfferBulkFailureItem struct {
	index int
	err   error
}

type introductoryOfferBulkResult struct {
	succeeded    int
	skipped      []int
	failures     []introductoryOfferBulkFailureItem
	operationErr error
	refused      error
	firstFailure error
	rateLimited  int
	// repeatWouldFail is set when the same command cannot finish the work, so
	// every failure needs the retry advice, not only a rate limit.
	repeatWouldFail bool
}

type introductoryOfferTarget struct {
	offerID   string
	territory string
	endDate   string
}

type introductoryOfferBulkUpdateOptions struct {
	subscriptionID      string
	appID               string
	selectedTerritories []string
	allTerritories      bool
	endDate             string
	dryRun              bool
	continueOnError     bool
	workers             int
	output              string
	pretty              bool
}

type introductoryOfferBulkDeleteOptions struct {
	subscriptionID      string
	appID               string
	selectedTerritories []string
	allTerritories      bool
	dryRun              bool
	continueOnError     bool
	workers             int
	output              string
	pretty              bool
}

func validateBulkWorkers(d *shared.Deps, fs *flag.FlagSet, workers int, continueOnError bool) error {
	if workers < 1 || workers > asc.BulkMutatingRequestLimit {
		return shared.WithDiagnostic(d.InvalidUsageError(fmt.Sprintf("--workers must be between 1 and %d", asc.BulkMutatingRequestLimit)), shared.DiagnosticInvalidInput, "--workers")
	}
	if !continueOnError && workers > 1 && shared.FlagProvided(fs, "workers") {
		return shared.WithDiagnostic(d.UsageError("--workers cannot exceed 1 with --continue-on-error=false"), shared.DiagnosticConflictingInput, "--continue-on-error")
	}
	return nil
}

func effectiveIntroductoryOfferWorkers(workers int, continueOnError bool) int {
	if !continueOnError {
		return 1
	}
	return workers
}

func validateIntroductoryOfferSingleModeFlags(d *shared.Deps, fs *flag.FlagSet, rejectConfirm bool) error {
	disallowed := []string{"all-territories", "territory", "dry-run", "continue-on-error", "workers", "app"}
	if rejectConfirm {
		disallowed = append(disallowed, "confirm")
	}
	for _, name := range disallowed {
		if shared.FlagProvided(fs, name) {
			return d.MissingUsageError(fmt.Sprintf("--%s requires --subscription-id", name))
		}
	}
	return nil
}

func validateIntroductoryOfferBulkTerritorySelector(d *shared.Deps, fs *flag.FlagSet, rawTerritory string, allTerritories bool) ([]string, error) {
	territoryProvided := shared.FlagProvided(fs, "territory")
	trimmed := strings.TrimSpace(rawTerritory)
	if territoryProvided && trimmed == "" {
		return nil, d.InvalidUsageError("invalid value for --territory: cannot be empty")
	}
	if territoryProvided && allTerritories {
		return nil, shared.WithDiagnostic(d.InvalidUsageError("exactly one of --territory or --all-territories is required"), shared.DiagnosticConflictingInput, "--all-territories")
	}
	if !territoryProvided && !allTerritories {
		return nil, d.MissingUsageError("exactly one of --territory or --all-territories is required")
	}
	if !territoryProvided {
		return nil, nil
	}
	parsed, err := shared.NormalizeASCTerritoryCSV(trimmed)
	if err != nil {
		return nil, d.UsageErr(shared.TerritoryFlagError("--territory", err))
	}
	territories := make([]string, 0, len(parsed))
	seen := make(map[string]struct{}, len(parsed))
	for _, t := range parsed {
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		territories = append(territories, t)
	}
	if len(territories) == 0 {
		return nil, d.InvalidUsageError("invalid value for --territory: cannot be empty")
	}
	return territories, nil
}

func runIntroductoryOfferBulkWork(
	ctx context.Context,
	count int,
	dryRun bool,
	continueOnError bool,
	workers int,
	shouldSkip func(idx int) bool,
	mutate func(idx int) error,
) introductoryOfferBulkResult {
	var res introductoryOfferBulkResult

	recordFailure := func(idx int, err error) {
		res.failures = append(res.failures, introductoryOfferBulkFailureItem{index: idx, err: err})
		res.refused = shared.KeepReadOnlyRefusal(res.refused, err)
		if res.firstFailure == nil {
			res.firstFailure = err
		}
		if isSubscriptionIntroductoryOfferRateLimited(err) {
			res.rateLimited++
		}
	}

	effectiveWorkers := effectiveIntroductoryOfferWorkers(workers, continueOnError)
	if dryRun || effectiveWorkers == 1 {
		for i := range count {
			if shouldSkip != nil && shouldSkip(i) {
				res.skipped = append(res.skipped, i)
				continue
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				recordFailure(i, ctxErr)
				res.operationErr = ctxErr
				break
			}
			if dryRun {
				res.succeeded++
				continue
			}
			err := mutate(i)
			if errors.Is(err, errIntroductoryOfferEnded) {
				res.skipped = append(res.skipped, i)
				continue
			}
			if err != nil {
				recordFailure(i, err)
				if ctxErr := ctx.Err(); ctxErr != nil {
					res.operationErr = ctxErr
					break
				}
				if !continueOnError {
					break
				}
				continue
			}
			res.succeeded++
		}
		return res
	}

	outcomes := make([]introductoryOfferWorkOutcome, count)
	workIndices := make([]int, 0, count)
	for i := range count {
		if shouldSkip != nil && shouldSkip(i) {
			outcomes[i] = introductoryOfferWorkOutcome{skipped: true}
			continue
		}
		workIndices = append(workIndices, i)
	}

	shared.RunBounded(len(workIndices), effectiveWorkers, func(pos int) {
		idx := workIndices[pos]
		switch ctxErr := ctx.Err(); {
		case ctxErr != nil:
			outcomes[idx] = introductoryOfferWorkOutcome{canceledBeforeStart: true, err: ctxErr, ctxErr: ctxErr}
		default:
			if err := mutate(idx); err != nil {
				outcomes[idx] = introductoryOfferWorkOutcome{skipped: errors.Is(err, errIntroductoryOfferEnded), err: err, ctxErr: ctx.Err()}
				return
			}
			outcomes[idx] = introductoryOfferWorkOutcome{succeeded: true}
		}
	})

	for i, o := range outcomes {
		switch {
		case o.skipped:
			res.skipped = append(res.skipped, i)
		case o.canceledBeforeStart:
			if res.operationErr == nil {
				recordFailure(i, o.err)
				res.operationErr = o.ctxErr
			}
		case o.err != nil:
			recordFailure(i, o.err)
			if o.ctxErr != nil && res.operationErr == nil {
				res.operationErr = o.ctxErr
			}
		case o.succeeded:
			res.succeeded++
		}
	}
	return res
}

func formatBulkIntroductoryOfferError(commandPrefix, singular, plural, retry string, jsonRecoveryHint shared.JSONHint, res introductoryOfferBulkResult) error {
	if res.operationErr != nil {
		err := fmt.Errorf("%s: operation stopped: %w", commandPrefix, res.operationErr)
		if res.refused != nil {
			return shared.NewReportedError(shared.NewErrorWithCause(err, res.refused))
		}
		return shared.NewReportedError(err)
	}
	failed := len(res.failures)
	if failed == 0 {
		return nil
	}
	cause := res.refused
	if cause == nil {
		cause = res.firstFailure
	}
	err := fmt.Errorf("%s: %d %s failed", commandPrefix, failed, pluralizeWord(failed, singular, plural))
	hint := ""
	switch {
	case res.rateLimited > 0:
		hint = fmt.Sprintf("App Store Connect rate-limited %d %s; %s", res.rateLimited, pluralizeWord(res.rateLimited, singular, plural), retry)
	case res.repeatWouldFail && res.refused == nil:
		hint = "Check the reported failures; " + retry
	}
	if hint != "" {
		hinted := &shared.HintedError{Err: err, Hint: hint}
		return shared.WithJSONRecoveryHint(shared.NewReportedError(shared.NewErrorWithCause(hinted, cause)), jsonRecoveryHint)
	}
	return shared.NewReportedError(shared.NewErrorWithCause(err, cause))
}

func pluralizeWord(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

func isSubscriptionIntroductoryOfferRateLimited(err error) bool {
	var statusErr interface{ HTTPStatusCode() int }
	return errors.As(err, &statusErr) && statusErr.HTTPStatusCode() == http.StatusTooManyRequests
}

// subscriptionOfferTerritories returns the ID of the availability that
// covers the plan and its territories. A MONTHLY plan has its own availability,
// which never includes the United States or Singapore.
func subscriptionOfferTerritories(ctx context.Context, d *shared.Deps, client *asc.Client, commandName, typedApp, subscriptionID string, planType asc.SubscriptionPlanType) (string, []string, error) {
	if planType == asc.SubscriptionPlanTypeMonthly {
		requestCtx, cancel := d.Timeout(ctx)
		plans, err := client.GetSubscriptionPlanAvailabilitiesForSubscription(requestCtx, subscriptionID)
		cancel()
		if err != nil {
			return "", nil, fmt.Errorf("%s: failed to fetch plan availabilities: %w", commandName, err)
		}
		plan, ok := findMonthlySubscriptionPlanAvailability(plans)
		if !ok {
			const hint = "Turn the monthly plan on first; see asc subscriptions pricing monthly-commitment enable --help."
			return "", nil, shared.WithRecoveryHints(shared.WithDiagnostic(
				shared.NewValidationError(fmt.Errorf("%s: subscription %q has no MONTHLY plan availability", commandName, subscriptionID)),
				shared.DiagnosticStateNotReady, "",
			), hint, hint)
		}
		territories, err := subscriptionPlanAvailabilityTerritories(ctx, d, client, plan.ID)
		if err != nil {
			return "", nil, fmt.Errorf("%s: failed to fetch MONTHLY plan territories: %w", commandName, err)
		}
		return strings.TrimSpace(plan.ID), territories, nil
	}

	availability, err := readSubscriptionAvailability(ctx, d, client, commandName, typedApp, subscriptionID)
	if err != nil {
		return "", nil, err
	}
	availabilityID := strings.TrimSpace(availability.Data.ID)
	if availabilityID == "" {
		return "", nil, fmt.Errorf("%s: subscription availability readback returned empty id", commandName)
	}
	territories, err := fetchIntroductoryOfferAvailabilityTerritories(ctx, d, client, availabilityID)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", commandName, err)
	}
	return availabilityID, territories, nil
}

// optionalSubscriptionAvailabilityID returns "" for a subscription without an availability.
func optionalSubscriptionAvailabilityID(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string) (string, error) {
	resp, err := shared.WaitOutRateLimit(ctx, func() (*asc.SubscriptionAvailabilityResponse, error) {
		requestCtx, cancel := d.Timeout(ctx)
		defer cancel()
		return client.GetSubscriptionAvailabilityForSubscription(requestCtx, subscriptionID)
	})
	if asc.IsMissingResourceOfType(err, "subscriptionAvailabilities") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Data.ID), nil
}

// createSubscriptionIntroductoryOffersInTerritories creates the offer in each
// selected territory, or in every availability territory when none is selected.
func createSubscriptionIntroductoryOffersInTerritories(
	ctx context.Context,
	d *shared.Deps,
	client *asc.Client,
	typedApp string,
	subscriptionID string,
	selected []string,
	attrs asc.SubscriptionIntroductoryOfferCreateAttributes,
	dryRun bool,
	continueOnError bool,
	workers int,
	output string,
	pretty bool,
) error {
	ctx = asc.WithBulkMutatingRequestLimit(ctx)

	availabilityID, planAvailabilityID, territories := "", "", selected
	if len(selected) == 0 || attrs.TargetSubscriptionPlanType == asc.SubscriptionPlanTypeMonthly {
		id, available, err := subscriptionOfferTerritories(ctx, d, client, "subscriptions introductory-offers create", typedApp, subscriptionID, attrs.TargetSubscriptionPlanType)
		if err != nil {
			return err
		}
		if len(selected) == 0 {
			availabilityID, territories = id, available
			if attrs.TargetSubscriptionPlanType == asc.SubscriptionPlanTypeMonthly {
				planAvailabilityID = id
				if availabilityID, err = optionalSubscriptionAvailabilityID(ctx, d, client, subscriptionID); err != nil {
					return fmt.Errorf("subscriptions introductory-offers create: failed to fetch subscription availability: %w", err)
				}
			}
		} else if missing := slices.DeleteFunc(slices.Clone(selected), func(territory string) bool { return slices.Contains(available, territory) }); len(missing) > 0 {
			return shared.WithDiagnostic(
				shared.NewValidationError(fmt.Errorf("subscriptions introductory-offers create: the MONTHLY plan is not available in %s; no offer was created", strings.Join(missing, ", "))),
				shared.DiagnosticInvalidInput, "--territory",
			)
		}
	}

	existing, err := fetchOverlappingIntroductoryOfferTerritories(ctx, d, client, subscriptionID, attrs)
	if err != nil {
		return fmt.Errorf("subscriptions introductory-offers create: %w", err)
	}

	res := runIntroductoryOfferBulkWork(
		ctx,
		len(territories),
		dryRun,
		continueOnError,
		workers,
		func(idx int) bool {
			_, ok := existing[territories[idx]]
			return ok
		},
		func(idx int) error {
			_, err := shared.WaitOutRateLimit(ctx, func() (*asc.SubscriptionIntroductoryOfferResponse, error) {
				createCtx, createCancel := d.Timeout(ctx)
				defer createCancel()
				return client.CreateSubscriptionIntroductoryOffer(createCtx, subscriptionID, attrs, territories[idx], "")
			})
			return err
		},
	)

	summary := &asc.SubscriptionIntroductoryOfferCreateSummary{
		SubscriptionID:     subscriptionID,
		AvailabilityID:     availabilityID,
		PlanAvailabilityID: planAvailabilityID,
		Territories:        selected,
		AllTerritories:     len(selected) == 0,
		DryRun:             dryRun,
		ContinueOnError:    continueOnError,
		Total:              len(territories),
		Created:            res.succeeded,
		Skipped:            len(res.skipped),
		Failed:             len(res.failures),
	}
	for _, idx := range res.skipped {
		summary.Skips = append(summary.Skips, asc.SubscriptionIntroductoryOfferCreateSummarySkip{
			Territory: territories[idx],
			Reason:    "an existing introductory offer in this territory blocks the new one",
		})
	}
	for _, failure := range res.failures {
		summary.Failures = append(summary.Failures, asc.SubscriptionIntroductoryOfferCreateSummaryFailure{
			Territory: territories[failure.index],
			Error:     failure.err.Error(),
		})
	}

	if err := d.PrintOutput(summary, output, pretty); err != nil {
		return err
	}
	return formatBulkIntroductoryOfferError(
		"subscriptions introductory-offers create",
		"territory",
		"territories",
		"rerun the same command later. Territories whose existing introductory offer overlaps the new one, or holds the one future slot, are skipped.",
		"Inspect the territory results. After rate limiting clears, repeat the same command to continue; territories with a blocking offer for the selected plan are skipped.",
		res,
	)
}

func executeBulkIntroductoryOfferUpdate(ctx context.Context, d *shared.Deps, opts introductoryOfferBulkUpdateOptions, attrs asc.SubscriptionIntroductoryOfferUpdateAttributes) error {
	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("subscriptions introductory-offers update: %w", err)
	}

	operationCtx, operationCancel := contextWithSubscriptionIntroductoryOfferCreateTimeout(ctx, d)
	defer operationCancel()
	operationCtx = shared.WithRateLimitWaits(asc.WithBulkMutatingRequestLimit(operationCtx), d)

	subID, err := resolveSubscriptionLookupIDWithTimeout(operationCtx, d, client, opts.appID, opts.subscriptionID)
	if err != nil {
		return err
	}

	targets, err := fetchIntroductoryOfferTargets(operationCtx, d, client, subID, opts.selectedTerritories)
	if err != nil {
		return fmt.Errorf("subscriptions introductory-offers update: %w", err)
	}

	ended := func(idx int) bool {
		return targets[idx].endDate != "" && targets[idx].endDate < shared.PricingDate(d.Now()).Format("2006-01-02")
	}
	res := runIntroductoryOfferBulkWork(
		operationCtx,
		len(targets),
		opts.dryRun,
		opts.continueOnError,
		opts.workers,
		ended,
		func(idx int) error {
			_, err := shared.WaitOutRateLimit(operationCtx, func() (*asc.SubscriptionIntroductoryOfferResponse, error) {
				if ended(idx) {
					return nil, errIntroductoryOfferEnded
				}
				reqCtx, reqCancel := d.Timeout(operationCtx)
				defer reqCancel()
				return client.UpdateSubscriptionIntroductoryOffer(reqCtx, targets[idx].offerID, attrs)
			})
			return err
		},
	)

	failures := buildIntroductoryOfferBulkFailures(targets, res.failures)
	summary := &asc.SubscriptionIntroductoryOfferUpdateSummary{
		SubscriptionID:  subID,
		Territories:     opts.selectedTerritories,
		AllTerritories:  opts.allTerritories,
		EndDate:         opts.endDate,
		DryRun:          opts.dryRun,
		ContinueOnError: opts.continueOnError,
		Total:           len(targets),
		Updated:         res.succeeded,
		Skipped:         len(res.skipped),
		Failed:          len(failures),
		Failures:        failures,
	}

	for _, idx := range res.skipped {
		summary.Skips = append(summary.Skips, asc.SubscriptionIntroductoryOfferBulkSkip{
			OfferID:   targets[idx].offerID,
			Territory: targets[idx].territory,
			Reason:    "the offer ended on " + targets[idx].endDate,
		})
	}

	if err := d.PrintOutput(summary, opts.output, opts.pretty); err != nil {
		return err
	}
	return formatBulkIntroductoryOfferError(
		"subscriptions introductory-offers update",
		"offer",
		"offers",
		"rerun the same command later.",
		"Inspect the offer results. After rate limiting clears, repeat the same bulk command to retry failed offers.",
		res,
	)
}

func executeBulkIntroductoryOfferDelete(ctx context.Context, d *shared.Deps, opts introductoryOfferBulkDeleteOptions) error {
	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("subscriptions introductory-offers delete: %w", err)
	}

	operationCtx, operationCancel := contextWithSubscriptionIntroductoryOfferCreateTimeout(ctx, d)
	defer operationCancel()
	operationCtx = shared.WithRateLimitWaits(asc.WithBulkMutatingRequestLimit(operationCtx), d)

	subID, err := resolveSubscriptionLookupIDWithTimeout(operationCtx, d, client, opts.appID, opts.subscriptionID)
	if err != nil {
		return err
	}

	targets, err := fetchIntroductoryOfferTargets(operationCtx, d, client, subID, opts.selectedTerritories)
	if err != nil {
		return fmt.Errorf("subscriptions introductory-offers delete: %w", err)
	}

	gone := make([]bool, len(targets))
	res := runIntroductoryOfferBulkWork(
		operationCtx,
		len(targets),
		opts.dryRun,
		opts.continueOnError,
		opts.workers,
		nil,
		func(idx int) error {
			_, err := shared.WaitOutRateLimit(operationCtx, func() (struct{}, error) {
				reqCtx, reqCancel := d.Timeout(operationCtx)
				defer reqCancel()
				return struct{}{}, client.DeleteSubscriptionIntroductoryOffer(reqCtx, targets[idx].offerID)
			})
			gone[idx] = err == nil || asc.IsNotFound(err)
			return err
		},
	)
	var remaining []string
	for idx, target := range targets {
		if !opts.dryRun && !gone[idx] && target.territory != "" && !slices.Contains(remaining, target.territory) {
			remaining = append(remaining, target.territory)
		}
	}
	byTerritory := len(opts.selectedTerritories) > 0
	unknown := slices.ContainsFunc(res.failures, func(item introductoryOfferBulkFailureItem) bool { return bulkDeleteOutcomeUnknown(item.err) })
	retry, jsonRetry := bulkDeleteRetry(byTerritory, remaining, res.rateLimited > 0, unknown, "`asc subscriptions offers introductory list --subscription-id SUB_ID --include territory --paginate --output json`")
	res.repeatWouldFail = byTerritory && len(remaining) > 0

	failures := buildIntroductoryOfferBulkFailures(targets, res.failures)
	summary := &asc.SubscriptionIntroductoryOfferDeleteSummary{
		SubscriptionID:  subID,
		Territories:     opts.selectedTerritories,
		AllTerritories:  opts.allTerritories,
		DryRun:          opts.dryRun,
		ContinueOnError: opts.continueOnError,
		Total:           len(targets),
		Deleted:         res.succeeded,
		Failed:          len(failures),
		Failures:        failures,

		RemainingTerritories: remaining,
	}

	if err := d.PrintOutput(summary, opts.output, opts.pretty); err != nil {
		return err
	}
	return formatBulkIntroductoryOfferError(
		"subscriptions introductory-offers delete",
		"offer",
		"offers",
		retry,
		jsonRetry,
		res,
	)
}

func buildIntroductoryOfferBulkFailures(targets []introductoryOfferTarget, items []introductoryOfferBulkFailureItem) []asc.SubscriptionIntroductoryOfferBulkFailure {
	if len(items) == 0 {
		return nil
	}
	failures := make([]asc.SubscriptionIntroductoryOfferBulkFailure, 0, len(items))
	for _, item := range items {
		target := targets[item.index]
		failures = append(failures, asc.SubscriptionIntroductoryOfferBulkFailure{
			OfferID:   target.offerID,
			Territory: target.territory,
			Error:     item.err.Error(),
		})
	}
	return failures
}

func fetchIntroductoryOfferAvailabilityTerritories(ctx context.Context, d *shared.Deps, client *asc.Client, availabilityID string) ([]string, error) {
	fetchPage := func(option asc.SubscriptionAvailabilityTerritoriesOption) (*asc.TerritoriesResponse, error) {
		return shared.WaitOutRateLimit(ctx, func() (*asc.TerritoriesResponse, error) {
			pageCtx, pageCancel := d.Timeout(ctx)
			defer pageCancel()
			return client.GetSubscriptionAvailabilityAvailableTerritories(pageCtx, availabilityID, option)
		})
	}
	firstPage, err := fetchPage(asc.Limit[asc.SubscriptionAvailabilityTerritoriesOption](200))
	if err != nil {
		return nil, fmt.Errorf("failed to fetch subscription availability territories: %w", err)
	}

	var count priceCollectionCount
	if err := checkPriceCollectionPage(&count, firstPage, "availability territory", asc.ResourceTypeTerritories); err != nil {
		return nil, err
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		page, err := fetchPage(asc.NextURL[asc.SubscriptionAvailabilityTerritoriesOption](nextURL))
		if err != nil {
			return nil, err
		}
		return page, checkPriceCollectionPage(&count, page, "availability territory", asc.ResourceTypeTerritories)
	})
	if err != nil {
		return nil, fmt.Errorf("paginate subscription availability territories: %w", err)
	}

	typed, ok := allPages.(*asc.TerritoriesResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected subscription availability territories response type %T", allPages)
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
	return territories, nil
}

func fetchAllSubscriptionIntroductoryOffers(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string) ([]asc.Resource[asc.SubscriptionIntroductoryOfferAttributes], error) {
	fetchPage := func(options ...asc.SubscriptionIntroductoryOffersOption) (*asc.SubscriptionIntroductoryOffersResponse, error) {
		return shared.WaitOutRateLimit(ctx, func() (*asc.SubscriptionIntroductoryOffersResponse, error) {
			pageCtx, pageCancel := d.Timeout(ctx)
			defer pageCancel()
			return client.GetSubscriptionIntroductoryOffers(pageCtx, subscriptionID, options...)
		})
	}
	firstPage, err := fetchPage(
		asc.Limit[asc.SubscriptionIntroductoryOffersOption](200),
		asc.WithSubscriptionIntroductoryOffersInclude([]string{"territory"}),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch existing introductory offers: %w", err)
	}

	allPages, err := asc.PaginateAll(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return fetchPage(asc.NextURL[asc.SubscriptionIntroductoryOffersOption](nextURL))
	})
	if err != nil {
		return nil, fmt.Errorf("paginate existing introductory offers: %w", err)
	}

	typed, ok := allPages.(*asc.SubscriptionIntroductoryOffersResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected introductory offers response type %T", allPages)
	}
	return typed.Data, nil
}

// fetchOverlappingIntroductoryOfferTerritories maps each territory to the
// existing offers for the same plan that block the new offer. Apple allows one
// current and one future introductory offer per storefront, so an offer that
// ends before the new one starts does not block it unless both start after
// today, the Pacific pricing date. Dates are inclusive; a missing start means
// already started and a missing end means open-ended.
func fetchOverlappingIntroductoryOfferTerritories(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string, attrs asc.SubscriptionIntroductoryOfferCreateAttributes) (map[string][]string, error) {
	offers, err := fetchAllSubscriptionIntroductoryOffers(ctx, d, client, subscriptionID)
	if err != nil {
		return nil, err
	}

	today := shared.PricingDate(d.Now()).Format("2006-01-02")
	newStart := attrs.StartDate
	if newStart == "" {
		newStart = today
	}
	existing := make(map[string][]string, len(offers))
	for _, offer := range offers {
		existingPlanType := offer.Attributes.TargetSubscriptionPlanType
		if attrs.TargetSubscriptionPlanType != "" && existingPlanType != "" && existingPlanType != attrs.TargetSubscriptionPlanType {
			continue
		}
		start, end := offer.Attributes.StartDate, offer.Attributes.EndDate
		bothFuture := start > today && newStart > today
		if !bothFuture && end != "" && end < newStart {
			continue
		}
		if !bothFuture && start != "" && attrs.EndDate != "" && start > attrs.EndDate {
			continue
		}
		territoryID := introductoryOfferTerritoryID(offer)
		if territoryID == "" {
			continue
		}
		existing[territoryID] = append(existing[territoryID], offer.ID)
	}
	return existing, nil
}

func fetchIntroductoryOfferTargets(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string, selectedTerritories []string) ([]introductoryOfferTarget, error) {
	offers, err := fetchAllSubscriptionIntroductoryOffers(ctx, d, client, subscriptionID)
	if err != nil {
		return nil, err
	}

	var filterSet map[string]struct{}
	var matched map[string]struct{}
	if len(selectedTerritories) > 0 {
		filterSet = make(map[string]struct{}, len(selectedTerritories))
		matched = make(map[string]struct{}, len(selectedTerritories))
		for _, t := range selectedTerritories {
			filterSet[t] = struct{}{}
		}
	}

	targets := make([]introductoryOfferTarget, 0, len(offers))
	for _, offer := range offers {
		terr := introductoryOfferTerritoryID(offer)
		if filterSet != nil {
			if _, ok := filterSet[terr]; !ok {
				continue
			}
			matched[terr] = struct{}{}
		}
		targets = append(targets, introductoryOfferTarget{
			offerID:   offer.ID,
			territory: terr,
			endDate:   offer.Attributes.EndDate,
		})
	}
	if len(selectedTerritories) > 0 {
		missing := make([]string, 0)
		for _, t := range selectedTerritories {
			if _, ok := matched[t]; !ok {
				missing = append(missing, t)
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("introductory offer not found for territories: %s", strings.Join(missing, ", "))
		}
	}
	return targets, nil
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

	// ASC omits territory relationships from some introductory offer lists,
	// while the opaque offer ID encodes the App Store territory code under "i".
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
