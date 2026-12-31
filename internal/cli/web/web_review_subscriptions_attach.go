package web

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	submitcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
)

// With --review-items, attach and attach-group add the subscription's version
// to the app's draft review submission through the App Store Connect API, the
// same request as `asc review items add --item-type subscriptionVersions`. They
// use the API key, not a web session. Without the flag they keep the
// web-session flow.

// reviewSubscriptionWebSessionFlags belong to the web-session flow only.
var reviewSubscriptionWebSessionFlags = []string{
	"apple-id", "two-factor-code-command", "two-factor-method", "two-factor-phone-id", "provider-id", "public-provider-id",
}

// reviewSubscriptionAttachFlags are the flags of the review-items path.
type reviewSubscriptionAttachFlags struct {
	reviewItems  *bool
	submissionID *string
	platform     *string
}

func bindReviewSubscriptionAttachFlags(fs *flag.FlagSet) reviewSubscriptionAttachFlags {
	return reviewSubscriptionAttachFlags{
		reviewItems:  fs.Bool("review-items", false, "Add the subscription's version to the app's review submission with the App Store Connect API key instead of the web session"),
		submissionID: fs.String("submission", "", "With --review-items: review submission ID (required when the app has several READY_FOR_REVIEW review submissions)"),
		platform:     fs.String("platform", "IOS", "With --review-items: platform of the review submission; picks the app's draft on that platform, or creates one when the app has none: IOS, MAC_OS, TV_OS, VISION_OS"),
	}
}

// reviewSubscriptionDraftFlags are the validated --submission and --platform.
type reviewSubscriptionDraftFlags struct {
	SubmissionID string
	Platform     asc.Platform
	PlatformSet  bool
}

// prepareWebSubscriptionAttach checks the flags of the web-session flow. That
// flow stays the default and is not deprecated: `list`, `remove` and
// `asc validate` read Apple's web listing, which does not show review items.
func prepareWebSubscriptionAttach(d *shared.Deps, fs *flag.FlagSet) error {
	if shared.FlagProvided(fs, "submission") || shared.FlagProvided(fs, "platform") {
		return d.UsageError("--submission and --platform require --review-items")
	}
	return nil
}

func validateReviewSubscriptionAttachDraftFlags(d *shared.Deps, fs *flag.FlagSet, flags reviewSubscriptionAttachFlags) (reviewSubscriptionDraftFlags, error) {
	for _, name := range reviewSubscriptionWebSessionFlags {
		if shared.FlagProvided(fs, name) {
			return reviewSubscriptionDraftFlags{}, d.InvalidUsageErrorf("--%s belongs to the web-session flow; drop it with --review-items", name)
		}
	}
	if err := d.RejectBlankFlags(fs, "submission"); err != nil {
		return reviewSubscriptionDraftFlags{}, err
	}
	trimmedSubmissionID := strings.TrimSpace(*flags.submissionID)
	normalized, err := shared.NormalizeAppStoreVersionPlatform(*flags.platform)
	if err != nil {
		return reviewSubscriptionDraftFlags{}, shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--platform")
	}
	platformSet := shared.FlagProvided(fs, "platform")
	if platformSet && trimmedSubmissionID != "" {
		return reviewSubscriptionDraftFlags{}, d.UsageError("--platform only applies when a new review submission is created; drop it when --submission is set")
	}
	return reviewSubscriptionDraftFlags{SubmissionID: trimmedSubmissionID, Platform: asc.Platform(normalized), PlatformSet: platformSet}, nil
}

// reviewSubscriptionReviewItemsOutput is the --review-items receipt. Its
// subscriptions carry only what the App Store Connect API returned; the web
// listing's attachment fields are not read on this path.
type reviewSubscriptionReviewItemsOutput struct {
	AppID                   string                                   `json:"appId"`
	Operation               string                                   `json:"operation"`
	GroupID                 string                                   `json:"groupId,omitempty"`
	GroupReferenceName      string                                   `json:"groupReferenceName,omitempty"`
	Changed                 bool                                     `json:"changed"`
	ReviewSubmissionID      string                                   `json:"reviewSubmissionId,omitempty"`
	ReviewSubmissionCreated bool                                     `json:"reviewSubmissionCreated"`
	Subscription            *reviewSubscriptionAPISubscription       `json:"subscription,omitempty"`
	ChangedCount            *int                                     `json:"changedCount,omitempty"`
	SkippedCount            *int                                     `json:"skippedCount,omitempty"`
	ChangedSubscriptions    []reviewSubscriptionAPISubscription      `json:"changedSubscriptions,omitempty"`
	Skipped                 []reviewSubscriptionAPISkip              `json:"skippedSubscriptions,omitempty"`
	Items                   []submitcli.ReviewSubscriptionStagedItem `json:"items"`
}

// reviewSubscriptionAPISubscription is a subscription as the App Store
// Connect API returned it; unlike the web listing it has no attachment state.
type reviewSubscriptionAPISubscription struct {
	ID                 string `json:"id"`
	GroupID            string `json:"groupId,omitempty"`
	GroupReferenceName string `json:"groupReferenceName,omitempty"`
	ProductID          string `json:"productId,omitempty"`
	Name               string `json:"name,omitempty"`
	State              string `json:"state,omitempty"`
}

// reviewSubscriptionAPISkip is a subscription attach-group left out, and why.
type reviewSubscriptionAPISkip struct {
	Subscription reviewSubscriptionAPISubscription `json:"subscription"`
	Reason       string                            `json:"reason"`
}

func apiSubscription(subscription submitcli.ReviewSubscriptionRecord) reviewSubscriptionAPISubscription {
	return reviewSubscriptionAPISubscription{
		ID: subscription.ID, GroupID: subscription.GroupID, GroupReferenceName: subscription.GroupReferenceName,
		ProductID: subscription.ProductID, Name: subscription.Name, State: subscription.State,
	}
}

func reviewSubscriptionRecordGroupLabel(subscriptions []submitcli.ReviewSubscriptionRecord, groupID string) string {
	for _, subscription := range subscriptions {
		if strings.TrimSpace(subscription.GroupReferenceName) != "" {
			return strings.TrimSpace(subscription.GroupReferenceName)
		}
	}
	return strings.TrimSpace(groupID)
}

func buildReviewSubscriptionReviewItemsRows(payload reviewSubscriptionReviewItemsOutput) [][]string {
	rows := [][]string{
		{"Mutation", "App ID", shared.OrNA(payload.AppID)},
		{"Mutation", "Operation", shared.OrNA(payload.Operation)},
		{"Mutation", "Changed", reviewSubscriptionBool(payload.Changed)},
		{"Mutation", "Review Submission ID", shared.OrNA(payload.ReviewSubmissionID)},
		{"Mutation", "Review Submission Created", reviewSubscriptionBool(payload.ReviewSubmissionCreated)},
	}
	if payload.GroupID != "" {
		rows = append(rows, []string{"Group", "Group ID", payload.GroupID})
	}
	for _, item := range payload.Items {
		rows = append(rows, []string{"Item", item.ItemType, fmt.Sprintf("%s (item %s, added %t)", item.ResourceID, shared.OrNA(item.ReviewSubmissionItemID), item.Added)})
	}
	for _, skip := range payload.Skipped {
		rows = append(rows, []string{"Skipped", shared.OrNA(skip.Subscription.ID), skip.Reason})
	}
	return rows
}

func printReviewSubscriptionReviewItemsOutput(d *shared.Deps, payload reviewSubscriptionReviewItemsOutput, format string, pretty bool) error {
	headers := []string{"Section", "Field", "Value"}
	return d.PrintOutputWithRenderers(payload, format, pretty,
		func() error {
			asc.RenderTableTo(d.IO.Out, headers, buildReviewSubscriptionReviewItemsRows(payload))
			return nil
		},
		func() error {
			asc.RenderMarkdownTo(d.IO.Out, headers, buildReviewSubscriptionReviewItemsRows(payload))
			return nil
		},
	)
}

// requireReviewSubscriptionDraft refuses a --submission that is not one of the
// app's drafts.
func requireReviewSubscriptionDraft(d *shared.Deps, drafts submitcli.ReviewSubscriptionDrafts, submissionID string) error {
	if submissionID != "" && !slices.Contains(drafts.IDs, submissionID) {
		return d.UsageError("--submission must identify a READY_FOR_REVIEW review submission of --app")
	}
	return nil
}

// requireReviewSubscriptionOnDraft refuses a subscription that is already on
// another draft than the one --submission or --platform asks for.
func requireReviewSubscriptionOnDraft(d *shared.Deps, subscriptionID string, existing submitcli.ReviewSubscriptionDraftItem, drafts submitcli.ReviewSubscriptionDrafts, opts reviewSubscriptionDraftFlags) error {
	if opts.SubmissionID != "" && existing.SubmissionID != opts.SubmissionID {
		return d.InvalidUsageErrorf("subscription %q is already on review submission %s; drop --submission or remove it there first with `asc review items remove --id %q --confirm`", subscriptionID, existing.SubmissionID, existing.ItemID)
	}
	if platform := drafts.Platforms[existing.SubmissionID]; opts.PlatformSet && platform != opts.Platform {
		return d.InvalidUsageErrorf("subscription %q is already on review submission %s (%s), not on --platform %s; drop --platform or remove it there first with `asc review items remove --id %q --confirm`", subscriptionID, existing.SubmissionID, platform, opts.Platform, existing.ItemID)
	}
	return nil
}

// selectReviewSubscriptionDraft picks the draft to add items to: --submission
// when given; for a first subscription, the one draft that already holds an
// app version; the only draft (on --platform when it is set); or a new one for
// --platform when there is none.
func selectReviewSubscriptionDraft(ctx context.Context, d *shared.Deps, client *asc.Client, appID string, drafts *submitcli.ReviewSubscriptionDrafts, opts reviewSubscriptionDraftFlags, first bool) (submitcli.ReviewSubscriptionDraftChoice, error) {
	if err := requireReviewSubscriptionDraft(d, *drafts, opts.SubmissionID); err != nil {
		return submitcli.ReviewSubscriptionDraftChoice{}, err
	}
	if opts.SubmissionID != "" {
		return submitcli.ReviewSubscriptionDraftChoice{ID: opts.SubmissionID}, nil
	}
	candidates := drafts.IDs
	if opts.PlatformSet && len(drafts.IDs) > 0 {
		candidates = slices.DeleteFunc(slices.Clone(drafts.IDs), func(id string) bool { return drafts.Platforms[id] != opts.Platform })
		if len(candidates) == 0 {
			listed := make([]string, 0, len(drafts.IDs))
			for _, id := range drafts.IDs {
				listed = append(listed, fmt.Sprintf("%s (%s)", id, drafts.Platforms[id]))
			}
			return submitcli.ReviewSubscriptionDraftChoice{}, d.InvalidUsageErrorf("--platform %s does not match the app's READY_FOR_REVIEW review submission %s; drop --platform or pick one with --submission", opts.Platform, strings.Join(listed, ", "))
		}
	}
	if first {
		withAppVersion := slices.DeleteFunc(slices.Clone(candidates), func(id string) bool {
			_, ok := drafts.FirstOfType(id, asc.ReviewSubmissionItemTypeAppStoreVersion)
			return !ok
		})
		if len(withAppVersion) == 1 {
			return submitcli.ReviewSubscriptionDraftChoice{ID: withAppVersion[0]}, nil
		}
	}
	switch len(candidates) {
	case 1:
		return submitcli.ReviewSubscriptionDraftChoice{ID: candidates[0]}, nil
	case 0:
		created, err := client.CreateReviewSubmission(ctx, appID, opts.Platform)
		if err != nil {
			return submitcli.ReviewSubscriptionDraftChoice{}, fmt.Errorf("create review submission for app %q: %w", appID, err)
		}
		createdID := strings.TrimSpace(created.Data.ID)
		if createdID == "" {
			return submitcli.ReviewSubscriptionDraftChoice{}, fmt.Errorf("create review submission for app %q: response has no id", appID)
		}
		drafts.IDs = append(drafts.IDs, createdID)
		drafts.Platforms[createdID] = opts.Platform
		fmt.Fprintf(d.IO.ErrOut, "Created review submission %s (%s) for app %s; it is a draft and is not submitted for review.\n", createdID, opts.Platform, appID)
		return submitcli.ReviewSubscriptionDraftChoice{ID: createdID, Created: true}, nil
	default:
		return submitcli.ReviewSubscriptionDraftChoice{}, d.InvalidUsageErrorf("multiple READY_FOR_REVIEW review submissions; select one with --submission: %s", strings.Join(candidates, ", "))
	}
}

// reviewSubscriptionAPIClient returns the API client, and tells a caller who
// only has a web session what --review-items needs.
func reviewSubscriptionAPIClient(d *shared.Deps, operation string) (*asc.Client, error) {
	client, err := d.Client()
	if err != nil {
		return nil, &shared.HintedError{
			Err:  fmt.Errorf("web review subscriptions %s: %w", operation, err),
			Hint: "`asc web review subscriptions " + operation + " --review-items` uses the App Store Connect API key, not the web session. Set up a key with `asc auth login`, or drop --review-items to use the web session.",
		}
	}
	return client, nil
}

func noteReviewSubscriptionCompanions(d *shared.Deps, appID string, first bool, planned []submitcli.ReviewSubscriptionPlannedItem) {
	parts := []string{}
	for _, plan := range planned {
		if plan.ItemType != asc.ReviewSubmissionItemTypeSubscriptionVersion {
			parts = append(parts, fmt.Sprintf("%s %s", plan.ItemType, plan.ResourceID))
		}
	}
	switch {
	case len(parts) == 0:
	case first:
		fmt.Fprintf(d.IO.ErrOut, "App %s has no approved subscription yet, so its first subscription goes on the review submission with %s.\n", appID, strings.Join(parts, " and "))
	default:
		fmt.Fprintf(d.IO.ErrOut, "The subscription group was never approved, so the review submission also gets %s.\n", strings.Join(parts, " and "))
	}
}

// reviewSubscriptionAttachRequest is a validated attach or attach-group call.
type reviewSubscriptionAttachRequest struct {
	AppID          string
	SubscriptionID string
	GroupID        string
	Draft          reviewSubscriptionDraftFlags
	Output         string
	Pretty         bool
}

// runReviewSubscriptionAttachWithReviewItems is `attach --review-items`.
func runReviewSubscriptionAttachWithReviewItems(ctx context.Context, d *shared.Deps, req reviewSubscriptionAttachRequest) error {
	client, err := reviewSubscriptionAPIClient(d, "attach")
	if err != nil {
		return err
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	subscriptions, err := withWebSpinnerValueWith(d, "Loading subscriptions", func() ([]submitcli.ReviewSubscriptionRecord, error) {
		return submitcli.LoadAPIReviewSubscriptions(requestCtx, client, req.AppID)
	})
	if err != nil {
		return fmt.Errorf("web review subscriptions attach: %w", err)
	}
	groupVersions, err := submitcli.LoadReviewSubscriptionGroupVersions(requestCtx, client, subscriptions)
	if err != nil {
		return fmt.Errorf("web review subscriptions attach: %w", err)
	}
	selected, err := submitcli.FindReviewSubscriptionRecord(subscriptions, req.SubscriptionID)
	if err != nil {
		return fmt.Errorf("subscription lookup for app %q failed: %w", req.AppID, submitcli.WithReviewSelectorDiagnostic(err, "--subscription-id"))
	}
	subscription := *selected
	if strings.EqualFold(subscription.State, "MISSING_METADATA") {
		return submitcli.ReviewSubscriptionMissingMetadataError("web review subscriptions attach", req.AppID, subscription.ID)
	}
	versionID, states, err := submitcli.ResolveReviewSubscriptionVersion(requestCtx, client, subscription.ID)
	if err != nil {
		return fmt.Errorf("web review subscriptions attach: %w", err)
	}
	if versionID == "" {
		return submitcli.ReviewSubscriptionNoVersionError("web review subscriptions attach", subscription.ID, states)
	}
	drafts, err := submitcli.LoadReviewSubscriptionDrafts(requestCtx, client, req.AppID)
	if err != nil {
		return fmt.Errorf("web review subscriptions attach: %w", err)
	}
	first := !submitcli.AppHasApprovedSubscription(subscriptions, groupVersions)

	var draft submitcli.ReviewSubscriptionDraftChoice
	if existing, ok := drafts.Items[submitcli.ReviewItemKey(asc.ReviewSubmissionItemTypeSubscriptionVersion, versionID)]; ok {
		if err := requireReviewSubscriptionOnDraft(d, subscription.ID, existing, drafts, req.Draft); err != nil {
			return err
		}
		draft = submitcli.ReviewSubscriptionDraftChoice{ID: existing.SubmissionID}
	}

	var planned []submitcli.ReviewSubscriptionPlannedItem
	plan := func(draftID string) error {
		companions, err := submitcli.PlanReviewSubscriptionCompanions(requestCtx, client, req.AppID, subscription.GroupID, groupVersions, first, drafts, draftID)
		if err != nil {
			return err
		}
		planned = append(companions, submitcli.ReviewSubscriptionPlannedItem{
			ItemType:       asc.ReviewSubmissionItemTypeSubscriptionVersion,
			ResourceID:     versionID,
			SubscriptionID: subscription.ID,
		})
		return nil
	}
	preplanned := false
	if draft.ID == "" {
		// With no draft, plan before creating one, so a missing app version
		// creates nothing.
		if req.Draft.SubmissionID == "" && len(drafts.IDs) == 0 {
			drafts.Platforms[""] = req.Draft.Platform
			if err := plan(""); err != nil {
				return fmt.Errorf("web review subscriptions attach: %w", err)
			}
			preplanned = true
		}
		draft, err = selectReviewSubscriptionDraft(requestCtx, d, client, req.AppID, &drafts, req.Draft, first)
		if err != nil {
			return err
		}
	}
	if !preplanned {
		if err := plan(draft.ID); err != nil {
			return fmt.Errorf("web review subscriptions attach: %w", err)
		}
	}
	noteReviewSubscriptionCompanions(d, req.AppID, first, planned)
	items, err := withWebSpinnerValueWith(d, "Adding subscription to review submission", func() ([]submitcli.ReviewSubscriptionStagedItem, error) {
		return submitcli.ApplyReviewSubscriptionItems(requestCtx, d, client, drafts, draft, planned, nil, nil)
	})
	if err != nil {
		return fmt.Errorf("web review subscriptions attach: %w", err)
	}
	payload := reviewSubscriptionReviewItemsOutput{
		AppID:                   req.AppID,
		Operation:               "attach",
		ReviewSubmissionID:      draft.ID,
		ReviewSubmissionCreated: draft.Created,
		Subscription:            new(apiSubscription(subscription)),
		Items:                   items,
		Changed:                 slices.ContainsFunc(items, func(item submitcli.ReviewSubscriptionStagedItem) bool { return item.Added }),
	}
	return printReviewSubscriptionReviewItemsOutput(d, payload, req.Output, req.Pretty)
}

// runReviewSubscriptionAttachGroupWithReviewItems is `attach-group --review-items`.
func runReviewSubscriptionAttachGroupWithReviewItems(ctx context.Context, d *shared.Deps, req reviewSubscriptionAttachRequest) error {
	client, err := reviewSubscriptionAPIClient(d, "attach-group")
	if err != nil {
		return err
	}
	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	subscriptions, err := withWebSpinnerValueWith(d, "Loading subscriptions", func() ([]submitcli.ReviewSubscriptionRecord, error) {
		return submitcli.LoadAPIReviewSubscriptions(requestCtx, client, req.AppID)
	})
	if err != nil {
		return fmt.Errorf("web review subscriptions attach-group: %w", err)
	}
	groupVersions, err := submitcli.LoadReviewSubscriptionGroupVersions(requestCtx, client, subscriptions)
	if err != nil {
		return fmt.Errorf("web review subscriptions attach-group: %w", err)
	}
	selectedGroup, err := submitcli.FindReviewSubscriptionGroupRecord(subscriptions, req.GroupID)
	if err != nil {
		return fmt.Errorf("subscription group lookup for app %q failed: %w", req.AppID, submitcli.WithReviewSelectorDiagnostic(err, "--group-id"))
	}
	groupID := strings.TrimSpace(selectedGroup.GroupID)
	groupSubscriptions := submitcli.FindReviewSubscriptionRecordsByGroup(subscriptions, groupID)
	drafts, err := submitcli.LoadReviewSubscriptionDrafts(requestCtx, client, req.AppID)
	if err != nil {
		return fmt.Errorf("web review subscriptions attach-group: %w", err)
	}
	if err := requireReviewSubscriptionDraft(d, drafts, req.Draft.SubmissionID); err != nil {
		return err
	}

	toAttach := []submitcli.ReviewSubscriptionPlannedItem{}
	attachedSubs := []reviewSubscriptionAPISubscription{}
	skipped := []reviewSubscriptionAPISkip{}
	for _, subscription := range groupSubscriptions {
		if strings.EqualFold(subscription.State, "MISSING_METADATA") {
			skipped = append(skipped, reviewSubscriptionAPISkip{Subscription: apiSubscription(subscription), Reason: fmt.Sprintf("state is MISSING_METADATA; run `asc validate subscriptions --app %q` to see what is missing", req.AppID)})
			continue
		}
		versionID, states, err := submitcli.ResolveReviewSubscriptionVersion(requestCtx, client, subscription.ID)
		if err != nil {
			return fmt.Errorf("web review subscriptions attach-group: %w", err)
		}
		if versionID == "" {
			skipped = append(skipped, reviewSubscriptionAPISkip{Subscription: apiSubscription(subscription), Reason: fmt.Sprintf("no version that can be submitted (version states: %s)", strings.Join(states, ", "))})
			continue
		}
		if existing, ok := drafts.Items[submitcli.ReviewItemKey(asc.ReviewSubmissionItemTypeSubscriptionVersion, versionID)]; ok {
			if err := requireReviewSubscriptionOnDraft(d, subscription.ID, existing, drafts, req.Draft); err != nil {
				return err
			}
			skipped = append(skipped, reviewSubscriptionAPISkip{Subscription: apiSubscription(subscription), Reason: "already on review submission " + existing.SubmissionID})
			continue
		}
		toAttach = append(toAttach, submitcli.ReviewSubscriptionPlannedItem{
			ItemType:       asc.ReviewSubmissionItemTypeSubscriptionVersion,
			ResourceID:     versionID,
			SubscriptionID: subscription.ID,
		})
		attachedSubs = append(attachedSubs, apiSubscription(subscription))
	}

	payload := reviewSubscriptionReviewItemsOutput{
		AppID:              req.AppID,
		Operation:          "attach-group",
		GroupID:            groupID,
		GroupReferenceName: reviewSubscriptionRecordGroupLabel(groupSubscriptions, groupID),
		Items:              []submitcli.ReviewSubscriptionStagedItem{},
	}
	if len(toAttach) == 0 {
		if !slices.ContainsFunc(skipped, func(skip reviewSubscriptionAPISkip) bool {
			return strings.HasPrefix(skip.Reason, "already on review submission")
		}) {
			reasons := make([]string, 0, len(skipped))
			for _, skip := range skipped {
				reasons = append(reasons, fmt.Sprintf("%s: %s", skip.Subscription.ID, skip.Reason))
			}
			return submitcli.ReviewSubscriptionNotReadyError(fmt.Errorf("web review subscriptions attach-group: group %q has no subscription that can be added to a review submission (%s)", groupID, strings.Join(reasons, "; ")), "--group-id")
		}
	} else {
		first := !submitcli.AppHasApprovedSubscription(subscriptions, groupVersions)
		var companions []submitcli.ReviewSubscriptionPlannedItem
		preplanned := false
		if req.Draft.SubmissionID == "" && len(drafts.IDs) == 0 {
			// With no draft, plan before creating one.
			drafts.Platforms[""] = req.Draft.Platform
			if companions, err = submitcli.PlanReviewSubscriptionCompanions(requestCtx, client, req.AppID, groupID, groupVersions, first, drafts, ""); err != nil {
				return fmt.Errorf("web review subscriptions attach-group: %w", err)
			}
			preplanned = true
		}
		draft, err := selectReviewSubscriptionDraft(requestCtx, d, client, req.AppID, &drafts, req.Draft, first)
		if err != nil {
			return err
		}
		if !preplanned {
			if companions, err = submitcli.PlanReviewSubscriptionCompanions(requestCtx, client, req.AppID, groupID, groupVersions, first, drafts, draft.ID); err != nil {
				return fmt.Errorf("web review subscriptions attach-group: %w", err)
			}
		}
		planned := append(companions, toAttach...)
		noteReviewSubscriptionCompanions(d, req.AppID, first, planned)
		items, err := withWebSpinnerValueWith(d, "Adding subscription group to review submission", func() ([]submitcli.ReviewSubscriptionStagedItem, error) {
			return submitcli.ApplyReviewSubscriptionItems(requestCtx, d, client, drafts, draft, planned, nil, nil)
		})
		if err != nil {
			return fmt.Errorf("web review subscriptions attach-group: %w", err)
		}
		payload.ReviewSubmissionID = draft.ID
		payload.ReviewSubmissionCreated = draft.Created
		payload.Items = items
		payload.Changed = slices.ContainsFunc(items, func(item submitcli.ReviewSubscriptionStagedItem) bool { return item.Added })
		payload.ChangedSubscriptions = attachedSubs
	}
	payload.Skipped = skipped
	changedCount, skippedCount := len(payload.ChangedSubscriptions), len(skipped)
	payload.ChangedCount, payload.SkippedCount = &changedCount, &skippedCount
	return printReviewSubscriptionReviewItemsOutput(d, payload, req.Output, req.Pretty)
}
