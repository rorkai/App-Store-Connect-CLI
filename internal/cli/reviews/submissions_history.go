package reviews

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// SubmissionHistoryEntry is the assembled result for one submission.
type SubmissionHistoryEntry struct {
	SubmissionID  string                  `json:"submissionId"`
	VersionString string                  `json:"versionString"`
	Platform      string                  `json:"platform"`
	State         string                  `json:"state"`
	SubmittedDate string                  `json:"submittedDate"`
	Outcome       string                  `json:"outcome"`
	Items         []SubmissionHistoryItem `json:"items"`

	// identifyErr is why some items may have no type or resource ID.
	identifyErr error
}

// SubmissionHistoryItem is a summary of one item in a submission.
type SubmissionHistoryItem struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	Type       string `json:"type"`
	ResourceID string `json:"resourceId"`
}

const submissionItemsConcurrency = 4

type submissionVersionContext struct {
	VersionString string
	Platform      string
}

func newReviewHistoryCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("history", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	platform := fs.String("platform", "", "Filter by platform: IOS, MAC_OS, TV_OS, VISION_OS (comma-separated)")
	state := fs.String("state", "", "Filter by state (comma-separated)")
	version := fs.String("version", "", "Filter by version string (e.g. 1.2.0); reads every page, so --limit cannot be combined with it")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "history",
		ShortUsage: "asc review history [flags]",
		ShortHelp:  "Show enriched review submission history for an app.",
		LongHelp: `Show enriched review submission history for an app.

Each entry includes the submission state, platform, version string, submitted
date, and a derived outcome (approved, rejected, or the raw state).

Examples:
  asc review history --app "123456789"
  asc review history --app "123456789" --platform IOS --state COMPLETE
  asc review history --app "123456789" --version "1.2.0"
  asc review history --app "123456789" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.ValidatePaginationFlags(ctx, fs, "review history", 200); err != nil {
				return err
			}
			versionFilter := strings.TrimSpace(*version)
			if versionFilter != "" && shared.FlagProvided(fs, "limit") {
				return shared.WithDiagnostic(d.InvalidUsageError("--limit cannot be used with --version"), shared.DiagnosticConflictingInput, "--limit")
			}

			platforms, err := shared.NormalizeAppStoreVersionPlatforms(*platform)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
			}
			states, err := shared.NormalizeReviewSubmissionStates(*state)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--state")
			}

			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("review history: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			opts := []asc.ReviewSubmissionsOption{
				asc.Limit[asc.ReviewSubmissionsOption](*limit),
				asc.WithReviewSubmissionsPlatforms(platforms),
				asc.WithReviewSubmissionsStates(states),
				asc.WithReviewSubmissionsInclude([]string{"appStoreVersionForReview"}),
			}
			fetchAllPages := *paginate || versionFilter != ""
			if fetchAllPages {
				opts = append([]asc.ReviewSubmissionsOption{asc.Limit[asc.ReviewSubmissionsOption](200)}, opts...)
			}

			submissions, versionContexts, morePages, err := fetchReviewSubmissions(requestCtx, d, client, resolvedAppID, opts, fetchAllPages)
			if err != nil {
				return fmt.Errorf("review history: %w", err)
			}

			entries, err := enrichSubmissions(requestCtx, client, submissions, versionContexts, versionFilter)
			if err != nil {
				return fmt.Errorf("review history: %w", err)
			}
			if morePages {
				fmt.Fprintln(d.IO.ErrOut, "Warning: more pages exist (use --paginate)")
			}
			for _, entry := range entries {
				if entry.identifyErr != nil {
					fmt.Fprintf(d.IO.ErrOut, "Warning: could not identify every item in submission %s: %v\n", entry.SubmissionID, entry.identifyErr)
				}
			}

			tableFunc := func() error { return printHistoryTable(d, entries) }
			markdownFunc := func() error { return printHistoryMarkdown(d, entries) }
			return d.PrintOutputWithRenderers(entries, *output.Output, *output.Pretty, tableFunc, markdownFunc)
		},
	}
}

func fetchReviewSubmissions(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, opts []asc.ReviewSubmissionsOption, paginate bool) ([]asc.ReviewSubmissionResource, map[string]submissionVersionContext, bool, error) {
	submissions := make([]asc.ReviewSubmissionResource, 0)
	versionContexts := make(map[string]submissionVersionContext)
	morePages := false

	collectPage := func(resp *asc.ReviewSubmissionsResponse) error {
		if resp == nil {
			return nil
		}
		submissions = append(submissions, resp.Data...)
		pageContexts, err := submissionVersionContexts(resp)
		if err != nil {
			return err
		}
		for submissionID, ctx := range pageContexts {
			versionContexts[submissionID] = ctx
		}
		return nil
	}

	fetchAll := func() error {
		resp, err := client.GetReviewSubmissions(ctx, appID, opts...)
		if err != nil {
			return err
		}
		if err := collectPage(resp); err != nil {
			return err
		}
		if !paginate {
			morePages = strings.TrimSpace(resp.Links.Next) != ""
			return nil
		}

		current := resp
		var nextGuard asc.NextPageGuard
		page := 1
		for current != nil && strings.TrimSpace(current.Links.Next) != "" {
			nextURL := strings.TrimSpace(current.Links.Next)
			if err := nextGuard.Check(page+1, nextURL); err != nil {
				return err
			}

			nextResp, err := client.GetReviewSubmissions(ctx, appID, asc.NextURL[asc.ReviewSubmissionsOption](nextURL))
			if err != nil {
				return fmt.Errorf("page %d: %w", page+1, err)
			}
			if err := collectPage(nextResp); err != nil {
				return fmt.Errorf("page %d: %w", page+1, err)
			}

			current = nextResp
			page++
		}
		return nil
	}

	if paginate {
		if err := d.WithSpinner("", fetchAll); err != nil {
			return nil, nil, false, err
		}
	} else if err := fetchAll(); err != nil {
		return nil, nil, false, err
	}

	return submissions, versionContexts, morePages, nil
}

func submissionVersionContexts(resp *asc.ReviewSubmissionsResponse) (map[string]submissionVersionContext, error) {
	contexts := make(map[string]submissionVersionContext)
	if resp == nil || len(resp.Data) == 0 {
		return contexts, nil
	}

	versionByID := make(map[string]submissionVersionContext)
	if len(resp.Included) != 0 {
		var included []asc.Resource[asc.AppStoreVersionAttributes]
		if err := json.Unmarshal(resp.Included, &included); err != nil {
			return nil, fmt.Errorf("failed to parse included review submission versions: %w", err)
		}
		for _, version := range included {
			if version.Type != asc.ResourceTypeAppStoreVersions {
				continue
			}
			versionByID[version.ID] = submissionVersionContext{
				VersionString: version.Attributes.VersionString,
				Platform:      string(version.Attributes.Platform),
			}
		}
	}

	for _, sub := range resp.Data {
		if sub.Relationships == nil || sub.Relationships.AppStoreVersionForReview == nil {
			continue
		}
		versionID := strings.TrimSpace(sub.Relationships.AppStoreVersionForReview.Data.ID)
		if versionID == "" {
			continue
		}
		if ctx, ok := versionByID[versionID]; ok {
			contexts[sub.ID] = ctx
		}
	}

	return contexts, nil
}

// enrichSubmissions takes already-fetched submissions and enriches each with
// item states and version strings. Applies client-side version filtering and
// sorts by submittedDate descending.
func enrichSubmissions(ctx context.Context, client *asc.Client, submissions []asc.ReviewSubmissionResource, versionContexts map[string]submissionVersionContext, versionFilter string) ([]SubmissionHistoryEntry, error) {
	entries := make([]SubmissionHistoryEntry, 0, len(submissions))
	for _, sub := range submissions {
		// Skip pre-submission drafts (no submittedDate)
		if strings.TrimSpace(sub.Attributes.SubmittedDate) == "" {
			continue
		}

		entry := SubmissionHistoryEntry{
			SubmissionID:  sub.ID,
			Platform:      string(sub.Attributes.Platform),
			State:         string(sub.Attributes.SubmissionState),
			SubmittedDate: sub.Attributes.SubmittedDate,
		}
		if versionCtx, ok := versionContexts[sub.ID]; ok {
			entry.VersionString = strings.TrimSpace(versionCtx.VersionString)
			if entry.Platform == "" {
				entry.Platform = strings.TrimSpace(versionCtx.Platform)
			}
		}
		if entry.VersionString == "" {
			entry.VersionString = "unknown"
		}
		if versionFilter != "" && entry.VersionString != versionFilter {
			continue
		}

		entries = append(entries, entry)
	}

	if err := fetchSubmissionHistoryItems(ctx, client, entries); err != nil {
		return nil, err
	}

	// Sort by submittedDate descending
	sort.Slice(entries, func(i, j int) bool {
		cmp := shared.CompareRFC3339DateStrings(entries[i].SubmittedDate, entries[j].SubmittedDate)
		if cmp == 0 {
			return entries[i].SubmissionID > entries[j].SubmissionID
		}
		return cmp > 0
	})

	return entries, nil
}

func fetchSubmissionHistoryItems(ctx context.Context, client *asc.Client, entries []SubmissionHistoryEntry) error {
	errs := make([]error, len(entries))
	next := make(chan int)
	var stop atomic.Bool
	var wg sync.WaitGroup
	for range min(submissionItemsConcurrency, len(entries)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				entry := &entries[i]
				items, err := fetchAllSubmissionItems(ctx, client, entry.SubmissionID, reviewSubmissionItemHistoryIncludes())
				if err != nil {
					errs[i] = fmt.Errorf("failed to fetch items for submission %s: %w", entry.SubmissionID, err)
					stop.Store(true)
					continue
				}

				itemStates := make([]string, 0, len(items))
				entry.Items = make([]SubmissionHistoryItem, 0, len(items))
				for _, item := range items {
					histItem := SubmissionHistoryItem{
						ID:    item.ID,
						State: item.Attributes.State,
					}
					populateSubmissionHistoryItem(&histItem, item)

					itemStates = append(itemStates, item.Attributes.State)
					entry.Items = append(entry.Items, histItem)
				}
				entry.Outcome = deriveOutcome(entry.State, itemStates)
				entry.identifyErr = identifyExperimentV2Items(ctx, client, entry)
				if entry.identifyErr != nil && errors.Is(ctx.Err(), context.Canceled) {
					errs[i] = fmt.Errorf("failed to identify items for submission %s: %w", entry.SubmissionID, ctx.Err())
					stop.Store(true)
				}
			}
		}()
	}
	for i := range entries {
		if stop.Load() {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// identifyExperimentV2Items fills in items that the first read left without a
// type. Apple refuses appStoreVersionExperiment and appStoreVersionExperimentV2
// in one request, so V2 experiments need a read of their own.
func identifyExperimentV2Items(ctx context.Context, client *asc.Client, entry *SubmissionHistoryEntry) error {
	unidentified := func(item SubmissionHistoryItem) bool { return item.Type == "" }
	if !slices.ContainsFunc(entry.Items, unidentified) {
		return nil
	}
	items, err := fetchAllSubmissionItems(ctx, client, entry.SubmissionID, []string{"appStoreVersionExperimentV2"})
	if err != nil {
		return err
	}
	byID := make(map[string]asc.ReviewSubmissionItemResource, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	for i := range entry.Items {
		if unidentified(entry.Items[i]) {
			populateSubmissionHistoryItem(&entry.Items[i], byID[entry.Items[i].ID])
		}
	}
	return nil
}

func fetchAllSubmissionItems(ctx context.Context, client *asc.Client, submissionID string, includes []string) ([]asc.ReviewSubmissionItemResource, error) {
	firstPage, err := client.GetReviewSubmissionItems(
		ctx,
		submissionID,
		asc.Limit[asc.ReviewSubmissionItemsOption](200),
		asc.WithReviewSubmissionItemsFields(reviewSubmissionItemHistoryFields()),
		asc.WithReviewSubmissionItemsInclude(includes),
	)
	if err != nil {
		return nil, err
	}
	if firstPage == nil {
		return []asc.ReviewSubmissionItemResource{}, nil
	}

	resp, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetReviewSubmissionItems(ctx, submissionID, asc.NextURL[asc.ReviewSubmissionItemsOption](nextURL))
	})
	if err != nil {
		return nil, err
	}

	aggResp, ok := resp.(*asc.ReviewSubmissionItemsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected review submission items pagination response type %T", resp)
	}
	if aggResp == nil || aggResp.Data == nil {
		return []asc.ReviewSubmissionItemResource{}, nil
	}

	return aggResp.Data, nil
}

func reviewSubmissionItemHistoryFields() []string {
	return []string{
		"state",
		"appStoreVersion",
		"appCustomProductPageVersion",
		"appAssetLibraryImage",
		"appAssetLibraryVideo",
		"appStoreVersionExperiment",
		"appStoreVersionExperimentV2",
		"appEvent",
		"backgroundAssetVersion",
		"gameCenterAchievementVersion",
		"gameCenterActivityVersion",
		"gameCenterChallengeVersion",
		"gameCenterLeaderboardSetVersion",
		"gameCenterLeaderboardVersion",
		"inAppPurchaseVersion",
		"subscriptionVersion",
		"subscriptionGroupVersion",
		"retentionMessageVersion",
	}
}

func reviewSubmissionItemHistoryIncludes() []string {
	return []string{
		"appStoreVersion",
		"appCustomProductPageVersion",
		"appAssetLibraryImage",
		"appAssetLibraryVideo",
		"appStoreVersionExperiment",
		"appEvent",
		"backgroundAssetVersion",
		"gameCenterAchievementVersion",
		"gameCenterActivityVersion",
		"gameCenterChallengeVersion",
		"gameCenterLeaderboardSetVersion",
		"gameCenterLeaderboardVersion",
		"inAppPurchaseVersion",
		"subscriptionVersion",
		"subscriptionGroupVersion",
		"retentionMessageVersion",
	}
}

func populateSubmissionHistoryItem(histItem *SubmissionHistoryItem, item asc.ReviewSubmissionItemResource) {
	if histItem == nil || item.Relationships == nil {
		return
	}

	// A relationship pointer can be non-nil with a zero-value Data (id "") when
	// Apple's API includes the key as `"data":null` for a type the item does not
	// actually carry — e.g. every item gets an `inAppPurchaseVersion` key even
	// with zero IAPs configured. Require a real ID, not just a non-nil pointer,
	// or every item mislabels as the first case in this switch.
	switch {
	case item.Relationships.InAppPurchaseVersion != nil && item.Relationships.InAppPurchaseVersion.Data.ID != "":
		histItem.Type = "inAppPurchaseVersion"
		histItem.ResourceID = item.Relationships.InAppPurchaseVersion.Data.ID
	case item.Relationships.SubscriptionVersion != nil && item.Relationships.SubscriptionVersion.Data.ID != "":
		histItem.Type = "subscriptionVersion"
		histItem.ResourceID = item.Relationships.SubscriptionVersion.Data.ID
	case item.Relationships.SubscriptionGroupVersion != nil && item.Relationships.SubscriptionGroupVersion.Data.ID != "":
		histItem.Type = "subscriptionGroupVersion"
		histItem.ResourceID = item.Relationships.SubscriptionGroupVersion.Data.ID
	case item.Relationships.RetentionMessageVersion != nil && item.Relationships.RetentionMessageVersion.Data.ID != "":
		histItem.Type = "retentionMessageVersion"
		histItem.ResourceID = item.Relationships.RetentionMessageVersion.Data.ID
	case item.Relationships.AppStoreVersion != nil && item.Relationships.AppStoreVersion.Data.ID != "":
		histItem.Type = "appStoreVersion"
		histItem.ResourceID = item.Relationships.AppStoreVersion.Data.ID
	case item.Relationships.AppCustomProductPageVersion != nil && item.Relationships.AppCustomProductPageVersion.Data.ID != "":
		histItem.Type = "appCustomProductPageVersion"
		histItem.ResourceID = item.Relationships.AppCustomProductPageVersion.Data.ID
	case item.Relationships.AppAssetLibraryImage != nil && item.Relationships.AppAssetLibraryImage.Data.ID != "":
		histItem.Type = "appAssetLibraryImage"
		histItem.ResourceID = item.Relationships.AppAssetLibraryImage.Data.ID
	case item.Relationships.AppAssetLibraryVideo != nil && item.Relationships.AppAssetLibraryVideo.Data.ID != "":
		histItem.Type = "appAssetLibraryVideo"
		histItem.ResourceID = item.Relationships.AppAssetLibraryVideo.Data.ID
	case item.Relationships.AppStoreVersionExperimentV2 != nil && item.Relationships.AppStoreVersionExperimentV2.Data.ID != "":
		histItem.Type = "appStoreVersionExperimentV2"
		histItem.ResourceID = item.Relationships.AppStoreVersionExperimentV2.Data.ID
	case item.Relationships.AppEvent != nil && item.Relationships.AppEvent.Data.ID != "":
		histItem.Type = "appEvent"
		histItem.ResourceID = item.Relationships.AppEvent.Data.ID
	case item.Relationships.BackgroundAssetVersion != nil && item.Relationships.BackgroundAssetVersion.Data.ID != "":
		histItem.Type = "backgroundAssetVersion"
		histItem.ResourceID = item.Relationships.BackgroundAssetVersion.Data.ID
	case item.Relationships.GameCenterAchievementVersion != nil && item.Relationships.GameCenterAchievementVersion.Data.ID != "":
		histItem.Type = "gameCenterAchievementVersion"
		histItem.ResourceID = item.Relationships.GameCenterAchievementVersion.Data.ID
	case item.Relationships.GameCenterActivityVersion != nil && item.Relationships.GameCenterActivityVersion.Data.ID != "":
		histItem.Type = "gameCenterActivityVersion"
		histItem.ResourceID = item.Relationships.GameCenterActivityVersion.Data.ID
	case item.Relationships.GameCenterChallengeVersion != nil && item.Relationships.GameCenterChallengeVersion.Data.ID != "":
		histItem.Type = "gameCenterChallengeVersion"
		histItem.ResourceID = item.Relationships.GameCenterChallengeVersion.Data.ID
	case item.Relationships.GameCenterLeaderboardSetVersion != nil && item.Relationships.GameCenterLeaderboardSetVersion.Data.ID != "":
		histItem.Type = "gameCenterLeaderboardSetVersion"
		histItem.ResourceID = item.Relationships.GameCenterLeaderboardSetVersion.Data.ID
	case item.Relationships.GameCenterLeaderboardVersion != nil && item.Relationships.GameCenterLeaderboardVersion.Data.ID != "":
		histItem.Type = "gameCenterLeaderboardVersion"
		histItem.ResourceID = item.Relationships.GameCenterLeaderboardVersion.Data.ID
	case item.Relationships.AppStoreVersionExperiment != nil && item.Relationships.AppStoreVersionExperiment.Data.ID != "":
		histItem.Type = "appStoreVersionExperiment"
		histItem.ResourceID = item.Relationships.AppStoreVersionExperiment.Data.ID
	}
}

func printHistoryTable(d *shared.Deps, entries []SubmissionHistoryEntry) error {
	headers := []string{"VERSION", "PLATFORM", "STATE", "SUBMITTED", "OUTCOME", "ITEMS"}
	rows := make([][]string, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, []string{
			e.VersionString,
			e.Platform,
			e.State,
			e.SubmittedDate,
			e.Outcome,
			formatItemsSummary(e.Items),
		})
	}
	asc.RenderTableTo(d.IO.Out, headers, rows)
	return nil
}

func printHistoryMarkdown(d *shared.Deps, entries []SubmissionHistoryEntry) error {
	headers := []string{"VERSION", "PLATFORM", "STATE", "SUBMITTED", "OUTCOME", "ITEMS"}
	rows := make([][]string, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, []string{
			e.VersionString,
			e.Platform,
			e.State,
			e.SubmittedDate,
			e.Outcome,
			formatItemsSummary(e.Items),
		})
	}
	asc.RenderMarkdownTo(d.IO.Out, headers, rows)
	return nil
}

func formatItemsSummary(items []SubmissionHistoryItem) string {
	if len(items) == 0 {
		return "0 items"
	}
	counts := map[string]int{}
	for _, item := range items {
		counts[strings.ToLower(item.State)]++
	}
	var parts []string
	for state, count := range counts {
		parts = append(parts, fmt.Sprintf("%d %s", count, state))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// deriveOutcome computes a human-readable outcome from submission and item states.
// Priority order:
// 1. Any item REJECTED → "rejected"
// 2. All items APPROVED → "approved"
// 3. Submission state UNRESOLVED_ISSUES → "rejected"
// 4. Fallback → lowercase submission state
func deriveOutcome(submissionState string, itemStates []string) string {
	hasRejected := false
	allApproved := len(itemStates) > 0

	for _, s := range itemStates {
		if s == "REJECTED" {
			hasRejected = true
		}
		if s != "APPROVED" {
			allApproved = false
		}
	}

	if hasRejected {
		return "rejected"
	}
	if allApproved {
		return "approved"
	}
	if submissionState == "UNRESOLVED_ISSUES" {
		return "rejected"
	}
	return strings.ToLower(submissionState)
}
