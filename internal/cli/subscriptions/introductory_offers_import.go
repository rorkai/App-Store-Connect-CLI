package subscriptions

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newSubscriptionsIntroductoryOffersImportCommand returns the introductory offers import subcommand.
func newSubscriptionsIntroductoryOffersImportCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("introductory-offers import", flag.ExitOnError)

	subscriptionID := shared.BindResourceIDFlag(fs, "subscription-id", "subscriptions", "Subscription ID, product ID, or exact current name")
	appID := addSubscriptionLookupAppFlag(fs)
	inputPath := fs.String("input", "", "Input CSV file path (required)")
	offerDuration := fs.String("offer-duration", "", "Default offer duration")
	offerMode := fs.String("offer-mode", "", "Default offer mode")
	numberOfPeriods := fs.Int("number-of-periods", 0, "Default number of periods")
	startDate := fs.String("start-date", "", "Default start date (YYYY-MM-DD)")
	endDate := fs.String("end-date", "", "Default end date (YYYY-MM-DD)")
	targetPlanType := d.BindTargetSubscriptionPlanTypeFlag(fs)
	dryRun := fs.Bool("dry-run", false, "Read the subscription's existing offers, validate input against them, and print the summary without writing anything")
	confirm := fs.Bool("confirm", false, "Confirm creating introductory offers (required unless --dry-run)")
	continueOnError := fs.Bool("continue-on-error", true, "Continue with the remaining rows when creating an offer fails; rows that overlap existing offers stop the import before any offer is created")
	workers := fs.Int("workers", defaultEqualizeWorkers, fmt.Sprintf("Number of concurrent API requests (1-%d; runs sequentially with --continue-on-error=false)", asc.BulkMutatingRequestLimit))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "import",
		ShortUsage: "asc subscriptions introductory-offers import --subscription-id \"SUB_ID\" --input \"./offers.csv\" [flags]",
		ShortHelp:  "Import introductory offers from a CSV file.",
		LongHelp: `Import introductory offers from a CSV file.

CSV is UTF-8 with a required header row.

Required column:
  territory

Optional columns:
  offer_mode, offer_duration, number_of_periods, start_date, end_date, price_point_id,
  target_subscription_plan_type

price_point_id is required in rows with a paid offer mode.

Header aliases:
  price_point -> price_point_id

Territory values:
  3-letter ASC territory IDs, 2-letter country codes, and English territory names

Precedence:
  Row values override command-level defaults.
  target_subscription_plan_type falls back to UPFRONT when neither sets it.

Examples:
  asc subscriptions introductory-offers import --subscription-id "SUB_ID" --input "./offers.csv" --confirm
  asc subscriptions introductory-offers import --subscription-id "SUB_ID" --input "./offers.csv" --offer-duration ONE_WEEK --offer-mode FREE_TRIAL --number-of-periods 1 --confirm
  asc subscriptions introductory-offers import --subscription-id "SUB_ID" --input "./offers.csv" --dry-run --offer-duration ONE_WEEK --offer-mode FREE_TRIAL --number-of-periods 1`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if strings.TrimSpace(*subscriptionID) == "" {
				return d.RequiredFlag("--subscription-id")
			}
			if strings.TrimSpace(*inputPath) == "" {
				return d.RequiredFlagError("--input", "--input is required; for the same free trial in every territory, use asc subscriptions offers introductory create --all-territories instead of a file")
			}
			normalizedOfferDuration := ""
			if strings.TrimSpace(*offerDuration) != "" {
				duration, err := normalizeSubscriptionOfferDuration(*offerDuration)
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return shared.HelpErrorFor(err)
				}
				normalizedOfferDuration = string(duration)
			}
			normalizedOfferMode := ""
			if strings.TrimSpace(*offerMode) != "" {
				mode, err := normalizeSubscriptionOfferMode(*offerMode)
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return shared.HelpErrorFor(err)
				}
				normalizedOfferMode = string(mode)
			}
			if *numberOfPeriods < 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --number-of-periods must be greater than or equal to 0")
				return flag.ErrHelp
			}
			normalizedStartDate := ""
			if strings.TrimSpace(*startDate) != "" {
				date, err := shared.NormalizeDate(*startDate, "--start-date")
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return flag.ErrHelp
				}
				normalizedStartDate = date
			}
			normalizedEndDate := ""
			if strings.TrimSpace(*endDate) != "" {
				date, err := shared.NormalizeDate(*endDate, "--end-date")
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err.Error())
					return flag.ErrHelp
				}
				normalizedEndDate = date
			}
			normalizedPlanType, err := targetPlanType()
			if err != nil {
				return err
			}
			if err := validateBulkWorkers(d, fs, *workers, *continueOnError); err != nil {
				return err
			}
			if err := d.RequireConfirmUnlessDryRun(*dryRun, *confirm); err != nil {
				return err
			}
			rows, err := readSubscriptionIntroductoryOffersImportCSV(d, *inputPath)
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers import: %w", err)
			}
			defaults := buildSubscriptionIntroductoryOfferImportDefaults(
				normalizedOfferDuration,
				normalizedOfferMode,
				*numberOfPeriods,
				normalizedStartDate,
				normalizedEndDate,
				normalizedPlanType,
			)
			resolvedRows, err := resolveSubscriptionIntroductoryOfferImportRows(d, rows, defaults)
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers import: %w", err)
			}
			summary := &subscriptionIntroductoryOfferImportSummary{
				SubscriptionID:  strings.TrimSpace(*subscriptionID),
				InputFile:       filepath.Clean(strings.TrimSpace(*inputPath)),
				DryRun:          *dryRun,
				ContinueOnError: *continueOnError,
				Total:           len(resolvedRows),
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers import: %w", err)
			}

			ctx = shared.WithRateLimitWaits(ctx, d)
			summary.SubscriptionID, err = shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (string, error) {
				return resolveSubscriptionLookupID(requestCtx, d, client, *appID, summary.SubscriptionID)
			})
			if err != nil {
				return err
			}
			stateIndex, err := fetchSubscriptionIntroductoryOfferImportState(ctx, d, client, summary.SubscriptionID)
			if err != nil {
				return fmt.Errorf("subscriptions introductory-offers import: fetch existing offers: %w", err)
			}

			// Check each row against the existing offers and the earlier rows, which
			// the import creates first.
			overlaps := make(map[int][]subscriptionIntroductoryOfferImportResolvedRow)
			precheck := &subscriptionIntroductoryOfferImportStateIndex{offers: slices.Clone(stateIndex.offers), now: stateIndex.now}
			today := shared.PricingDate(stateIndex.now).Format(equalizeDateLayout)
			for i, row := range resolvedRows {
				if row.endDate != "" && row.endDate <= today && !precheck.matches(row) {
					return fmt.Errorf("subscriptions introductory-offers import: %w", d.UsageErr(fmt.Errorf("row %d: end date %s must be after today, %s in US Pacific time", row.row, row.endDate, today)))
				}
				if existing := precheck.overlapping(row); len(existing) > 0 {
					overlaps[i] = existing
				} else if !precheck.matches(row) {
					precheck.add(row)
				}
			}
			overlapErr := subscriptionIntroductoryOfferImportOverlapError(summary.SubscriptionID, stateIndex.offers, resolvedRows, overlaps, today)

			if *dryRun {
				for i, row := range resolvedRows {
					item := subscriptionIntroductoryOfferImportResultItem{
						Row:             row.row,
						Territory:       row.territory,
						OfferMode:       row.offerMode,
						OfferDuration:   row.offerDuration,
						NumberOfPeriods: row.numberOfPeriods,
						StartDate:       row.startDate,
						EndDate:         row.endDate,
						PricePointID:    row.pricePointID,
						TargetPlanType:  string(row.planType),
						Status:          "planned",
					}
					if existing, ok := overlaps[i]; ok {
						item.Status = "conflict"
						item.Error = "overlaps " + describeSubscriptionIntroductoryOfferImportOverlaps(existing)
						if slices.ContainsFunc(existing, func(offer subscriptionIntroductoryOfferImportResolvedRow) bool {
							return bothFutureOffers(offer, row, today)
						}) {
							item.Error = "conflicts with " + describeSubscriptionIntroductoryOfferImportOverlaps(existing) + "; only one future offer is allowed per territory"
						}
						summary.Failed++
					} else if stateIndex.matches(row) {
						item.Status = string(reconciledMutationSkipped)
						summary.Skipped++
					} else {
						summary.Created++
						stateIndex.add(row)
					}
					summary.Results = append(summary.Results, item)
				}
				if err := d.PrintOutputWithRenderers(
					summary,
					*output.Output,
					*output.Pretty,
					func() error { return renderSubscriptionIntroductoryOfferImportSummary(d, summary, false) },
					func() error { return renderSubscriptionIntroductoryOfferImportSummary(d, summary, true) },
				); err != nil {
					return err
				}
				return shared.NewReportedError(overlapErr)
			}
			if overlapErr != nil {
				return overlapErr
			}

			bulkWriteCtx := asc.WithBulkMutatingRequestLimit(ctx)
			writeRow := func(row subscriptionIntroductoryOfferImportResolvedRow) (reconciledMutationStatus, error) {
				if stateIndex.matches(row) {
					return reconciledMutationSkipped, nil
				}
				if err := stateIndex.unresolvedErr(row); err != nil {
					return "", err
				}
				attrs := asc.SubscriptionIntroductoryOfferCreateAttributes{
					Duration:                   asc.SubscriptionOfferDuration(row.offerDuration),
					OfferMode:                  asc.SubscriptionOfferMode(row.offerMode),
					NumberOfPeriods:            row.numberOfPeriods,
					TargetSubscriptionPlanType: row.planType,
				}
				if row.startDate != "" {
					attrs.StartDate = row.startDate
				}
				if row.endDate != "" {
					attrs.EndDate = row.endDate
				}
				status, rowErr := runReconciledMutation(
					bulkWriteCtx,
					d,
					func(readbackCtx context.Context) (bool, error) {
						refreshed, err := fetchSubscriptionIntroductoryOfferImportState(readbackCtx, d, client, summary.SubscriptionID)
						if err != nil {
							return false, err
						}
						matched := refreshed.matches(row)
						stateIndex.merge(refreshed)
						return matched, nil
					},
					func(mutationCtx context.Context) error {
						_, err := client.CreateSubscriptionIntroductoryOffer(mutationCtx, summary.SubscriptionID, attrs, row.territory, row.pricePointID)
						return err
					},
				)
				if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](rowErr); unknown {
					err := fmt.Errorf("could not confirm whether App Store Connect created the offer; check asc subscriptions offers introductory list --subscription-id %s --territory %s before rerunning the import, which skips offers that already exist: %w", summary.SubscriptionID, row.territory, rowErr)
					stateIndex.addUnresolved(row, err)
					return "", err
				}
				if rowErr != nil {
					return "", rowErr
				}
				if status != reconciledMutationSkipped {
					stateIndex.add(row)
				}
				return status, nil
			}

			recordSuccess := func(row subscriptionIntroductoryOfferImportResolvedRow, status reconciledMutationStatus) {
				summary.Results = append(summary.Results, subscriptionIntroductoryOfferImportResultItem{
					Row:             row.row,
					Territory:       row.territory,
					OfferMode:       row.offerMode,
					OfferDuration:   row.offerDuration,
					NumberOfPeriods: row.numberOfPeriods,
					StartDate:       row.startDate,
					EndDate:         row.endDate,
					PricePointID:    row.pricePointID,
					TargetPlanType:  string(row.planType),
					Status:          string(status),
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

			if !*continueOnError || *workers <= 1 {
				for _, row := range resolvedRows {
					status, rowErr := writeRow(row)
					if rowErr != nil {
						appendSubscriptionIntroductoryOfferImportFailure(summary, row, rowErr)
						if !*continueOnError {
							break
						}
						continue
					}
					recordSuccess(row, status)
				}
			} else {
				type rowOutcome struct {
					status reconciledMutationStatus
					err    error
				}
				outcomes := make([]rowOutcome, len(resolvedRows))
				groupIndex := make(map[subscriptionIntroductoryOfferImportWriteKey]int)
				var pendingGroups [][]int
				for i, row := range resolvedRows {
					key := subscriptionIntroductoryOfferImportWriteKey{
						territory: strings.ToUpper(strings.TrimSpace(row.territory)),
						planType:  row.planType,
					}
					pos, ok := groupIndex[key]
					if !ok {
						pos = len(pendingGroups)
						groupIndex[key] = pos
						pendingGroups = append(pendingGroups, nil)
					}
					pendingGroups[pos] = append(pendingGroups[pos], i)
				}
				shared.RunBounded(len(pendingGroups), *workers, func(pos int) {
					for _, idx := range pendingGroups[pos] {
						status, rowErr := writeRow(resolvedRows[idx])
						outcomes[idx] = rowOutcome{status: status, err: rowErr}
					}
				})
				for i, row := range resolvedRows {
					if outcomes[i].err != nil {
						appendSubscriptionIntroductoryOfferImportFailure(summary, row, outcomes[i].err)
						continue
					}
					recordSuccess(row, outcomes[i].status)
				}
			}

			if summary.Failed > 0 {
				artifactPath, artifactErr := writeSubscriptionIntroductoryOfferImportFailureArtifact(d, summary)
				if artifactErr != nil {
					summary.FailureArtifactError = artifactErr.Error()
				} else {
					summary.FailureArtifactPath = artifactPath
				}
			}

			if err := d.PrintOutputWithRenderers(
				summary,
				*output.Output,
				*output.Pretty,
				func() error { return renderSubscriptionIntroductoryOfferImportSummary(d, summary, false) },
				func() error { return renderSubscriptionIntroductoryOfferImportSummary(d, summary, true) },
			); err != nil {
				return err
			}
			if summary.Failed > 0 {
				rowErr := fmt.Errorf("subscriptions introductory-offers import: %d row(s) failed", summary.Failed)
				if summary.FailureArtifactError != "" {
					rowErr = errors.Join(rowErr, fmt.Errorf("write failure artifact: %s", summary.FailureArtifactError))
				}
				return shared.NewReportedError(shared.NewBatchWriteError(rowErr.Error(), cmp.Or(summary.refused, summary.firstCause)))
			}
			return nil
		},
	}
}

type subscriptionIntroductoryOfferImportSummary struct {
	SubscriptionID       string                                              `json:"subscriptionId"`
	InputFile            string                                              `json:"inputFile"`
	DryRun               bool                                                `json:"dryRun"`
	ContinueOnError      bool                                                `json:"continueOnError"`
	Total                int                                                 `json:"total"`
	Created              int                                                 `json:"created"`
	Skipped              int                                                 `json:"skipped,omitempty"`
	Reconciled           int                                                 `json:"reconciled,omitempty"`
	Failed               int                                                 `json:"failed"`
	Failures             []subscriptionIntroductoryOfferImportSummaryFailure `json:"failures,omitempty"`
	FailureArtifactPath  string                                              `json:"failureArtifactPath,omitempty"`
	FailureArtifactError string                                              `json:"failureArtifactError,omitempty"`
	Results              []subscriptionIntroductoryOfferImportResultItem     `json:"results,omitempty"`

	refused    error
	firstCause error
}

type subscriptionIntroductoryOfferImportSummaryFailure struct {
	Row       int    `json:"row"`
	Territory string `json:"territory,omitempty"`
	Error     string `json:"error"`
}

type subscriptionIntroductoryOfferImportResultItem struct {
	Row             int    `json:"row"`
	Territory       string `json:"territory,omitempty"`
	OfferMode       string `json:"offerMode,omitempty"`
	OfferDuration   string `json:"offerDuration,omitempty"`
	NumberOfPeriods int    `json:"numberOfPeriods"`
	StartDate       string `json:"startDate,omitempty"`
	EndDate         string `json:"endDate,omitempty"`
	PricePointID    string `json:"pricePointId,omitempty"`
	TargetPlanType  string `json:"targetSubscriptionPlanType"`
	Status          string `json:"status"`
	Error           string `json:"error,omitempty"`
}

type subscriptionIntroductoryOfferImportWriteKey struct {
	territory string
	planType  asc.SubscriptionPlanType
}

type subscriptionIntroductoryOfferImportStateIndex struct {
	mu     sync.RWMutex
	offers []subscriptionIntroductoryOfferImportResolvedRow
	now    time.Time
	// unresolved holds creates whose outcome stayed unknown, so an identical
	// later row fails with the same error instead of sending the create again.
	unresolved []subscriptionIntroductoryOfferImportUnresolved
}

type subscriptionIntroductoryOfferImportUnresolved struct {
	row subscriptionIntroductoryOfferImportResolvedRow
	err error
}

type subscriptionIntroductoryOfferImportFailureArtifact struct {
	SchemaVersion  int                                             `json:"schemaVersion"`
	Command        string                                          `json:"command"`
	SubscriptionID string                                          `json:"subscriptionId"`
	InputFile      string                                          `json:"inputFile"`
	Failed         int                                             `json:"failed"`
	GeneratedAt    string                                          `json:"generatedAt"`
	Results        []subscriptionIntroductoryOfferImportResultItem `json:"results"`
}

func renderSubscriptionIntroductoryOfferImportSummary(d *shared.Deps, summary *subscriptionIntroductoryOfferImportSummary, markdown bool) error {
	if summary == nil {
		return fmt.Errorf("summary is nil")
	}

	render := asc.RenderTableTo
	if markdown {
		render = asc.MarkdownTables()
	}

	render(
		d.IO.Out,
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
			summary.FailureArtifactPath,
			summary.FailureArtifactError,
		}},
	)

	if len(summary.Failures) > 0 {
		rows := make([][]string, 0, len(summary.Failures))
		for _, failure := range summary.Failures {
			rows = append(rows, []string{
				fmt.Sprintf("%d", failure.Row),
				failure.Territory,
				failure.Error,
			})
		}
		render(d.IO.Out, []string{"Row", "Territory", "Error"}, rows)
	}

	return nil
}

func appendSubscriptionIntroductoryOfferImportFailure(summary *subscriptionIntroductoryOfferImportSummary, row subscriptionIntroductoryOfferImportResolvedRow, err error) {
	if summary == nil || err == nil {
		return
	}
	summary.Failed++
	summary.refused = shared.KeepReadOnlyRefusal(summary.refused, err)
	if summary.firstCause == nil {
		summary.firstCause = err
	}
	if _, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err); unknown {
		if _, already := errors.AsType[*shared.MutationOutcomeUnknownError](summary.firstCause); !already {
			summary.firstCause = &shared.MutationOutcomeUnknownError{Err: summary.firstCause}
		}
	}
	summary.Failures = append(summary.Failures, subscriptionIntroductoryOfferImportSummaryFailure{
		Row:       row.row,
		Territory: row.territory,
		Error:     err.Error(),
	})
	summary.Results = append(summary.Results, subscriptionIntroductoryOfferImportResultItem{
		Row:             row.row,
		Territory:       row.territory,
		OfferMode:       row.offerMode,
		OfferDuration:   row.offerDuration,
		NumberOfPeriods: row.numberOfPeriods,
		StartDate:       row.startDate,
		EndDate:         row.endDate,
		PricePointID:    row.pricePointID,
		TargetPlanType:  string(row.planType),
		Status:          "failed",
		Error:           err.Error(),
	})
}

func fetchSubscriptionIntroductoryOfferImportState(ctx context.Context, d *shared.Deps, client *asc.Client, subscriptionID string) (*subscriptionIntroductoryOfferImportStateIndex, error) {
	query := url.Values{
		"fields[subscriptionIntroductoryOffers]": []string{"startDate,endDate,duration,offerMode,numberOfPeriods,targetSubscriptionPlanType,territory,subscriptionPricePoint"},
		"include":                                []string{"territory,subscriptionPricePoint"},
		"limit":                                  []string{"200"},
	}
	fetchPage := func(nextURL string) (*asc.SubscriptionIntroductoryOffersResponse, error) {
		if nextURL != "" {
			mergedNext, err := mergeSubscriptionPricesNextQuery(nextURL, query)
			if err != nil {
				return nil, err
			}
			return shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionIntroductoryOffersResponse, error) {
				return client.GetSubscriptionIntroductoryOffers(requestCtx, subscriptionID, asc.NextURL[asc.SubscriptionIntroductoryOffersOption](mergedNext))
			})
		}
		return shared.ReadWaitingOutRateLimit(ctx, d, func(requestCtx context.Context) (*asc.SubscriptionIntroductoryOffersResponse, error) {
			return client.GetSubscriptionIntroductoryOffers(
				requestCtx,
				subscriptionID,
				asc.Limit[asc.SubscriptionIntroductoryOffersOption](200),
				asc.WithSubscriptionIntroductoryOffersFields([]string{"startDate", "endDate", "duration", "offerMode", "numberOfPeriods", "targetSubscriptionPlanType", "territory", "subscriptionPricePoint"}),
				asc.WithSubscriptionIntroductoryOffersInclude([]string{"territory", "subscriptionPricePoint"}),
			)
		})
	}

	firstPage, err := fetchPage("")
	if err != nil {
		return nil, err
	}
	index := &subscriptionIntroductoryOfferImportStateIndex{}
	err = asc.PaginateEach(ctx, firstPage, func(_ context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return fetchPage(nextURL)
	}, func(page asc.PaginatedResponse) error {
		offers, ok := page.(*asc.SubscriptionIntroductoryOffersResponse)
		if !ok {
			return fmt.Errorf("unexpected introductory offers response type %T", page)
		}
		for _, offer := range offers.Data {
			attrs := offer.Attributes
			index.offers = append(index.offers, subscriptionIntroductoryOfferImportResolvedRow{
				offerID:         offer.ID,
				territory:       introductoryOfferTerritoryID(offer),
				offerMode:       string(attrs.OfferMode),
				offerDuration:   string(attrs.Duration),
				numberOfPeriods: attrs.NumberOfPeriods,
				startDate:       strings.TrimSpace(attrs.StartDate),
				endDate:         strings.TrimSpace(attrs.EndDate),
				pricePointID:    extractResourceRelationshipID(offer.Relationships, "subscriptionPricePoint"),
				planType:        attrs.TargetSubscriptionPlanType,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	index.now = d.Now()
	return index, nil
}

func (index *subscriptionIntroductoryOfferImportStateIndex) merge(refreshed *subscriptionIntroductoryOfferImportStateIndex) {
	if index == nil || refreshed == nil {
		return
	}
	refreshed.mu.RLock()
	incoming := append([]subscriptionIntroductoryOfferImportResolvedRow(nil), refreshed.offers...)
	refreshedNow := refreshed.now
	refreshed.mu.RUnlock()

	index.mu.Lock()
	defer index.mu.Unlock()
	existing := make(map[subscriptionIntroductoryOfferImportResolvedRow]struct{}, len(index.offers))
	for _, offer := range index.offers {
		existing[offer] = struct{}{}
	}
	for _, offer := range incoming {
		if _, ok := existing[offer]; ok {
			continue
		}
		existing[offer] = struct{}{}
		index.offers = append(index.offers, offer)
	}
	if refreshedNow.After(index.now) {
		index.now = refreshedNow
	}
}

func (index *subscriptionIntroductoryOfferImportStateIndex) matches(target subscriptionIntroductoryOfferImportResolvedRow) bool {
	if index == nil {
		return false
	}
	index.mu.RLock()
	defer index.mu.RUnlock()
	return index.matchesLocked(target)
}

func (index *subscriptionIntroductoryOfferImportStateIndex) matchesLocked(target subscriptionIntroductoryOfferImportResolvedRow) bool {
	for _, offer := range index.offers {
		if index.sameOfferLocked(offer, target) {
			return true
		}
	}
	return false
}

func (index *subscriptionIntroductoryOfferImportStateIndex) sameOfferLocked(offer, target subscriptionIntroductoryOfferImportResolvedRow) bool {
	return strings.EqualFold(offer.territory, target.territory) &&
		offer.pricePointID == target.pricePointID &&
		offer.planType == target.planType &&
		offer.offerDuration == target.offerDuration &&
		offer.offerMode == target.offerMode &&
		offer.numberOfPeriods == target.numberOfPeriods &&
		introductoryOfferStartDateMatches(offer.startDate, target.startDate, index.now) &&
		offer.endDate == target.endDate
}

func (index *subscriptionIntroductoryOfferImportStateIndex) addUnresolved(target subscriptionIntroductoryOfferImportResolvedRow, err error) {
	index.mu.Lock()
	defer index.mu.Unlock()
	index.unresolved = append(index.unresolved, subscriptionIntroductoryOfferImportUnresolved{row: index.withStartDateLocked(target), err: err})
}

func (index *subscriptionIntroductoryOfferImportStateIndex) unresolvedErr(target subscriptionIntroductoryOfferImportResolvedRow) error {
	index.mu.RLock()
	defer index.mu.RUnlock()
	for _, unresolved := range index.unresolved {
		if index.sameOfferLocked(unresolved.row, target) {
			return unresolved.err
		}
	}
	return nil
}

// overlapping returns the existing offers in the target's territory and plan
// whose dates overlap the target's, which App Store Connect refuses to create
// alongside it. An exact match is not an overlap, because the import skips it.
// A missing end date runs indefinitely, and an end date on or before the other
// offer's start date does not overlap it. Two offers that both start after
// today always conflict, because Apple allows one future offer per storefront.
func (index *subscriptionIntroductoryOfferImportStateIndex) overlapping(target subscriptionIntroductoryOfferImportResolvedRow) []subscriptionIntroductoryOfferImportResolvedRow {
	if index == nil {
		return nil
	}
	index.mu.RLock()
	defer index.mu.RUnlock()
	if index.matchesLocked(target) {
		return nil
	}
	var overlapping []subscriptionIntroductoryOfferImportResolvedRow
	today := shared.PricingDate(index.now).Format(equalizeDateLayout)
	start := strings.TrimSpace(target.startDate)
	if start == "" {
		start = today
	}
	for _, offer := range index.offers {
		if !strings.EqualFold(offer.territory, target.territory) {
			continue
		}
		if offer.planType != "" && target.planType != "" && offer.planType != target.planType {
			continue
		}
		if bothFutureOffers(offer, target, today) {
			overlapping = append(overlapping, offer)
			continue
		}
		if offer.endDate != "" && offer.endDate <= start {
			continue
		}
		if target.endDate != "" && offer.startDate != "" && target.endDate <= offer.startDate {
			continue
		}
		overlapping = append(overlapping, offer)
	}
	return overlapping
}

func bothFutureOffers(a, b subscriptionIntroductoryOfferImportResolvedRow, today string) bool {
	return a.startDate > today && b.startDate > today
}

func describeSubscriptionIntroductoryOfferImportOverlaps(offers []subscriptionIntroductoryOfferImportResolvedRow) string {
	described := make([]string, 0, len(offers))
	for _, offer := range offers {
		described = append(described, describeSubscriptionIntroductoryOfferImportExisting(offer))
	}
	return strings.Join(described, "; ")
}

func describeSubscriptionIntroductoryOfferImportExisting(offer subscriptionIntroductoryOfferImportResolvedRow) string {
	name := "offer " + offer.offerID
	if offer.offerID == "" {
		name = fmt.Sprintf("input row %d", offer.row)
	}
	start := "starts immediately"
	if offer.startDate != "" {
		start = "starts " + offer.startDate
	}
	end := "no end date"
	if offer.endDate != "" {
		end = "ends " + offer.endDate
	}
	return fmt.Sprintf("%s: %s, %s, %d period(s), %s, %s", name, offer.offerMode, offer.offerDuration, offer.numberOfPeriods, start, end)
}

// subscriptionIntroductoryOfferImportMaxListedOverlaps bounds how many overlaps
// the error lists one by one; past it, the hint names one command for all of them.
const subscriptionIntroductoryOfferImportMaxListedOverlaps = 5

func subscriptionIntroductoryOfferImportOverlapError(subscriptionID string, existingOffers []subscriptionIntroductoryOfferImportResolvedRow, rows []subscriptionIntroductoryOfferImportResolvedRow, overlaps map[int][]subscriptionIntroductoryOfferImportResolvedRow, today string) error {
	if len(overlaps) == 0 {
		return nil
	}
	details := make([]string, 0, len(overlaps))
	deletes := make([]string, 0, len(overlaps))
	endings := make([]string, 0, len(overlaps))
	territories := make([]string, 0, len(overlaps))
	seenOffers := make(map[string]struct{}, len(overlaps))
	seenTerritories := make(map[string]struct{}, len(overlaps))
	overlapsInput, bothFuture := false, false
	for i, row := range rows {
		existing, ok := overlaps[i]
		if !ok {
			continue
		}
		details = append(details, fmt.Sprintf("%s (row %d, %s)", row.territory, row.row, describeSubscriptionIntroductoryOfferImportOverlaps(existing)))
		// A later start clears the row only when every offer it overlaps ends,
		// only from the latest of those end dates, and only if the row still
		// ends after that date. It never clears a future offer, because the row
		// would then need the same future slot.
		var latest *subscriptionIntroductoryOfferImportResolvedRow
		for j, offer := range existing {
			bothFuture = bothFuture || bothFutureOffers(offer, row, today)
			if offer.endDate == "" || offer.startDate > today {
				latest = nil
				break
			}
			if latest == nil || offer.endDate > latest.endDate {
				latest = &existing[j]
			}
		}
		if latest != nil && (row.endDate == "" || row.endDate > latest.endDate) {
			endings = append(endings, fmt.Sprintf("%s row %d on or after %s", row.territory, row.row, latest.endDate))
		}
		for _, offer := range existing {
			if offer.offerID == "" {
				overlapsInput = true
				continue
			}
			if _, ok := seenTerritories[strings.ToUpper(row.territory)]; !ok {
				seenTerritories[strings.ToUpper(row.territory)] = struct{}{}
				territories = append(territories, row.territory)
			}
			if _, ok := seenOffers[offer.offerID]; ok {
				continue
			}
			seenOffers[offer.offerID] = struct{}{}
			deletes = append(deletes, fmt.Sprintf("`asc subscriptions offers introductory delete --id %s --confirm`", offer.offerID))
		}
	}
	listed := details
	if len(details) > subscriptionIntroductoryOfferImportMaxListedOverlaps {
		listed = append(slices.Clone(details[:subscriptionIntroductoryOfferImportMaxListedOverlaps]),
			fmt.Sprintf("and %d more", len(details)-subscriptionIntroductoryOfferImportMaxListedOverlaps))
	}
	verb := "overlap"
	if bothFuture {
		verb = "overlap or share the one future offer slot with"
	}
	overlapped := "an existing introductory offer"
	if overlapsInput {
		overlapped += " or an earlier input row"
	}
	err := shared.NewErrorWithCause(
		fmt.Errorf("subscriptions introductory-offers import: %d row(s) %s %s in the same territory: %s", len(details), verb, overlapped, strings.Join(listed, "; ")),
		asc.ErrConflict,
	)
	var hints []string
	if bothFuture {
		hints = append(hints, "Apple allows only one future introductory offer per territory, even when the dates do not overlap.")
	}
	pointsAtDryRunJSON := false
	if len(deletes) > subscriptionIntroductoryOfferImportMaxListedOverlaps {
		scope := fmt.Sprintf("--subscription-id %s --territory %s", subscriptionID, strings.Join(territories, ","))
		// Bulk delete by territory removes every introductory offer there, so name
		// it only when that is exactly the set of overlapping offers.
		onlyOverlapping := true
		for _, offer := range existingOffers {
			_, inTerritory := seenTerritories[strings.ToUpper(offer.territory)]
			_, overlapping := seenOffers[offer.offerID]
			onlyOverlapping = onlyOverlapping && (!inTerritory || overlapping)
		}
		if onlyOverlapping {
			hints = append(hints, fmt.Sprintf("Delete the %d overlapping offers with `asc subscriptions offers introductory delete %s --confirm` and rerun; preview with --dry-run in place of --confirm, which should report %d offers.",
				len(deletes), scope, len(deletes)))
		} else {
			hints = append(hints, fmt.Sprintf("Those territories also have introductory offers the import does not overlap, so deleting by territory would remove them too. Delete each of the %d overlapping offers with `asc subscriptions offers introductory delete --id OFFER_ID --confirm` and rerun; the conflict rows of `--dry-run --output json` name them.",
				len(deletes)))
			pointsAtDryRunJSON = true
		}
	} else if len(deletes) > 0 {
		hints = append(hints, "Delete each overlapping offer and rerun: "+strings.Join(deletes, ", ")+".")
	}
	if overlapsInput {
		hints = append(hints, "Remove from the input each row that overlaps an earlier row.")
	}
	if len(endings) > subscriptionIntroductoryOfferImportMaxListedOverlaps {
		endings = append(endings[:subscriptionIntroductoryOfferImportMaxListedOverlaps],
			fmt.Sprintf("and %d more", len(endings)-subscriptionIntroductoryOfferImportMaxListedOverlaps))
	}
	if len(endings) > 0 {
		hints = append(hints, "Or change these rows' start dates: "+strings.Join(endings, ", ")+".")
	}
	if len(details) > subscriptionIntroductoryOfferImportMaxListedOverlaps && !pointsAtDryRunJSON {
		hints = append(hints, "The conflict rows of `--dry-run --output json` list every overlapping row and the end dates of what it overlaps.")
	}
	const recovery = "Rows overlap existing introductory offers or earlier input rows in the same territory. Find the offer IDs with asc subscriptions offers introductory list --subscription-id SUBSCRIPTION_ID --territory TERRITORY. Delete each overlapping offer with asc subscriptions offers introductory delete --id OFFER_ID --confirm and remove each row that overlaps an earlier row, then rerun, or, when everything a row overlaps has already started and ends before the row does, start the row on or after the latest of those end dates. Apple allows only one future introductory offer per territory."
	return shared.WithRecoveryHints(shared.WithDiagnostic(err, shared.DiagnosticResourceConflict, "--input"), strings.Join(hints, " "), recovery)
}

func (index *subscriptionIntroductoryOfferImportStateIndex) add(target subscriptionIntroductoryOfferImportResolvedRow) {
	if index == nil {
		return
	}
	index.mu.Lock()
	defer index.mu.Unlock()
	index.offers = append(index.offers, index.withStartDateLocked(target))
}

func (index *subscriptionIntroductoryOfferImportStateIndex) withStartDateLocked(target subscriptionIntroductoryOfferImportResolvedRow) subscriptionIntroductoryOfferImportResolvedRow {
	if strings.TrimSpace(target.startDate) == "" {
		target.startDate = shared.PricingDate(index.now).Format(equalizeDateLayout)
	}
	return target
}

// introductoryOfferStartDateMatches compares an existing offer's start date
// with a target's. An explicit target start date is the caller's own date and
// must match exactly; an immediate target matches an offer that has started on
// today's US Pacific pricing date. End dates are compared exactly by the
// caller, because the import row supplies them.
func introductoryOfferStartDateMatches(actual, target string, now time.Time) bool {
	actual = strings.TrimSpace(actual)
	target = strings.TrimSpace(target)
	if target != "" {
		return actual == target
	}
	if actual == "" {
		return true
	}
	parsed, err := time.Parse(equalizeDateLayout, actual)
	return err == nil && shared.PriceActiveOn(&parsed, nil, shared.PricingDate(now))
}

func extractResourceRelationshipID(relationships json.RawMessage, key string) string {
	if len(relationships) == 0 {
		return ""
	}
	var values map[string]json.RawMessage
	if err := json.Unmarshal(relationships, &values); err != nil {
		return ""
	}
	var relationship struct {
		Data asc.ResourceData `json:"data"`
	}
	if err := json.Unmarshal(values[key], &relationship); err != nil {
		return ""
	}
	return strings.TrimSpace(relationship.Data.ID)
}

func writeSubscriptionIntroductoryOfferImportFailureArtifact(d *shared.Deps, summary *subscriptionIntroductoryOfferImportSummary) (string, error) {
	failures := make([]subscriptionIntroductoryOfferImportResultItem, 0, summary.Failed)
	for _, result := range summary.Results {
		if result.Status == "failed" {
			failures = append(failures, result)
		}
	}
	artifact := subscriptionIntroductoryOfferImportFailureArtifact{
		SchemaVersion:  1,
		Command:        "subscriptions offers introductory import",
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
	path := filepath.Join(".asc", "reports", "subscription-introductory-offers-import", fmt.Sprintf("failures-%d.json", d.Now().UTC().UnixNano()))
	if _, err := d.WriteStreamToFile(path, bytes.NewReader(data)); err != nil {
		return "", err
	}
	return path, nil
}
